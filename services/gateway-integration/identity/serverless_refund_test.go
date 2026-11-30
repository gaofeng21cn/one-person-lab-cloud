package identity

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

func TestServerlessRefundEntitlementXOR(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		request := &api.WalletRefundCommand{OriginalWalletOperationId: "charge", RefundPolicyVersionId: "policy", SubscriptionPeriodId: "period", AmountUsdMicros: 42}
		if mask&1 != 0 {
			request.ConfirmedDeletionReceiptId = "deletion"
		}
		if mask&2 != 0 {
			request.ConfirmedRenewalRejectionReference = "renewal"
		}
		if mask&4 != 0 {
			request.ConfirmedStopActionReference = proto.String(" stop ")
		}
		req, err := workspaceRefundRequest(request)
		switch mask {
		case 1, 2:
			if err != nil || req.kind != "refund" || req.entitlement != "policy" {
				t.Fatalf("mask %d: %v %v", mask, req, err)
			}
		case 4:
			if err != nil || req.kind != "stop_refund" || req.entitlement != "stop" || req.purpose != "serverless_stop_refund" || nativeAdjustmentMicros(WalletRecord{Kind: req.kind, AmountUSDMicros: req.amount}) != 42 {
				t.Fatalf("mask %d: %v %v", mask, req, err)
			}
			request.SubscriptionPeriodId = "other"
			other, err := workspaceRefundRequest(request)
			if err != nil || walletRequestFingerprint(other) == walletRequestFingerprint(req) {
				t.Fatal("stop refund fingerprint lost the period binding", err)
			}
			request.SubscriptionPeriodId = " "
			if _, err := workspaceRefundRequest(request); status.Code(err) != codes.InvalidArgument {
				t.Fatal(err)
			}
		default:
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("mask %d: %v", mask, err)
			}
		}
	}
}
