package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type adminReceiptLedgerProbe struct {
	api.LedgerProductServiceClient
	listReq  *api.ListReceiptsRpcRequest
	listResp *api.ReceiptPage
	listErr  error
	getReq   *api.GetReceiptRpcRequest
	getResp  *api.Receipt
	getErr   error
}

func (p *adminReceiptLedgerProbe) ListReceipts(_ context.Context, r *api.ListReceiptsRpcRequest, _ ...grpc.CallOption) (*api.ReceiptPage, error) {
	p.listReq = r
	return p.listResp, p.listErr
}

func (p *adminReceiptLedgerProbe) GetReceipt(_ context.Context, r *api.GetReceiptRpcRequest, _ ...grpc.CallOption) (*api.Receipt, error) {
	p.getReq = r
	return p.getResp, p.getErr
}

func (p *adminReceiptLedgerProbe) GetWorkspaceFinancialReceipt(_ context.Context, _ *api.GetWorkspaceFinancialReceiptRpcRequest, _ ...grpc.CallOption) (*api.WorkspaceFinancialReceipt, error) {
	return nil, status.Error(codes.Unimplemented, "unused")
}

func TestAdminReceiptsBFFRoutesEnforcePlatformScopeAndQueryBounds(t *testing.T) {
	now := timestamppb.New(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	digest := "sha256:" + strings.Repeat("f", 64)
	ledgerProbe := &adminReceiptLedgerProbe{
		listResp: &api.ReceiptPage{
			Items: []*api.Receipt{{
				Id:              "receipt-1",
				Kind:            api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT,
				Owner:           api.OwnerEnum_OWNER_ENUM_GATEWAY,
				ArtifactDigest:  proto.String(digest),
				Outcome:         api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
				EvidenceSummary: "Wallet adjustment confirmed",
				CreatedAt:       now,
			}},
			NextCursor: proto.String("next-cursor-1"),
		},
		getResp: &api.Receipt{
			Id:              "receipt-1",
			Kind:            api.ReceiptKindEnum_RECEIPT_KIND_ENUM_GATEWAY_WALLET_ADJUSTMENT,
			Owner:           api.OwnerEnum_OWNER_ENUM_GATEWAY,
			Outcome:         api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED,
			EvidenceSummary: "Wallet adjustment confirmed",
			CreatedAt:       now,
		},
	}
	identity := &fakeIdentity{
		session: &api.Session{ActorId: "admin-1", TenantId: proto.String("tenant-1"), CsrfToken: "csrf-admin"},
		decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS: activationPlatformDecision(
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTRECEIPTS,
				api.OwnerEnum_OWNER_ENUM_LEDGER,
				api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT, "", "auth-list-1",
			),
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT: activationPlatformDecision(
				api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETRECEIPT,
				api.OwnerEnum_OWNER_ENUM_LEDGER,
				api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_RECEIPT, "receipt-1", "auth-get-1",
			),
		},
	}
	handler := (&Server{identity: identity, ledger: ledgerProbe}).Handler()

	send := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	res := send("/api/v2/admin/receipts?cursor=c1&limit=10&artifactDigest=" + digest)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"kind":"gateway_wallet_adjustment"`) {
		t.Fatalf("list status=%d body=%s", res.Code, res.Body.String())
	}
	if ledgerProbe.listReq.GetContext().GetScope().GetPlatform() == nil || ledgerProbe.listReq.GetQueryCursor() != "c1" || ledgerProbe.listReq.GetQueryLimit() != 10 || ledgerProbe.listReq.GetQueryArtifactDigest() != digest {
		t.Fatalf("unexpected list request: %+v", ledgerProbe.listReq)
	}

	ledgerProbe.listReq = nil
	if bad := send("/api/v2/admin/receipts?limit=101"); bad.Code != http.StatusBadRequest || ledgerProbe.listReq != nil {
		t.Fatalf("invalid limit status=%d req=%v", bad.Code, ledgerProbe.listReq)
	}
	if bad := send("/api/v2/admin/receipts?tenantId=foreign"); bad.Code != http.StatusBadRequest || ledgerProbe.listReq != nil {
		t.Fatalf("unknown query status=%d req=%v", bad.Code, ledgerProbe.listReq)
	}

	got := send("/api/v2/admin/receipts/receipt-1")
	if got.Code != http.StatusOK || ledgerProbe.getReq.GetReceiptId() != "receipt-1" || !strings.Contains(got.Body.String(), `"id":"receipt-1"`) {
		t.Fatalf("get status=%d body=%s", got.Code, got.Body.String())
	}
	ledgerProbe.getReq = nil
	if bad := send("/api/v2/admin/receipts/receipt-1?foo=bar"); bad.Code != http.StatusBadRequest || ledgerProbe.getReq != nil {
		t.Fatalf("get query rejected status=%d", bad.Code)
	}
	ledgerProbe.getResp = &api.Receipt{Id: "wrong-id"}
	if mismatch := send("/api/v2/admin/receipts/receipt-1"); mismatch.Code != http.StatusServiceUnavailable {
		t.Fatalf("mismatched receipt id status=%d", mismatch.Code)
	}
	ledgerProbe.getErr = status.Error(codes.NotFound, "absent")
	if nf := send("/api/v2/admin/receipts/receipt-1"); nf.Code != http.StatusNotFound {
		t.Fatalf("missing receipt status=%d", nf.Code)
	}
}
