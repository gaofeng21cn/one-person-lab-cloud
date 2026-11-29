package coordination_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/fabric/coordination"
	"opl-cloud/services/fabric/internal/fabric"
)

// The hot-retention lifecycle surface of ResourceDispatcher is new in this
// slice. The fixtures below cover the purchase, Secret, deletion, renewal and
// resize surfaces of the same interface, and their own suites never dispatch a
// lifecycle action, so the adaptation belongs to this slice's own test file
// rather than to each fixture's suite. Every stub refuses instead of
// inventing a lifecycle fact.
func (d *localFixture) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *localFixture) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *localFixture) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

func (d *managedSecretDispatcher) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *managedSecretDispatcher) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *managedSecretDispatcher) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

func (d *tencentFixture) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *tencentFixture) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *tencentFixture) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

func (d *secretDispatcher) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *secretDispatcher) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *secretDispatcher) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

func (d *rebindDispatcher) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *rebindDispatcher) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *rebindDispatcher) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

func (d *resizeDispatcherFixture) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("stop not used in resize fixture")
}

func (d *resizeDispatcherFixture) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("start not used in resize fixture")
}

func (d *resizeDispatcherFixture) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("release not used in resize fixture")
}

func (d *renewalFixture) StopResources(context.Context, coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	return coordination.ResourceStopFact{}, fmt.Errorf("fixture_provider_stop_unavailable")
}

func (d *renewalFixture) StartResources(context.Context, coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	return coordination.ResourceStartFact{}, fmt.Errorf("fixture_provider_start_unavailable")
}

func (d *renewalFixture) ReleaseResources(context.Context, coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	return coordination.ResourceReleaseFact{}, fmt.Errorf("fixture_provider_release_unavailable")
}

// lifecycleFixture models one provider for the converged hot-retention
// lifecycle. It records every mutation it was allowed to send, so a test can
// prove that one epoch sends at most one provider mutation and that an
// unknown outcome is never reported as a confirmed absence.
type lifecycleFixture struct {
	mu               sync.Mutex
	stopCalls        int
	startCalls       int
	releaseCalls     int
	stopMutations    int
	startMutations   int
	releaseMutations int
	stopEpochs       []int64
	startEpochs      []int64
	releaseEpochs    []int64
	stopped          bool
	running          bool
	released         bool
	stopErr          error
	startErr         error
	releaseErr       error
	// pendingRetryCount is the number of mutations the provider accepts but
	// never applies. Its readback then proves the mutation never landed, so
	// the owner may send it once more under a fresh epoch.
	pendingRetryCount int
}

func (d *lifecycleFixture) Provider() string { return "local-docker" }

func (d *lifecycleFixture) EnsureResources(context.Context, coordination.ResourceIntent) (*coordination.ResourceResult, error) {
	return nil, fmt.Errorf("fixture_provider_ensure_unavailable")
}

func (d *lifecycleFixture) BindSecret(context.Context, coordination.SecretBindIntent) (coordination.SecretBindResult, error) {
	return coordination.SecretBindResult{}, fmt.Errorf("fixture_provider_bind_unavailable")
}

func (d *lifecycleFixture) PutManagedSecret(context.Context, coordination.PutManagedSecretIntent) (coordination.ManagedSecretResult, error) {
	return coordination.ManagedSecretResult{}, fmt.Errorf("fixture_provider_put_unavailable")
}

func (d *lifecycleFixture) DeleteResource(context.Context, coordination.ResourceDeletionIntent, string) (coordination.ResourceDeletionFact, error) {
	return coordination.ResourceDeletionFact{}, fmt.Errorf("fixture_provider_delete_unavailable")
}

func (d *lifecycleFixture) RenewResource(context.Context, coordination.ResourceRenewalIntent) (coordination.ResourceRenewalResult, error) {
	return coordination.ResourceRenewalResult{}, fmt.Errorf("fixture_provider_renew_unavailable")
}

