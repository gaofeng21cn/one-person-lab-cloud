package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "opl-cloud/packages/contracts/go/api"
)

type pushDeviceOwnerProbe struct {
	api.TenantProductServiceClient
}

func (p *pushDeviceOwnerProbe) UpsertClientPushDevice(_ context.Context, r *api.UpsertClientPushDeviceRpcRequest, _ ...grpc.CallOption) (*api.ClientPushDevice, error) {
	return &api.ClientPushDevice{
		DeviceId:  r.GetBody().GetDeviceId(),
		Name:      r.GetBody().GetName(),
		ApnsToken: r.GetBody().GetApnsToken(),
		PublicKey: r.GetBody().GetPublicKey(),
		Sandbox:   r.GetBody().GetSandbox(),
		UpdatedAt: timestamppb.Now(),
	}, nil
}

func TestClientUpsertPushDeviceDoesNotRecordBearerPrefixAsActor(t *testing.T) {
	owner := &pushDeviceOwnerProbe{}
	s := NewServer(&tenantRouteReader{fakeReader: &fakeReader{}, tenant: owner}, allowedIdentity())
	mux := http.NewServeMux()
	s.registerClientPushDeviceRoutes(mux)

	body := `{"device_id":"ios-1","name":"Phone","apns_token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","public_key":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","sandbox":true}`
	req := httptest.NewRequest(http.MethodPut, "/api/v2/client/push-devices", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-bearer-token-value")
	ctx, slot := withActorSlot(req.Context())
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /api/v2/client/push-devices status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := slot.get(); got != "" {
		t.Fatalf("expected no bearer prefix recorded as actor, got %q", got)
	}
}
