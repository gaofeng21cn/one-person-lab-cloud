package eventconsumer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/services/ledger/internal/ledger"
)

// purgeCredentialRequest is the request the Workspace purge path builds at
// services/workspace/internal/launch/purge.go: the confirmed release of the
// retained volume, bound to the Workspace owner commit that accepted the
// release. It is transcribed field for field from purgeEvidence(op) and
// purgeContinuation(op,...) rather than invented here, so this test proves the
// real closure shape reaches the Ledger writer: a PROVIDER_ACTION receipt that
// names the released volume and the confirmed release outcome, carrying no
// QuoteAcceptance and no WalletOperation.
func purgeCredentialRequest(workspaceID, operationID string) *api.AppendReceiptRequest {
	scope := &api.AuthorizationScope{Scope: &api.AuthorizationScope_Tenant{Tenant: &api.TenantScope{TenantId: "tenant-local"}}}
	digest := "sha256:" + strings.Repeat("d", 64)
	commit := &api.OwnerCommitEvidence{Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: operationID, ResourceId: workspaceID,
		AcceptedInputDigest: digest, CommittedVersion: 1, AcceptedAt: timestamppb.Now(), AuthorizationContextId: "accepted-purge-authorization",
		ActorId: "actor-local", Scope: scope, AcceptedAction: api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_RELEASEACCEPTEDRESOURCES,
		AuthorizationResource: &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)},
		ContinuationResources: []*api.AuthorizationResource{{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_WORKSPACE, Id: proto.String(workspaceID)}}}
	summary, _ := json.Marshal(ledger.PurgeCredentialSummary{WorkspaceID: workspaceID, ResourceSetID: "resource-set-local",
		ReleasedVolumeID: "volume-local", ReleaseOutcome: "confirmed", ReleaseOperationID: "fabric-release-local",
		RetentionDeadline: "2026-12-27T00:00:00Z"})
	return &api.AppendReceiptRequest{
		Context:                &api.CallContext{RequestId: "req-purge-original:purge_credential", IdempotencyKey: operationID + ":purge_credential", ActorId: "actor-local", Scope: scope, AcceptedOperationGrantId: proto.String("grant-local")},
		Receipt:                &api.Receipt{Kind: api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION, Owner: api.OwnerEnum_OWNER_ENUM_WORKSPACE, OperationId: proto.String(operationID), Outcome: api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED, EvidenceSummary: string(summary)},
		EvidenceDigest:         digest,
		OwnerEvidenceReference: operationID,
		OwnerCommitEvidence:    commit,
	}
}

