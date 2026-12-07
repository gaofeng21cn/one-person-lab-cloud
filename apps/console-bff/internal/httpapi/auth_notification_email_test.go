package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
)

type fakeNotificationEmailIdentity struct {
	fakeLoginIdentity
	state       *api.NotificationEmailState
	err         error
	lastStarted string
	lastCode    string
	deleted     bool
}

func (f *fakeNotificationEmailIdentity) GetNotificationEmail(context.Context) (*api.NotificationEmailState, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.state == nil {
		return &api.NotificationEmailState{MailerConfigured: true}, nil
	}
	return f.state, nil
}

func (f *fakeNotificationEmailIdentity) StartNotificationEmailVerification(_ context.Context, req *api.StartNotificationEmailVerificationRequest) (*api.NotificationEmailState, error) {
	f.lastStarted = req.GetEmail()
	if f.err != nil {
		return nil, f.err
	}
	f.state = &api.NotificationEmailState{
		Email:            "",
		Verified:         false,
		PendingEmail:     req.GetEmail(),
		PendingExpiresAt: timestamppb.New(time.Now().Add(10 * time.Minute)),
		MailerConfigured: true,
	}
	return f.state, nil
}

func (f *fakeNotificationEmailIdentity) ConfirmNotificationEmailVerification(_ context.Context, req *api.ConfirmNotificationEmailVerificationRequest) (*api.NotificationEmailState, error) {
	f.lastCode = req.GetCode()
	if f.err != nil {
		return nil, f.err
	}
	email := "alerts@example.test"
	if f.state != nil && f.state.GetPendingEmail() != "" {
		email = f.state.GetPendingEmail()
	}
	f.state = &api.NotificationEmailState{
		Email:            email,
		Verified:         true,
		VerifiedAt:       timestamppb.New(time.Now().UTC()),
		PendingEmail:     "",
		MailerConfigured: true,
	}
	return f.state, nil
}

func (f *fakeNotificationEmailIdentity) DeleteNotificationEmail(context.Context) error {
	f.deleted = true
	if f.err != nil {
		return f.err
	}
	f.state = &api.NotificationEmailState{MailerConfigured: true}
	return nil
}

func TestNotificationEmailAuthRoutesAndSecurity(t *testing.T) {
	id := &fakeNotificationEmailIdentity{
		fakeLoginIdentity: fakeLoginIdentity{session: persistentSession()},
	}
	handler := NewServer(nil, id).Handler()

	// Unauthenticated GET is rejected.
	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/v2/auth/notification-email", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET status = %d, want 401", unauth.Code)
	}

	// Authenticated GET returns required schema fields even when false/empty.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v2/auth/notification-email", nil)
	getReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	getRes := httptest.NewRecorder()
	handler.ServeHTTP(getRes, getReq)
	if getRes.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body = %s", getRes.Code, getRes.Body.String())
	}
	var gotState map[string]any
	if err := json.Unmarshal(getRes.Body.Bytes(), &gotState); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if gotState["verified"] != false || gotState["mailerConfigured"] != true {
		t.Fatalf("unexpected state payload: %+v", gotState)
	}

	// Missing CSRF header is rejected on start.
	noCSRF := httptest.NewRequest(http.MethodPost, "/api/v2/auth/notification-email/start", strings.NewReader(`{"email":"alerts@example.test"}`))
	noCSRF.Header.Set("Content-Type", "application/json")
	noCSRF.Header.Set("Origin", "http://"+noCSRF.Host)
	noCSRF.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	noCSRFRes := httptest.NewRecorder()
	handler.ServeHTTP(noCSRFRes, noCSRF)
	if noCSRFRes.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", noCSRFRes.Code)
	}

	// Start verification succeeds with session + CSRF + same-origin.
	startReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/notification-email/start", strings.NewReader(`{"email":"alerts@example.test"}`))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Origin", "http://"+startReq.Host)
	startReq.Header.Set("X-CSRF-Token", "csrf-101")
	startReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	startRes := httptest.NewRecorder()
	handler.ServeHTTP(startRes, startReq)
	if startRes.Code != http.StatusOK || id.lastStarted != "alerts@example.test" {
		t.Fatalf("start status = %d, body = %s", startRes.Code, startRes.Body.String())
	}

	// Confirm OTP succeeds and marks verified=true.
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/notification-email/verify", strings.NewReader(`{"code":"123456"}`))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.Header.Set("Origin", "http://"+verifyReq.Host)
	verifyReq.Header.Set("X-CSRF-Token", "csrf-101")
	verifyReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	verifyRes := httptest.NewRecorder()
	handler.ServeHTTP(verifyRes, verifyReq)
	if verifyRes.Code != http.StatusOK || id.lastCode != "123456" {
		t.Fatalf("verify status = %d, body = %s", verifyRes.Code, verifyRes.Body.String())
	}
	var verifiedState map[string]any
	if err := json.Unmarshal(verifyRes.Body.Bytes(), &verifiedState); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if verifiedState["email"] != "alerts@example.test" || verifiedState["verified"] != true {
		t.Fatalf("unexpected verified payload: %+v", verifiedState)
	}

	// Expired OTP maps to 410 Gone.
	id.err = status.Error(codes.FailedPrecondition, "verification code expired")
	expReq := httptest.NewRequest(http.MethodPost, "/api/v2/auth/notification-email/verify", strings.NewReader(`{"code":"999999"}`))
	expReq.Header.Set("Content-Type", "application/json")
	expReq.Header.Set("Origin", "http://"+expReq.Host)
	expReq.Header.Set("X-CSRF-Token", "csrf-101")
	expReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	expRes := httptest.NewRecorder()
	handler.ServeHTTP(expRes, expReq)
	if expRes.Code != http.StatusGone {
		t.Fatalf("expired code status = %d, want 410", expRes.Code)
	}
	id.err = nil

	// Unbind succeeds with 204.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/auth/notification-email", nil)
	delReq.Header.Set("Origin", "http://"+delReq.Host)
	delReq.Header.Set("X-CSRF-Token", "csrf-101")
	delReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session-notif-1"})
	delRes := httptest.NewRecorder()
	handler.ServeHTTP(delRes, delReq)
	if delRes.Code != http.StatusNoContent || !id.deleted {
		t.Fatalf("delete status = %d, want 204", delRes.Code)
	}
}

