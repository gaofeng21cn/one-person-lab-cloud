package identity_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/gateway-integration/gatewaymigrations"
	"opl-cloud/services/gateway-integration/identity"
	"opl-cloud/services/gateway-integration/migrations"
	"opl-cloud/services/internal/ownerservice"
	"opl-cloud/services/internal/ownerstore/ownerstoretest"
)

type notificationMailerFunc func(context.Context, string, string, time.Duration) error

func (f notificationMailerFunc) SendVerificationCode(ctx context.Context, email, code string, ttl time.Duration) error {
	return f(ctx, email, code, ttl)
}

type sentOTPMessage struct {
	to   string
	code string
}

type recordingNotificationMailer struct {
	mu   sync.Mutex
	sent []sentOTPMessage
}

func (m *recordingNotificationMailer) SendVerificationCode(_ context.Context, toEmail, code string, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, sentOTPMessage{to: toEmail, code: code})
	return nil
}

func (m *recordingNotificationMailer) latest() (sentOTPMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return sentOTPMessage{}, false
	}
	return m.sent[len(m.sent)-1], true
}

func TestNotificationEmailAndPushDevicesPostgres(t *testing.T) {
	ctx := t.Context()
	dsn := ownerstoretest.EnsureAdminDSNOrSkip(os.Getenv, t.Skip)
	h, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN: dsn, Owner: "tenant", Database: "opl_tenant",
		SchemaOwnerRole: "opl_tenant_owner", WriterRole: "opl_tenant_writer", RuntimeRole: "opl_tenant_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	source, err := migrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Install(ctx, h.OwnerDSN, h.DatabaseName(), source); err != nil {
		t.Fatal(err)
	}
	db, err := h.Open(ctx, h.RuntimeDSN, h.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	gwH, err := ownerstoretest.Setup(ctx, ownerstoretest.Config{
		AdminDSN: dsn, Owner: "gateway", Database: "opl_gateway",
		SchemaOwnerRole: "opl_gateway_owner", WriterRole: "opl_gateway_writer", RuntimeRole: "opl_gateway_runtime",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gwH.Close(context.Background()) })
	gwSource, err := gatewaymigrations.Source()
	if err != nil {
		t.Fatal(err)
	}
	if err = gwH.Install(ctx, gwH.OwnerDSN, gwH.DatabaseName(), gwSource); err != nil {
		t.Fatal(err)
	}
	gwDB, err := gwH.Open(ctx, gwH.RuntimeDSN, gwH.DatabaseName())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gwDB.Close() })

	actors := map[string]int64{
		"admin@example.test":     103,
		"customer@example.test":  201,
		"directory@example.test": 900,
	}
	gatewaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/login":
			var body struct {
				Email string `json:"email"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			actor, ok := actors[strings.ToLower(strings.TrimSpace(body.Email))]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"access_token": "gw-" + body.Email,
					"user":         identity.GatewayIdentity{ID: actor, Email: body.Email, Status: "active"},
				},
			})
		case r.URL.Path == "/api/v1/auth/me":
			auth := r.Header.Get("Authorization")
			email := strings.TrimPrefix(auth, "Bearer gw-")
			actor, ok := actors[email]
			if !strings.HasPrefix(auth, "Bearer gw-") || !ok {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": identity.GatewayIdentity{ID: actor, Email: email, Status: "active"},
			})
		case r.URL.Path == "/api/v1/admin/users":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page <= 0 {
				page = 1
			}
			pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
			if pageSize <= 0 {
				pageSize = 20
			}
			search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			var items []identity.GatewayIdentity
			for email, candidate := range actors {
				if email != "directory@example.test" && (search == "" || strings.Contains(email, search)) {
					items = append(items, identity.GatewayIdentity{ID: candidate, Email: email, Status: "active"})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"items":     items,
					"total":     len(items),
					"page":      page,
					"page_size": pageSize,
					"pages":     1,
				},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/"):
			id, parseErr := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), 10, 64)
			if parseErr != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			for email, candidate := range actors {
				if candidate == id && email != "directory@example.test" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 0,
						"data": identity.GatewayIdentity{ID: id, Email: email, Status: "active"},
					})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(gatewaySrv.Close)

	gwClient, err := identity.NewGatewayWithDirectory(gatewaySrv.URL, &identity.GatewayDirectory{Email: "directory@example.test", Password: "dir"})
	if err != nil {
		t.Fatal(err)
	}
	signingKey := make([]byte, 32)
	_, _ = rand.Read(signingKey)
	svc, err := identity.New(db, gwClient, signingKey, []string{"103"}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	gwStore, err := identity.NewGatewayStore(gwDB)
	if err != nil {
		t.Fatal(err)
	}
	svc.GatewayStore = gwStore

	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	sum := sha256.Sum256([]byte("oidc-pg-secret"))
	clients, err := identity.ParseOIDCClientsJSON(`[{
		"client_id": "status-oidc",
		"client_secret_sha256": "` + hex.EncodeToString(sum[:]) + `",
		"redirect_uris": ["https://status.example.test/api/auth/callback"],
		"scopes": ["openid", "profile", "email"],
		"public": false
	}]`)
	if err != nil {
		t.Fatal(err)
	}
	oidcProv, err := identity.NewOIDCProvider(rsaPEM, "oidc-pg-1", "https://cloud.example.test", "", clients, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureOIDC(oidcProv)

	adminSess := seedSessionForTest(t, db, gwDB, "103", "admin@example.test")
	custCookie := strings.Repeat("d", 64)
	custSess := owneridentity.SessionReference(custCookie)
	if _, err := gwDB.ExecContext(ctx, `INSERT INTO gateway.identity_mappings(id,actor_id,sub2api_user_id,external_identity_ref,verified_at) VALUES('id-201-pg','201','201','sub2api:user:201',now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO tenant.sessions(id,session_hash,actor_id,gateway_session_ref,csrf_hash,expires_at,display_name) VALUES($1,$2,'201',$1,$2,now()+interval '1 hour','customer@example.test')`, custSess, custCookie); err != nil {
		t.Fatal(err)
	}

	bffCtx := ownerservice.WithPeerOwner(ctx, owneridentity.ConsoleBFF)
	custCall := &api.CallContext{ActorId: "201", SessionId: proto.String(custSess), RequestId: "req-1", IdempotencyKey: "id-1"}
	adminCall := &api.CallContext{ActorId: "103", SessionId: proto.String(adminSess), RequestId: "req-2", IdempotencyKey: "id-2"}

	// Unconfigured mailer returns FailedPrecondition
	if _, err := svc.StartNotificationEmailVerification(bffCtx, &api.StartNotificationEmailVerificationRpcRequest{
		Context: custCall,
		Body:    &api.StartNotificationEmailVerificationRequest{Email: "notify@example.test"},
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition when mailer unconfigured, got %v", err)
	}

	mailer := &recordingNotificationMailer{}
	svc.SetNotificationEmailMailer(mailer)

	state, err := svc.StartNotificationEmailVerification(bffCtx, &api.StartNotificationEmailVerificationRpcRequest{
		Context: custCall,
		Body:    &api.StartNotificationEmailVerificationRequest{Email: "Notify+Ops@Example.Test"},
	})
	if err != nil || state.GetPendingEmail() != "notify+ops@example.test" || !state.GetMailerConfigured() {
		t.Fatalf("StartNotificationEmailVerification = (%+v, %v)", state, err)
	}
	otpMsg, ok := mailer.latest()
	if !ok || otpMsg.to != "notify+ops@example.test" || len(otpMsg.code) != 6 {
		t.Fatalf("unexpected sent OTP: %+v ok=%v", otpMsg, ok)
	}

	t.Run("daily quotas and failed send compensation", func(t *testing.T) {
		configure := func(actor, global string) {
			t.Helper()
			if err := svc.ConfigureNotificationEmailFromEnv(func(key string) string {
				switch key {
				case "OPL_NOTIFICATION_EMAIL_ACTOR_DAILY_LIMIT":
					return actor
				case "OPL_NOTIFICATION_EMAIL_GLOBAL_DAILY_LIMIT":
					return global
				}
				return ""
			}); err != nil {
				t.Fatal(err)
			}
		}
		defer func() {
			configure("", "")
			svc.SetNotificationEmailMailer(mailer)
		}()
		start := func(ctx context.Context, call *api.CallContext) error {
			t.Helper()
			_, err := svc.StartNotificationEmailVerification(ctx, &api.StartNotificationEmailVerificationRpcRequest{
				Context: call, Body: &api.StartNotificationEmailVerificationRequest{Email: "extra@example.test"},
			})
			return err
		}
		checkRejected := func(call *api.CallContext) {
			t.Helper()
			svc.SetNotificationEmailMailer(notificationMailerFunc(func(context.Context, string, string, time.Duration) error {
				t.Error("over-limit request attempted to send email")
				return nil
			}))
			if err := start(bffCtx, call); status.Code(err) != codes.ResourceExhausted || !strings.Contains(err.Error(), "daily") {
				t.Fatalf("daily quota returned %v", err)
			}
		}
		configure("1", "80")
		checkRejected(custCall)
		configure("10", "1")
		checkRejected(adminCall)
		configure("", "")

		maxOpen := db.Stats().MaxOpenConnections
		db.SetMaxOpenConns(1)
		defer db.SetMaxOpenConns(maxOpen)
		sendCtx, cancelSend := context.WithCancel(bffCtx)
		defer cancelSend()
		svc.SetNotificationEmailMailer(notificationMailerFunc(func(ctx context.Context, _, _ string, _ time.Duration) error {
			dbCtx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			var committed int
			err := db.QueryRowContext(dbCtx, `SELECT count(*) FROM tenant.notification_email_challenges
				WHERE actor_id='103' AND consumed_at IS NULL`).Scan(&committed)
			if err != nil || committed != 1 {
				t.Errorf("mailer saw %d committed challenges, err=%v", committed, err)
			}
			cancelSend()
			return errors.New("test SMTP failure")
		}))
		if err := start(sendCtx, adminCall); status.Code(err) != codes.Unavailable {
			t.Fatalf("failed send returned %v", err)
		}
		var consumed bool
		if err := db.QueryRowContext(bffCtx, `SELECT consumed_at IS NOT NULL FROM tenant.notification_email_challenges
			WHERE actor_id='103' AND email='extra@example.test'`).Scan(&consumed); err != nil || !consumed {
			t.Fatalf("failed challenge consumed=%v err=%v", consumed, err)
		}
	})

	// Wrong code increments attempts without binding
	wrongCode := "000000"
	if otpMsg.code == wrongCode {
		wrongCode = "999999"
	}
	if _, err := svc.ConfirmNotificationEmailVerification(bffCtx, &api.ConfirmNotificationEmailVerificationRpcRequest{
		Context: custCall,
		Body:    &api.ConfirmNotificationEmailVerificationRequest{Code: wrongCode},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("wrong OTP code error = %v, want InvalidArgument", err)
	}

	verifiedState, err := svc.ConfirmNotificationEmailVerification(bffCtx, &api.ConfirmNotificationEmailVerificationRpcRequest{
		Context: custCall,
		Body:    &api.ConfirmNotificationEmailVerificationRequest{Code: otpMsg.code},
	})
	if err != nil || !verifiedState.GetVerified() || verifiedState.GetEmail() != "notify+ops@example.test" {
		t.Fatalf("ConfirmNotificationEmailVerification = (%+v, %v)", verifiedState, err)
	}

	// OIDC exchange + UserInfo should carry notification_email for customer 201
	issueAccessToken := func(sessionID string) string {
		t.Helper()
		verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra-entropy-12345"
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])
		authResp, err := svc.AuthorizeOIDCRequest(bffCtx, &api.AuthorizeOIDCRequestRpcRequest{
			SessionId:           &sessionID,
			ClientId:            "status-oidc",
			RedirectUri:         "https://status.example.test/api/auth/callback",
			ResponseType:        "code",
			Scope:               "openid profile email",
			State:               "s1",
			Nonce:               "n1",
			CodeChallenge:       challenge,
			CodeChallengeMethod: "S256",
		})
		if err != nil || !authResp.GetAllowed() {
			t.Fatalf("AuthorizeOIDCRequest failed: %+v %v", authResp, err)
		}
		tokResp, err := svc.ExchangeOIDCCode(bffCtx, &api.ExchangeOIDCCodeRpcRequest{
			GrantType:    "authorization_code",
			Code:         authResp.GetCode(),
			ClientId:     "status-oidc",
			ClientSecret: "oidc-pg-secret",
			RedirectUri:  "https://status.example.test/api/auth/callback",
			CodeVerifier: verifier,
		})
		if err != nil {
			t.Fatalf("ExchangeOIDCCode failed: %v", err)
		}
		return tokResp.GetAccessToken()
	}

	custOIDCTok := issueAccessToken(custCookie)
	custUI, err := svc.GetOIDCUserInfo(bffCtx, &api.GetOIDCUserInfoRpcRequest{AccessToken: custOIDCTok})
	if err != nil || custUI.GetNotificationEmail() != "notify+ops@example.test" || !custUI.GetNotificationEmailVerified() {
		t.Fatalf("UserInfo notification_email = (%+v, %v)", custUI, err)
	}

	// Delete notification email clears it
	if _, err := svc.DeleteNotificationEmail(bffCtx, &api.DeleteNotificationEmailRpcRequest{Context: custCall}); err != nil {
		t.Fatalf("DeleteNotificationEmail failed: %v", err)
	}
	afterDelState, err := svc.GetNotificationEmail(bffCtx, &api.GetNotificationEmailRpcRequest{Context: custCall})
	if err != nil || afterDelState.GetVerified() || afterDelState.GetEmail() != "" {
		t.Fatalf("expected cleared state after delete, got (%+v, %v)", afterDelState, err)
	}

	_, grantKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	grantSigner, err := identity.NewGrantSigner(base64.RawURLEncoding.EncodeToString(grantKey.Seed()), "push-test", "https://cloud.example.test", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	svc.ConfigureServiceGrants(nil, grantSigner)

	// Push device sync: customer registers via Gateway bearer, reads own devices, blocked from reading admin's, admin can read customer's
	pubKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	name := "Customer iPhone"
	sandbox := false
	devResp, err := svc.UpsertClientPushDevice(bffCtx, &api.UpsertClientPushDeviceRpcRequest{
		BearerToken: "gw-customer@example.test",
		Body: &api.UpsertClientPushDeviceRequest{
			DeviceId:  "ios-dev-201",
			Name:      &name,
			ApnsToken: strings.Repeat("cd", 32),
			PublicKey: pubKey,
			Sandbox:   &sandbox,
		},
	})
	if err != nil || devResp.GetDeviceId() != "ios-dev-201" || devResp.GetName() != "Customer iPhone" {
		t.Fatalf("UpsertClientPushDevice = (%+v, %v)", devResp, err)
	}

	ownDevs, err := svc.ListOIDCPushDevices(bffCtx, &api.ListOIDCPushDevicesRpcRequest{AccessToken: custOIDCTok})
	if err != nil || len(ownDevs.GetDevices()) != 1 || ownDevs.GetEmail() != "customer@example.test" {
		t.Fatalf("ListOIDCPushDevices own = (%+v, %v)", ownDevs, err)
	}

	otherEmail := "admin@example.test"
	if _, err := svc.ListOIDCPushDevices(bffCtx, &api.ListOIDCPushDevicesRpcRequest{
		AccessToken: custOIDCTok,
		TargetEmail: &otherEmail,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-admin cross-account read = %v, want PermissionDenied", err)
	}

	_ = adminCall
	adminOIDCTok := issueAccessToken(seededSessionCookie)
	custEmail := "customer@example.test"
	adminReadCustDevs, err := svc.ListOIDCPushDevices(bffCtx, &api.ListOIDCPushDevicesRpcRequest{
		AccessToken: adminOIDCTok,
		TargetEmail: &custEmail,
	})
	if err != nil || adminReadCustDevs.GetActorId() != "201" || len(adminReadCustDevs.GetDevices()) != 1 {
		t.Fatalf("admin cross-account push device read = (%+v, %v)", adminReadCustDevs, err)
	}

	if _, err := svc.DeleteClientPushDevice(bffCtx, &api.DeleteClientPushDeviceRpcRequest{
		BearerToken: "gw-customer@example.test",
		DeviceId:    "ios-dev-201",
	}); err != nil {
		t.Fatalf("DeleteClientPushDevice failed: %v", err)
	}
	afterDelDevs, err := svc.ListOIDCPushDevices(bffCtx, &api.ListOIDCPushDevicesRpcRequest{AccessToken: custOIDCTok})
	if err != nil || len(afterDelDevs.GetDevices()) != 0 {
		t.Fatalf("expected 0 devices after delete, got (%+v, %v)", afterDelDevs, err)
	}
}
