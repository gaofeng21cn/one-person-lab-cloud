package eventconsumer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerservice"
	ledgerhttp "opl-cloud/services/ledger/internal/http"
	"opl-cloud/services/ledger/internal/ledger"
)

type archiveOwnerStub struct {
	api.UnimplementedFabricCoordinationServer
	workspaceID string
	actionID    string
	readback    *api.ResourceReadback
}

func (s *archiveOwnerStub) ReadResources(_ context.Context, r *api.ResourceReadbackRequest) (*api.ResourceReadback, error) {
	if r.GetWorkspaceId() != s.workspaceID || (r.GetResourceActionId() != s.actionID && r.GetResourceActionId() != "pending-action") || r.GetContext().GetAuthorizationContextId() != "" {
		return nil, status.Error(codes.NotFound, "archive identity differs")
	}
	actual := proto.Clone(s.readback).(*api.ResourceReadback)
	if r.GetResourceActionId() == "pending-action" {
		actual.PodAbsent = false
	}
	return actual, nil
}

func TestServerlessReceiptsPostgres(t *testing.T) {
	ctx := t.Context()
	db := coordinationDB(t)
	for _, test := range []struct {
		kind             api.ReceiptKindEnum
		receiptType      string
		reader, rejected owneridentity.Owner
	}{
		{api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND, ledger.StopRefundReceiptType, owneridentity.Tenant, owneridentity.Fabric},
		{api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED, ledger.ArchiveConfirmedReceiptType, owneridentity.Fabric, owneridentity.Tenant},
	} {
		t.Run(test.receiptType, func(t *testing.T) {
			s, err := New(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Install(ctx); err != nil {
				t.Fatal(err)
			}
			r := serverlessReceiptRequest(test.kind)
			c := r.GetOwnerCommitEvidence()
			owners := &coordinationOwners{quote: coordinationFixtureRequest().QuoteAcceptance, commit: proto.Clone(c).(*api.OwnerCommitEvidence), wallet: r.WalletOperation}
			archive := &archiveOwnerStub{workspaceID: c.ResourceId, actionID: r.OwnerEvidenceReference, readback: confirmedArchive(c.ResourceId)}
			wire := grpc.NewServer()
			api.RegisterCloudIdentityAuthorizationServer(wire, owners)
			api.RegisterOwnerCommitReadbackServer(wire, owners)
			api.RegisterGatewayCoordinationServer(wire, owners)
			api.RegisterFabricCoordinationServer(wire, archive)
			ownerAddr := startCoordinationWire(t, wire)
			config := ownerservice.Config{Owner: owneridentity.Ledger, TLS: owneridentity.TLSConfig{AllowInsecureLocal: true},
				Peers:             map[owneridentity.Service]string{owneridentity.Workspace.Service(): coordinationToken, owneridentity.Tenant.Service(): coordinationToken, owneridentity.Fabric.Service(): coordinationToken},
				CloudIdentityAddr: ownerAddr, CloudIdentityToken: coordinationToken}
			closePeers, err := s.ConfigureCoordination(config, func(name string) string {
				if strings.HasSuffix(name, "_ADDR") {
					return ownerAddr
				}
				if strings.HasSuffix(name, "_TOKEN") {
					return coordinationToken
				}
				return ""
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(closePeers)
			server, err := s.NewGRPC(config)
			if err != nil {
				t.Fatal(err)
			}
			addr := startCoordinationWire(t, server)
			ws := coordinationClient(t, addr, owneridentity.Workspace)
			reader := coordinationClient(t, addr, test.reader)
			rejected := coordinationClient(t, addr, test.rejected)
			if _, err := reader.AppendReceipt(ctx, r); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("foreign append: %v", err)
			}
			stale := proto.Clone(r).(*api.AppendReceiptRequest)
			stale.OwnerCommitEvidence.CommittedVersion++
			if _, err := ws.AppendReceipt(ctx, stale); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("unverified commit: %v", err)
			}
			if r.WalletOperation != nil {
				absent := proto.Clone(r).(*api.AppendReceiptRequest)
				absent.WalletOperation.Id = "missing-wallet-operation"
				if _, err := ws.AppendReceipt(ctx, absent); status.Code(err) != codes.NotFound {
					t.Fatalf("missing Gateway readback: %v", err)
				}
				different := proto.Clone(r).(*api.AppendReceiptRequest)
				different.WalletOperation.AmountUsdMicros++
				if _, err := ws.AppendReceipt(ctx, different); status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("different Gateway amount: %v", err)
				}
			} else {
				absent := proto.Clone(r).(*api.AppendReceiptRequest)
				absent.OwnerEvidenceReference = "missing-archive-action"
				if _, err := ws.AppendReceipt(ctx, absent); status.Code(err) != codes.NotFound {
					t.Fatalf("missing Fabric readback: %v", err)
				}
				pending := proto.Clone(r).(*api.AppendReceiptRequest)
				pending.OwnerEvidenceReference = "pending-action"
				if _, err := ws.AppendReceipt(ctx, pending); status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("pending archive: %v", err)
				}
			}
			if _, err := s.store.ReadServerlessReceipt(ctx, test.receiptType, r.OwnerEvidenceReference); !errors.Is(err, ledger.ErrReceiptNotFound) {
				t.Fatalf("invalid receipt persisted: %v", err)
			}
			receipt, err := ws.AppendReceipt(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			replay, err := ws.AppendReceipt(ctx, r)
			if err != nil || !proto.Equal(replay, receipt) {
				t.Fatalf("replay=%v err=%v", replay, err)
			}
			read := &api.GetReceiptByReferenceRequest{Context: r.Context, Owner: "workspace", OwnerEvidenceReference: r.OwnerEvidenceReference}
			for _, client := range []api.LedgerCoordinationClient{ws, reader} {
				got, err := client.ReadReceiptByReference(ctx, read)
				if err != nil || !proto.Equal(receipt, got) {
					t.Fatalf("typed read=%v err=%v", got, err)
				}
			}
			if _, err := rejected.ReadReceiptByReference(ctx, read); status.Code(err) != codes.NotFound {
				t.Fatalf("foreign read=%v", err)
			}
			handler := ledgerhttp.NewServerWithAuth(s.store, coordinationToken, httpBoundaryCapabilityKey)
			generic := httpBoundaryRead(t, handler, httpBoundaryReceiptTarget(receipt.Id), "receipt", receipt.Id, "read_receipt")
			if _, err := s.store.Receipt(ctx, receipt.Id); !errors.Is(err, ledger.ErrReceiptNotFound) {
				t.Fatalf("generic store read: %v", err)
			}
			if generic.Code != http.StatusForbidden {
				t.Fatalf("generic HTTP read status=%d body=%s", generic.Code, generic.Body)
			}
			genericList := httpBoundaryRead(t, handler, "/ledger/receipts?accountId="+httpBoundaryAccount, "receipt_collection", httpBoundaryAccount, "list_receipts")
			if genericList.Code != http.StatusOK || strings.Contains(genericList.Body.String(), receipt.Id) {
				t.Fatalf("generic list status=%d body=%s", genericList.Code, genericList.Body)
			}
			input, err := json.Marshal(ledger.ReceiptInput{Type: test.receiptType, Status: "completed", Surface: "cloud", WorkspaceID: c.ResourceId})
			if err != nil {
				t.Fatal(err)
			}
			write := httptest.NewRequest(http.MethodPost, "/ledger/receipts", bytes.NewReader(input))
			write.Header.Set("Authorization", "Bearer "+coordinationToken)
			write.Header.Set("Idempotency-Key", "generic")
			result := httptest.NewRecorder()
			ledgerhttp.NewServer(s.store, coordinationToken).ServeHTTP(result, write)
			if result.Code != http.StatusBadRequest {
				t.Fatalf("generic HTTP write status=%d body=%s", result.Code, result.Body)
			}
			admin, err := s.store.GetPublicReceipt(ctx, receipt.Id)
			if err != nil || admin.GetKind() != test.kind || admin.GetId() != receipt.Id || admin.GetOperationId() != c.OperationId || strings.Contains(admin.String(), "archive.tar.zst") {
				t.Fatalf("admin projection=%v err=%v", admin, err)
			}
		})
	}
}
