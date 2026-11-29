package fabric

import (
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"opl-cloud/services/fabric/internal/fabric/sqlcgen"
	"opl-cloud/services/internal/postgresmigrate"
)

var ErrOperationNotFound = errors.New("fabric_operation_not_found")
var ErrOperationIdentityConflict = errors.New("fabric_operation_identity_conflict")
var ErrInvalidOperationPage = errors.New("invalid_fabric_operation_page")

const MaxFabricOperationPageSize = 100
const maxFabricOperationCursorSize = 1024

type FabricOperationPage struct {
	Operations []FabricOperation `json:"operations"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

type fabricOperationCursor struct {
	CreatedAt time.Time `json:"createdAt"`
	ID        string    `json:"id"`
}

// OperationStore is the infrastructure composition contract implemented by the
// unified in-memory and PostgreSQL backends. Application capabilities receive
// the narrow ports derived from this backend in NewServiceWithOperationStore.
type OperationStore interface {
	CancelWorkspaceLaunchQueuedCompute(context.Context, FabricOperation, string, time.Time) error
	WorkspaceLaunchStages(context.Context, string) ([]FabricOperation, error)
	RuntimeOperationStore
	Append(ctx context.Context, operation FabricOperation) error
	Get(ctx context.Context, id string) (FabricOperation, error)
	OperationByActionIdempotency(ctx context.Context, action, idempotencyKey string) (FabricOperation, bool, error)
	OperationByResourceActionIdempotency(ctx context.Context, resourceKind, resourceID, action, idempotencyKey string) (FabricOperation, bool, error)
	LatestResourceOperation(ctx context.Context, resourceKind, resourceID string) (FabricOperation, bool, error)
	WorkspaceRuntimeIdentityCandidates(ctx context.Context, workspaceID string) ([]FabricOperation, error)
	WorkspaceApplicationRuntimeOwnerCandidates(ctx context.Context, workspaceID string) ([]FabricOperation, error)
	SaveJobHeartbeat(ctx context.Context, operation FabricOperation) (FabricOperation, error)
	ComputeClaimTerminalOperation(ctx context.Context, approvalID, idempotencyKey string) (FabricOperation, bool, error)
	ClaimComputePoolRuntime(ctx context.Context, operation FabricOperation) (FabricOperation, bool, error)
	ComputePoolHead(ctx context.Context, poolKey string) (FabricOperation, bool, error)
	TryClaimComputePoolHead(ctx context.Context, operationID, poolKey, leaseOwner string, now, leaseExpiresAt time.Time) (FabricOperation, bool, error)
	ReleaseComputePoolHead(ctx context.Context, operationID, poolKey, leaseOwner string) error
	SaveComputeClaimRecovery(ctx context.Context, current, next FabricOperation) error
	List(ctx context.Context) ([]FabricOperation, error)
	ListPage(ctx context.Context, cursor string, limit int) (FabricOperationPage, error)
	ClaimMachine(ctx context.Context, ownership MachineOwnership) (MachineOwnership, bool, error)
	SaveMachineOwnership(ctx context.Context, ownership MachineOwnership) error
	MachineOwnership(ctx context.Context, resourceID string) (MachineOwnership, error)
	WithPoolLock(ctx context.Context, poolKey string, fn func(context.Context) error) error
}

type MemoryOperationStore struct {
	mu                sync.Mutex
	operation         []FabricOperation
	machineOwnerships map[string]MachineOwnership
	poolLocks         map[string]*sync.Mutex
}

func NewMemoryOperationStore() *MemoryOperationStore {
	return &MemoryOperationStore{machineOwnerships: map[string]MachineOwnership{}, poolLocks: map[string]*sync.Mutex{}}
}

func (s *MemoryOperationStore) WithPoolLock(ctx context.Context, poolKey string, fn func(context.Context) error) error {
	s.mu.Lock()
	lock := s.poolLocks[poolKey]
	if lock == nil {
		lock = &sync.Mutex{}
		s.poolLocks[poolKey] = lock
	}
	s.mu.Unlock()
	lock.Lock()
	defer lock.Unlock()
	return fn(ctx)
}

func computePoolLockKey(poolKey string) string {
	return "fabric-pool:" + poolKey
}

func (s *MemoryOperationStore) ClaimMachine(_ context.Context, ownership MachineOwnership) (MachineOwnership, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.machineOwnerships[ownership.ResourceID]; ok {
		if existing.Status == "released" {
			if !sameMachineOwnershipResource(existing, ownership) {
				return MachineOwnership{}, false, ErrMachineOwnershipConflict
			}
			for resourceID, candidate := range s.machineOwnerships {
				if resourceID != ownership.ResourceID && (candidate.MachineID == ownership.MachineID || (ownership.InstanceID != "" && candidate.InstanceID == ownership.InstanceID)) {
					return MachineOwnership{}, false, ErrMachineOwnershipConflict
				}
			}
			ownership.ID = existing.ID
			s.machineOwnerships[ownership.ResourceID] = ownership
			return ownership, true, nil
		}
		if !sameMachineOwnershipReplay(existing, ownership) {
			return MachineOwnership{}, false, ErrMachineOwnershipConflict
		}
		return existing, false, nil
	}
	for _, existing := range s.machineOwnerships {
		if existing.MachineID == ownership.MachineID || (ownership.InstanceID != "" && existing.InstanceID == ownership.InstanceID) {
			return MachineOwnership{}, false, ErrMachineOwnershipConflict
		}
	}
	s.machineOwnerships[ownership.ResourceID] = ownership
	return ownership, true, nil
}

func sameMachineOwnershipResource(existing, requested MachineOwnership) bool {
	return existing.ResourceID == requested.ResourceID && existing.AccountID == requested.AccountID && existing.WorkspaceID == requested.WorkspaceID && existing.PackageID == requested.PackageID
}

func sameMachineOwnershipReplay(existing, requested MachineOwnership) bool {
	return sameMachineOwnershipResource(existing, requested) && existing.MachineID == requested.MachineID && existing.InstanceID == requested.InstanceID
}

func (s *MemoryOperationStore) SaveMachineOwnership(_ context.Context, ownership MachineOwnership) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.machineOwnerships[ownership.ResourceID]; !ok {
		return ErrMachineOwnershipNotFound
	}
	s.machineOwnerships[ownership.ResourceID] = ownership
	return nil
}

func (s *MemoryOperationStore) MachineOwnership(_ context.Context, resourceID string) (MachineOwnership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ownership, ok := s.machineOwnerships[resourceID]
	if !ok {
		return MachineOwnership{}, ErrMachineOwnershipNotFound
	}
	return ownership, nil
}

func (s *MemoryOperationStore) ListMachineOwnerships(_ context.Context) ([]MachineOwnership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]MachineOwnership, 0, len(s.machineOwnerships))
	for _, ownership := range s.machineOwnerships {
		out = append(out, ownership)
	}
	return out, nil
}

func (s *MemoryOperationStore) Append(_ context.Context, operation FabricOperation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.operation = append(s.operation, operation)
	return nil
}

func (s *MemoryOperationStore) Get(_ context.Context, id string) (FabricOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := len(s.operation) - 1; index >= 0; index-- {
		if s.operation[index].ID == id {
			return s.operation[index], nil
		}
	}
	return FabricOperation{}, ErrOperationNotFound
}

func (s *MemoryOperationStore) OperationByActionIdempotency(_ context.Context, action, idempotencyKey string) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var match FabricOperation
	found := false
	for _, operation := range s.operation {
		if operation.Action != action || operation.IdempotencyKey != idempotencyKey {
			continue
		}
		if found {
			return FabricOperation{}, false, ErrOperationIdentityConflict
		}
		match, found = operation, true
	}
	return match, found, nil
}

func (s *MemoryOperationStore) OperationByResourceActionIdempotency(_ context.Context, resourceKind, resourceID, action, idempotencyKey string) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var match FabricOperation
	found := false
	for _, operation := range s.operation {
		if operation.ResourceKind != resourceKind || operation.ResourceID != resourceID || operation.Action != action || operation.IdempotencyKey != idempotencyKey {
			continue
		}
		if found {
			return FabricOperation{}, false, ErrOperationIdentityConflict
		}
		match, found = operation, true
	}
	return match, found, nil
}

func (s *MemoryOperationStore) LatestResourceOperation(_ context.Context, resourceKind, resourceID string) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest FabricOperation
	found := false
	for _, operation := range s.operation {
		if operation.ResourceKind != resourceKind || operation.ResourceID != resourceID {
			continue
		}
		if !found || operation.CreatedAt.After(latest.CreatedAt) || operation.CreatedAt.Equal(latest.CreatedAt) && operation.ID > latest.ID {
			latest, found = operation, true
		}
	}
	return latest, found, nil
}

func (s *MemoryOperationStore) WorkspaceRuntimeIdentityCandidates(_ context.Context, workspaceID string) ([]FabricOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return workspaceRuntimeIdentityCandidatesFromOperations(s.operation, workspaceID)
}

// WorkspaceApplicationRuntimeOwnerCandidates returns the durable
// workspace_application_runtime records of one workspace. The legacy runtime
// candidate semantics above stay untouched: application runtimes are a
// different resource kind with a different record shape, so ownership reads
// them through their own typed query instead of widening the legacy one.
func (s *MemoryOperationStore) WorkspaceApplicationRuntimeOwnerCandidates(_ context.Context, workspaceID string) ([]FabricOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := make([]FabricOperation, 0, 1)
	for _, operation := range s.operation {
		if operation.WorkspaceID == workspaceID && operation.ResourceKind == "workspace_application_runtime" {
			candidates = append(candidates, operation)
		}
	}
	return candidates, nil
}

type canonicalWorkspaceRuntimeParent struct {
	operation FabricOperation
	binding   WorkspaceLaunchStageBinding
	record    workspaceLaunchStageRecord
}

func workspaceRuntimePredecessorEvidence(operations []FabricOperation, workspaceID, runtimeOperationID string) (WorkspaceRuntime, bool) {
	var match WorkspaceRuntime
	found := false
	for _, operation := range operations {
		if operation.WorkspaceID != workspaceID || operation.ResourceKind != "workspace_runtime" || operation.Status != "succeeded" ||
			operation.Action == "repair_workspace_runtime" {
			continue
		}
		var runtime WorkspaceRuntime
		if !decodeOperationResource(operation, &runtime) || runtime.OperationID != runtimeOperationID || runtime.WorkspaceID != workspaceID ||
			runtime.ID == "" || runtime.ServiceName == "" || runtime.ImageID == "" {
			continue
		}
		if found && (match.ID != runtime.ID || match.OperationID != runtime.OperationID || match.ServiceName != runtime.ServiceName || match.ImageID != runtime.ImageID) {
			return WorkspaceRuntime{}, false
		}
		match, found = runtime, true
	}
	return match, found
}

func workspaceRuntimeRepairCandidateFromOperations(operations []FabricOperation, workspaceID string) (FabricOperation, bool, error) {
	var candidate FabricOperation
	found := false
	for _, operation := range operations {
		if operation.WorkspaceID != workspaceID || operation.Action != "repair_workspace_runtime" {
			continue
		}
		if operation.Status != "succeeded" {
			continue
		}
		if found || operation.ResourceKind != "workspace_runtime" || operation.ResourceID != workspaceID || operation.ID == "" ||
			operation.IdempotencyKey == "" || operation.RequestHash == "" {
			return FabricOperation{}, false, ErrLaunchStageBindingConflict
		}
		var runtime WorkspaceRuntime
		if !decodeOperationResource(operation, &runtime) || runtime.WorkspaceID != workspaceID || runtime.ID == "" || runtime.ServiceName == "" {
			return FabricOperation{}, false, ErrLaunchStageBindingConflict
		}
		binding, err := workspaceRuntimeRepairBindingFromOperation(operation, runtime, operations)
		if err != nil {
			return FabricOperation{}, false, err
		}
		if runtime.OperationID != binding.ReplacementRuntimeOperationID || runtime.ImageID != binding.ImageID {
			return FabricOperation{}, false, ErrLaunchStageBindingConflict
		}
		predecessor, predecessorFound := workspaceRuntimePredecessorEvidence(operations, workspaceID, binding.PreviousRuntimeOperationID)
		if !predecessorFound || predecessor.ID != runtime.ID || predecessor.ServiceName != runtime.ServiceName ||
			operation.AccountID == "" || predecessor.OperationID != binding.PreviousRuntimeOperationID {
			return FabricOperation{}, false, ErrLaunchStageBindingConflict
		}
		candidate, found = operation, true
	}
	return candidate, found, nil
}

// workspaceRuntimeRepairBindingFromOperation preserves authoritative readback
// for the first repair implementation, which persisted the replacement
// Runtime resource but omitted the redacted repair binding. The replacement
// operation identity and predecessor resource are both required before the
// binding is derived; malformed or ambiguous records still fail closed.
func workspaceRuntimeRepairBindingFromOperation(operation FabricOperation, runtime WorkspaceRuntime, operations []FabricOperation) (workspaceRuntimeRepairBinding, error) {
	value, present := operation.RedactedProviderPayload[workspaceRuntimeRepairPayloadKey]
	if present {
		body, err := json.Marshal(value)
		var binding workspaceRuntimeRepairBinding
		if err != nil || json.Unmarshal(body, &binding) != nil || binding.SchemaVersion != 1 || binding.PreviousRuntimeOperationID == "" ||
			binding.ReplacementRuntimeOperationID == "" || binding.ReplacementRuntimeOperationID == binding.PreviousRuntimeOperationID || binding.ImageID == "" {
			return workspaceRuntimeRepairBinding{}, ErrLaunchStageBindingConflict
		}
		return binding, nil
	}
	if operation.IdempotencyKey == "" || !strings.HasSuffix(runtime.OperationID, ":create") ||
		operation.IdempotencyKey != strings.TrimSuffix(runtime.OperationID, ":create") {
		return workspaceRuntimeRepairBinding{}, ErrLaunchStageBindingConflict
	}
	launchID, _, found := strings.Cut(operation.IdempotencyKey, ":runtime-repair:")
	if !found || launchID == "" || strings.Contains(launchID, ":") {
		return workspaceRuntimeRepairBinding{}, ErrLaunchStageBindingConflict
	}
	previousRuntimeOperationID := launchID + ":runtime"
	predecessor, found := workspaceRuntimePredecessorEvidence(operations, operation.WorkspaceID, previousRuntimeOperationID)
	if !found || predecessor.ID != runtime.ID || predecessor.ServiceName != runtime.ServiceName || predecessor.OperationID != previousRuntimeOperationID {
		return workspaceRuntimeRepairBinding{}, ErrLaunchStageBindingConflict
	}
	return workspaceRuntimeRepairBinding{
		SchemaVersion: 1, PreviousRuntimeOperationID: previousRuntimeOperationID,
		ReplacementRuntimeOperationID: runtime.OperationID, ImageID: runtime.ImageID,
	}, nil
}

func workspaceRuntimeImageReplacementProviderMutation(child FabricOperation, binding providerMutationBinding, operationsByOperationID map[string][]FabricOperation) bool {
	parents := operationsByOperationID[binding.Parent.FabricOperationID]
	if len(parents) != 1 {
		return false
	}
	replacement := parents[0]
	if replacement.Action != workspaceRuntimeImageReplacementAction || replacement.ResourceKind != "workspace_runtime" ||
		replacement.ResourceID != replacement.WorkspaceID || replacement.OperationID != replacement.IdempotencyKey ||
		replacement.AccountID == "" || replacement.WorkspaceID == "" ||
		(replacement.Status != "started" && replacement.Status != "succeeded") ||
		binding.Parent.LaunchOperationID == "" || binding.Parent.AccountID != replacement.AccountID ||
		binding.Parent.WorkspaceID != replacement.WorkspaceID || binding.Parent.Stage != "runtime" ||
		binding.Parent.Action != "ensure_runtime" || binding.Parent.IdempotencyKey != replacement.IdempotencyKey ||
		binding.Parent.RequestHash != replacement.RequestHash || binding.ResourceKind != "workspace_runtime" || child.Status != "succeeded" {
		return false
	}
	rawInput, ok := replacement.RedactedProviderPayload["replacement"]
	if !ok {
		return false
	}
	var input WorkspaceRuntimeImageReplacementInput
	var runtime WorkspaceRuntime
	if !decodeStrictJSON(mustJSON(rawInput), &input) || !decodeOperationResource(child, &runtime) {
		return false
	}
	return replacement.RequestHash == hashInput(input) && input.LaunchOperationID == binding.Parent.LaunchOperationID && input.AccountID == replacement.AccountID &&
		input.WorkspaceID == replacement.WorkspaceID && input.RuntimeServiceName == binding.Parent.ExpectedResourceBinding &&
		input.RuntimeServiceName == binding.ResourceID && input.RuntimeServiceName == binding.ExpectedResourceBinding &&
		runtime.ID == input.RuntimeID && runtime.OperationID == input.RuntimeOperationID && runtime.WorkspaceID == input.WorkspaceID &&
		runtime.ServiceName == input.RuntimeServiceName && runtime.ImageID == input.ReplacementImageDigest
}

func legacyLocalDockerRuntimeReadbackCandidate(child FabricOperation, binding providerMutationBinding, parent canonicalWorkspaceRuntimeParent) (FabricOperation, bool) {
	if parent.operation.Provider != "local-docker" || child.Provider != "local-docker" || binding.Action != "local_docker_runtime_create" ||
		child.Status != "failed" || child.ErrorCode != "local_docker_runtime_readback_mismatch" || child.Retryable ||
		child.CreatedAt.IsZero() || child.FinishedAt.IsZero() {
		return FabricOperation{}, false
	}
	state, err := decodeLocalDockerWorkspaceLaunchState(parent.record)
	if err != nil || state.Runtime == nil {
		return FabricOperation{}, false
	}
	runtime := *state.Runtime
	resources := parent.record.Resources
	if runtime.ID == "" || runtime.ID != binding.ResourceID || runtime.ID != resources.RuntimeID ||
		runtime.OperationID != parent.operation.ID || runtime.WorkspaceID != parent.operation.WorkspaceID ||
		runtime.ServiceName == "" || runtime.ServiceName != binding.ExpectedResourceBinding || runtime.ServiceName != resources.RuntimeServiceName ||
		runtime.URL == "" || runtime.URL != resources.RuntimeURL || !validWorkspaceRuntimeImageIdentity(runtime.ImageID) ||
		runtime.Status != "running" || !runtime.Ready || runtime.Access.Password != "" ||
		runtime.Access.Username == "" || runtime.Access.Username != resources.RuntimeUsername ||
		runtime.Access.CredentialStatus != "configured" || runtime.Access.CredentialStatus != resources.RuntimeCredentialStatus ||
		runtime.Access.CredentialVersion == "" || runtime.Access.CredentialVersion != resources.RuntimeCredentialVersion ||
		runtime.Access.SecretRef == "" || runtime.Access.SecretRef != resources.RuntimeCredentialSecretRef {
		return FabricOperation{}, false
	}
	var failed WorkspaceRuntime
	if !decodeOperationResource(child, &failed) || failed.ID != runtime.ID || failed.WorkspaceID != runtime.WorkspaceID ||
		failed.OperationID != "" && failed.OperationID != runtime.OperationID ||
		failed.URL != "" && failed.URL != runtime.URL || failed.ServiceName != "" && failed.ServiceName != runtime.ServiceName ||
		failed.ImageID != "" && failed.ImageID != runtime.ImageID || failed.ProviderRequestID != "" && failed.ProviderRequestID != runtime.ProviderRequestID ||
		failed.Access.Username != "" && failed.Access.Username != runtime.Access.Username ||
		failed.Access.CredentialStatus != "" && failed.Access.CredentialStatus != runtime.Access.CredentialStatus ||
		failed.Access.CredentialVersion != "" && failed.Access.CredentialVersion != runtime.Access.CredentialVersion ||
		failed.Access.SecretRef != "" && failed.Access.SecretRef != runtime.Access.SecretRef || failed.Access.Password != "" {
		return FabricOperation{}, false
	}
	candidate := child
	fillOperationResource(&candidate, runtime)
	return candidate, true
}

func workspaceRuntimeIdentityCandidatesFromOperations(operations []FabricOperation, workspaceID string) ([]FabricOperation, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return nil, ErrLaunchStageBindingConflict
	}
	if repair, found, err := workspaceRuntimeRepairCandidateFromOperations(operations, workspaceID); err != nil {
		return nil, err
	} else if found {
		return []FabricOperation{repair}, nil
	}
	byID := make(map[string]FabricOperation, len(operations))
	operationsByOperationID := make(map[string][]FabricOperation, len(operations))
	parents := map[string]canonicalWorkspaceRuntimeParent{}
	children := make([]FabricOperation, 0, 2)
	matches := make([]FabricOperation, 0, 2)
	for _, operation := range operations {
		if operation.ID == "" {
			if operation.WorkspaceID == workspaceID && (operation.Action == "create_workspace_runtime" || operation.Action == "ensure_runtime" || operation.ResourceKind == "workspace_runtime" || operation.ResourceKind == "workspace_launch_stage") {
				return nil, ErrLaunchStageBindingConflict
			}
			continue
		}
		if _, exists := byID[operation.ID]; exists {
			return nil, ErrLaunchStageBindingConflict
		}
		byID[operation.ID] = operation
		if operation.WorkspaceID != workspaceID {
			continue
		}
		if operation.OperationID != "" {
			operationsByOperationID[operation.OperationID] = append(operationsByOperationID[operation.OperationID], operation)
		}
		if operation.Action == "create_workspace_runtime" && operation.ResourceKind == "workspace_runtime" && operation.Status == "succeeded" && operation.ResourceID == workspaceID {
			matches = append(matches, operation)
		}
		if operation.Action == "ensure_runtime" || operation.ResourceKind == "workspace_launch_stage" {
			binding, bindingOK := decodeLaunchStageBinding(operation)
			if !bindingOK {
				if operation.Action == "ensure_runtime" {
					return nil, ErrLaunchStageBindingConflict
				}
				continue
			}
			if binding.Stage != "runtime" {
				continue
			}
			record, recordOK := decodeWorkspaceLaunchStageRecord(operation)
			if !recordOK || operation.Status != "succeeded" || operation.Action != "ensure_runtime" ||
				operation.ResourceKind != "workspace_launch_stage" || operation.ID != binding.FabricOperationID ||
				operation.OperationID != binding.FabricOperationID || operation.ResourceID != binding.FabricOperationID ||
				binding.WorkspaceID != workspaceID || operation.Provider == "" || operation.Provider != record.ProviderProfileRef ||
				record.RequestResources.RuntimeBindingRef != binding.ExpectedResourceBinding ||
				!workspaceLaunchResourcesContain(record.Resources, record.RequestResources) ||
				record.Resources.RuntimeBindingRef != operation.ID || record.Resources.RuntimeID == "" ||
				record.Resources.RuntimeServiceName == "" {
				return nil, ErrLaunchStageBindingConflict
			}
			parents[operation.ID] = canonicalWorkspaceRuntimeParent{operation: operation, binding: binding, record: record}
		}
		if operation.ResourceKind == "workspace_runtime" {
			if _, canonical := operation.RedactedProviderPayload[providerMutationBindingPayloadKey]; canonical {
				children = append(children, operation)
			}
		}
	}

	childCounts := map[string]int{}
	legacyParents := map[string]bool{}
	for _, child := range children {
		binding, ok := decodeProviderMutationBinding(child)
		if !ok {
			return nil, ErrLaunchStageBindingConflict
		}
		parent, ok := parents[binding.Parent.FabricOperationID]
		if !ok {
			if workspaceRuntimeImageReplacementProviderMutation(child, binding, operationsByOperationID) {
				continue
			}
			return nil, ErrLaunchStageBindingConflict
		}
		if binding.ResourceKind != "workspace_runtime" || binding.Parent.Stage != "runtime" || binding.Parent.Action != "ensure_runtime" ||
			binding.Parent.WorkspaceID != workspaceID ||
			binding.FabricOperationID != providerMutationOperationID(binding.Parent, binding.Action, binding.ResourceKind, binding.ResourceID, binding.ExpectedResourceBinding) {
			return nil, ErrLaunchStageBindingConflict
		}
		if parent.binding != binding.Parent || child.Provider == "" || child.Provider != parent.operation.Provider {
			return nil, ErrLaunchStageBindingConflict
		}
		if child.Status != "succeeded" {
			var compatible bool
			child, compatible = legacyLocalDockerRuntimeReadbackCandidate(child, binding, parent)
			if !compatible {
				return nil, ErrLaunchStageBindingConflict
			}
			legacyParents[parent.operation.ID] = true
		}
		var runtime WorkspaceRuntime
		if !decodeOperationResource(child, &runtime) || runtime.ID == "" || runtime.ID != binding.ResourceID ||
			runtime.ID != parent.record.Resources.RuntimeID || runtime.WorkspaceID != workspaceID ||
			runtime.OperationID != parent.operation.ID || runtime.ServiceName == "" ||
			runtime.ServiceName != binding.ExpectedResourceBinding || runtime.ServiceName != parent.record.Resources.RuntimeServiceName {
			return nil, ErrLaunchStageBindingConflict
		}
		childCounts[parent.operation.ID]++
		matches = append(matches, child)
	}
	for parentID := range parents {
		if childCounts[parentID] == 0 || legacyParents[parentID] && childCounts[parentID] != 1 {
			return nil, ErrLaunchStageBindingConflict
		}
	}
	sortFabricOperations(matches)
	if len(matches) > 2 {
		matches = matches[:2]
	}
	return matches, nil
}

func (s *MemoryOperationStore) SaveJobHeartbeat(_ context.Context, operation FabricOperation) (FabricOperation, error) {
	if !validJobHeartbeatOperation(operation) {
		return FabricOperation{}, ErrOperationIdentityConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		current := s.operation[index]
		if current.ID != operation.ID {
			continue
		}
		if !sameJobHeartbeatIdentity(current, operation) {
			return FabricOperation{}, ErrOperationIdentityConflict
		}
		if !operation.StartedAt.After(current.StartedAt) {
			return current, nil
		}
		operation.CreatedAt = current.CreatedAt
		s.operation[index] = operation
		return operation, nil
	}
	s.operation = append(s.operation, operation)
	return operation, nil
}

func (s *MemoryOperationStore) ComputeClaimTerminalOperation(_ context.Context, approvalID, idempotencyKey string) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var match FabricOperation
	found := false
	for _, operation := range s.operation {
		if operation.Action != "create_compute_allocation" || !computeClaimTerminalIdentityMatches(operation, approvalID, idempotencyKey) {
			continue
		}
		if found {
			return FabricOperation{}, false, ErrOperationIdentityConflict
		}
		match, found = operation, true
	}
	return match, found, nil
}

func computeClaimTerminalIdentityMatches(operation FabricOperation, approvalID, idempotencyKey string) bool {
	value, present := operation.RedactedProviderPayload[computeClaimTerminalEvidencePayloadKey]
	if !present {
		return false
	}
	body, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var identity struct {
		OperatorApprovalID     string `json:"operatorApprovalId"`
		OperatorIdempotencyKey string `json:"operatorIdempotencyKey"`
	}
	if json.Unmarshal(body, &identity) != nil {
		return false
	}
	return identity.OperatorApprovalID == approvalID || identity.OperatorIdempotencyKey == idempotencyKey
}

func (s *MemoryOperationStore) ClaimRuntime(_ context.Context, operation FabricOperation) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimRuntimeLocked(operation)
}

func (s *MemoryOperationStore) ClaimComputePoolRuntime(_ context.Context, operation FabricOperation) (FabricOperation, bool, error) {
	if strings.TrimSpace(operation.ComputePoolKey) == "" {
		return FabricOperation{}, false, fmt.Errorf("compute_pool_key_required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index, existing := range s.operation {
		if existing.Action == operation.Action && existing.IdempotencyKey == operation.IdempotencyKey &&
			existing.ResourceKind == "workspace_launch_stage" && existing.Status == "failed" && sameRuntimeOperationRequest(existing, operation) {
			if head := memoryComputePoolHeadIndex(s.operation, operation.ComputePoolKey); head >= 0 && s.operation[head].ID != existing.ID {
				return existing, false, nil
			}
			existing.ComputePoolKey, existing.Status, existing.ErrorCode = operation.ComputePoolKey, "started", ""
			existing.StartedAt, existing.FinishedAt, existing.Retryable = operation.StartedAt, time.Time{}, false
			existing.ComputePoolLeaseOwner, existing.ComputePoolLeaseExpires = "", nil
			s.operation[index] = existing
			return existing, true, nil
		}
	}
	operation.CreatedAt = time.Now().UTC()
	return s.claimRuntimeLocked(operation)
}

func (s *MemoryOperationStore) claimRuntimeLocked(operation FabricOperation) (FabricOperation, bool, error) {
	for index := len(s.operation) - 1; index >= 0; index-- {
		existing := s.operation[index]
		if existing.Action == operation.Action && existing.IdempotencyKey == operation.IdempotencyKey && existing.Status != "rejected" {
			if existing.RequestHash == operation.RequestHash && existing.ComputePoolKey == "" && operation.ComputePoolKey != "" {
				existing.ComputePoolKey = operation.ComputePoolKey
				s.operation[index] = existing
			}
			if existing.Action == "destroy_workspace_runtime" && existing.Status == "failed" {
				if !sameRuntimeOperationRequest(existing, operation) {
					return existing, false, ErrRuntimeIdempotencyConflict
				}
				operation.ID = existing.ID
				s.operation[index] = operation
				return operation, true, nil
			}
			if existing.ResourceKind == "workspace_launch_stage" && existing.Status == "failed" &&
				existing.RequestHash == operation.RequestHash && existing.ResourceID == operation.ResourceID &&
				existing.AccountID == operation.AccountID && existing.WorkspaceID == operation.WorkspaceID {
				operation.ID = existing.ID
				operation.CreatedAt = existing.CreatedAt
				s.operation[index] = operation
				return operation, true, nil
			}
			return existing, false, nil
		}
	}
	s.operation = append(s.operation, operation)
	return operation, true, nil
}

func (s *MemoryOperationStore) TryClaimComputePoolHead(_ context.Context, operationID, poolKey, leaseOwner string, now, leaseExpiresAt time.Time) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := memoryComputePoolHeadIndex(s.operation, poolKey)
	if head < 0 {
		return FabricOperation{}, false, fmt.Errorf("compute_pool_head_not_found")
	}
	current := s.operation[head]
	if current.ID != operationID {
		return current, false, nil
	}
	if current.Status != "started" {
		return current, false, nil
	}
	if current.ComputePoolLeaseOwner != "" && current.ComputePoolLeaseOwner != leaseOwner && current.ComputePoolLeaseExpires != nil && current.ComputePoolLeaseExpires.After(now) {
		return current, false, nil
	}
	current.ComputePoolLeaseOwner = leaseOwner
	current.ComputePoolLeaseExpires = &leaseExpiresAt
	s.operation[head] = current
	return current, true, nil
}

func (s *MemoryOperationStore) ComputePoolHead(_ context.Context, poolKey string) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	head := memoryComputePoolHeadIndex(s.operation, poolKey)
	if head < 0 {
		return FabricOperation{}, false, nil
	}
	return s.operation[head], true, nil
}

func memoryComputePoolHeadIndex(operations []FabricOperation, poolKey string) int {
	head := -1
	for index := range operations {
		operation := operations[index]
		if !computePoolAction(operation.Action) || !computePoolHeadStatus(operation.Status) || operation.ComputePoolKey != poolKey {
			continue
		}
		if head < 0 || operation.CreatedAt.Before(operations[head].CreatedAt) || (operation.CreatedAt.Equal(operations[head].CreatedAt) && operation.ID < operations[head].ID) {
			head = index
		}
	}
	return head
}

func (s *MemoryOperationStore) ReleaseComputePoolHead(_ context.Context, operationID, poolKey, leaseOwner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		operation := s.operation[index]
		if operation.ID != operationID {
			continue
		}
		if operation.ComputePoolKey != poolKey || operation.ComputePoolLeaseOwner != leaseOwner {
			return ErrRuntimeOperationNotCurrent
		}
		operation.ComputePoolLeaseOwner = ""
		operation.ComputePoolLeaseExpires = nil
		s.operation[index] = operation
		return nil
	}
	return fmt.Errorf("runtime_operation_not_found")
}

func (s *MemoryOperationStore) ReclaimRuntime(_ context.Context, id string, priorStartedAt, startedAt time.Time) (FabricOperation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		operation := s.operation[index]
		if operation.ID != id {
			continue
		}
		if operation.Status == "started" && operation.StartedAt.Equal(priorStartedAt) {
			operation.StartedAt = startedAt
			operation.FinishedAt = time.Time{}
			operation.ErrorCode = ""
			operation.Retryable = false
			s.operation[index] = operation
			return operation, true, nil
		}
		return operation, false, nil
	}
	return FabricOperation{}, false, fmt.Errorf("runtime_operation_not_found")
}

func sameRuntimeOperationRequest(existing, requested FabricOperation) bool {
	return existing.Action == requested.Action &&
		existing.ResourceKind == requested.ResourceKind &&
		existing.ResourceID == requested.ResourceID &&
		existing.AccountID == requested.AccountID &&
		existing.WorkspaceID == requested.WorkspaceID &&
		existing.IdempotencyKey == requested.IdempotencyKey &&
		existing.RequestHash == requested.RequestHash
}

func sameRuntimeReadbackIdentity(current, expected FabricOperation) bool {
	return current.ID == expected.ID && current.OperationID == expected.OperationID &&
		current.CallerService == expected.CallerService && current.Action == expected.Action &&
		current.ResourceKind == expected.ResourceKind && current.ResourceID == expected.ResourceID &&
		current.AccountID == expected.AccountID && current.WorkspaceID == expected.WorkspaceID &&
		current.Provider == expected.Provider && current.ProviderRequestID == expected.ProviderRequestID &&
		current.IdempotencyKey == expected.IdempotencyKey && current.RequestHash == expected.RequestHash &&
		current.Status == expected.Status && current.StartedAt.Equal(expected.StartedAt) &&
		current.ComputePoolKey == expected.ComputePoolKey && current.ComputePoolLeaseOwner == expected.ComputePoolLeaseOwner &&
		sameOptionalTime(current.ComputePoolLeaseExpires, expected.ComputePoolLeaseExpires)
}

func validRuntimeReadbackConvergence(expected, next FabricOperation) bool {
	return expected.ID != "" && (expected.Status == "started" || expected.Status == "failed") && next.ID == expected.ID &&
		next.Status == "succeeded" && !next.FinishedAt.IsZero() &&
		next.OperationID == expected.OperationID && next.CallerService == expected.CallerService &&
		next.Action == expected.Action && next.ResourceKind == expected.ResourceKind &&
		next.AccountID == expected.AccountID && next.WorkspaceID == expected.WorkspaceID &&
		next.IdempotencyKey == expected.IdempotencyKey && next.RequestHash == expected.RequestHash &&
		next.StartedAt.Equal(expected.StartedAt)
}

func sameOptionalTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

func sameWorkspaceLaunchStageDiagnosticOperation(left, right FabricOperation) bool {
	return sameRuntimeReadbackIdentity(left, right) && left.ErrorCode == right.ErrorCode && left.Retryable == right.Retryable &&
		left.FinishedAt.Equal(right.FinishedAt) && left.CreatedAt.Equal(right.CreatedAt) &&
		left.ComputePoolKey == right.ComputePoolKey && left.ComputePoolLeaseOwner == right.ComputePoolLeaseOwner &&
		sameOptionalTime(left.ComputePoolLeaseExpires, right.ComputePoolLeaseExpires)
}

func workspaceLaunchStagePayloadWithoutDiagnostic(operation FabricOperation) (string, error) {
	payload := make(map[string]any, len(operation.RedactedProviderPayload))
	for key, value := range operation.RedactedProviderPayload {
		if key != workspaceLaunchStageDiagnosticPayloadKey {
			payload[key] = value
		}
	}
	body, err := json.Marshal(payload)
	return string(body), err
}

func validWorkspaceLaunchStageDiagnosticConvergence(expected, next FabricOperation) bool {
	binding, bindingOK := decodeLaunchStageBinding(expected)
	diagnostic, diagnosticOK := decodeWorkspaceLaunchStageDiagnostic(next)
	if !bindingOK || !diagnosticOK || binding.Stage != "runtime" || expected.Provider != "tencent-tke" ||
		!sameWorkspaceLaunchStageDiagnosticOperation(expected, next) {
		return false
	}
	expectedPayload, expectedErr := workspaceLaunchStagePayloadWithoutDiagnostic(expected)
	nextPayload, nextErr := workspaceLaunchStagePayloadWithoutDiagnostic(next)
	if expectedErr != nil || nextErr != nil || expectedPayload != nextPayload {
		return false
	}
	if previous, ok := decodeWorkspaceLaunchStageDiagnostic(expected); ok {
		previousAt, previousErr := time.Parse(time.RFC3339Nano, previous.ObservedAt)
		nextAt, nextErr := time.Parse(time.RFC3339Nano, diagnostic.ObservedAt)
		if previousErr != nil || nextErr != nil || nextAt.Before(previousAt) {
			return false
		}
	}
	return true
}

func sameProviderMutationReplayEpochIdentity(left, right providerMutationReplayEpoch) bool {
	return left.SchemaVersion == right.SchemaVersion && left.ReplayID == right.ReplayID &&
		left.ParentFabricOperationID == right.ParentFabricOperationID && left.ChildOperationID == right.ChildOperationID &&
		left.IdempotencyKey == right.IdempotencyKey && left.ReplayClass == right.ReplayClass && left.AuthorityDigest == right.AuthorityDigest &&
		left.PreviousImageDigest == right.PreviousImageDigest && left.ReplacementImageDigest == right.ReplacementImageDigest
}

func validSucceededGenericRuntimeImageRevisionEpochUpgrade(expected FabricOperation, previous, next providerMutationReplayEpoch) bool {
	return previous.ReplayClass == "" && previous.State == "succeeded" &&
		previous.SchemaVersion == next.SchemaVersion && previous.ReplayID == next.ReplayID &&
		previous.ParentFabricOperationID == next.ParentFabricOperationID && previous.ChildOperationID == next.ChildOperationID &&
		previous.IdempotencyKey == next.IdempotencyKey && next.State == "leased" &&
		next.LeaseGeneration == previous.LeaseGeneration+1 && next.LeaseExpiresAt != previous.LeaseExpiresAt &&
		next.DispatchStartedAt == "" && correctableSucceededRuntimeImageRevision(expected, next)
}

func validPendingRuntimeImageRevisionSupersession(expected, next FabricOperation, previous, current providerMutationReplayEpoch) bool {
	var persisted, retained WorkspaceRuntime
	return expected.Status == "succeeded" && previous.ReplayClass == providerMutationRuntimeImageRevisionReplayClass &&
		previous.State == "awaiting_readback" && previous.DispatchStartedAt != "" && previous.CompletedAt == "" &&
		current.ReplayClass == providerMutationRuntimeImageRevisionReplayClass && current.State == "leased" &&
		previous.SchemaVersion == current.SchemaVersion && previous.ReplayID == current.ReplayID &&
		previous.ParentFabricOperationID == current.ParentFabricOperationID && previous.ChildOperationID == current.ChildOperationID &&
		previous.IdempotencyKey == current.IdempotencyKey && previous.AuthorityDigest != current.AuthorityDigest &&
		current.PreviousImageDigest == previous.ReplacementImageDigest && current.ReplacementImageDigest != previous.PreviousImageDigest &&
		current.ReplacementImageDigest != previous.ReplacementImageDigest && current.LeaseGeneration == previous.LeaseGeneration+1 &&
		current.LeaseExpiresAt != previous.LeaseExpiresAt && current.DispatchStartedAt == "" && current.CompletedAt == "" &&
		decodeOperationResource(expected, &persisted) && decodeOperationResource(next, &retained) &&
		persisted.ImageID == previous.PreviousImageDigest && retained.ImageID == previous.ReplacementImageDigest &&
		retained.Status == "unready" && !retained.Ready && retained.ProviderRequestID == persisted.ProviderRequestID &&
		retained.CreatedAt.Equal(persisted.CreatedAt) && sameWorkspaceRuntimeRevisionIdentity(persisted, retained)
}

func validProviderMutationReplayEpochTransition(expected, next FabricOperation) bool {
	nextEpoch, nextOK := decodeProviderMutationReplayEpoch(next)
	if !nextOK {
		return false
	}
	expectedEpoch, expectedEpochOK := decodeProviderMutationReplayEpoch(expected)
	supersession := expectedEpochOK && validPendingRuntimeImageRevisionSupersession(expected, next, expectedEpoch, nextEpoch)
	if !sameRuntimeReadbackIdentity(expected, next) || expected.Status != next.Status ||
		expected.Status != "started" && expected.Status != "failed" && !correctableSucceededNodeClaim(expected) && !correctableSucceededRuntimeImageRevision(expected, nextEpoch) && !supersession ||
		!sameProviderMutationState(expected, next) {
		return false
	}
	_, expectedHasEpoch := expected.RedactedProviderPayload[providerMutationReplayEpochPayloadKey]
	if !expectedHasEpoch {
		return nextEpoch.State == "leased" && nextEpoch.LeaseGeneration == 1
	}
	if !expectedEpochOK {
		return false
	}
	if !sameProviderMutationReplayEpochIdentity(expectedEpoch, nextEpoch) {
		return validSucceededGenericRuntimeImageRevisionEpochUpgrade(expected, expectedEpoch, nextEpoch) || supersession
	}
	if expectedEpoch.State == "succeeded" || expectedEpoch.State == "blocked" {
		return false
	}
	switch {
	case (expectedEpoch.State == "leased" || expectedEpoch.State == "awaiting_readback") && nextEpoch.State == "leased":
		return nextEpoch.LeaseGeneration == expectedEpoch.LeaseGeneration+1 && nextEpoch.LeaseExpiresAt != expectedEpoch.LeaseExpiresAt &&
			nextEpoch.DispatchStartedAt == expectedEpoch.DispatchStartedAt
	case expectedEpoch.State == "leased" && nextEpoch.State == "awaiting_readback":
		return nextEpoch.LeaseGeneration == expectedEpoch.LeaseGeneration && nextEpoch.LeaseExpiresAt == expectedEpoch.LeaseExpiresAt &&
			nextEpoch.DispatchStartedAt != "" && (expectedEpoch.DispatchStartedAt == "" || nextEpoch.DispatchStartedAt == expectedEpoch.DispatchStartedAt)
	case expectedEpoch.State == "leased" && nextEpoch.State == "blocked":
		return expectedEpoch.DispatchStartedAt == "" && nextEpoch.LeaseGeneration == expectedEpoch.LeaseGeneration &&
			nextEpoch.LeaseExpiresAt == expectedEpoch.LeaseExpiresAt
	default:
		return false
	}
}

func sameProviderMutationTerminalIdentity(expected, next FabricOperation) bool {
	return next.ID == expected.ID && next.OperationID == expected.OperationID && next.CallerService == expected.CallerService &&
		next.Action == expected.Action && next.ResourceKind == expected.ResourceKind && next.ResourceID == expected.ResourceID &&
		next.AccountID == expected.AccountID && next.WorkspaceID == expected.WorkspaceID && next.Provider == expected.Provider &&
		next.IdempotencyKey == expected.IdempotencyKey && next.RequestHash == expected.RequestHash && next.StartedAt.Equal(expected.StartedAt)
}

func validProviderMutationReplayConvergence(expected, next FabricOperation) bool {
	expectedEpoch, expectedOK := decodeProviderMutationReplayEpoch(expected)
	if expected.ID == "" || expected.Status != "started" && expected.Status != "failed" && !correctableSucceededNodeClaim(expected) && !(expectedOK && correctableSucceededRuntimeImageRevision(expected, expectedEpoch)) ||
		next.Status != "succeeded" || next.FinishedAt.IsZero() ||
		!sameProviderMutationTerminalIdentity(expected, next) {
		return false
	}
	nextEpoch, nextOK := decodeProviderMutationReplayEpoch(next)
	if !expectedOK || !nextOK || !sameProviderMutationReplayEpochIdentity(expectedEpoch, nextEpoch) ||
		expectedEpoch.State != "leased" && expectedEpoch.State != "awaiting_readback" || nextEpoch.State != "succeeded" ||
		nextEpoch.LeaseGeneration != expectedEpoch.LeaseGeneration || nextEpoch.LeaseExpiresAt != expectedEpoch.LeaseExpiresAt ||
		nextEpoch.DispatchStartedAt != expectedEpoch.DispatchStartedAt {
		return false
	}
	expectedBinding, expectedBindingOK := decodeProviderMutationBinding(expected)
	nextBinding, nextBindingOK := decodeProviderMutationBinding(next)
	return expectedBindingOK && nextBindingOK && expectedBinding == nextBinding && sameProviderMutationState(expected, next)
}

func correctableSucceededRuntimeImageRevision(operation FabricOperation, epoch providerMutationReplayEpoch) bool {
	binding, bindingOK := decodeProviderMutationBinding(operation)
	var runtime WorkspaceRuntime
	return bindingOK && operation.Status == "succeeded" && epoch.ReplayClass == providerMutationRuntimeImageRevisionReplayClass &&
		binding.Action == "tencent_workspace_runtime_apply" && binding.ResourceKind == "workspace_runtime" &&
		binding.Parent.Stage == "runtime" && binding.Parent.Action == "ensure_runtime" &&
		epoch.ParentFabricOperationID == binding.Parent.FabricOperationID && epoch.ChildOperationID == operation.ID &&
		decodeOperationResource(operation, &runtime) && runtime.ID == binding.ResourceID && runtime.WorkspaceID == binding.Parent.WorkspaceID &&
		runtime.OperationID == binding.Parent.FabricOperationID && runtime.ServiceName == binding.ExpectedResourceBinding &&
		runtime.ImageID == epoch.PreviousImageDigest
}

func (s *MemoryOperationStore) SaveRuntime(_ context.Context, operation FabricOperation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		if s.operation[index].ID == operation.ID {
			if s.operation[index].Status != "started" || !s.operation[index].StartedAt.Equal(operation.StartedAt) ||
				(operation.ComputePoolKey != "" && (operation.ComputePoolLeaseOwner == "" || s.operation[index].ComputePoolLeaseOwner != operation.ComputePoolLeaseOwner)) {
				return ErrRuntimeOperationNotCurrent
			}
			if operation.Status != "started" {
				operation.ComputePoolLeaseOwner = ""
				operation.ComputePoolLeaseExpires = nil
			}
			s.operation[index] = operation
			return nil
		}
	}
	return fmt.Errorf("runtime_operation_not_found")
}

func (s *MemoryOperationStore) ConvergeRuntimeReadback(_ context.Context, expected, next FabricOperation) error {
	if !validRuntimeReadbackConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		current := s.operation[index]
		currentPayload, payloadErr := operationPayloadJSON(current)
		if payloadErr != nil {
			return payloadErr
		}
		if current.ID == expected.ID && sameRuntimeReadbackIdentity(current, expected) && currentPayload == expectedPayload {
			next.ComputePoolLeaseOwner, next.ComputePoolLeaseExpires = "", nil
			s.operation[index] = next
			return nil
		}
	}
	return ErrRuntimeOperationNotCurrent
}

func (s *MemoryOperationStore) ConvergeWorkspaceLaunchStageDiagnostic(_ context.Context, expected, next FabricOperation) error {
	if !validWorkspaceLaunchStageDiagnosticConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		current := s.operation[index]
		currentPayload, payloadErr := operationPayloadJSON(current)
		if payloadErr != nil {
			return payloadErr
		}
		if sameWorkspaceLaunchStageDiagnosticOperation(current, expected) && currentPayload == expectedPayload {
			s.operation[index] = next
			return nil
		}
	}
	return ErrRuntimeOperationNotCurrent
}

func (s *MemoryOperationStore) SaveProviderMutationReplayEpoch(_ context.Context, expected, next FabricOperation) error {
	if !validProviderMutationReplayEpochTransition(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		currentPayload, payloadErr := operationPayloadJSON(s.operation[index])
		if payloadErr != nil {
			return payloadErr
		}
		if sameRuntimeReadbackIdentity(s.operation[index], expected) && currentPayload == expectedPayload {
			s.operation[index] = next
			return nil
		}
	}
	return ErrRuntimeOperationNotCurrent
}

func (s *MemoryOperationStore) ConvergeProviderMutationReplay(_ context.Context, expected, next FabricOperation) error {
	if !validProviderMutationReplayConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for index := range s.operation {
		currentPayload, payloadErr := operationPayloadJSON(s.operation[index])
		if payloadErr != nil {
			return payloadErr
		}
		if sameRuntimeReadbackIdentity(s.operation[index], expected) && currentPayload == expectedPayload {
			s.operation[index] = next
			return nil
		}
	}
	return ErrRuntimeOperationNotCurrent
}

func (s *MemoryOperationStore) SaveComputeClaimRecovery(_ context.Context, expected, next FabricOperation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validComputeClaimRecoveryTransition(expected, next) || !sameComputeClaimRecoveryOperation(expected, next) ||
		!validComputeClaimRecoveryBindingTransition(expected, next) || !validComputeClaimRecoveryMutationTransition(expected, next) ||
		!validComputeClaimRecoveryReconciliationTransition(expected, next) || !validComputeClaimTerminalTransition(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	for index := range s.operation {
		current := s.operation[index]
		if current.ID != next.ID {
			continue
		}
		currentPayload, err := operationPayloadJSON(current)
		if err != nil {
			return err
		}
		if current.Status != expected.Status || !sameComputeClaimRecoveryOperation(current, expected) || currentPayload != expectedPayload {
			return ErrRuntimeOperationNotCurrent
		}
		s.operation[index] = next
		return nil
	}
	return fmt.Errorf("runtime_operation_not_found")
}

func (s *MemoryOperationStore) List(_ context.Context) ([]FabricOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	operations := make([]FabricOperation, len(s.operation))
	copy(operations, s.operation)
	return operations, nil
}

func (s *MemoryOperationStore) ListPage(_ context.Context, cursor string, limit int) (FabricOperationPage, error) {
	position, err := decodeFabricOperationCursor(cursor)
	if err != nil || limit <= 0 || limit > MaxFabricOperationPageSize {
		return FabricOperationPage{}, ErrInvalidOperationPage
	}
	s.mu.Lock()
	operations := make([]FabricOperation, len(s.operation))
	copy(operations, s.operation)
	s.mu.Unlock()
	sortFabricOperations(operations)
	page := make([]FabricOperation, 0, limit+1)
	for _, operation := range operations {
		if cursor != "" && !fabricOperationAfterCursor(operation, position) {
			continue
		}
		page = append(page, operation)
		if len(page) == limit+1 {
			break
		}
	}
	return buildFabricOperationPage(page, limit)
}

type PostgresOperationStore struct {
	db      *sql.DB
	pool    *pgxpool.Pool
	queries *sqlcgen.Queries
}

func (s *PostgresOperationStore) q() *sqlcgen.Queries {
	if s.queries != nil {
		return s.queries
	}
	return sqlcgen.New(s.db)
}

func (s *PostgresOperationStore) Pool() *pgxpool.Pool {
	if s == nil {
		return nil
	}
	return s.pool
}

func (s *PostgresOperationStore) Close() error {
	if s == nil {
		return nil
	}
	var err error
	if s.db != nil {
		err = s.db.Close()
	}
	if s.pool != nil {
		s.pool.Close()
	}
	return err
}

const fabricOperationColumns = `id, operation_id, caller_service, action, resource_kind, resource_id, account_id, workspace_id,
	provider, provider_request_id, idempotency_key, request_hash, redacted_provider_payload, status,
	error_code, retryable, compute_pool_key, compute_pool_lease_owner, compute_pool_lease_expires_at,
	started_at, finished_at, created_at`

const machineOwnershipColumns = `id, resource_id, account_id, workspace_id, package_id, node_pool_id, machine_id, instance_id, node_name, status, provider_request_id, claimed_at, released_at`

//go:embed ent_migrations/*.sql
var fabricMigrations embed.FS

type embeddedMigration struct {
	version string
	query   string
}

func fabricEmbeddedMigrations() ([]embeddedMigration, error) {
	entries, err := fabricMigrations.ReadDir("ent_migrations")
	if err != nil {
		return nil, err
	}
	migrations := make([]embeddedMigration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		data, err := fabricMigrations.ReadFile("ent_migrations/" + entry.Name())
		if err != nil {
			return nil, err
		}
		migrations = append(migrations, embeddedMigration{
			version: strings.TrimSuffix(entry.Name(), ".sql"),
			query:   string(data),
		})
	}
	return migrations, nil
}

func PostgresOperationSchemaSQL() string {
	migrations, err := fabricEmbeddedMigrations()
	if err != nil {
		return ""
	}
	var out strings.Builder
	for _, migration := range migrations {
		out.WriteString(migration.query)
		out.WriteByte('\n')
	}
	return out.String()
}

func NewPostgresOperationStore(databaseURL string) (*PostgresOperationStore, error) {
	if err := postgresmigrate.ValidateTLS(databaseURL); err != nil {
		return nil, err
	}
	return newPostgresOperationStore(databaseURL)
}

func newTestPostgresOperationStore(databaseURL string) (*PostgresOperationStore, error) {
	return newPostgresOperationStore(databaseURL)
}

func newPostgresOperationStore(databaseURL string) (*PostgresOperationStore, error) {
	ctx := context.Background()
	pool, db, err := postgresmigrate.OpenPool(ctx, databaseURL, nil)
	if err != nil {
		return nil, err
	}
	store := &PostgresOperationStore{
		db:      db,
		pool:    pool,
		queries: sqlcgen.New(db),
	}
	if err := store.Install(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	return store, nil
}

func (s *PostgresOperationStore) Install(ctx context.Context) error {
	return postgresmigrate.ApplyFS(ctx, s.db, "", "fabric", fabricMigrations, "ent_migrations")
}

func fabricOperationFromRow(
	id, operationID, callerService, action, resourceKind, resourceID,
	accountID, workspaceID, provider, providerRequestID, idempotencyKey,
	requestHash, payload, status, errorCode string,
	retryable bool,
	computePoolKey, computePoolLeaseOwner string,
	leaseExpiresAt sql.NullTime,
	startedAt time.Time,
	finishedAt sql.NullTime,
	createdAt time.Time,
) FabricOperation {
	op := FabricOperation{
		ID:                    id,
		OperationID:           operationID,
		CallerService:         callerService,
		Action:                action,
		ResourceKind:          resourceKind,
		ResourceID:            resourceID,
		AccountID:             accountID,
		WorkspaceID:           workspaceID,
		Provider:              provider,
		ProviderRequestID:     providerRequestID,
		IdempotencyKey:        idempotencyKey,
		RequestHash:           requestHash,
		Status:                status,
		ErrorCode:             errorCode,
		Retryable:             retryable,
		ComputePoolKey:        computePoolKey,
		ComputePoolLeaseOwner: computePoolLeaseOwner,
		StartedAt:             startedAt,
		CreatedAt:             createdAt,
	}
	if leaseExpiresAt.Valid {
		t := leaseExpiresAt.Time
		op.ComputePoolLeaseExpires = &t
	}
	if finishedAt.Valid {
		op.FinishedAt = finishedAt.Time
	}
	if payload != "" {
		_ = json.Unmarshal([]byte(payload), &op.RedactedProviderPayload)
	}
	return op
}

func machineOwnershipFromSQLC(row sqlcgen.MachineOwnership) MachineOwnership {
	ownership := MachineOwnership{
		ID:                row.ID,
		ResourceID:        row.ResourceID,
		AccountID:         row.AccountID,
		WorkspaceID:       row.WorkspaceID,
		PackageID:         row.PackageID,
		NodePoolID:        row.NodePoolID,
		MachineID:         row.MachineID,
		NodeName:          row.NodeName,
		Status:            row.Status,
		ProviderRequestID: row.ProviderRequestID,
		ClaimedAt:         row.ClaimedAt.UTC(),
	}
	if row.InstanceID.Valid {
		ownership.InstanceID = row.InstanceID.String
	}
	if row.ReleasedAt.Valid {
		t := row.ReleasedAt.Time.UTC()
		ownership.ReleasedAt = &t
	}
	return ownership
}

func (s *PostgresOperationStore) Append(ctx context.Context, operation FabricOperation) error {
	payloadJSON, err := operationPayloadJSON(operation)
	if err != nil {
		return err
	}
	return s.q().InsertFabricOperation(ctx, sqlcgen.InsertFabricOperationParams{
		ID:                        operation.ID,
		OperationID:               operation.OperationID,
		CallerService:             operation.CallerService,
		Action:                    operation.Action,
		ResourceKind:              operation.ResourceKind,
		ResourceID:                operation.ResourceID,
		AccountID:                 operation.AccountID,
		WorkspaceID:               operation.WorkspaceID,
		Provider:                  operation.Provider,
		ProviderRequestID:         operation.ProviderRequestID,
		IdempotencyKey:            operation.IdempotencyKey,
		RequestHash:               operation.RequestHash,
		RedactedProviderPayload:   payloadJSON,
		Status:                    operation.Status,
		ErrorCode:                 operation.ErrorCode,
		Retryable:                 operation.Retryable,
		ComputePoolKey:            operation.ComputePoolKey,
		ComputePoolLeaseOwner:     operation.ComputePoolLeaseOwner,
		ComputePoolLeaseExpiresAt: nullableTimePtr(operation.ComputePoolLeaseExpires),
		StartedAt:                 operation.StartedAt,
		FinishedAt:                nullableTime(operation.FinishedAt),
		CreatedAt:                 operation.CreatedAt,
	})
}

func (s *PostgresOperationStore) Get(ctx context.Context, id string) (FabricOperation, error) {
	row, err := s.q().GetFabricOperationByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return FabricOperation{}, ErrOperationNotFound
	}
	if err != nil {
		return FabricOperation{}, err
	}
	return fabricOperationFromRow(
		row.ID, row.OperationID, row.CallerService, row.Action, row.ResourceKind, row.ResourceID,
		row.AccountID, row.WorkspaceID, row.Provider, row.ProviderRequestID, row.IdempotencyKey,
		row.RequestHash, row.RedactedProviderPayload, row.Status, row.ErrorCode, row.Retryable,
		row.ComputePoolKey, row.ComputePoolLeaseOwner, row.ComputePoolLeaseExpiresAt,
		row.StartedAt, row.FinishedAt, row.CreatedAt,
	), nil
}

func (s *PostgresOperationStore) OperationByActionIdempotency(ctx context.Context, action, idempotencyKey string) (FabricOperation, bool, error) {
	rows, err := s.queryOperations(ctx, `WHERE action = $1 AND idempotency_key = $2 LIMIT 2`, action, idempotencyKey)
	if err != nil {
		return FabricOperation{}, false, err
	}
	if len(rows) == 0 {
		return FabricOperation{}, false, nil
	}
	if len(rows) != 1 {
		return FabricOperation{}, false, ErrOperationIdentityConflict
	}
	return rows[0], true, nil
}

func (s *PostgresOperationStore) OperationByResourceActionIdempotency(ctx context.Context, resourceKind, resourceID, action, idempotencyKey string) (FabricOperation, bool, error) {
	rows, err := s.queryOperations(ctx,
		`WHERE resource_kind = $1 AND resource_id = $2 AND action = $3 AND idempotency_key = $4 LIMIT 2`,
		resourceKind, resourceID, action, idempotencyKey)
	if err != nil {
		return FabricOperation{}, false, err
	}
	if len(rows) == 0 {
		return FabricOperation{}, false, nil
	}
	if len(rows) != 1 {
		return FabricOperation{}, false, ErrOperationIdentityConflict
	}
	return rows[0], true, nil
}

func (s *PostgresOperationStore) LatestResourceOperation(ctx context.Context, resourceKind, resourceID string) (FabricOperation, bool, error) {
	operation, err := scanPostgresFabricOperation(s.db.QueryRowContext(ctx,
		`SELECT `+fabricOperationColumns+` FROM fabric_operations WHERE resource_kind = $1 AND resource_id = $2 ORDER BY created_at DESC, id DESC LIMIT 1`,
		resourceKind, resourceID))
	if errors.Is(err, sql.ErrNoRows) {
		return FabricOperation{}, false, nil
	}
	if err != nil {
		return FabricOperation{}, false, err
	}
	return operation, true, nil
}

func (s *PostgresOperationStore) WorkspaceRuntimeIdentityCandidates(ctx context.Context, workspaceID string) ([]FabricOperation, error) {
	operations, err := s.queryOperations(ctx,
		`WHERE workspace_id = $1 AND (resource_kind = 'workspace_runtime' OR resource_kind = 'workspace_launch_stage' OR action = 'ensure_runtime') ORDER BY created_at ASC, id ASC`,
		workspaceID)
	if err != nil {
		return nil, err
	}
	return workspaceRuntimeIdentityCandidatesFromOperations(operations, workspaceID)
}

// WorkspaceApplicationRuntimeOwnerCandidates reads the durable
// workspace_application_runtime records of one workspace. It deliberately does
// not widen WorkspaceRuntimeIdentityCandidates: every legacy consumer decodes
// those candidates as a WorkspaceRuntime, and an application record is a
// different typed resource.
func (s *PostgresOperationStore) WorkspaceApplicationRuntimeOwnerCandidates(ctx context.Context, workspaceID string) ([]FabricOperation, error) {
	return s.queryOperations(ctx,
		`WHERE workspace_id = $1 AND resource_kind = 'workspace_application_runtime' ORDER BY created_at ASC, id ASC`,
		workspaceID)
}

func (s *PostgresOperationStore) SaveJobHeartbeat(ctx context.Context, operation FabricOperation) (FabricOperation, error) {
	if !validJobHeartbeatOperation(operation) {
		return FabricOperation{}, ErrOperationIdentityConflict
	}
	current, err := s.Get(ctx, operation.ID)
	if errors.Is(err, ErrOperationNotFound) {
		if appendErr := s.Append(ctx, operation); appendErr == nil {
			return operation, nil
		} else if !isConstraintViolation(appendErr) {
			return FabricOperation{}, appendErr
		}
		current, err = s.Get(ctx, operation.ID)
	}
	if err != nil {
		return FabricOperation{}, err
	}
	if !sameJobHeartbeatIdentity(current, operation) {
		return FabricOperation{}, ErrOperationIdentityConflict
	}
	if !operation.StartedAt.After(current.StartedAt) {
		return current, nil
	}
	payloadJSON, err := operationPayloadJSON(operation)
	if err != nil {
		return FabricOperation{}, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE fabric_operations
		SET provider_request_id = $1, redacted_provider_payload = $2, started_at = $3, finished_at = $4
		WHERE id = $5 AND operation_id = $6 AND caller_service = $7 AND action = $8 AND
			resource_kind = $9 AND resource_id = $10 AND workspace_id = $11 AND idempotency_key = $12 AND
			request_hash = $13 AND status = 'running' AND started_at < $14`,
		operation.ProviderRequestID, payloadJSON, operation.StartedAt, nullableTime(operation.FinishedAt),
		operation.ID, operation.OperationID, operation.CallerService, operation.Action,
		operation.ResourceKind, operation.ResourceID, operation.WorkspaceID, operation.IdempotencyKey,
		operation.RequestHash, operation.StartedAt)
	if err != nil {
		return FabricOperation{}, err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return FabricOperation{}, err
	}
	if updated == 1 {
		operation.CreatedAt = current.CreatedAt
		return operation, nil
	}
	latest, err := s.Get(ctx, operation.ID)
	if err != nil {
		return FabricOperation{}, err
	}
	if !sameJobHeartbeatIdentity(latest, operation) {
		return FabricOperation{}, ErrOperationIdentityConflict
	}
	return latest, nil
}

