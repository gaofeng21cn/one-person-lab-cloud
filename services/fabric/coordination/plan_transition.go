package coordination

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
)

const transitionApprovalTTL = 15 * time.Minute

type planSKUResolver interface {
	resolvePlanSKUs(tenant string, vcpus, memoryMiB, capacityGiB int32) (string, string, bool)
}

func sha256Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReadApprovedPlanTransition classifies a proposed source->target resource plan
// transition strictly by approved resource dimensions, selects the provider's
// concrete execution strategy, freezes the signed ProviderPlanChangeExecutionPlan
// into fabric.resource_actions(prepare_resize), and returns the typed admission.
func (s *Service) ReadApprovedPlanTransition(ctx context.Context, r *api.PlanTransitionRequest) (*api.ApprovedPlanTransition, error) {
	if err := peer(ctx, owneridentity.ResourceCatalog.Service(), owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(r.GetWorkspaceId()) == "" ||
		strings.TrimSpace(r.GetSourceComputePlanId()) == "" ||
		strings.TrimSpace(r.GetSourceStoragePlanId()) == "" ||
		strings.TrimSpace(r.GetTargetComputePlanId()) == "" ||
		strings.TrimSpace(r.GetTargetStoragePlanId()) == "" {
		return nil, status.Error(codes.InvalidArgument, "workspace and source/target plan IDs are required")
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READAPPROVEDPLANTRANSITION); err != nil {
		return nil, err
	}
	if s.CatalogPlans == nil {
		return nil, status.Error(codes.Unavailable, "Resource Catalog product client is unavailable")
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistenceError(err)
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "fabric:workspace:"+r.GetWorkspaceId()); err != nil {
		return nil, persistenceError(err)
	}
	if err = refuseDeletedProvision(ctx, tx, r.GetWorkspaceId(), tenant); err != nil {
		return nil, err
	}

	var (
		setID, storedTenant, computePlanID, storagePlanID, observation string
		approvedSpecRaw                                                []byte
		updatedAt                                                      time.Time
	)
	err = tx.QueryRowContext(ctx, `SELECT id,tenant_id,compute_plan_id,storage_plan_id,approved_specification,observation_result,updated_at FROM fabric.resource_sets WHERE workspace_id=$1`, r.GetWorkspaceId()).
		Scan(&setID, &storedTenant, &computePlanID, &storagePlanID, &approvedSpecRaw, &observation, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "no resource set for this workspace")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	if storedTenant != tenant {
		return nil, status.Error(codes.PermissionDenied, "resource set belongs to another tenant")
	}
	if observation != "confirmed" {
		return nil, status.Error(codes.FailedPrecondition, "only confirmed resource sets support plan transitions")
	}
	if r.GetResourceSetId() != "" && r.GetResourceSetId() != setID {
		return nil, status.Error(codes.FailedPrecondition, "resource set ID differs from active workspace resource set")
	}
	resourceVersion := strconv.FormatInt(updatedAt.UTC().UnixNano(), 10)
	if r.GetExpectedResourceVersion() != "" && r.GetExpectedResourceVersion() != resourceVersion {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "resource version changed"), api.ErrorCodeEnum_ERROR_CODE_ENUM_VERSION_CONFLICT)
	}
	if computePlanID != r.GetSourceComputePlanId() || storagePlanID != r.GetSourceStoragePlanId() {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "source plan differs from active Fabric resource set"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_QUOTE_STALE)
	}
	source := &api.ResourcePlanSnapshot{}
	if err = protojson.Unmarshal(approvedSpecRaw, source); err != nil {
		return nil, status.Error(codes.DataLoss, "approved resource specification is invalid")
	}

	if source.GetProvider() == providerTencentTKEServerless {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "serverless resource sets do not support prepaid plan transitions"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
	}
	if err = refuseLifecycleInFlight(ctx, tx, setID, ""); err != nil {
		return nil, err
	}

	var sourceComputeID, sourceStorageID string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM fabric.resources WHERE resource_set_id=$1 AND kind='compute' AND deleted_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, setID).Scan(&sourceComputeID); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT id FROM fabric.resources WHERE resource_set_id=$1 AND kind='storage' AND deleted_at IS NULL ORDER BY created_at DESC, id DESC LIMIT 1`, setID).Scan(&sourceStorageID); err != nil {
		return nil, persistenceError(err)
	}
	var sourceAttachmentID string
	if prevRes, readErr := readResourceResult(ctx, tx, setID); readErr == nil && prevRes != nil && prevRes.Binding != nil {
		sourceAttachmentID = prevRes.Binding.DataAttachmentId
	}

	targetComputePlan, targetStoragePlan, err := s.lookupCatalogTargetPlans(ctx, r.GetContext(), r.GetTargetComputePlanId(), r.GetTargetStoragePlanId(), source.GetBillingMode())
	if err != nil {
		return nil, err
	}

	dv := targetComputePlan.GetVcpus() - source.GetVcpus()
	dm := targetComputePlan.GetMemoryMiB() - source.GetMemoryMib()
	dd := targetStoragePlan.GetCapacityGiB() - source.GetCapacityGib()

	storageShrinkSupported := targetStoragePlan.GetShrinkSupported() && source.GetProvider() != providerTencentTKE && source.GetProvider() != providerLocalDocker
	if dv == 0 && dm == 0 && dd == 0 {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "target plan matches active plan"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_CHANGE_NO_OP)
	}
	if dd < 0 && !storageShrinkSupported {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "persistent storage shrink is unsupported"), api.ErrorCodeEnum_ERROR_CODE_ENUM_STORAGE_SHRINK_UNSUPPORTED)
	}
	hasUp := dv > 0 || dm > 0 || dd > 0
	hasDown := dv < 0 || dm < 0 || dd < 0
	if hasUp && hasDown {
		return nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "mixed upgrade and downgrade dimensions are unsupported"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_MIXED)
	}

	kind := api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_UPGRADE_IMMEDIATE
	if hasDown {
		kind = api.PlanChangeKindEnum_PLAN_CHANGE_KIND_ENUM_DOWNGRADE_NEXT_PERIOD
	}

	target := &api.ResourcePlanSnapshot{
		ComputePlanId:                     targetComputePlan.GetId(),
		StoragePlanId:                     targetStoragePlan.GetId(),
		ProviderProfileId:                 source.GetProviderProfileId(),
		Vcpus:                             targetComputePlan.GetVcpus(),
		MemoryMib:                         targetComputePlan.GetMemoryMiB(),
		CapacityGib:                       targetStoragePlan.GetCapacityGiB(),
		PrepaidMonths:                     source.GetPrepaidMonths(),
		ProviderCapabilityVersion:         firstNonEmptyString(targetComputePlan.GetProviderCapabilityVersion(), source.GetProviderCapabilityVersion()),
		ConditionalRouteRevisionSupported: source.GetConditionalRouteRevisionSupported(),
		Provider:                          source.GetProvider(),
		Region:                            source.GetRegion(),
		BillingMode:                       source.GetBillingMode(),
	}
	if target.GetComputePlanId() == source.GetComputePlanId() {
		target.ProviderComputeSkuId = source.GetProviderComputeSkuId()
	}
	if target.GetStoragePlanId() == source.GetStoragePlanId() {
		target.ProviderStorageSkuId = source.GetProviderStorageSkuId()
	}
	if target.GetProviderComputeSkuId() == "" || target.GetProviderStorageSkuId() == "" {
		if resolver, ok := s.Dispatcher.(planSKUResolver); ok {
			if cSKU, sSKU, resolved := resolver.resolvePlanSKUs(tenant, target.Vcpus, target.MemoryMib, target.CapacityGib); resolved {
				if target.ProviderComputeSkuId == "" {
					target.ProviderComputeSkuId = cSKU
				}
				if target.ProviderStorageSkuId == "" {
					target.ProviderStorageSkuId = sSKU
				}
			}
		}
		if target.ProviderComputeSkuId == "" {
			target.ProviderComputeSkuId = target.ComputePlanId
		}
		if target.ProviderStorageSkuId == "" {
			target.ProviderStorageSkuId = target.StoragePlanId
		}
	}

	storageAction := api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_KEEP
	reversibility := api.TransitionReversibility_TRANSITION_REVERSIBILITY_VERIFIED_RESTORE
	if dd > 0 {
		storageAction = api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND
		reversibility = api.TransitionReversibility_TRANSITION_REVERSIBILITY_IRREVERSIBLE_STORAGE_GROWTH
	}
	strategy := api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_IN_PLACE_RESIZE
	var targetPoolID *string
	drainRequired := false
	if source.GetProvider() == providerTencentTKE && (dv != 0 || dm != 0) {
		strategy = api.PlanChangeExecutionStrategy_PLAN_CHANGE_EXECUTION_STRATEGY_CLAIM_TARGET_POOL_AND_REBIND_EXISTING_STORAGE
		drainRequired = true
		pool := "target-pool:" + target.ProviderComputeSkuId
		targetPoolID = &pool
	}
	fsExpand := source.GetProvider() == providerTencentTKE && storageAction == api.PlanChangeStorageAction_PLAN_CHANGE_STORAGE_ACTION_EXPAND

	now := time.Now().UTC()
	actionID := "raction_" + uuid.NewString()
	approvalReceiptID := "prep_" + actionID
	transitionID := "tr_" + uuid.NewString()
	execPlan := &api.ProviderPlanChangeExecutionPlan{
		Reference: &api.ProviderPlanChangeExecutionPlanReference{
			Id:                actionID,
			Strategy:          strategy,
			ApprovalReceiptId: approvalReceiptID,
		},
		WorkspaceId:                   r.GetWorkspaceId(),
		ProviderProfileId:             source.GetProviderProfileId(),
		SourceResourceSetId:           setID,
		ExpectedSourceResourceVersion: resourceVersion,
		SourceComputeResourceId:       sourceComputeID,
		SourceStorageResourceId:       sourceStorageID,
		SourceAttachmentId:            sourceAttachmentID,
		Source:                        source,
		Target:                        target,
		TargetPoolId:                  targetPoolID,
		StorageAction:                 storageAction,
		FilesystemExpansionRequired:   fsExpand,
		DrainRequired:                 drainRequired,
		PreserveStorageIdentity:       true,
		ApprovedAt:                    timestamppb.New(now),
	}
	planBytes, err := (proto.MarshalOptions{Deterministic: true}).Marshal(execPlan)
	if err != nil {
		return nil, status.Error(codes.Internal, "encode execution plan")
	}
	planDigest := sha256Digest(planBytes)
	approvedInput, err := protojson.Marshal(r)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "transition request cannot be encoded")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fabric.resource_actions (id,resource_set_id,resource_id,command_id,action,provider_idempotency_key,approved_input,authorization_receipt_ref,observation_result,evidence_ref,execution_plan_digest,execution_plan_bytes) VALUES ($1,$2,$3,$4,'prepare_resize',$5,$6,$7,'confirmed',$8,$9,$10)`,
		actionID, setID, sourceComputeID, actionID, "prepare_resize:"+actionID, approvedInput, approvalReceiptID, actionID, planDigest, planBytes); err != nil {
		return nil, persistenceError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, persistenceError(err)
	}

	return &api.ApprovedPlanTransition{
		Id:                        transitionID,
		WorkspaceId:               r.GetWorkspaceId(),
		Kind:                      kind,
		ProviderProfileId:         source.GetProviderProfileId(),
		CapabilityClass:           "workspace_runtime",
		Source:                    source,
		Target:                    target,
		ProviderCapabilityVersion: target.GetProviderCapabilityVersion(),
		StorageShrinkSupported:    storageShrinkSupported,
		ExpectedInterruption:      "brief_runtime_restart",
		Reversibility:             reversibility,
		AdmissionReceiptId:        approvalReceiptID,
		ObservedAt:                timestamppb.New(now),
		ExpiresAt:                 timestamppb.New(now.Add(transitionApprovalTTL)),
		Outcome:                   api.Observation_OBSERVATION_CONFIRMED,
		ExecutionPlan: &api.ProviderPlanChangeExecutionPlanReference{
			Id:                actionID,
			Digest:            planDigest,
			Strategy:          strategy,
			ApprovalReceiptId: approvalReceiptID,
		},
	}, nil
}

