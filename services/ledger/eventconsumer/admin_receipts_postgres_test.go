package eventconsumer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	contracts "opl-cloud/packages/contracts/go"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

type adminReceiptOwners struct {
	api.UnimplementedCloudIdentityAuthorizationServer
	api.UnimplementedGatewayCoordinationServer
	wallet *api.WalletOperation
	deny   bool
}

func (o *adminReceiptOwners) AuthorizeAction(_ context.Context, r *api.AuthorizationRequest) (*api.AuthorizationDecision, error) {
	if o.deny {
		return nil, status.Error(codes.PermissionDenied, "platform_admin required")
	}
	return &api.AuthorizationDecision{
		Issuer:            api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY,
		Result:            api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED,
		ActorId:           r.ActorId,
		Scope:             r.Scope,
		SessionId:         r.SessionId,
		AudienceOwner:     r.AudienceOwner,
		Action:            r.Action,
		Resource:          r.Resource,
		PermissionVersion: 1,
		IssuedAt:          timestamppb.New(time.Now().Add(-time.Second)),
		ExpiresAt:         timestamppb.New(time.Now().Add(time.Minute)),
	}, nil
}

func (o *adminReceiptOwners) ReadWalletAction(_ context.Context, r *api.WalletReadbackRequest) (*api.WalletOperation, error) {
	if o.wallet == nil || r.GetWalletOperationId() != o.wallet.GetId() {
		return nil, status.Error(codes.NotFound, "absent")
	}
	return proto.Clone(o.wallet).(*api.WalletOperation), nil
}