func (d *lifecycleFixture) ResizeResources(context.Context, coordination.ResourceResizeIntent) (coordination.ResourceResizeResult, error) {
	return coordination.ResourceResizeResult{}, fmt.Errorf("fixture_provider_resize_unavailable")
}

// StopResources stops the compute and keeps the volume. A mutation is only
// sent when the owner still holds the epoch's one-send fence.
func (d *lifecycleFixture) StopResources(_ context.Context, in coordination.ResourceStopIntent) (coordination.ResourceStopFact, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopCalls++
	if in.Mutate {
		d.stopMutations++
		d.stopEpochs = append(d.stopEpochs, in.ExecutionEpoch)
		if d.pendingRetryCount > 0 {
			d.pendingRetryCount--
		} else {
			d.stopped = true
		}
	}
	if d.stopErr != nil {
		return coordination.ResourceStopFact{}, d.stopErr
	}
	fact := coordination.ResourceStopFact{
		Provider: "local-docker", ComputeID: in.Current.Compute.ID, VolumeID: in.Current.Storage.ID,
		HotRetentionDeadlineAt: in.HotRetentionDeadlineAt, ObservedAt: time.Now().UTC(),
	}
	if !d.stopped {
		fact.DispatchState = contracts.WorkspaceDeleteOutcomePendingRetry
		return fact, nil
	}
	fact.ComputeStopped = true
	fact.VolumeRetained = !d.released
	fact.VolumeProviderReference = in.Current.Storage.ProviderResourceID
	fact.EvidenceRef = "evidence-stop-" + in.Current.Storage.ID
	return fact, nil
}

// StartResources restarts the compute on the retained volume.
func (d *lifecycleFixture) StartResources(_ context.Context, in coordination.ResourceStartIntent) (coordination.ResourceStartFact, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.startCalls++
	if in.Mutate {
		d.startMutations++
		d.startEpochs = append(d.startEpochs, in.ExecutionEpoch)
		d.running = true
	}
	if d.startErr != nil {
		return coordination.ResourceStartFact{}, d.startErr
	}
	fact := coordination.ResourceStartFact{
		Provider: "local-docker", ComputeID: in.Current.Compute.ID, VolumeID: in.Current.Storage.ID,
		ObservedAt: time.Now().UTC(),
	}
	if !d.running {
		fact.DispatchState = contracts.WorkspaceDeleteOutcomePendingRetry
		return fact, nil
	}
	fact.ComputeRunning = true
	fact.VolumeReattached = true
	fact.VolumeProviderReference = in.Current.Storage.ProviderResourceID
	fact.EvidenceRef = "evidence-start-" + in.Current.Storage.ID
	return fact, nil
}

// ReleaseResources releases the retained volume.
func (d *lifecycleFixture) ReleaseResources(_ context.Context, in coordination.ResourceReleaseIntent) (coordination.ResourceReleaseFact, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.releaseCalls++
	if in.Mutate {
		d.releaseMutations++
		d.releaseEpochs = append(d.releaseEpochs, in.ExecutionEpoch)
		d.released = true
	}
	if d.releaseErr != nil {
		return coordination.ResourceReleaseFact{}, d.releaseErr
	}
	fact := coordination.ResourceReleaseFact{
		Provider: "local-docker", VolumeID: in.Current.Storage.ID, ObservedAt: time.Now().UTC(),
	}
	if !d.released {
		fact.DispatchState = contracts.WorkspaceDeleteOutcomePendingRetry
		return fact, nil
	}
	fact.VolumeAbsent = true
	fact.VolumeProviderReference = in.Current.Storage.ProviderResourceID
	fact.EvidenceRef = "evidence-release-" + in.Current.Storage.ID
	return fact, nil
}

func (d *lifecycleFixture) mutations() (stops, starts, releases int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stopMutations, d.startMutations, d.releaseMutations
}

func (d *lifecycleFixture) stopEpochList() []int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]int64(nil), d.stopEpochs...)
}

// lifecycleLedger answers the confirmed charge of one obligation. An
// obligation the fixture does not hold is not answered, so the start path
// refuses the same way it would against the live Ledger.
type lifecycleLedger struct {
	api.LedgerCoordinationClient
	mu       sync.Mutex
	receipts map[string]*api.Receipt
}

