package eventconsumer

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/ledger/internal/ledger"
)

func TestAdminReceiptsRejectsMissingPeerSessionOrPlatformScope(t *testing.T) {
	srv := &Server{store: ledger.NewPostgresStore(nil)}
	bffCtx := ownerservice.WithPeerOwner(context.Background(), owneridentity.ConsoleBFF)
	nonBFFCtx := ownerservice.WithPeerOwner(context.Background(), owneridentity.Workspace.Service())

	platformCall := func(sessionID, grantID string) *api.CallContext {
		return &api.CallContext{
			Scope:                    &api.AuthorizationScope{Scope: &api.AuthorizationScope_Platform{Platform: &api.PlatformScope{}}},
			ActorId:                  "admin-1",
			SessionId:                proto.String(sessionID),
			AcceptedOperationGrantId: proto.String(grantID),
			RequestId:                "req-1",
		}
	}
	if _, err := srv.ListReceipts(context.Background(), &api.ListReceiptsRpcRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing peer: got %v, want Unauthenticated", err)
	}
	if _, err := srv.ListReceipts(nonBFFCtx, &api.ListReceiptsRpcRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("non-BFF peer: got %v, want Unauthenticated", err)
	}
	if _, err := srv.ListReceipts(bffCtx, &api.ListReceiptsRpcRequest{Context: platformCall("", "")}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing session: got %v, want Unauthenticated", err)
	}
	if _, err := srv.ListReceipts(bffCtx, &api.ListReceiptsRpcRequest{Context: platformCall("sess-1", "grant-1")}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("grant on admin read: got %v, want Unauthenticated", err)
	}
	if _, err := srv.ListReceipts(bffCtx, &api.ListReceiptsRpcRequest{
		Context: &api.CallContext{
			Scope:     &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "t-1"}}},
			ActorId:   "admin-1",
			SessionId: proto.String("sess-1"),
			RequestId: "req-1",
		},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("tenant scope: got %v, want PermissionDenied", err)
	}
	if _, err := srv.GetReceipt(bffCtx, &api.GetReceiptRpcRequest{Context: platformCall("sess-1", ""), ReceiptId: " "}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty receipt id: got %v, want InvalidArgument", err)
	}
}
