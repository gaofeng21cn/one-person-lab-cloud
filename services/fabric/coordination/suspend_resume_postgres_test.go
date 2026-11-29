package coordination_test

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/fabric/coordination"
	"opl-cloud/services/internal/ownerservice"
)

func TestSuspendAndResumeResourcesPostgresLifecycle(t *testing.T) {
	db := database(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	catalogOwner := &catalog{acceptances: map[string]*api.QuoteAcceptance{}}
	catalogServer := grpc.NewServer()
	api.RegisterCatalogCoordinationServer(catalogServer, catalogOwner)
	catListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go catalogServer.Serve(catListener)
	t.Cleanup(catalogServer.Stop)
	catConn, err := grpc.NewClient(catListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { catConn.Close() })

	authority := &identity{}
	service, err := coordination.New(db, ownerservice.NewAuthorizer(ownerservice.OwnerFabric, authority).Authorize, api.NewCatalogCoordinationClient(catConn))
	if err != nil {
		t.Fatal(err)
	}
	fixture := newDeletionFixture()
	service.Dispatcher = fixture
	token := "isolated-fabric-suspend-resume-token-0001"
	config := ownerservice.Config{
		Owner: ownerservice.OwnerFabric,
		TLS:   owneridentity.TLSConfig{AllowInsecureLocal: true},
		Peers: map[owneridentity.Service]string{
			owneridentity.Workspace.Service(): token,
			owneridentity.Serve.Service():     token,
		},
	}
	server, err := ownerservice.NewServer(config)
	if err != nil {
		t.Fatal(err)
	}
	if err = service.Register(server); err != nil {
		t.Fatal(err)
	}
	fabricListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go server.ServeOn(fabricListener)
	t.Cleanup(server.Stop)

	dialAs := func(peer owneridentity.Service) api.FabricCoordinationClient {
		opts, e := config.TLS.DialOptions(peer, owneridentity.Fabric.Service(), token)
		if e != nil {
			t.Fatal(e)
		}
		conn, e := grpc.NewClient(fabricListener.Addr().String(), opts...)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { conn.Close() })
		return api.NewFabricCoordinationClient(conn)
	}
	client := dialAs(owneridentity.Workspace.Service())
	serve := dialAs(owneridentity.Serve.Service())

	// Provision one confirmed resource set.
	req := command("suspend")
	req.Plan.Provider = "local-docker"
	req.QuoteAcceptance.ResourcePlan.Provider = "local-docker"
	req.ConfirmedChargeReceiptId = "zero-receipt-suspend"
	catalogOwner.acceptances[req.QuoteAcceptance.Quote.Id] = proto.Clone(req.QuoteAcceptance).(*api.QuoteAcceptance)
	service.Ledger = &ledger{evidence: &api.LocalNoChargeReceiptEvidence{
		Receipt:             &api.Receipt{Id: req.ConfirmedChargeReceiptId, Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(req.ObligationId), Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_LOCAL_NO_CHARGE, Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED},
		QuoteAcceptance:     proto.Clone(req.QuoteAcceptance).(*api.QuoteAcceptance),
		OwnerCommitEvidence: &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: req.ObligationId, ResourceId: req.WorkspaceId, ActorId: req.Context.ActorId, Scope: req.Context.Scope, CommittedVersion: 1},
		EvidenceDigest:      req.QuoteAcceptance.SnapshotDigest,
	}}
	provisioned, err := client.EnsureResources(ctx, req)
	if err != nil || provisioned.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("EnsureResources: %v %v", provisioned, err)
	}
	setID := provisioned.GetResourceId()

	// Serve peer cannot suspend or resume.
	suspendCall := proto.Clone(req.Context).(*api.CallContext)
	suspendCall.IdempotencyKey = "suspend-1"
	if _, err := serve.SuspendResources(ctx, &api.MutateResourcesCommand{Context: suspendCall, WorkspaceId: req.WorkspaceId, ResourceSetId: setID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Serve suspended resources: %v", err)
	}

	// Cross-tenant call is refused.
	crossTenant := proto.Clone(suspendCall).(*api.CallContext)
	crossTenant.Scope = &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "other-tenant"}}}
	if _, err := client.SuspendResources(ctx, &api.MutateResourcesCommand{Context: crossTenant, WorkspaceId: req.WorkspaceId, ResourceSetId: setID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-tenant suspended resources: %v", err)
	}

	// Stale expected_resource_version is rejected.
	if _, err := client.SuspendResources(ctx, &api.MutateResourcesCommand{Context: suspendCall, WorkspaceId: req.WorkspaceId, ResourceSetId: setID, ExpectedResourceVersion: "stale-version"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale resource version was allowed: %v", err)
	}

	// Read current resource_version and suspend cleanly.
	readback, err := client.ReadResources(ctx, &api.ResourceReadbackRequest{Context: req.Context, ResourceSetId: setID})
	if err != nil {
		t.Fatal(err)
	}
	suspendCmd := &api.MutateResourcesCommand{Context: suspendCall, WorkspaceId: req.WorkspaceId, ResourceSetId: setID, ExpectedResourceVersion: readback.GetResourceVersion()}
	suspendOp, err := client.SuspendResources(ctx, suspendCmd)
	if err != nil {
		t.Fatalf("SuspendResources: %v", err)
	}
	if suspendOp.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_SUSPEND || suspendOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED || suspendOp.GetObservationResult() != api.OperationObservationResultEnum_OPERATION_OBSERVATION_RESULT_ENUM_CONFIRMED {
		t.Fatalf("unexpected suspend operation: %+v", suspendOp)
	}

	var suspendedOpID string
	var setSuspendedAt, totalResources, resSuspendedCount int
	if err := db.QueryRowContext(ctx, `SELECT suspend_operation_id, CASE WHEN suspended_at IS NOT NULL THEN 1 ELSE 0 END FROM fabric.resource_sets WHERE id=$1`, setID).Scan(&suspendedOpID, &setSuspendedAt); err != nil {
		t.Fatal(err)
	}
	if suspendedOpID != suspendOp.GetOperationId() || setSuspendedAt != 1 {
		t.Fatalf("resource_sets suspended state: op=%q set=%d", suspendedOpID, setSuspendedAt)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE suspended_at IS NOT NULL) FROM fabric.resources WHERE resource_set_id=$1`, setID).Scan(&totalResources, &resSuspendedCount); err != nil || totalResources < 2 || resSuspendedCount != totalResources {
		t.Fatalf("resources suspended count=%d/%d err=%v", resSuspendedCount, totalResources, err)
	}

	// Replay with same key returns same operation without duplicating action.
	replay, err := client.SuspendResources(ctx, suspendCmd)
	if err != nil || replay.GetOperationId() != suspendOp.GetOperationId() {
		t.Fatalf("suspend replay mismatch: %v %v", replay, err)
	}
	conflictCmd := proto.Clone(suspendCmd).(*api.MutateResourcesCommand)
	conflictCmd.ExpectedResourceVersion = "different"
	if _, err := client.SuspendResources(ctx, conflictCmd); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}

	// Resume clears suspended_at and suspend_operation_id.
	resumeCall := proto.Clone(req.Context).(*api.CallContext)
	resumeCall.IdempotencyKey = "resume-1"
	resumeOp, err := client.ResumeResources(ctx, &api.MutateResourcesCommand{Context: resumeCall, WorkspaceId: req.WorkspaceId, ResourceSetId: setID})
	if err != nil {
		t.Fatalf("ResumeResources: %v", err)
	}
	if resumeOp.GetKind() != api.OperationKindEnum_OPERATION_KIND_ENUM_RESOURCE_RESUME || resumeOp.GetStatus() != api.OperationStatusEnum_OPERATION_STATUS_ENUM_SUCCEEDED {
		t.Fatalf("unexpected resume operation: %+v", resumeOp)
	}
	if err := db.QueryRowContext(ctx, `SELECT suspend_operation_id, CASE WHEN suspended_at IS NOT NULL THEN 1 ELSE 0 END FROM fabric.resource_sets WHERE id=$1`, setID).Scan(&suspendedOpID, &setSuspendedAt); err != nil {
		t.Fatal(err)
	}
	if suspendedOpID != "" || setSuspendedAt != 0 {
		t.Fatalf("resource_sets remained suspended after resume: op=%q set=%d", suspendedOpID, setSuspendedAt)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fabric.resources WHERE resource_set_id=$1 AND suspended_at IS NOT NULL`, setID).Scan(&resSuspendedCount); err != nil || resSuspendedCount != 0 {
		t.Fatalf("resources remained suspended count=%d err=%v", resSuspendedCount, err)
	}

	// A second cycle (suspend again with new key) also works.
	suspendCall2 := proto.Clone(req.Context).(*api.CallContext)
	suspendCall2.IdempotencyKey = "suspend-2"
	suspendOp2, err := client.SuspendResources(ctx, &api.MutateResourcesCommand{Context: suspendCall2, WorkspaceId: req.WorkspaceId, ResourceSetId: setID})
	if err != nil || suspendOp2.GetOperationId() == suspendOp.GetOperationId() {
		t.Fatalf("second cycle suspend failed: %v %v", suspendOp2, err)
	}

	// After DeleteResources, SuspendResources and ResumeResources are refused.
	fixture.markAbsent(req.WorkspaceId, deletionKinds()...)
	delCall := proto.Clone(req.Context).(*api.CallContext)
	delCall.IdempotencyKey = "delete-after-suspend"
	if _, err := client.DeleteResources(ctx, &api.MutateResourcesCommand{Context: delCall, WorkspaceId: req.WorkspaceId, ResourceSetId: setID}); err != nil {
		t.Fatal(err)
	}
	suspendCall3 := proto.Clone(req.Context).(*api.CallContext)
	suspendCall3.IdempotencyKey = "suspend-3"
	if _, err := client.SuspendResources(ctx, &api.MutateResourcesCommand{Context: suspendCall3, WorkspaceId: req.WorkspaceId, ResourceSetId: setID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("deleted set was suspended: %v", err)
	}
	resumeCall2 := proto.Clone(req.Context).(*api.CallContext)
	resumeCall2.IdempotencyKey = "resume-2"
	if _, err := client.ResumeResources(ctx, &api.MutateResourcesCommand{Context: resumeCall2, WorkspaceId: req.WorkspaceId, ResourceSetId: setID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("deleted set was resumed: %v", err)
	}
}