func dialLedgerProductAsBFF(t *testing.T, addr string) api.LedgerProductServiceClient {
	t.Helper()
	options, err := (owneridentity.TLSConfig{AllowInsecureLocal: true}).DialOptions(owneridentity.ConsoleBFF, owneridentity.Ledger.Service(), coordinationToken)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(addr, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return api.NewLedgerProductServiceClient(conn)
}

func TestAdminReceiptsPostgresListFilterPaginateAndStripPrivateEvidence(t *testing.T) {
	db := coordinationDB(t)
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	wallet := &api.WalletOperation{
		Id:              "wallet-admin-receipt-1",
		Kind:            api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_RECHARGE,
		AmountUsdMicros: 5_000_000,
		Status:          api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED,
		ReceiptId:       proto.String("receipt-admin-adj-1"),
		ActorId:         proto.String("secret-operator-actor"),
		Reason:          proto.String("manual adjustment"),
		CreatedAt:       timestamppb.New(time.Now().Add(-time.Minute).UTC()),
		UpdatedAt:       timestamppb.New(time.Now().Add(-time.Minute).UTC()),
	}
	owners := &adminReceiptOwners{wallet: wallet}
	wire := grpc.NewServer()
	api.RegisterCloudIdentityAuthorizationServer(wire, owners)
	api.RegisterGatewayCoordinationServer(wire, owners)
	peerAddr := startCoordinationWire(t, wire)
	config := ownerservice.Config{
		Owner: owneridentity.Ledger,
		TLS:   owneridentity.TLSConfig{AllowInsecureLocal: true},
		Peers: map[owneridentity.Service]string{
			owneridentity.ConsoleBFF:        coordinationToken,
			owneridentity.Tenant.Service():    coordinationToken,
			owneridentity.Workspace.Service(): coordinationToken,
		},
		CloudIdentityAddr:  peerAddr,
		CloudIdentityToken: coordinationToken,
	}
	closeFn, err := s.ConfigureCoordination(config, func(name string) string {
		if strings.HasSuffix(name, "_ADDR") {
			return peerAddr
		}
		if strings.HasSuffix(name, "_TOKEN") {
			return coordinationToken
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeFn)
	grpcServer, err := s.NewGRPC(config)
	if err != nil {
		t.Fatal(err)
	}
	addr := startCoordinationWire(t, grpcServer)
	tenantCoord := coordinationClient(t, addr, owneridentity.Tenant)
	bff := dialLedgerProductAsBFF(t, addr)

	// 1) Append a GatewayWalletAdjustment typed receipt through coordination.
	digest, err := contracts.WalletOperationDigest(wallet)
	if err != nil {
		t.Fatal(err)
	}
	adjReceipt := &api.Receipt{
		Kind:            api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT,
		Owner:           api.OwnerEnum_OWNER_ENUM_GATEWAY,
		OperationId:     proto.String(wallet.GetId()),
		Outcome:         api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
		EvidenceSummary: "Administrator wallet recharge confirmed",
	}
	_, err = tenantCoord.AppendReceipt(t.Context(), &api.AppendReceiptRequest{
		Context: &api.CallContext{
			Scope:          &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-admin-test"}}},
			ActorId:        "secret-operator-actor",
			SessionId:      proto.String("session-operator-1"),
			IdempotencyKey: "idem-adj-1",
			RequestId:      "req-adj-1",
		},
		OwnerEvidenceReference: wallet.GetId(),
		EvidenceDigest:         digest,
		Receipt:                adjReceipt,
		GatewayWalletAdjustmentEvidence: &api.GatewayWalletAdjustmentReceiptEvidence{
			Receipt:         adjReceipt,
			WalletOperation: wallet,
			EvidenceDigest:  digest,
		},
	})
	if err != nil {
		t.Fatalf("append gateway adjustment receipt: %v", err)
	}

	// 2) Record two domain events (one with distinct artifact digest for filtering).
	buildDigest := "sha256:" + strings.Repeat("d", 64)
	_, err = s.store.RecordDomainEvent(t.Context(), &api.EventEnvelope{
		EventId:          "evt-build-1",
		SchemaVersion:    1,
		EventType:        "build.artifact_confirmed.v1",
		Owner:            "build",
		AggregateId:      "build-job-1",
		AggregateVersion: 1,
		Scope:            "tenant",
		TenantId:         "tenant-admin-test",
		RequestId:        "req-evt-1",
		OccurredAt:       timestamppb.Now(),
		Payload: &api.EventEnvelope_BuildArtifactConfirmed{
			BuildArtifactConfirmed: &api.BuildArtifactConfirmedEvent{
				BuildJobId:                 "build-job-1",
				PackageVersionId:           "pkgv-1",
				RuntimeVersionId:           "rtv-1",
				WebuiVersionId:             "webv-1",
				ArtifactReceiptId:          "art-receipt-1",
				ArtifactDigest:             buildDigest,
				DeploymentDescriptorDigest: "sha256:" + strings.Repeat("e", 64),
			},
		},
	})
	if err != nil {
		t.Fatalf("record build domain event: %v", err)
	}
	_, err = s.store.RecordReceipt(t.Context(), ledger.ReceiptInput{
		Type: "source_check.verified.v1", Status: "completed", Surface: "cloud",
		OrganizationID: "tenant-admin-test", WorkspaceID: "ws-admin-test", RequestID: "req-src-1",
		Owner: map[string]any{"name": "capability"},
		Execution: map[string]any{
			"sourceSha":     "abcdef1234567",
			"workflowRunId": "run-123",
		},
		IdempotencyKey: "idem-src-1",
	})
	if err != nil {
		t.Fatalf("record generic receipt: %v", err)
	}

	adminCall := &api.CallContext{
		Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
		ActorId:   "admin-viewer",
		SessionId: proto.String("sess-admin"),
		RequestId: "req-list-1",
	}

	// Verify cursor pagination across all 3 receipts with limit=2.
	page1, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{Context: adminCall, QueryLimit: proto.Int32(2)})
	if err != nil {
		t.Fatalf("list page 1: %v", err)
	}
	if len(page1.GetItems()) != 2 || page1.GetNextCursor() == "" {
		t.Fatalf("page 1=%+v", page1)
	}
	page2, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{
		Context: adminCall, QueryCursor: page1.NextCursor, QueryLimit: proto.Int32(2),
	})
	if err != nil {
		t.Fatalf("list page 2: %v", err)
	}
	if len(page2.GetItems()) != 1 || page2.GetNextCursor() != "" {
		t.Fatalf("page 2=%+v", page2)
	}

	// Verify artifactDigest filtering.
	filtered, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{
		Context: adminCall, QueryArtifactDigest: proto.String(buildDigest),
	})
	if err != nil || len(filtered.GetItems()) != 1 || filtered.GetItems()[0].GetArtifactDigest() != buildDigest {
		t.Fatalf("filtered=%+v err=%v", filtered, err)
	}

	// Verify GetReceipt + publicjson encoding of gateway_wallet_adjustment + privacy stripping.
	gotAdj, err := bff.GetReceipt(t.Context(), &api.GetReceiptRpcRequest{Context: adminCall, ReceiptId: "receipt-admin-adj-1"})
	if err != nil {
		t.Fatalf("get gateway adjustment receipt: %v", err)
	}
	if gotAdj.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT || gotAdj.GetOwner() != api.OwnerEnum_OWNER_ENUM_GATEWAY {
		t.Fatalf("unexpected adjustment projection: %+v", gotAdj)
	}
	rawJSON, err := publicjson.Marshal(gotAdj)
	if err != nil {
		t.Fatalf("publicjson.Marshal failed on gateway_wallet_adjustment: %v", err)
	}
	var decoded map[string]any
	if json.Unmarshal(rawJSON, &decoded) != nil || decoded["kind"] != "gateway_wallet_adjustment" {
		t.Fatalf("unexpected public JSON: %s", rawJSON)
	}
	if strings.Contains(string(rawJSON), "secret-operator-actor") {
		t.Fatalf("public receipt leaked private actor identity: %s", rawJSON)
	}

	// Invalid cursor / limit / NotFound / PermissionDenied.
	if _, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{Context: adminCall, QueryCursor: proto.String("not-base64")}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("bad cursor code=%v", err)
	}
	if _, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{Context: adminCall, QueryLimit: proto.Int32(101)}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("limit > 100 code=%v", err)
	}
	if _, err := bff.GetReceipt(t.Context(), &api.GetReceiptRpcRequest{Context: adminCall, ReceiptId: "missing-id"}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing id code=%v", err)
	}
	owners.deny = true
	if _, err := bff.ListReceipts(t.Context(), &api.ListReceiptsRpcRequest{Context: adminCall}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("denied list code=%v", err)
	}
}