func (l *lifecycleLedger) ReadReceiptByReference(_ context.Context, r *api.GetReceiptByReferenceRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	receipt := l.receipts[r.GetOwnerEvidenceReference()]
	if receipt == nil {
		return nil, status.Error(codes.NotFound, "no confirmed wallet charge")
	}
	return proto.Clone(receipt).(*api.Receipt), nil
}

// lifecycleCharge is the confirmed wallet charge of one obligation.
func lifecycleCharge(suffix string) *api.Receipt {
	return &api.Receipt{Id: "receipt-" + suffix, Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String("obligation-" + suffix), Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED}
}

// seedLifecycleResourceSet stores one confirmed local resource set with its
// confirmed provider execution evidence, so the lifecycle actions act on the
// very resources the set owns.
func seedLifecycleResourceSet(t *testing.T, db *sql.DB, suffix, billingMode string) (string, string) {
	t.Helper()
	ctx := context.Background()
	setID, workspaceID := "rset-"+suffix, "workspace-"+suffix
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.resource_sets (id,tenant_id,workspace_id,provider,provider_profile_ref,region,compute_plan_id,storage_plan_id,accepted_quote_id,approved_specification,observation_result,observed_at) VALUES ($1,'tenant',$2,'local-docker','profile','local','cp','sp','quote-`+suffix+`','{}'::jsonb,'confirmed',now())`, setID, workspaceID); err != nil {
		t.Fatal(err)
	}
	computeID, storageID := "res-"+suffix+"-compute", "res-"+suffix+"-storage"
	for _, row := range []struct{ id, kind, ref string }{
		{computeID, "compute", "network-" + suffix},
		{storageID, "storage", "directory-" + suffix},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO fabric.resources (id,resource_set_id,kind,provider_resource_ref,provider_purchase_key,billing_mode,requested_specification,observed_specification,observation_result,observed_at) VALUES ($1,$2,$3,$4,$5,$6,'{}'::jsonb,'{}'::jsonb,'confirmed',now())`, row.id, setID, row.kind, row.ref, "purchase:"+row.id, billingMode); err != nil {
			t.Fatal(err)
		}
	}
	result, err := json.Marshal(coordination.ResourceResult{
		Binding:    &api.ResourceExecutionBinding{ComputeAllocationId: computeID, StorageVolumeId: storageID, DataAttachmentId: "att-" + suffix, DataAttachmentOperationId: "op-" + suffix + ":attachment", AccountId: "acct-" + suffix},
		Compute:    fabric.ComputeAllocation{ID: computeID, AccountID: "acct-" + suffix, WorkspaceID: workspaceID, Status: "running", Provider: "local-docker", ProviderResourceID: "network-" + suffix, ProviderRequestID: "req-compute-" + suffix},
		Storage:    fabric.StorageVolume{ID: storageID, AccountID: "acct-" + suffix, WorkspaceID: workspaceID, Status: "ready", Provider: "local-docker", ProviderResourceID: "directory-" + suffix, ProviderRequestID: "req-storage-" + suffix, SizeGB: 10},
		Attachment: fabric.StorageAttachment{ID: "att-" + suffix, OperationID: "op-" + suffix + ":attachment", WorkspaceID: workspaceID, ComputeID: computeID, VolumeID: storageID, Status: "attached", Provider: "local-docker", ProviderAttachmentID: "docker/att-" + suffix, ProviderRequestID: "req-attachment-" + suffix},
		Network:    &coordination.NetworkFact{ProviderReference: "network-" + suffix},
		ObservedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO fabric.operations (id,tenant_id,actor_id,kind,resource_id,status,stage,request_id,accepted_input,result,observation_result,created_at,updated_at,completed_at) VALUES ($1,'tenant','actor','resource_provision',$2,'succeeded','succeeded','request-`+suffix+`','{}'::jsonb,$3,'confirmed',now(),now(),now())`, "op-"+suffix, setID, result); err != nil {
		t.Fatal(err)
	}
	return setID, workspaceID
}

// stopCommand is the Workspace owner's stop command for one accepted
// resource set.
func stopCommand(suffix, workspaceID, setID string, deadline time.Time) *api.StopResourcesCommand {
	return &api.StopResourcesCommand{
		Context:                        &api.CallContext{ActorId: "actor", RequestId: "request-" + suffix, IdempotencyKey: "key-" + suffix, SessionId: proto.String("session"), AuthorizationContextId: "workspace-stop-decision", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant"}}}},
		WorkspaceId:                    workspaceID,
		ResourceSetId:                  setID,
		InstanceAuthorizationReference: "instance-authorization-" + suffix,
		HotRetentionDeadlineAt:         timestamppb.New(deadline),
	}
}

// startCommand is the Workspace owner's start command for one hot-retained
// resource set.
func startCommand(suffix, workspaceID, setID string) *api.StartResourcesCommand {
	return &api.StartResourcesCommand{
		Context:                        &api.CallContext{ActorId: "actor", RequestId: "request-" + suffix, IdempotencyKey: "key-" + suffix, SessionId: proto.String("session"), AuthorizationContextId: "workspace-start-decision", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant"}}}},
		WorkspaceId:                    workspaceID,
		ResourceSetId:                  setID,
		InstanceAuthorizationReference: "instance-authorization-" + suffix,
		ConfirmedChargeReceiptId:       "receipt-" + suffix,
		ObligationId:                   "obligation-" + suffix,
	}
}

// releaseCommand is the Workspace owner's purge command for one hot-retained
// resource set.
func releaseCommand(suffix, workspaceID, setID string) *api.ReleaseResourcesCommand {
	return &api.ReleaseResourcesCommand{
		Context:                        &api.CallContext{ActorId: "actor", RequestId: "request-" + suffix, IdempotencyKey: "key-" + suffix, SessionId: proto.String("session"), AuthorizationContextId: "workspace-release-decision", Scope: &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant"}}}},
		WorkspaceId:                    workspaceID,
		ResourceSetId:                  setID,
		InstanceAuthorizationReference: "instance-authorization-" + suffix,
		ObligationId:                   "obligation-purge-" + suffix,
	}
}

func TestStopResourcesRetainsTheVolumeAndConfirmsTheComputeAbsence(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "stop", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{}
	client := renewalSystem(t, db, dispatcher, nil)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	operation, err := client.StopResources(ctx, stopCommand("stop", workspaceID, setID, deadline))
	if err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		operation.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED ||
		operation.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_STOP_WORKSPACE {
		t.Fatalf("stop did not reach a confirmed state: %v", operation)
	}
	stops, _, _ := dispatcher.mutations()
	if stops != 1 {
		t.Fatalf("provider stop mutations=%d, want 1", stops)
	}
	var retainedAt, retainedDeadline sql.NullTime
	if err = db.QueryRowContext(ctx, `SELECT hot_retained_at,hot_retention_deadline_at FROM fabric.resource_sets WHERE id=$1`, setID).Scan(&retainedAt, &retainedDeadline); err != nil {
		t.Fatal(err)
	}
	if !retainedAt.Valid || !retainedDeadline.Valid || !retainedDeadline.Time.UTC().Equal(deadline.UTC().Truncate(time.Microsecond)) {
		t.Fatalf("hot retention was not recorded: %v %v", retainedAt, retainedDeadline)
	}
	var deletedAt sql.NullTime
	var evidence sql.NullString
	if err = db.QueryRowContext(ctx, `SELECT deleted_at,deletion_evidence_ref FROM fabric.resources WHERE resource_set_id=$1 AND kind='storage'`, setID).Scan(&deletedAt, &evidence); err != nil {
		t.Fatal(err)
	}
	if deletedAt.Valid {
		t.Fatal("the stop released the volume")
	}
	var epoch sql.NullInt64
	var dispatchState string
	if err = db.QueryRowContext(ctx, `SELECT execution_epoch,dispatch_state FROM fabric.resource_actions WHERE resource_set_id=$1 AND action='stop'`, setID).Scan(&epoch, &dispatchState); err != nil {
		t.Fatal(err)
	}
	if !epoch.Valid || epoch.Int64 != 1 || dispatchState != "sent" {
		t.Fatalf("stop fence epoch=%v dispatchState=%q", epoch, dispatchState)
	}
}

func TestStopResourcesSendsOneMutationPerEpochAndNeverReportsAnUnknownOutcomeAsAbsent(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "unknown", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{stopErr: fmt.Errorf("provider outcome unknown")}
	client := renewalSystem(t, db, dispatcher, nil)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	operation, err := client.StopResources(ctx, stopCommand("unknown", workspaceID, setID, deadline))
	if err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION ||
		operation.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_UNKNOWN {
		t.Fatalf("an unknown provider outcome was reported as confirmed: %v", operation)
	}
	stops, _, _ := dispatcher.mutations()
	if stops != 1 {
		t.Fatalf("provider stop mutations=%d, want 1", stops)
	}
	var hotRetained sql.NullTime
	if err = db.QueryRowContext(ctx, `SELECT hot_retained_at FROM fabric.resource_sets WHERE id=$1`, setID).Scan(&hotRetained); err != nil {
		t.Fatal(err)
	}
	if hotRetained.Valid {
		t.Fatal("an unknown provider outcome was recorded as a confirmed retention")
	}
	// The epoch's mutation was already sent, so the next attempt reads the
	// provider back instead of sending it again.
	dispatcher.mu.Lock()
	dispatcher.stopErr = nil
	dispatcher.mu.Unlock()
	replay := stopCommand("unknown-replay", workspaceID, setID, deadline)
	replay.Context.IdempotencyKey = "key-unknown-replay"
	replayed, err := client.StopResources(ctx, replay)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("the readback did not resolve the unknown outcome: %v", replayed)
	}
	stops, _, _ = dispatcher.mutations()
	if stops != 1 {
		t.Fatalf("the unknown outcome was sent again: provider stop mutations=%d, want 1", stops)
	}
}

func TestStopResourcesSendsAFreshEpochWhenTheProviderProvesTheMutationNeverApplied(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "retry", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{pendingRetryCount: 1}
	client := renewalSystem(t, db, dispatcher, nil)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)

	operation, err := client.StopResources(ctx, stopCommand("retry", workspaceID, setID, deadline))
	if err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION {
		t.Fatalf("a mutation the provider never applied was reported as a stop: %v", operation)
	}
	// The next attempt reads the provider back, learns that the mutation
	// never landed, and sends it once more under a fresh epoch.
	replay := stopCommand("retry-replay", workspaceID, setID, deadline)
	replayed, err := client.StopResources(ctx, replay)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("the stop did not converge: %v", replayed)
	}
	epochs := dispatcher.stopEpochList()
	if len(epochs) != 2 || epochs[0] >= epochs[1] {
		t.Fatalf("the retry did not take a fresh epoch: %v", epochs)
	}
}

func TestStartResourcesRequiresAConfirmedChargeAndReattachesTheRetainedVolume(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "start", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{stopped: true}
	client := renewalSystem(t, db, dispatcher, &lifecycleLedger{receipts: map[string]*api.Receipt{}})
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)
	if _, err := client.StopResources(ctx, stopCommand("start", workspaceID, setID, deadline)); err != nil {
		t.Fatal(err)
	}

	unfunded, err := client.StartResources(ctx, startCommand("start", workspaceID, setID))
	if err != nil {
		t.Fatal(err)
	}
	if unfunded.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION {
		t.Fatalf("an unconfirmed charge started the compute: %v", unfunded)
	}
	_, starts, _ := dispatcher.mutations()
	if starts != 0 {
		t.Fatalf("an unconfirmed charge dispatched a provider mutation: %d", starts)
	}

	funded := renewalSystem(t, db, dispatcher, &lifecycleLedger{receipts: map[string]*api.Receipt{"obligation-start": lifecycleCharge("start")}})
	started, err := funded.StartResources(ctx, startCommand("start", workspaceID, setID))
	if err != nil {
		t.Fatal(err)
	}
	if started.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("the confirmed charge did not start the compute: %v", started)
	}
	_, starts, _ = dispatcher.mutations()
	if starts != 1 {
		t.Fatalf("provider start mutations=%d, want 1", starts)
	}
	var hotRetained sql.NullTime
	if err = db.QueryRowContext(ctx, `SELECT hot_retained_at FROM fabric.resource_sets WHERE id=$1`, setID).Scan(&hotRetained); err != nil {
		t.Fatal(err)
	}
	if hotRetained.Valid {
		t.Fatal("the restarted Workspace is still recorded as hot-retained")
	}
}

func TestReleaseResourcesRequiresAConfirmedAbsenceAndDestroysOnlyTheRetainedVolume(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "release", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{}
	client := renewalSystem(t, db, dispatcher, nil)

	if _, err := client.ReleaseResources(ctx, releaseCommand("release", workspaceID, setID)); err == nil {
		t.Fatal("a resource set without a confirmed compute absence released its volume")
	}
	_, _, releases := dispatcher.mutations()
	if releases != 0 {
		t.Fatalf("an unconfirmed absence dispatched a release: %d", releases)
	}

	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)
	if _, err := client.StopResources(ctx, stopCommand("release", workspaceID, setID, deadline)); err != nil {
		t.Fatal(err)
	}
	operation, err := client.ReleaseResources(ctx, releaseCommand("release", workspaceID, setID))
	if err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED ||
		operation.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
		t.Fatalf("the release did not reach a confirmed state: %v", operation)
	}
	_, _, releases = dispatcher.mutations()
	if releases != 1 {
		t.Fatalf("provider release mutations=%d, want 1", releases)
	}
	var deletedAt sql.NullTime
	var evidence sql.NullString
	if err = db.QueryRowContext(ctx, `SELECT deleted_at,deletion_evidence_ref FROM fabric.resources WHERE resource_set_id=$1 AND kind='storage'`, setID).Scan(&deletedAt, &evidence); err != nil {
		t.Fatal(err)
	}
	if !deletedAt.Valid || !evidence.Valid || evidence.String == "" {
		t.Fatalf("the released volume carries no owning readback: %v %v", deletedAt, evidence)
	}
	var computeDeleted sql.NullTime
	if err = db.QueryRowContext(ctx, `SELECT deleted_at FROM fabric.resources WHERE resource_set_id=$1 AND kind='compute'`, setID).Scan(&computeDeleted); err != nil {
		t.Fatal(err)
	}
	if computeDeleted.Valid {
		t.Fatal("the release destroyed the compute resource row")
	}
}

func TestReleaseResourcesKeepsTheVolumeWhenTheProviderOutcomeIsUnknown(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	setID, workspaceID := seedLifecycleResourceSet(t, db, "release-unknown", "PREPAID_MONTHLY")
	dispatcher := &lifecycleFixture{stopped: true, releaseErr: fmt.Errorf("provider outcome unknown")}
	client := renewalSystem(t, db, dispatcher, nil)
	deadline := time.Now().UTC().Add(7 * 24 * time.Hour)
	if _, err := client.StopResources(ctx, stopCommand("release-unknown", workspaceID, setID, deadline)); err != nil {
		t.Fatal(err)
	}

	operation, err := client.ReleaseResources(ctx, releaseCommand("release-unknown", workspaceID, setID))
	if err != nil {
		t.Fatal(err)
	}
	if operation.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_AWAITING_CONFIRMATION ||
		operation.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_UNKNOWN {
		t.Fatalf("an unknown release outcome was reported as a released volume: %v", operation)
	}
	var deletedAt sql.NullTime
	if err = db.QueryRowContext(ctx, `SELECT deleted_at FROM fabric.resources WHERE resource_set_id=$1 AND kind='storage'`, setID).Scan(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if deletedAt.Valid {
		t.Fatal("an unknown release outcome destroyed the volume")
	}
}
