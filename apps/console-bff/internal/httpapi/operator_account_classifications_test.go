package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
)

type operatorGovernanceTenantProbe struct {
	api.TenantProductServiceClient
	set    *api.SetAccountClassificationRpcRequest
	batch  *api.BatchSetAccountClassificationsRpcRequest
	enroll *api.EnrollGatewayAccountRpcRequest
}

func (p *operatorGovernanceTenantProbe) SetAccountClassification(_ context.Context, req *api.SetAccountClassificationRpcRequest, _ ...grpc.CallOption) (*api.AccountClassificationCommand, error) {
	p.set = req
	return &api.AccountClassificationCommand{
		OperationId: "classification-1", AccountId: req.GetTargetActorId(), Status: "succeeded", Segment: req.GetBody().GetSegment(),
	}, nil
}

func (p *operatorGovernanceTenantProbe) BatchSetAccountClassifications(_ context.Context, req *api.BatchSetAccountClassificationsRpcRequest, _ ...grpc.CallOption) (*api.BatchAccountClassificationCommand, error) {
	p.batch = req
	return &api.BatchAccountClassificationCommand{
		OperationId: "classification-batch-1", Status: "succeeded", Segment: req.GetBody().GetSegment(), UpdatedCount: int32(len(req.GetBody().GetActorIds())),
	}, nil
}

func (p *operatorGovernanceTenantProbe) EnrollGatewayAccount(_ context.Context, req *api.EnrollGatewayAccountRpcRequest, _ ...grpc.CallOption) (*api.EnrollGatewayAccountCommand, error) {
	p.enroll = req
	return &api.EnrollGatewayAccountCommand{
		OperationId: "enroll-1", AccountId: "acct-1", ActorId: req.GetTargetActorId(), TenantId: "tenant-1",
		Status: "succeeded", Segment: req.GetBody().GetSegment(), CloudAdoption: "cloud_activated", WalletBindingActive: true,
	}, nil
}

func TestOperatorAccountGovernanceRoutesAuthorizeAndPublishCommands(t *testing.T) {
	for _, route := range []struct {
		method, path, actor, input, resultField string
		action                                  api.AuthorizationActionEnum
		call                                    func(*operatorGovernanceTenantProbe) *api.CallContext
	}{
		{http.MethodPut, "/api/v2/operator/accounts/45/classification", "45",
			`{"confirmationAccountId":"45","segment":"sandbox_test","notes":"qa","reason":"isolate credits"}`, "linkRelayEnabled",
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_SETACCOUNTCLASSIFICATION,
			func(p *operatorGovernanceTenantProbe) *api.CallContext { return p.set.GetContext() }},
		{http.MethodPost, "/api/v2/operator/accounts/classifications/batch", "",
			`{"actorIds":["45","46"],"segment":"internal_staff","reason":"staff accounts"}`, "updatedCount",
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_BATCHSETACCOUNTCLASSIFICATIONS,
			func(p *operatorGovernanceTenantProbe) *api.CallContext { return p.batch.GetContext() }},
		{http.MethodPost, "/api/v2/operator/accounts/45/enroll", "45",
			`{"confirmationAccountId":"45","segment":"external_commercial","name":"Customer","reason":"onboarding"}`, "walletBindingActive",
			api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ENROLLGATEWAYACCOUNT,
			func(p *operatorGovernanceTenantProbe) *api.CallContext { return p.enroll.GetContext() }},
	} {
		t.Run(route.action.String(), func(t *testing.T) {
			tenant := &operatorGovernanceTenantProbe{}
			identity := &fakeIdentity{
				session: &api.Session{ActorId: "admin-1", CsrfToken: "csrf-admin", TenantId: proto.String("tenant-1")},
				decisions: map[api.AuthorizationActionEnum]*api.AuthorizationDecision{
					route.action: activationPlatformDecision(route.action, api.OwnerEnum_OWNER_ENUM_TENANT,
						api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, route.actor, "governance-auth"),
				},
			}
			handler := (&Server{identity: identity, tenant: tenant}).Handler()
			request := func(body string) *http.Request {
				r := httptest.NewRequest(route.method, route.path, strings.NewReader(body))
				r.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-admin"})
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-CSRF-Token", "csrf-admin")
				r.Header.Set("Idempotency-Key", "governance-key")
				return r
			}
			rec := httptest.NewRecorder()
			malformed := request(strings.TrimSuffix(route.input, "}") + `,"unexpected":true}`)
			handler.ServeHTTP(rec, malformed)
			if rec.Code != http.StatusBadRequest || route.call(tenant) != nil {
				t.Fatalf("unknown field reached owner: status=%d body=%s", rec.Code, rec.Body.String())
			}
			rec = httptest.NewRecorder()
			unguarded := request(route.input)
			unguarded.Header.Del("X-CSRF-Token")
			handler.ServeHTTP(rec, unguarded)
			if rec.Code != http.StatusForbidden || route.call(tenant) != nil {
				t.Fatalf("unguarded command reached owner: status=%d body=%s", rec.Code, rec.Body.String())
			}
			rec = httptest.NewRecorder()
			handler.ServeHTTP(rec, request(route.input))
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			payload := activationCommandOf(t, rec)
			if payload["status"] != "succeeded" || payload[route.resultField] == nil {
				t.Fatalf("missing declared receipt field: %v", payload)
			}
			call := route.call(tenant)
			if call.GetScope().GetPlatform() == nil || call.GetActorId() != "admin-1" ||
				call.GetAuthorizationContextId() != "governance-auth" || call.GetIdempotencyKey() != "governance-key" {
				t.Fatalf("incorrect owner authorization context: %v", call)
			}
		})
	}
}