func (s *PostgresOperationStore) ComputeClaimTerminalOperation(ctx context.Context, approvalID, idempotencyKey string) (FabricOperation, bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, operation_id, caller_service, action, resource_kind, resource_id, account_id, workspace_id,
			provider, provider_request_id, idempotency_key, request_hash, redacted_provider_payload, status,
			error_code, retryable, compute_pool_key, compute_pool_lease_owner, compute_pool_lease_expires_at,
			started_at, finished_at, created_at
		FROM fabric_operations
		WHERE action = 'create_compute_allocation' AND (
			redacted_provider_payload::jsonb #>> '{computeClaimTerminalEvidence,operatorApprovalId}' = $1 OR
			redacted_provider_payload::jsonb #>> '{computeClaimTerminalEvidence,operatorIdempotencyKey}' = $2
		)
		ORDER BY created_at DESC, id DESC
		LIMIT 2`, approvalID, idempotencyKey)
	if err != nil {
		return FabricOperation{}, false, err
	}
	defer rows.Close()
	var match FabricOperation
	count := 0
	for rows.Next() {
		operation, scanErr := scanPostgresFabricOperation(rows)
		if scanErr != nil {
			return FabricOperation{}, false, scanErr
		}
		match = operation
		count++
	}
	if err := rows.Err(); err != nil {
		return FabricOperation{}, false, err
	}
	if count == 0 {
		return FabricOperation{}, false, nil
	}
	if count != 1 {
		return FabricOperation{}, false, ErrOperationIdentityConflict
	}
	return match, true, nil
}

func (s *PostgresOperationStore) ClaimMachine(ctx context.Context, ownership MachineOwnership) (MachineOwnership, bool, error) {
	result, err := s.MachineOwnership(ctx, ownership.ResourceID)
	if err == nil {
		if result.Status == "released" {
			if !sameMachineOwnershipResource(result, ownership) {
				return MachineOwnership{}, false, ErrMachineOwnershipConflict
			}
			ownership.ID = result.ID
			if err := s.SaveMachineOwnership(ctx, ownership); err != nil {
				return MachineOwnership{}, false, err
			}
			return ownership, true, nil
		}
		if !sameMachineOwnershipReplay(result, ownership) {
			return MachineOwnership{}, false, ErrMachineOwnershipConflict
		}
		return result, false, nil
	}
	if !errors.Is(err, ErrMachineOwnershipNotFound) {
		return MachineOwnership{}, false, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO machine_ownerships (
		`+machineOwnershipColumns+`
	) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		ownership.ID, ownership.ResourceID, ownership.AccountID, ownership.WorkspaceID,
		ownership.PackageID, ownership.NodePoolID, ownership.MachineID, nullableString(ownership.InstanceID),
		ownership.NodeName, ownership.Status, ownership.ProviderRequestID, ownership.ClaimedAt,
		nullableTimePtr(ownership.ReleasedAt))
	if isConstraintViolation(err) {
		return MachineOwnership{}, false, ErrMachineOwnershipConflict
	}
	if err != nil {
		return MachineOwnership{}, false, err
	}
	return ownership, true, nil
}

func (s *PostgresOperationStore) SaveMachineOwnership(ctx context.Context, ownership MachineOwnership) error {
	rows, err := s.q().UpdateMachineOwnership(ctx, sqlcgen.UpdateMachineOwnershipParams{
		ResourceID:        ownership.ResourceID,
		AccountID:         ownership.AccountID,
		WorkspaceID:       ownership.WorkspaceID,
		PackageID:         ownership.PackageID,
		NodePoolID:        ownership.NodePoolID,
		MachineID:         ownership.MachineID,
		InstanceID:        nullableString(ownership.InstanceID),
		NodeName:          ownership.NodeName,
		Status:            ownership.Status,
		ProviderRequestID: ownership.ProviderRequestID,
		ClaimedAt:         ownership.ClaimedAt,
		ReleasedAt:        nullableTimePtr(ownership.ReleasedAt),
	})
	if isConstraintViolation(err) {
		return ErrMachineOwnershipConflict
	}
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrMachineOwnershipNotFound
	}
	return nil
}

func (s *PostgresOperationStore) MachineOwnership(ctx context.Context, resourceID string) (MachineOwnership, error) {
	row, err := s.q().GetMachineOwnershipByResourceID(ctx, resourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return MachineOwnership{}, ErrMachineOwnershipNotFound
	}
	if err != nil {
		return MachineOwnership{}, err
	}
	return machineOwnershipFromSQLC(row), nil
}

func (s *PostgresOperationStore) ListMachineOwnerships(ctx context.Context) ([]MachineOwnership, error) {
	rows, err := s.q().ListMachineOwnerships(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MachineOwnership, 0, len(rows))
	for _, row := range rows {
		out = append(out, machineOwnershipFromSQLC(row))
	}
	return out, nil
}

func (s *PostgresOperationStore) WithPoolLock(ctx context.Context, poolKey string, fn func(context.Context) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	key := computePoolLockKey(poolKey)
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock(hashtext($1))", key); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock(hashtext($1))", key) }()
	return fn(ctx)
}

func (s *PostgresOperationStore) ClaimRuntime(ctx context.Context, operation FabricOperation) (FabricOperation, bool, error) {
	existing, err := scanPostgresFabricOperation(s.db.QueryRowContext(ctx,
		`SELECT `+fabricOperationColumns+` FROM fabric_operations WHERE action = $1 AND idempotency_key = $2 AND status <> 'rejected' ORDER BY created_at DESC, id DESC LIMIT 1`,
		operation.Action, operation.IdempotencyKey))
	if err == nil {
		if existing.RequestHash == operation.RequestHash && existing.ComputePoolKey == "" && operation.ComputePoolKey != "" {
			res, updateErr := s.db.ExecContext(ctx,
				`UPDATE fabric_operations SET compute_pool_key = $1 WHERE id = $2 AND compute_pool_key = '' AND request_hash = $3`,
				operation.ComputePoolKey, existing.ID, operation.RequestHash)
			if updateErr != nil {
				return FabricOperation{}, false, updateErr
			}
			if updated, err := res.RowsAffected(); err == nil && updated == 1 {
				existing, err = s.Get(ctx, existing.ID)
				if err != nil {
					return FabricOperation{}, false, err
				}
			}
		}
		if existing.Action == "destroy_workspace_runtime" && existing.Status == "failed" {
			if !sameRuntimeOperationRequest(existing, operation) {
				return FabricOperation{}, false, ErrRuntimeIdempotencyConflict
			}
			current, err := scanPostgresFabricOperation(s.db.QueryRowContext(ctx, `UPDATE fabric_operations
				SET status = 'started', error_code = '', retryable = false, started_at = $1, finished_at = NULL
				WHERE id = $2 AND status = 'failed' AND action = $3 AND resource_kind = $4 AND resource_id = $5 AND
					account_id = $6 AND workspace_id = $7 AND idempotency_key = $8 AND request_hash = $9
				RETURNING `+fabricOperationColumns,
				operation.StartedAt, existing.ID, operation.Action, operation.ResourceKind, operation.ResourceID,
				operation.AccountID, operation.WorkspaceID, operation.IdempotencyKey, operation.RequestHash))
			if err == nil {
				return current, true, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return FabricOperation{}, false, err
			}
			existing, err = s.Get(ctx, existing.ID)
			if err != nil {
				return FabricOperation{}, false, err
			}
			if !sameRuntimeOperationRequest(existing, operation) {
				return FabricOperation{}, false, ErrRuntimeIdempotencyConflict
			}
		}
		if existing.ResourceKind == "workspace_launch_stage" && existing.Status == "failed" &&
			existing.RequestHash == operation.RequestHash && existing.ResourceID == operation.ResourceID &&
			existing.AccountID == operation.AccountID && existing.WorkspaceID == operation.WorkspaceID {
			current, err := scanPostgresFabricOperation(s.db.QueryRowContext(ctx, `UPDATE fabric_operations
				SET status = 'started', error_code = '', retryable = false, started_at = $1, finished_at = NULL
				WHERE id = $2 AND status = 'failed' AND resource_kind = 'workspace_launch_stage' AND request_hash = $3
				RETURNING `+fabricOperationColumns,
				operation.StartedAt, existing.ID, operation.RequestHash))
			if err == nil {
				return current, true, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return FabricOperation{}, false, err
			}
			existing, err = s.Get(ctx, existing.ID)
			if err != nil {
				return FabricOperation{}, false, err
			}
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return FabricOperation{}, false, err
	}
	payloadJSON, err := operationPayloadJSON(operation)
	if err != nil {
		return FabricOperation{}, false, err
	}
	err = s.db.QueryRowContext(ctx, `
		INSERT INTO fabric_operations (
			id, operation_id, caller_service, action, resource_kind, resource_id, account_id, workspace_id,
			provider, provider_request_id, idempotency_key, request_hash, redacted_provider_payload, status,
			error_code, retryable, compute_pool_key, compute_pool_lease_owner, compute_pool_lease_expires_at, started_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
		RETURNING started_at`,
		operation.ID, operation.OperationID, operation.CallerService, operation.Action, operation.ResourceKind, operation.ResourceID,
		operation.AccountID, operation.WorkspaceID, operation.Provider, operation.ProviderRequestID, operation.IdempotencyKey,
		operation.RequestHash, payloadJSON, operation.Status, operation.ErrorCode, operation.Retryable, operation.ComputePoolKey,
		operation.ComputePoolLeaseOwner, operation.ComputePoolLeaseExpires, operation.StartedAt, operation.CreatedAt,
	).Scan(&operation.StartedAt)
	if err == nil {
		return operation, true, nil
	}
	concurrent, queryErr := s.Get(ctx, operation.ID)
	if queryErr != nil {
		return FabricOperation{}, false, queryErr
	}
	return concurrent, false, nil
}

func (s *PostgresOperationStore) ClaimComputePoolRuntime(ctx context.Context, operation FabricOperation) (FabricOperation, bool, error) {
	poolKey := strings.TrimSpace(operation.ComputePoolKey)
	if poolKey == "" {
		return FabricOperation{}, false, fmt.Errorf("compute_pool_key_required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FabricOperation{}, false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", computePoolLockKey(poolKey)); err != nil {
		return FabricOperation{}, false, err
	}
	existing, err := postgresFabricOperationByClaim(ctx, tx, operation.Action, operation.IdempotencyKey)
	if err == nil {
		if existing.ResourceKind == "workspace_launch_stage" && existing.Status == "failed" && sameRuntimeOperationRequest(existing, operation) {
			head, headErr := postgresFabricOperationByPoolHead(ctx, tx, poolKey)
			if headErr != nil && !errors.Is(headErr, sql.ErrNoRows) {
				return FabricOperation{}, false, headErr
			}
			if headErr == nil && head.ID != existing.ID {
				if err := tx.Commit(); err != nil {
					return FabricOperation{}, false, err
				}
				committed = true
				return existing, false, nil
			}
			_, updateErr := tx.ExecContext(ctx, `
				UPDATE fabric_operations SET compute_pool_key = $1, status = 'started', error_code = '', retryable = false,
				started_at = $2, finished_at = NULL, compute_pool_lease_owner = '', compute_pool_lease_expires_at = NULL
				WHERE id = $3 AND status = 'failed'`, poolKey, operation.StartedAt, existing.ID)
			if updateErr != nil {
				return FabricOperation{}, false, updateErr
			}
			existing, err = postgresFabricOperationByClaim(ctx, tx, operation.Action, operation.IdempotencyKey)
			if err != nil {
				return FabricOperation{}, false, err
			}
			if err := tx.Commit(); err != nil {
				return FabricOperation{}, false, err
			}
			committed = true
			return existing, true, nil
		}
		if existing.RequestHash == operation.RequestHash && existing.ComputePoolKey == "" {
			result, updateErr := tx.ExecContext(ctx, `
				UPDATE fabric_operations SET compute_pool_key = $1
				WHERE id = $2 AND request_hash = $3 AND compute_pool_key = ''`, poolKey, existing.ID, operation.RequestHash)
			if updateErr != nil {
				return FabricOperation{}, false, updateErr
			}
			updated, updateErr := result.RowsAffected()
			if updateErr != nil {
				return FabricOperation{}, false, updateErr
			}
			if updated == 1 {
				existing.ComputePoolKey = poolKey
			}
		}
		if err := tx.Commit(); err != nil {
			return FabricOperation{}, false, err
		}
		committed = true
		return existing, false, nil
	}
	if err != sql.ErrNoRows {
		return FabricOperation{}, false, err
	}
	payloadJSON, err := operationPayloadJSON(operation)
	if err != nil {
		return FabricOperation{}, false, err
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO fabric_operations (
			id, operation_id, caller_service, action, resource_kind, resource_id, account_id, workspace_id,
			provider, provider_request_id, idempotency_key, request_hash, redacted_provider_payload, status,
			error_code, retryable, compute_pool_key, compute_pool_lease_owner, compute_pool_lease_expires_at, started_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, clock_timestamp())
		ON CONFLICT (id) DO NOTHING
		RETURNING started_at, created_at`,
		operation.ID, operation.OperationID, operation.CallerService, operation.Action, operation.ResourceKind, operation.ResourceID,
		operation.AccountID, operation.WorkspaceID, operation.Provider, operation.ProviderRequestID, operation.IdempotencyKey,
		operation.RequestHash, payloadJSON, operation.Status, operation.ErrorCode, operation.Retryable, operation.ComputePoolKey,
		operation.ComputePoolLeaseOwner, operation.ComputePoolLeaseExpires, operation.StartedAt,
	).Scan(&operation.StartedAt, &operation.CreatedAt)
	claimed := err == nil
	if err == sql.ErrNoRows {
		operation, err = postgresFabricOperationByClaim(ctx, tx, operation.Action, operation.IdempotencyKey)
	}
	if err != nil {
		return FabricOperation{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return FabricOperation{}, false, err
	}
	committed = true
	return operation, claimed, nil
}

func postgresFabricOperationByClaim(ctx context.Context, tx *sql.Tx, action, idempotencyKey string) (FabricOperation, error) {
	row, err := sqlcgen.New(tx).GetFabricOperationByClaim(ctx, sqlcgen.GetFabricOperationByClaimParams{
		Action:         action,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return FabricOperation{}, err
	}
	return fabricOperationFromRow(
		row.ID, row.OperationID, row.CallerService, row.Action, row.ResourceKind, row.ResourceID,
		row.AccountID, row.WorkspaceID, row.Provider, row.ProviderRequestID, row.IdempotencyKey,
		row.RequestHash, row.RedactedProviderPayload, row.Status, row.ErrorCode, row.Retryable,
		row.ComputePoolKey, row.ComputePoolLeaseOwner, row.ComputePoolLeaseExpiresAt,
		row.StartedAt, row.FinishedAt, row.CreatedAt,
	), nil
}

func postgresFabricOperationByPoolHead(ctx context.Context, tx *sql.Tx, poolKey string) (FabricOperation, error) {
	row, err := sqlcgen.New(tx).GetComputePoolHead(ctx, poolKey)
	if err != nil {
		return FabricOperation{}, err
	}
	return fabricOperationFromRow(
		row.ID, row.OperationID, row.CallerService, row.Action, row.ResourceKind, row.ResourceID,
		row.AccountID, row.WorkspaceID, row.Provider, row.ProviderRequestID, row.IdempotencyKey,
		row.RequestHash, row.RedactedProviderPayload, row.Status, row.ErrorCode, row.Retryable,
		row.ComputePoolKey, row.ComputePoolLeaseOwner, row.ComputePoolLeaseExpiresAt,
		row.StartedAt, row.FinishedAt, row.CreatedAt,
	), nil
}

func computePoolHeadStatus(status string) bool {
	return status == "started" || status == "claim_pending"
}

func computePoolAction(action string) bool {
	return action == "create_compute_allocation" || action == "ensure_compute_allocation"
}

type postgresRowScanner interface {
	Scan(dest ...any) error
}

func scanPostgresFabricOperation(row postgresRowScanner) (FabricOperation, error) {
	var operation FabricOperation
	var payload string
	var leaseExpiresAt, finishedAt sql.NullTime
	err := row.Scan(
		&operation.ID, &operation.OperationID, &operation.CallerService, &operation.Action, &operation.ResourceKind, &operation.ResourceID,
		&operation.AccountID, &operation.WorkspaceID, &operation.Provider, &operation.ProviderRequestID, &operation.IdempotencyKey,
		&operation.RequestHash, &payload, &operation.Status, &operation.ErrorCode, &operation.Retryable, &operation.ComputePoolKey,
		&operation.ComputePoolLeaseOwner, &leaseExpiresAt, &operation.StartedAt, &finishedAt, &operation.CreatedAt,
	)
	if err != nil {
		return FabricOperation{}, err
	}
	if leaseExpiresAt.Valid {
		operation.ComputePoolLeaseExpires = &leaseExpiresAt.Time
	}
	if finishedAt.Valid {
		operation.FinishedAt = finishedAt.Time
	}
	if payload != "" {
		_ = json.Unmarshal([]byte(payload), &operation.RedactedProviderPayload)
	}
	return operation, nil
}

func (s *PostgresOperationStore) ComputePoolHead(ctx context.Context, poolKey string) (FabricOperation, bool, error) {
	row, err := s.q().GetComputePoolHead(ctx, poolKey)
	if errors.Is(err, sql.ErrNoRows) {
		return FabricOperation{}, false, nil
	}
	if err != nil {
		return FabricOperation{}, false, err
	}
	return fabricOperationFromRow(
		row.ID, row.OperationID, row.CallerService, row.Action, row.ResourceKind, row.ResourceID,
		row.AccountID, row.WorkspaceID, row.Provider, row.ProviderRequestID, row.IdempotencyKey,
		row.RequestHash, row.RedactedProviderPayload, row.Status, row.ErrorCode, row.Retryable,
		row.ComputePoolKey, row.ComputePoolLeaseOwner, row.ComputePoolLeaseExpiresAt,
		row.StartedAt, row.FinishedAt, row.CreatedAt,
	), true, nil
}

func (s *PostgresOperationStore) TryClaimComputePoolHead(ctx context.Context, operationID, poolKey, leaseOwner string, now, leaseExpiresAt time.Time) (FabricOperation, bool, error) {
	leaseDuration := leaseExpiresAt.Sub(now)
	if leaseDuration <= 0 {
		return FabricOperation{}, false, fmt.Errorf("compute_pool_lease_duration_invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FabricOperation{}, false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", computePoolLockKey(poolKey)); err != nil {
		return FabricOperation{}, false, err
	}
	current, err := postgresFabricOperationByPoolHead(ctx, tx, poolKey)
	if err != nil {
		if err == sql.ErrNoRows {
			return FabricOperation{}, false, fmt.Errorf("compute_pool_head_not_found")
		}
		return FabricOperation{}, false, err
	}
	claimed := false
	if current.ID == operationID {
		var databaseLeaseExpiresAt time.Time
		updateErr := tx.QueryRowContext(ctx, `
			UPDATE fabric_operations
			SET compute_pool_lease_owner = $1,
				compute_pool_lease_expires_at = clock_timestamp() + ($2 * interval '1 microsecond')
			WHERE id = $3 AND status = 'started' AND compute_pool_key = $4
				AND (compute_pool_lease_owner = '' OR compute_pool_lease_owner = $1
					OR compute_pool_lease_expires_at IS NULL OR compute_pool_lease_expires_at <= clock_timestamp())
			RETURNING compute_pool_lease_expires_at`, leaseOwner, leaseDuration.Microseconds(), operationID, poolKey).Scan(&databaseLeaseExpiresAt)
		if updateErr != nil && updateErr != sql.ErrNoRows {
			return FabricOperation{}, false, updateErr
		}
		if updateErr == nil {
			current.ComputePoolLeaseOwner = leaseOwner
			current.ComputePoolLeaseExpires = &databaseLeaseExpiresAt
			claimed = true
		}
	}
	if err := tx.Commit(); err != nil {
		return FabricOperation{}, false, err
	}
	committed = true
	return current, claimed, nil
}

func (s *PostgresOperationStore) ReleaseComputePoolHead(ctx context.Context, operationID, poolKey, leaseOwner string) error {
	updated, err := s.q().ReleaseComputePoolHeadLease(ctx, sqlcgen.ReleaseComputePoolHeadLeaseParams{
		ID:                    operationID,
		ComputePoolKey:        poolKey,
		ComputePoolLeaseOwner: leaseOwner,
	})
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func (s *PostgresOperationStore) ReclaimRuntime(ctx context.Context, id string, priorStartedAt, startedAt time.Time) (FabricOperation, bool, error) {
	existing, err := s.Get(ctx, id)
	if errors.Is(err, ErrOperationNotFound) {
		return FabricOperation{}, false, fmt.Errorf("runtime_operation_not_found")
	}
	if err != nil {
		return FabricOperation{}, false, err
	}
	err = s.db.QueryRowContext(ctx, `
		UPDATE fabric_operations
		SET started_at = $1, finished_at = NULL, error_code = '', retryable = false
		WHERE id = $2 AND status = 'started' AND started_at = $3
		RETURNING started_at`, startedAt, id, priorStartedAt).Scan(&existing.StartedAt)
	if err == nil {
		existing.FinishedAt = time.Time{}
		existing.ErrorCode = ""
		existing.Retryable = false
		return existing, true, nil
	}
	if err != sql.ErrNoRows {
		return FabricOperation{}, false, err
	}
	current, err := s.Get(ctx, id)
	if errors.Is(err, ErrOperationNotFound) {
		return FabricOperation{}, false, fmt.Errorf("runtime_operation_not_found")
	}
	if err != nil {
		return FabricOperation{}, false, err
	}
	return current, false, nil
}

func (s *PostgresOperationStore) SaveRuntime(ctx context.Context, operation FabricOperation) error {
	payloadJSON, err := operationPayloadJSON(operation)
	if err != nil {
		return err
	}
	args := []any{
		operation.ResourceID,
		operation.WorkspaceID,
		operation.Provider,
		operation.ProviderRequestID,
		payloadJSON,
		operation.Status,
		operation.ErrorCode,
		operation.Retryable,
		nullableTime(operation.FinishedAt),
	}
	setClauses := `resource_id = $1, workspace_id = $2, provider = $3, provider_request_id = $4,
		redacted_provider_payload = $5, status = $6, error_code = $7, retryable = $8, finished_at = $9`
	whereClauses := fmt.Sprintf(`id = $10 AND status = 'started' AND started_at = $11`)
	args = append(args, operation.ID, operation.StartedAt)
	if operation.ComputePoolKey != "" {
		if operation.ComputePoolLeaseOwner == "" {
			return ErrRuntimeOperationNotCurrent
		}
		args = append(args, operation.ComputePoolKey, operation.ComputePoolLeaseOwner)
		whereClauses += fmt.Sprintf(` AND compute_pool_key = $%d AND compute_pool_lease_owner = $%d`, len(args)-1, len(args))
		if operation.Status == "started" {
			args = append(args, operation.ComputePoolKey, operation.ComputePoolLeaseOwner, nullableTimePtr(operation.ComputePoolLeaseExpires))
			setClauses += fmt.Sprintf(`, compute_pool_key = $%d, compute_pool_lease_owner = $%d, compute_pool_lease_expires_at = $%d`, len(args)-2, len(args)-1, len(args))
		} else {
			args = append(args, operation.ComputePoolKey)
			setClauses += fmt.Sprintf(`, compute_pool_key = $%d, compute_pool_lease_owner = '', compute_pool_lease_expires_at = NULL`, len(args))
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE fabric_operations SET `+setClauses+` WHERE `+whereClauses, args...)
	if err != nil {
		return err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 1 {
		return nil
	}
	_, err = s.Get(ctx, operation.ID)
	if errors.Is(err, ErrOperationNotFound) {
		return fmt.Errorf("runtime_operation_not_found")
	}
	if err != nil {
		return err
	}
	return ErrRuntimeOperationNotCurrent
}

func (s *PostgresOperationStore) SaveComputeClaimRecovery(ctx context.Context, expected, next FabricOperation) error {
	if !validComputeClaimRecoveryTransition(expected, next) || !sameComputeClaimRecoveryOperation(expected, next) ||
		!validComputeClaimRecoveryBindingTransition(expected, next) || !validComputeClaimRecoveryMutationTransition(expected, next) ||
		!validComputeClaimRecoveryReconciliationTransition(expected, next) || !validComputeClaimTerminalTransition(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayloadJSON, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	nextPayloadJSON, err := operationPayloadJSON(next)
	if err != nil {
		return err
	}
	var finishedAt sql.NullTime
	if next.Status != "claim_pending" {
		if next.FinishedAt.IsZero() {
			return ErrRuntimeOperationNotCurrent
		}
		finishedAt = sql.NullTime{Time: next.FinishedAt, Valid: true}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE fabric_operations
		SET status = $1, error_code = $2, retryable = false, provider = $3, provider_request_id = $4,
			redacted_provider_payload = $5, finished_at = $6
		WHERE id = $7 AND status = $8 AND action = 'create_compute_allocation' AND
			resource_kind = $9 AND resource_id = $10 AND account_id = $11 AND workspace_id = $12 AND
			idempotency_key = $13 AND request_hash = $14 AND redacted_provider_payload::jsonb = $15::jsonb`,
		next.Status, next.ErrorCode, next.Provider, next.ProviderRequestID, nextPayloadJSON, finishedAt,
		expected.ID, expected.Status, expected.ResourceKind, expected.ResourceID, expected.AccountID,
		expected.WorkspaceID, expected.IdempotencyKey, expected.RequestHash, expectedPayloadJSON)
	if err != nil {
		return err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func (s *PostgresOperationStore) ConvergeRuntimeReadback(ctx context.Context, expected, next FabricOperation) error {
	if !validRuntimeReadbackConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	nextPayload, err := operationPayloadJSON(next)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE fabric_operations
		SET resource_id = $1, workspace_id = $2, provider = $3, provider_request_id = $4,
			redacted_provider_payload = $5::jsonb, status = $6, error_code = $7,
			retryable = false, finished_at = $8, compute_pool_lease_owner = '', compute_pool_lease_expires_at = NULL
		WHERE id = $9 AND operation_id = $10 AND caller_service = $11 AND action = $12 AND
			resource_kind = $13 AND resource_id = $14 AND account_id = $15 AND workspace_id = $16 AND
			provider = $17 AND provider_request_id = $18 AND idempotency_key = $19 AND request_hash = $20 AND
			status = $21 AND started_at = $22 AND redacted_provider_payload::jsonb = $23::jsonb AND
			compute_pool_key = $24 AND compute_pool_lease_owner = $25 AND compute_pool_lease_expires_at IS NOT DISTINCT FROM $26`,
		next.ResourceID, next.WorkspaceID, next.Provider, next.ProviderRequestID, nextPayload,
		next.Status, next.ErrorCode, next.FinishedAt, expected.ID, expected.OperationID, expected.CallerService,
		expected.Action, expected.ResourceKind, expected.ResourceID, expected.AccountID, expected.WorkspaceID,
		expected.Provider, expected.ProviderRequestID, expected.IdempotencyKey, expected.RequestHash, expected.Status,
		expected.StartedAt, expectedPayload, expected.ComputePoolKey, expected.ComputePoolLeaseOwner, expected.ComputePoolLeaseExpires)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func (s *PostgresOperationStore) ConvergeWorkspaceLaunchStageDiagnostic(ctx context.Context, expected, next FabricOperation) error {
	if !validWorkspaceLaunchStageDiagnosticConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	nextPayload, err := operationPayloadJSON(next)
	if err != nil {
		return err
	}
	var finishedAt any
	if !expected.FinishedAt.IsZero() {
		finishedAt = expected.FinishedAt
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE fabric_operations SET redacted_provider_payload = $1::jsonb
		WHERE id = $2 AND operation_id = $3 AND caller_service = $4 AND action = $5 AND
			resource_kind = $6 AND resource_id = $7 AND account_id = $8 AND workspace_id = $9 AND
			provider = $10 AND provider_request_id = $11 AND idempotency_key = $12 AND request_hash = $13 AND
			status = $14 AND started_at = $15 AND error_code = $16 AND retryable = $17 AND
			finished_at IS NOT DISTINCT FROM $18 AND redacted_provider_payload::jsonb = $19::jsonb`,
		nextPayload, expected.ID, expected.OperationID, expected.CallerService, expected.Action,
		expected.ResourceKind, expected.ResourceID, expected.AccountID, expected.WorkspaceID,
		expected.Provider, expected.ProviderRequestID, expected.IdempotencyKey, expected.RequestHash,
		expected.Status, expected.StartedAt, expected.ErrorCode, expected.Retryable, finishedAt, expectedPayload)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func (s *PostgresOperationStore) SaveProviderMutationReplayEpoch(ctx context.Context, expected, next FabricOperation) error {
	if !validProviderMutationReplayEpochTransition(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	nextPayload, err := operationPayloadJSON(next)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE fabric_operations SET redacted_provider_payload = $1::jsonb
		WHERE id = $2 AND operation_id = $3 AND caller_service = $4 AND action = $5 AND
			resource_kind = $6 AND resource_id = $7 AND account_id = $8 AND workspace_id = $9 AND
			provider = $10 AND provider_request_id = $11 AND idempotency_key = $12 AND request_hash = $13 AND
			status = $14 AND started_at = $15 AND redacted_provider_payload::jsonb = $16::jsonb`,
		nextPayload, expected.ID, expected.OperationID, expected.CallerService, expected.Action,
		expected.ResourceKind, expected.ResourceID, expected.AccountID, expected.WorkspaceID,
		expected.Provider, expected.ProviderRequestID, expected.IdempotencyKey, expected.RequestHash,
		expected.Status, expected.StartedAt, expectedPayload)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func (s *PostgresOperationStore) ConvergeProviderMutationReplay(ctx context.Context, expected, next FabricOperation) error {
	if !validProviderMutationReplayConvergence(expected, next) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	nextPayload, err := operationPayloadJSON(next)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE fabric_operations
		SET provider_request_id = $1, redacted_provider_payload = $2::jsonb, status = $3,
			error_code = $4, retryable = false, finished_at = $5
		WHERE id = $6 AND operation_id = $7 AND caller_service = $8 AND action = $9 AND
			resource_kind = $10 AND resource_id = $11 AND account_id = $12 AND workspace_id = $13 AND
			provider = $14 AND provider_request_id = $15 AND idempotency_key = $16 AND request_hash = $17 AND
			status = $18 AND started_at = $19 AND redacted_provider_payload::jsonb = $20::jsonb`,
		next.ProviderRequestID, nextPayload, next.Status, next.ErrorCode, next.FinishedAt,
		expected.ID, expected.OperationID, expected.CallerService, expected.Action, expected.ResourceKind,
		expected.ResourceID, expected.AccountID, expected.WorkspaceID, expected.Provider, expected.ProviderRequestID,
		expected.IdempotencyKey, expected.RequestHash, expected.Status, expected.StartedAt, expectedPayload)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func operationPayloadJSON(operation FabricOperation) (string, error) {
	payload := operation.RedactedProviderPayload
	if payload == nil {
		payload = map[string]any{}
	}
	data, err := json.Marshal(payload)
	return string(data), err
}

func (s *PostgresOperationStore) List(ctx context.Context) ([]FabricOperation, error) {
	return s.queryOperations(ctx, `ORDER BY created_at ASC, id ASC`)
}

func (s *PostgresOperationStore) ListPage(ctx context.Context, cursor string, limit int) (FabricOperationPage, error) {
	position, err := decodeFabricOperationCursor(cursor)
	if err != nil || limit <= 0 || limit > MaxFabricOperationPageSize {
		return FabricOperationPage{}, ErrInvalidOperationPage
	}
	var operations []FabricOperation
	if cursor != "" {
		operations, err = s.queryOperations(ctx,
			`WHERE (created_at > $1 OR (created_at = $1 AND id > $2)) ORDER BY created_at ASC, id ASC LIMIT $3`,
			position.CreatedAt, position.ID, limit+1)
	} else {
		operations, err = s.queryOperations(ctx, `ORDER BY created_at ASC, id ASC LIMIT $1`, limit+1)
	}
	if err != nil {
		return FabricOperationPage{}, err
	}
	return buildFabricOperationPage(operations, limit)
}

func (s *Service) ListOperationsPage(ctx context.Context, cursor string, limit int) (FabricOperationPage, error) {
	return s.operationHistory.ListPage(ctx, cursor, limit)
}

func validJobHeartbeatOperation(operation FabricOperation) bool {
	return operation.ID != "" && operation.OperationID != "" && operation.CallerService == "runner" &&
		operation.Action == "heartbeat_job" && operation.ResourceKind == "job" && operation.ResourceID != "" &&
		operation.WorkspaceID != "" && operation.IdempotencyKey != "" && operation.RequestHash != "" &&
		operation.Status == "running" && !operation.StartedAt.IsZero() && !operation.FinishedAt.IsZero() && !operation.CreatedAt.IsZero()
}

func sameJobHeartbeatIdentity(current, next FabricOperation) bool {
	return validJobHeartbeatOperation(current) && validJobHeartbeatOperation(next) &&
		current.ID == next.ID && current.OperationID == next.OperationID && current.CallerService == next.CallerService &&
		current.Action == next.Action && current.ResourceKind == next.ResourceKind && current.ResourceID == next.ResourceID &&
		current.AccountID == next.AccountID && current.WorkspaceID == next.WorkspaceID && current.Provider == next.Provider &&
		current.IdempotencyKey == next.IdempotencyKey && current.RequestHash == next.RequestHash
}

func sortFabricOperations(operations []FabricOperation) {
	sort.Slice(operations, func(left, right int) bool {
		if operations[left].CreatedAt.Equal(operations[right].CreatedAt) {
			return operations[left].ID < operations[right].ID
		}
		return operations[left].CreatedAt.Before(operations[right].CreatedAt)
	})
}

func fabricOperationAfterCursor(operation FabricOperation, cursor fabricOperationCursor) bool {
	return operation.CreatedAt.After(cursor.CreatedAt) || operation.CreatedAt.Equal(cursor.CreatedAt) && operation.ID > cursor.ID
}

func encodeFabricOperationCursor(operation FabricOperation) (string, error) {
	data, err := json.Marshal(fabricOperationCursor{CreatedAt: operation.CreatedAt, ID: operation.ID})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func decodeFabricOperationCursor(cursor string) (fabricOperationCursor, error) {
	if cursor == "" {
		return fabricOperationCursor{}, nil
	}
	if len(cursor) > maxFabricOperationCursorSize {
		return fabricOperationCursor{}, ErrInvalidOperationPage
	}
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return fabricOperationCursor{}, ErrInvalidOperationPage
	}
	var position fabricOperationCursor
	if json.Unmarshal(data, &position) != nil || position.CreatedAt.IsZero() || position.ID == "" {
		return fabricOperationCursor{}, ErrInvalidOperationPage
	}
	return position, nil
}

func buildFabricOperationPage(operations []FabricOperation, limit int) (FabricOperationPage, error) {
	page := FabricOperationPage{Operations: operations}
	if len(operations) <= limit {
		return page, nil
	}
	page.Operations = operations[:limit]
	cursor, err := encodeFabricOperationCursor(page.Operations[len(page.Operations)-1])
	if err != nil {
		return FabricOperationPage{}, err
	}
	page.NextCursor = cursor
	return page, nil
}

func (s *PostgresOperationStore) queryOperations(ctx context.Context, clause string, args ...any) ([]FabricOperation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+fabricOperationColumns+` FROM fabric_operations `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	operations := make([]FabricOperation, 0)
	for rows.Next() {
		operation, scanErr := scanPostgresFabricOperation(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		operations = append(operations, operation)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return operations, nil
}

func scanPostgresMachineOwnership(row postgresRowScanner) (MachineOwnership, error) {
	var ownership MachineOwnership
	var instanceID sql.NullString
	var releasedAt sql.NullTime
	err := row.Scan(
		&ownership.ID, &ownership.ResourceID, &ownership.AccountID, &ownership.WorkspaceID,
		&ownership.PackageID, &ownership.NodePoolID, &ownership.MachineID, &instanceID,
		&ownership.NodeName, &ownership.Status, &ownership.ProviderRequestID, &ownership.ClaimedAt, &releasedAt,
	)
	if err != nil {
		return MachineOwnership{}, err
	}
	ownership.ClaimedAt = ownership.ClaimedAt.UTC()
	if instanceID.Valid {
		ownership.InstanceID = instanceID.String
	}
	if releasedAt.Valid {
		t := releasedAt.Time.UTC()
		ownership.ReleasedAt = &t
	}
	return ownership, nil
}

func nullableTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t, Valid: !t.IsZero()}
}

func nullableTimePtr(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func nullableString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

func isConstraintViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23")
}

// A Workspace has five Launch stages. A sixth row is retained to expose a
// duplicate owner instead of silently truncating conflicting state.
func (s *MemoryOperationStore) WorkspaceLaunchStages(_ context.Context, workspaceID string) ([]FabricOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]FabricOperation, 0, 6)
	for _, op := range s.operation {
		if op.WorkspaceID == workspaceID && op.ResourceKind == "workspace_launch_stage" {
			out = append(out, op)
			if len(out) == 6 {
				break
			}
		}
	}
	return out, nil
}

func (s *PostgresOperationStore) WorkspaceLaunchStages(ctx context.Context, workspaceID string) ([]FabricOperation, error) {
	return s.queryOperations(ctx, `WHERE workspace_id = $1 AND resource_kind = 'workspace_launch_stage' LIMIT 6`, workspaceID)
}

func validWorkspaceLaunchQueuedCloseout(expected, closeout FabricOperation, now time.Time) bool {
	binding, bound := decodeLaunchStageBinding(expected)
	record, recorded := decodeWorkspaceLaunchStageRecord(expected)
	var input WorkspaceLaunchCloseoutInput
	return bound && recorded && binding.Stage == "ensure_compute_allocation" && record.ComputePoolQueued &&
		expected.Status == "started" && expected.ComputePoolKey != "" &&
		(expected.ComputePoolLeaseExpires == nil || !expected.ComputePoolLeaseExpires.After(now)) &&
		decodeWorkspaceLaunchCloseoutPayload(closeout.RedactedProviderPayload[workspaceLaunchCloseoutPayloadKey], &input) &&
		closeout.ID == workspaceLaunchCloseoutID(binding.LaunchOperationID) && closeout.Action == "closeout_workspace_launch" && closeout.RequestHash == hashInput(input) &&
		input.LaunchOperationID == binding.LaunchOperationID && input.AccountID == binding.AccountID && input.WorkspaceID == binding.WorkspaceID && input.SpecDigest == record.SpecDigest
}

func (s *MemoryOperationStore) CancelWorkspaceLaunchQueuedCompute(_ context.Context, expected FabricOperation, closeoutID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var closeout FabricOperation
	for _, op := range s.operation {
		if op.ID == closeoutID {
			closeout = op
		}
	}
	if !validWorkspaceLaunchQueuedCloseout(expected, closeout, now) {
		return ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	for i, current := range s.operation {
		if current.ID != expected.ID {
			continue
		}
		payload, err := operationPayloadJSON(current)
		if err != nil {
			return err
		}
		if !sameRuntimeReadbackIdentity(current, expected) || payload != expectedPayload {
			return ErrRuntimeOperationNotCurrent
		}
		current.Status, current.ErrorCode, current.FinishedAt = "failed", "workspace_launch_closed", now
		current.ComputePoolLeaseOwner, current.ComputePoolLeaseExpires = "", nil
		s.operation[i] = current
		return nil
	}
	return ErrOperationNotFound
}

func (s *PostgresOperationStore) CancelWorkspaceLaunchQueuedCompute(ctx context.Context, expected FabricOperation, closeoutID string, now time.Time) error {
	closeout, err := s.Get(ctx, closeoutID)
	if err != nil {
		return err
	}
	if !validWorkspaceLaunchQueuedCloseout(expected, closeout, now) {
		return ErrRuntimeOperationNotCurrent
	}
	payload, err := operationPayloadJSON(expected)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE fabric_operations SET status = 'failed', error_code = 'workspace_launch_closed', finished_at = $1,
 compute_pool_lease_owner = '', compute_pool_lease_expires_at = NULL
 WHERE id = $2 AND status = 'started' AND request_hash = $3 AND compute_pool_key = $4 AND started_at = $5
 AND compute_pool_lease_owner = $6 AND compute_pool_lease_expires_at IS NOT DISTINCT FROM $7
 AND (compute_pool_lease_expires_at IS NULL OR compute_pool_lease_expires_at <= clock_timestamp())
 AND redacted_provider_payload::jsonb = $8::jsonb`, now, expected.ID, expected.RequestHash, expected.ComputePoolKey, expected.StartedAt, expected.ComputePoolLeaseOwner, expected.ComputePoolLeaseExpires, payload)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrRuntimeOperationNotCurrent
	}
	return nil
}

func validWorkspaceRuntimeDeleteReopen(op FabricOperation) bool {
	return op.ID != "" && op.Action == "destroy_workspace_runtime" && op.ResourceKind == "workspace_runtime" &&
		op.ResourceID != "" && op.ResourceID == op.WorkspaceID && op.ComputePoolKey == "" && op.IdempotencyKey != "" &&
		op.RequestHash == hashInput(map[string]string{"workspaceId": op.WorkspaceID}) && (op.Status == "succeeded" || op.Status == "started")
}

func (s *MemoryOperationStore) ReopenWorkspaceRuntimeDelete(_ context.Context, expected FabricOperation, now time.Time) (FabricOperation, error) {
	if !validWorkspaceRuntimeDeleteReopen(expected) {
		return FabricOperation{}, ErrRuntimeOperationNotCurrent
	}
	expectedPayload, err := operationPayloadJSON(expected)
	if err != nil {
		return FabricOperation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, current := range s.operation {
		payload, err := operationPayloadJSON(current)
		if err != nil {
			return FabricOperation{}, err
		}
		if sameRuntimeReadbackIdentity(current, expected) && payload == expectedPayload {
			current.Status, current.StartedAt, current.FinishedAt, current.ErrorCode, current.Retryable = "started", now, time.Time{}, "", false
			s.operation[i] = current
			return current, nil
		}
	}
	return FabricOperation{}, ErrRuntimeOperationNotCurrent
}

func (s *PostgresOperationStore) ReopenWorkspaceRuntimeDelete(ctx context.Context, expected FabricOperation, now time.Time) (FabricOperation, error) {
	if !validWorkspaceRuntimeDeleteReopen(expected) {
		return FabricOperation{}, ErrRuntimeOperationNotCurrent
	}
	payload, err := operationPayloadJSON(expected)
	if err != nil {
		return FabricOperation{}, err
	}
	var startedAt time.Time
	err = s.db.QueryRowContext(ctx, `UPDATE fabric_operations
 SET status = 'started', started_at = $1, finished_at = NULL, error_code = '', retryable = false
 WHERE id = $2 AND action = 'destroy_workspace_runtime' AND resource_kind = 'workspace_runtime'
 AND resource_id = $3 AND workspace_id = $3 AND request_hash = $4 AND status = $5 AND started_at = $6
 AND idempotency_key = $7 AND redacted_provider_payload::jsonb = $8::jsonb
 RETURNING started_at`, now, expected.ID, expected.WorkspaceID, expected.RequestHash, expected.Status, expected.StartedAt, expected.IdempotencyKey, payload).Scan(&startedAt)
	if err == sql.ErrNoRows {
		return FabricOperation{}, ErrRuntimeOperationNotCurrent
	}
	if err != nil {
		return FabricOperation{}, err
	}
	expected.Status, expected.StartedAt, expected.FinishedAt, expected.ErrorCode, expected.Retryable = "started", startedAt, time.Time{}, "", false
	return expected, nil
}
