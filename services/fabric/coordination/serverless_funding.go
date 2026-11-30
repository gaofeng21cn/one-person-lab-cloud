package coordination

import (
	"context"
	"encoding/json"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
)

// Only the Ledger's typed charge evidence proves a debit for this Workspace.
// A generic wallet receipt can also represent a refund.
func (s *Service) serverlessChargeEvidence(ctx context.Context, call *api.CallContext, workspace, obligation, receiptID string, expected *api.QuoteAcceptance, days int32) (json.RawMessage, bool) {
	if s.Ledger == nil || workspace == "" || obligation == "" || receiptID == "" || days <= 0 {
		return nil, false
	}
	read := proto.Clone(call).(*api.CallContext)
	read.AuthorizationContextId = ""
	evidence, err := s.Ledger.ReadWalletActionReceipt(ctx, &api.GetReceiptByReferenceRequest{Context: read, Owner: "workspace", OwnerEvidenceReference: obligation})
	if err != nil {
		return nil, false
	}
	receipt, wallet, acceptance, commit := evidence.GetReceipt(), evidence.GetWalletOperation(), evidence.GetQuoteAcceptance(), evidence.GetOwnerCommitEvidence()
	if receipt.GetId() != receiptID || receipt.GetKind() != api.ReceiptKindEnum_RECEIPT_KIND_ENUM_WALLET_ACTION ||
		receipt.GetOwner() != api.OwnerEnum_OWNER_ENUM_WORKSPACE || receipt.GetOperationId() != obligation ||
		receipt.GetOutcome() != api.ReceiptOutcomeEnum_RECEIPT_OUTCOME_ENUM_CONFIRMED ||
		wallet.GetKind() != api.WalletOperationKindEnum_WALLET_OPERATION_KIND_ENUM_CHARGE ||
		wallet.GetStatus() != api.WalletOperationStatusEnum_WALLET_OPERATION_STATUS_ENUM_CONFIRMED ||
		wallet.GetPurpose() != api.WalletOperationPurposeEnum_WALLET_OPERATION_PURPOSE_ENUM_SERVERLESS_CEILING ||
		wallet.GetWorkspaceId() != workspace || wallet.GetAmountUsdMicros() <= 0 ||
		acceptance.GetWorkspaceId() != workspace || acceptance.GetObligationId() != obligation ||
		acceptance.GetQuote().GetPeriodDays() != days || wallet.GetAmountUsdMicros() != acceptance.GetQuote().GetTotalUsdMicros() ||
		!validPlanBilling(acceptance.GetResourcePlan()) || acceptance.GetResourcePlan().GetBillingMode() != billingServerlessCeiling ||
		commit.GetOperationId() != obligation || commit.GetResourceId() != workspace || !proto.Equal(commit.GetScope(), call.GetScope()) ||
		(expected != nil && !proto.Equal(expected, acceptance)) {
		return nil, false
	}
	encoded, err := protojson.Marshal(evidence)
	return encoded, err == nil
}