// TestPurgeCredentialReceiptPostgresWirePersistence is the behaviour the purge
// closure depends on. Against a real Ledger process over real gRPC and isolated
// PostgreSQL it proves the confirmed release of a retained volume is admitted
// into its own writer, persisted under its own receipt type, and resolvable
// again by the original owner reference so the Workspace may be recorded as
// purged against evidence that really exists.
func TestPurgeCredentialReceiptPostgresWirePersistence(t *testing.T) {
	db, _, owners, client, _ := coordinatedService(t)
	ctx := context.Background()
	request := purgeCredentialRequest("workspace-local", "op_purge_original")
	owners.commit = proto.Clone(request.OwnerCommitEvidence).(*api.OwnerCommitEvidence)

	appended, err := client.AppendReceipt(ctx, request)
	if err != nil {
		t.Fatalf("append confirmed purge credential: %v", err)
	}
	if appended.GetId() == "" || appended.GetCreatedAt() == nil || appended.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_PROVIDER_ACTION ||
		appended.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED || appended.GetOperationId() != "op_purge_original" {
		t.Fatalf("receipt=%v", appended)
	}
	// A lost response replays the identical credential rather than recording the
	// same confirmed release twice.
	replay := proto.Clone(request).(*api.AppendReceiptRequest)
	replay.Context.RequestId = "req-purge-original:purge_credential_retry"
	replay.Context.IdempotencyKey = request.Context.IdempotencyKey + ":retry"
	second, err := client.AppendReceipt(ctx, replay)
	if err != nil || !proto.Equal(appended, second) {
		t.Fatalf("replay differs: %v %v", second, err)
	}
	read := &api.GetReceiptByReferenceRequest{Context: replay.Context, Owner: "workspace", OwnerEvidenceReference: request.OwnerEvidenceReference}
	public, err := client.ReadReceiptByReference(ctx, read)
	if err != nil || !proto.Equal(public, appended) {
		t.Fatalf("public read-by-reference=%v %v, want the stored purge credential", public, err)
	}
	// The stored evidence names the released volume and the confirmed release
	// outcome, and it carries no funding reference at all.
	evidence, err := ledger.NewPostgresStore(db).ReadPurgeCredentialReceipt(ctx, request.OwnerEvidenceReference)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(evidence.Evidence.Receipt, appended) || !proto.Equal(evidence.Evidence.OwnerCommitEvidence, request.OwnerCommitEvidence) ||
		evidence.Evidence.ReleasedVolumeID != "volume-local" || evidence.Evidence.ReleaseOutcome != "confirmed" ||
		evidence.Evidence.WorkspaceID != "workspace-local" {
		t.Fatalf("stored purge evidence differs: %+v", evidence.Evidence)
	}
	if evidence.WorkspaceID != "workspace-local" || evidence.TenantID != "tenant-local" || evidence.ActorID != "actor-local" {
		t.Fatalf("stored identity workspace=%q tenant=%q actor=%q", evidence.WorkspaceID, evidence.TenantID, evidence.ActorID)
	}
	var workspaceID, payload, receiptType string
	if err = db.QueryRowContext(ctx, `SELECT workspace_id,payload_json,receipt_type FROM evidence_receipts WHERE receipt_type=$1`, ledger.PurgeCredentialReceiptType).Scan(&workspaceID, &payload, &receiptType); err != nil {
		t.Fatal(err)
	}
	if receiptType != ledger.PurgeCredentialReceiptType || workspaceID != "workspace-local" {
		t.Fatalf("stored row type=%q workspace=%q", receiptType, workspaceID)
	}
	for _, forbidden := range []string{"quoteAcceptance", "walletOperation", "amountUsdMicros", "billingMode"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("the purge credential carries a funding reference %q: %s", forbidden, payload)
		}
	}
	// The purge credential is its own receipt type: it never stands in for the
	// deletion receipt of the same owner.
	var deletionRows int
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM evidence_receipts WHERE receipt_type=$1`, ledger.ProviderActionReceiptType).Scan(&deletionRows); err != nil {
		t.Fatal(err)
	}
	if deletionRows != 0 {
		t.Fatalf("the purge credential was stored as a deletion receipt")
	}
	// A credential that claims a release the provider did not confirm is refused.
	unconfirmed := purgeCredentialRequest("workspace-local", "op_purge_unconfirmed")
	unconfirmed.OwnerCommitEvidence.OperationId = "op_purge_unconfirmed"
	unconfirmed.Receipt.OperationId = proto.String("op_purge_unconfirmed")
	unconfirmed.OwnerEvidenceReference = "op_purge_unconfirmed"
	unconfirmed.Receipt.EvidenceSummary = strings.Replace(unconfirmed.Receipt.GetEvidenceSummary(), `"releaseOutcome":"confirmed"`, `"releaseOutcome":"pending"`, 1)
	owners.commit = proto.Clone(unconfirmed.OwnerCommitEvidence).(*api.OwnerCommitEvidence)
	if _, err = client.AppendReceipt(ctx, unconfirmed); err == nil {
		t.Fatal("an unconfirmed release was recorded as a purge credential")
	}
	// A credential that names no released volume is refused as well.
	unnamed := purgeCredentialRequest("workspace-local", "op_purge_unnamed")
	unnamed.OwnerCommitEvidence.OperationId = "op_purge_unnamed"
	unnamed.Receipt.OperationId = proto.String("op_purge_unnamed")
	unnamed.OwnerEvidenceReference = "op_purge_unnamed"
	unnamed.Receipt.EvidenceSummary = strings.Replace(unnamed.Receipt.GetEvidenceSummary(), `"releasedVolumeId":"volume-local"`, `"releasedVolumeId":""`, 1)
	owners.commit = proto.Clone(unnamed.OwnerCommitEvidence).(*api.OwnerCommitEvidence)
	if _, err = client.AppendReceipt(ctx, unnamed); err == nil {
		t.Fatal("a credential that names no released volume was recorded")
	}
	// The generic reader never serves the typed coordination evidence, so the
	// credential is only readable through the authenticated owner boundary.
	if _, err = ledger.NewPostgresStore(db).Receipt(ctx, appended.GetId()); err == nil {
		t.Fatal("the generic receipt reader served the typed purge credential")
	}
}