// ReadExecutionPlan loads and verifies the immutable ProviderPlanChangeExecutionPlan
// stored in fabric.resource_actions by its exact ID, digest, strategy and receipt.
func (s *Service) ReadExecutionPlan(ctx context.Context, r *api.ReadProviderExecutionPlanRequest) (*api.ProviderPlanChangeExecutionPlan, error) {
	if err := peer(ctx, owneridentity.ResourceCatalog.Service(), owneridentity.Workspace.Service()); err != nil {
		return nil, err
	}
	if err := ownerservice.ValidateCallContext(ctx, r.GetContext()); err != nil {
		return nil, err
	}
	ref := r.GetReference()
	if strings.TrimSpace(r.GetWorkspaceId()) == "" || ref == nil || strings.TrimSpace(ref.GetId()) == "" || strings.TrimSpace(ref.GetDigest()) == "" {
		return nil, status.Error(codes.InvalidArgument, "workspaceId and execution plan reference id/digest are required")
	}
	tenant := r.GetContext().GetScope().GetTenant().GetTenantId()
	if err := s.authorizeWorkspace(ctx, r.GetContext(), r.GetWorkspaceId(), tenant, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_READEXECUTIONPLAN); err != nil {
		return nil, err
	}
	var (
		storedTenant, storedWorkspace, obs, storedDigest string
		planBytes                                        []byte
	)
	err := s.DB.QueryRowContext(ctx, `SELECT rs.tenant_id,rs.workspace_id,ra.observation_result,COALESCE(ra.execution_plan_digest,''),ra.execution_plan_bytes FROM fabric.resource_actions ra JOIN fabric.resource_sets rs ON rs.id=ra.resource_set_id WHERE ra.id=$1 AND ra.action='prepare_resize'`, ref.GetId()).
		Scan(&storedTenant, &storedWorkspace, &obs, &storedDigest, &planBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "execution plan was not found")
	}
	if err != nil {
		return nil, persistenceError(err)
	}
	if storedTenant != tenant || storedWorkspace != r.GetWorkspaceId() {
		return nil, status.Error(codes.PermissionDenied, "execution plan belongs to another workspace")
	}
	if obs != "confirmed" || storedDigest != ref.GetDigest() || sha256Digest(planBytes) != storedDigest {
		return nil, status.Error(codes.FailedPrecondition, "execution plan digest verification failed")
	}
	plan := &api.ProviderPlanChangeExecutionPlan{}
	if err = proto.Unmarshal(planBytes, plan); err != nil {
		return nil, status.Error(codes.DataLoss, "stored execution plan cannot be decoded")
	}
	if plan.GetReference().GetId() != ref.GetId() ||
		(ref.GetStrategy() != 0 && plan.GetReference().GetStrategy() != ref.GetStrategy()) ||
		(ref.GetApprovalReceiptId() != "" && plan.GetReference().GetApprovalReceiptId() != ref.GetApprovalReceiptId()) {
		return nil, status.Error(codes.FailedPrecondition, "execution plan reference differs from stored plan")
	}
	plan.Reference.Digest = storedDigest
	return plan, nil
}

