package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"opl-cloud/apps/console-bff/internal/clients"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/packages/contracts/go/publicjson"
)

type operatorClassificationInput struct {
	ConfirmationAccountID string  `json:"confirmationAccountId"`
	Segment               string  `json:"segment"`
	BillingGroup          *string `json:"billingGroup"`
	Notes                 *string `json:"notes"`
	Reason                string  `json:"reason"`
}

type operatorBatchClassificationInput struct {
	ActorIDs     []string `json:"actorIds"`
	Segment      string   `json:"segment"`
	BillingGroup *string  `json:"billingGroup"`
	Reason       string   `json:"reason"`
}

type operatorEnrollmentInput struct {
	operatorClassificationInput
	Name *string `json:"name"`
}

func validAccountSegment(segment string) bool {
	switch segment {
	case operatorCommercialSegment, "internal_staff", "other", "sandbox_test", "unclassified":
		return true
	default:
		return false
	}
}

func defaultOperatorReason(raw, fallback string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return fallback
}

func (s *Server) registerOperatorAccountClassificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v2/operator/accounts/{actorId}/classification", operatorAccountCommand(
		s, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETACCOUNTCLASSIFICATION, true,
		func(ctx context.Context, call *api.CallContext, actorID string, input operatorClassificationInput) (proto.Message, error) {
			return s.tenant.SetAccountClassification(ctx, &api.SetAccountClassificationRpcRequest{
				Context: call, TargetActorId: actorID, Body: &api.SetAccountClassificationRequest{
					ConfirmationAccountId: input.ConfirmationAccountID, Segment: input.Segment,
					BillingGroup: input.BillingGroup, Notes: input.Notes, Reason: defaultOperatorReason(input.Reason, "operator_console"),
				},
			})
		}))
	mux.HandleFunc("POST /api/v2/operator/accounts/classifications/batch", operatorAccountCommand(
		s, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BATCHSETACCOUNTCLASSIFICATIONS, false,
		func(ctx context.Context, call *api.CallContext, _ string, input operatorBatchClassificationInput) (proto.Message, error) {
			return s.tenant.BatchSetAccountClassifications(ctx, &api.BatchSetAccountClassificationsRpcRequest{
				Context: call, Body: &api.BatchSetAccountClassificationsRequest{
					ActorIds: input.ActorIDs, Segment: input.Segment, BillingGroup: input.BillingGroup, Reason: defaultOperatorReason(input.Reason, "operator_batch_console"),
				},
			})
		}))
	mux.HandleFunc("POST /api/v2/operator/accounts/{actorId}/enroll", operatorAccountCommand(
		s, api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ENROLLGATEWAYACCOUNT, true,
		func(ctx context.Context, call *api.CallContext, actorID string, input operatorEnrollmentInput) (proto.Message, error) {
			return s.tenant.EnrollGatewayAccount(ctx, &api.EnrollGatewayAccountRpcRequest{
				Context: call, TargetActorId: actorID, Body: &api.EnrollGatewayAccountRequest{
					ConfirmationAccountId: input.ConfirmationAccountID, Segment: input.Segment, Name: input.Name,
					BillingGroup: input.BillingGroup, Notes: input.Notes, Reason: defaultOperatorReason(input.Reason, "operator_enroll_cloud"),
				},
			})
		}))
}

func operatorAccountCommand[T any](s *Server, action api.AuthorizationActionEnum, hasTarget bool,
	execute func(context.Context, *api.CallContext, string, T) (proto.Message, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		publisherRequestID(r)
		w.Header().Set("Cache-Control", "private, no-store")
		caller, err := RequireSession(r.Context(), s.identity, r)
		if err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		caller.Session = proto.Clone(caller.Session).(*api.Session)
		caller.Session.TenantId = nil
		ctx := WithCaller(r.Context(), caller, r.Header.Get(requestIDHeader))
		call := clients.CallContext(ctx)
		if !requirePublisherWriteGuards(w, r, caller, call) {
			return
		}
		resource := &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM}
		actorID := r.PathValue("actorId")
		if hasTarget {
			parsed, err := strconv.ParseInt(actorID, 10, 64)
			if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != actorID {
				writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "a valid target actor id is required")
				return
			}
			resource.Id = proto.String(actorID)
		}

		var input *T
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, operatorMutationMaxBodyBytes))
		decoder.DisallowUnknownFields()
		if r.URL.RawQuery != "" || decoder.Decode(&input) != nil || input == nil || decoder.Decode(new(any)) != io.EOF {
			writePublisherError(w, r, http.StatusBadRequest, "invalid_request", "invalid request body or query")
			return
		}
		if s.tenant == nil {
			writePublisherError(w, r, http.StatusServiceUnavailable, "owner_unconfigured", "tenant owner is not configured")
			return
		}
		if err := RequireAuthorizedAction(ctx, s.identity, caller, owneridentity.Tenant, action, resource, call.GetRequestId()); err != nil {
			writePublisherIdentityError(w, r, err)
			return
		}
		code, declared := successStatus[action]
		if !declared {
			writePublisherError(w, r, http.StatusInternalServerError, "undeclared_success_status", "this route has no declared success status")
			return
		}
		response, err := execute(ctx, call, actorID, *input)
		if err != nil {
			writeOwnerCallFailure(w, r, err)
			return
		}
		raw, err := publicjson.Marshal(response)
		if err != nil {
			writePublisherError(w, r, http.StatusBadGateway, "invalid_owner_response", "publisher owner returned an invalid response")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(raw)
	}
}
