package eventconsumer

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/ledger/internal/ledger"
)

func serverlessReceiptRequest(kind api.ReceiptKindEnum) *api.AppendReceiptRequest {
	r := coordinationFixtureRequest()
	r.Receipt.Kind = kind
	r.QuoteAcceptance = nil
	c := r.GetOwnerCommitEvidence()
	c.AuthorizationResource = &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(c.ResourceId)}
	r.EvidenceDigest = c.AcceptedInputDigest
	switch kind {
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND:
		c.AcceptedAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_STOPWORKSPACE
		r.WalletOperation = &api.WalletOperation{Id: "stop-refund", WorkspaceId: proto.String(c.ResourceId), AmountUsdMicros: 8_000_000, Kind: api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_STOP_REFUND, Status: api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED}
	case api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED:
		c.AcceptedAction = api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ARCHIVEWORKSPACE
		r.OwnerEvidenceReference = "archive-action-id"
	}
	return r
}

func TestServerlessReceiptValidationAndPeers(t *testing.T) {
	for _, test := range []struct {
		kind             api.ReceiptKindEnum
		reader, rejected owneridentity.Service
	}{
		{api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND, owneridentity.Tenant.Service(), owneridentity.Fabric.Service()},
		{api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_ARCHIVE_CONFIRMED, owneridentity.Fabric.Service(), owneridentity.Tenant.Service()},
	} {
		t.Run(test.kind.String(), func(t *testing.T) {
			r := serverlessReceiptRequest(test.kind)
			if err := ledger.ValidateServerlessReceiptInput(r); err != nil {
				t.Fatal(err)
			}
			access := receiptKindAccessTable[test.kind]
			if access.peer != owneridentity.Workspace.Service() || !peerMayReadKind(owneridentity.Workspace.Service(), test.kind) ||
				!peerMayReadKind(test.reader, test.kind) || peerMayReadKind(test.rejected, test.kind) {
				t.Fatalf("incorrect peers: %+v", access)
			}
			r.OwnerCommitEvidence.AuthorizationResource.Id = proto.String("foreign")
			if err := ledger.ValidateServerlessReceiptInput(r); err == nil {
				t.Fatal("accepted a foreign Workspace owner commit")
			}
		})
	}
	for _, change := range []func(*api.WalletOperation){
		func(w *api.WalletOperation) { w.AmountUsdMicros = -1 },
		func(w *api.WalletOperation) { w.WorkspaceId = proto.String("foreign") },
		func(w *api.WalletOperation) { w.Kind = api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_REFUND },
		func(w *api.WalletOperation) {
			w.Status = api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_UNKNOWN
		},
	} {
		r := serverlessReceiptRequest(api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WORKSPACE_STOP_REFUND)
		change(r.WalletOperation)
		if err := ledger.ValidateServerlessReceiptInput(r); err == nil {
			t.Fatal("accepted invalid stop refund", r.WalletOperation)
		}
	}
}

func confirmedArchive(workspace string) *api.ResourceReadback {
	return &api.ResourceReadback{ResourceSetId: "resource-set", WorkspaceId: workspace, Outcome: api.Observation_OBSERVATION_CONFIRMED, PodAbsent: true,
		ArchiveObjectKey: proto.String("private/tenant/workspace/archive.tar.zst"), ArchiveSha256: proto.String(strings.Repeat("a", 64)), ArchiveSizeBytes: proto.Int64(42)}
}

func TestServerlessArchiveReadbackValidation(t *testing.T) {
	if err := ledger.ValidateArchiveReadback(confirmedArchive("ws"), "ws"); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*api.ResourceReadback){
		func(a *api.ResourceReadback) { a.PodAbsent = false },
		func(a *api.ResourceReadback) { a.Outcome = api.Observation_OBSERVATION_UNKNOWN },
		func(a *api.ResourceReadback) { a.WorkspaceId = "foreign" },
		func(a *api.ResourceReadback) { a.ResourceSetId = "" },
		func(a *api.ResourceReadback) { a.ArchiveObjectKey = nil },
		func(a *api.ResourceReadback) { a.ArchiveSha256 = proto.String("not-a-sha256") },
		func(a *api.ResourceReadback) { a.ArchiveSizeBytes = proto.Int64(0) },
	} {
		a := confirmedArchive("ws")
		change(a)
		if err := ledger.ValidateArchiveReadback(a, "ws"); err == nil {
			t.Fatal("accepted invalid archive", a)
		}
	}
}