func (s *Service) lookupCatalogTargetPlans(ctx context.Context, call *api.CallContext, computePlanID, storagePlanID, expectedBillingMode string) (*api.ComputePlan, *api.StoragePlan, error) {
	cctx := proto.Clone(call).(*api.CallContext)
	cctx.AuthorizationContextId = ""

	var foundCompute *api.ComputePlan
	var cCursor *string
	for {
		page, err := s.CatalogPlans.ListComputePlans(ctx, &api.ListComputePlansRpcRequest{
			Context:     cctx,
			QueryCursor: cCursor,
			QueryLimit:  proto.Int32(100),
		})
		if err != nil {
			return nil, nil, err
		}
		for _, item := range page.GetItems() {
			if item.GetId() == computePlanID {
				foundCompute = item
				break
			}
		}
		if foundCompute != nil || page.GetNextCursor() == "" {
			break
		}
		next := page.GetNextCursor()
		cCursor = &next
	}
	if foundCompute == nil {
		return nil, nil, status.Error(codes.NotFound, "target compute plan not found")
	}
	if foundCompute.GetAvailability() != api.ComputePlanAvailabilityEnum_COMPUTE_PLAN_AVAILABILITY_ENUM_AVAILABLE {
		return nil, nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "target compute plan is not available"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
	}
	if !billingModeMatchesCompute(expectedBillingMode, foundCompute.GetBillingMode()) {
		return nil, nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "target compute plan billing mode mismatch"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
	}

	var foundStorage *api.StoragePlan
	var sCursor *string
	for {
		page, err := s.CatalogPlans.ListStoragePlans(ctx, &api.ListStoragePlansRpcRequest{
			Context:     cctx,
			QueryCursor: sCursor,
			QueryLimit:  proto.Int32(100),
		})
		if err != nil {
			return nil, nil, err
		}
		for _, item := range page.GetItems() {
			if item.GetId() == storagePlanID {
				foundStorage = item
				break
			}
		}
		if foundStorage != nil || page.GetNextCursor() == "" {
			break
		}
		next := page.GetNextCursor()
		sCursor = &next
	}
	if foundStorage == nil {
		return nil, nil, status.Error(codes.NotFound, "target storage plan not found")
	}
	if foundStorage.GetAvailability() != api.StoragePlanAvailabilityEnum_STORAGE_PLAN_AVAILABILITY_ENUM_AVAILABLE {
		return nil, nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "target storage plan is not available"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
	}
	if !billingModeMatchesStorage(expectedBillingMode, foundStorage.GetBillingMode()) {
		return nil, nil, owneridentity.WithErrorCode(status.Error(codes.FailedPrecondition, "target storage plan billing mode mismatch"), api.ErrorCodeEnum_ERROR_CODE_ENUM_PLAN_TRANSITION_NOT_SUPPORTED)
	}
	return foundCompute, foundStorage, nil
}

func billingModeMatchesCompute(expected string, actual api.ComputePlanBillingModeEnum) bool {
	switch expected {
	case billingPrepaidMonthly:
		return actual == api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY
	case billingServerlessCeiling:
		return actual == api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_SERVERLESS_CEILING
	case billingLocalNoCharge:
		return actual == api.ComputePlanBillingModeEnum_COMPUTE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE
	default:
		return false
	}
}

func billingModeMatchesStorage(expected string, actual api.StoragePlanBillingModeEnum) bool {
	switch expected {
	case billingPrepaidMonthly:
		return actual == api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_PREPAID_MONTHLY
	case billingServerlessCeiling:
		return actual == api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_SERVERLESS_CEILING
	case billingLocalNoCharge:
		return actual == api.StoragePlanBillingModeEnum_STORAGE_PLAN_BILLING_MODE_ENUM_LOCAL_NO_CHARGE
	default:
		return false
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