type pushDeviceTenantProbe struct {
	api.TenantProductServiceClient
	upsertReq     *api.UpsertClientPushDeviceRpcRequest
	deleteReq     *api.DeleteClientPushDeviceRpcRequest
	listOIDCReq   *api.ListOIDCPushDevicesRpcRequest
	notifUserInfo bool
}

func (p *pushDeviceTenantProbe) GetOIDCMetadata(_ context.Context, _ *api.GetOIDCMetadataRpcRequest, _ ...grpc.CallOption) (*api.OIDCMetadataResponse, error) {
	return &api.OIDCMetadataResponse{Issuer: "https://cloud.example.test"}, nil
}

func (p *pushDeviceTenantProbe) GetOIDCUserInfo(_ context.Context, req *api.GetOIDCUserInfoRpcRequest, _ ...grpc.CallOption) (*api.OIDCUserInfoResponse, error) {
	if req.GetAccessToken() != "oidc-tok-1" {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	st, _ := structpb.NewStruct(map[string]any{})
	resp := &api.OIDCUserInfoResponse{
		Sub:               "1001",
		Email:             "alice@example.test",
		EmailVerified:     true,
		Name:              "Alice",
		PreferredUsername: "alice",
		OplRole:           "user",
		OplLimits:         st,
	}
	if p.notifUserInfo {
		resp.NotificationEmail = "alerts@example.test"
		resp.NotificationEmailVerified = true
	}
	return resp, nil
}

func (p *pushDeviceTenantProbe) UpsertClientPushDevice(_ context.Context, req *api.UpsertClientPushDeviceRpcRequest, _ ...grpc.CallOption) (*api.ClientPushDevice, error) {
	p.upsertReq = req
	return &api.ClientPushDevice{
		DeviceId:  req.GetBody().GetDeviceId(),
		Name:      req.GetBody().GetName(),
		ApnsToken: req.GetBody().GetApnsToken(),
		PublicKey: req.GetBody().GetPublicKey(),
		Sandbox:   req.GetBody().GetSandbox(),
		UpdatedAt: timestamppb.New(time.Unix(1795834920, 0).UTC()),
	}, nil
}

func (p *pushDeviceTenantProbe) DeleteClientPushDevice(_ context.Context, req *api.DeleteClientPushDeviceRpcRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	p.deleteReq = req
	return &emptypb.Empty{}, nil
}

func (p *pushDeviceTenantProbe) ListOIDCPushDevices(_ context.Context, req *api.ListOIDCPushDevicesRpcRequest, _ ...grpc.CallOption) (*api.OIDCPushDevicesResponse, error) {
	p.listOIDCReq = req
	if req.GetAccessToken() != "oidc-tok-1" {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	if req.GetTargetEmail() == "denied@example.test" {
		return nil, status.Error(codes.PermissionDenied, "platform administrator privilege required")
	}
	return &api.OIDCPushDevicesResponse{
		ActorId: "1001",
		Email:   "alice@example.test",
		Devices: []*api.ClientPushDevice{
			{
				DeviceId:  "iphone-1",
				Name:      "Alice iPhone",
				ApnsToken: strings.Repeat("ab", 32),
				PublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
				Sandbox:   false,
				UpdatedAt: timestamppb.New(time.Unix(1795834920, 0).UTC()),
			},
		},
	}, nil
}

func TestClientPushDevicesAndOIDCPushDevicesRoutes(t *testing.T) {
	probe := &pushDeviceTenantProbe{notifUserInfo: true}
	handler := NewServer(oidcOwnerReader{tenant: probe}, nil).Handler()

	// Session cookie is rejected on client push device endpoint.
	cookieReq := httptest.NewRequest(http.MethodPut, "/api/v2/client/push-devices", strings.NewReader(`{"device_id":"dev-1","apns_token":"`+strings.Repeat("ab", 32)+`","public_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`))
	cookieReq.Header.Set("Content-Type", "application/json")
	cookieReq.Header.Set("Authorization", "Bearer gw-tok-1")
	cookieReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "browser-sess"})
	cookieRes := httptest.NewRecorder()
	handler.ServeHTTP(cookieRes, cookieReq)
	if cookieRes.Code != http.StatusUnauthorized {
		t.Fatalf("session cookie on client push-devices = %d, want 401", cookieRes.Code)
	}

	// PUT /api/v2/client/push-devices registers device with Bearer token.
	putBody := `{"device_id":"dev-1","name":"iPhone 16 Pro","apns_token":"` + strings.Repeat("ab", 32) + `","public_key":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=","sandbox":true}`
	putReq := httptest.NewRequest(http.MethodPut, "/api/v2/client/push-devices", strings.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Authorization", "Bearer gw-tok-1")
	putRes := httptest.NewRecorder()
	handler.ServeHTTP(putRes, putReq)
	if putRes.Code != http.StatusOK || probe.upsertReq == nil || probe.upsertReq.GetBearerToken() != "gw-tok-1" {
		t.Fatalf("PUT push-devices = %d, body=%s", putRes.Code, putRes.Body.String())
	}

	// DELETE /api/v2/client/push-devices/{deviceId} returns 204.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v2/client/push-devices/dev-1", nil)
	delReq.Header.Set("Authorization", "Bearer gw-tok-1")
	delRes := httptest.NewRecorder()
	handler.ServeHTTP(delRes, delReq)
	if delRes.Code != http.StatusNoContent || probe.deleteReq == nil || probe.deleteReq.GetDeviceId() != "dev-1" {
		t.Fatalf("DELETE push-devices = %d, want 204", delRes.Code)
	}

	// GET /oauth2/userinfo forwards notification_email claims when present.
	uiReq := httptest.NewRequest(http.MethodGet, "/oauth2/userinfo", nil)
	uiReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	uiRes := httptest.NewRecorder()
	handler.ServeHTTP(uiRes, uiReq)
	if uiRes.Code != http.StatusOK {
		t.Fatalf("userinfo status = %d", uiRes.Code)
	}
	var ui map[string]any
	if err := json.Unmarshal(uiRes.Body.Bytes(), &ui); err != nil {
		t.Fatal(err)
	}
	if ui["notification_email"] != "alerts@example.test" || ui["notification_email_verified"] != true {
		t.Fatalf("userinfo missing notification_email claims: %+v", ui)
	}

	// GET /oauth2/push-devices rejects unsupported query param and forwards ?email=.
	badQueryRes := httptest.NewRecorder()
	badQueryReq := httptest.NewRequest(http.MethodGet, "/oauth2/push-devices?foo=bar", nil)
	badQueryReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	handler.ServeHTTP(badQueryRes, badQueryReq)
	if badQueryRes.Code != http.StatusBadRequest {
		t.Fatalf("unsupported query status = %d, want 400", badQueryRes.Code)
	}

	deniedReq := httptest.NewRequest(http.MethodGet, "/oauth2/push-devices?email=denied@example.test", nil)
	deniedReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	deniedRes := httptest.NewRecorder()
	handler.ServeHTTP(deniedRes, deniedReq)
	if deniedRes.Code != http.StatusForbidden {
		t.Fatalf("denied cross-account push-devices = %d, want 403", deniedRes.Code)
	}

	okDevicesReq := httptest.NewRequest(http.MethodGet, "/oauth2/push-devices?email=alice@example.test", nil)
	okDevicesReq.Header.Set("Authorization", "Bearer oidc-tok-1")
	okDevicesRes := httptest.NewRecorder()
	handler.ServeHTTP(okDevicesRes, okDevicesReq)
	if okDevicesRes.Code != http.StatusOK {
		t.Fatalf("GET /oauth2/push-devices = %d, body=%s", okDevicesRes.Code, okDevicesRes.Body.String())
	}
	var devBody map[string]any
	if err := json.Unmarshal(okDevicesRes.Body.Bytes(), &devBody); err != nil {
		t.Fatal(err)
	}
	devs, _ := devBody["devices"].([]any)
	if devBody["email"] != "alice@example.test" || len(devs) != 1 {
		t.Fatalf("unexpected push-devices payload: %+v", devBody)
	}
}
