package identity_test

import (
	"strconv"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

func TestAccountClassificationAndFilteredDirectoryPostgres(t *testing.T) {
	users := []directoryUserFixture{
		{id: 103, email: "admin@example.test", status: "active", balance: "5000"},
		{id: 201, email: "paid-one@example.test", status: "active", balance: "12"},
		{id: 202, email: "paid-two@example.test", status: "active", balance: "4"},
		{id: 203, email: "sandbox@example.test", status: "active", balance: "1000"},
	}
	for id := int64(204); id < 252; id++ {
		users = append(users, directoryUserFixture{id: id, email: "trial-" + strconv.FormatInt(id, 10) + "@example.test", status: "active", balance: "1"})
	}
	sys := newPlatformAdminSystem(t, []string{"103"}, users)
	ctx := t.Context()
	cookie, session := memberLogin(t, sys.bffClient, "admin@example.test")

	set := &api.SetAccountClassificationRpcRequest{
		Context: provisionCall(session, cookie, "classification-201"), TargetActorId: "201",
		Body: &api.SetAccountClassificationRequest{
			ConfirmationAccountId: "201", Segment: "external_commercial",
			BillingGroup: proto.String(" standard "), Notes: proto.String(" preserve notes "), Reason: "operator verification",
		},
	}
	first, err := sys.bffClient.SetAccountClassification(ctx, set)
	if err != nil || !first.GetWorkspacePurchaseEnabled() || !first.GetLinkRelayEnabled() || first.GetBillingGroup() != "standard" || first.GetNotes() != "preserve notes" {
		t.Fatalf("classification result=%v err=%v", first, err)
	}
	replay, err := sys.bffClient.SetAccountClassification(ctx, set)
	if err != nil || !proto.Equal(first, replay) {
		t.Fatalf("classification replay=%v err=%v", replay, err)
	}
	set.Body.Reason = "conflicting request"
	if _, err := sys.bffClient.SetAccountClassification(ctx, set); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("classification key reuse=%v", err)
	}

	batch := &api.BatchSetAccountClassificationsRpcRequest{
		Context: provisionCall(session, cookie, "classification-batch"),
		Body: &api.BatchSetAccountClassificationsRequest{
			ActorIds: []string{"201", "99999"}, Segment: "sandbox_test", Reason: "batch verification",
		},
	}
	if _, err := sys.bffClient.BatchSetAccountClassifications(ctx, batch); status.Code(err) != codes.Unavailable {
		t.Fatalf("missing batch subject=%v", err)
	}
	var segmentAfterRefusal string
	if err := sys.db.QueryRowContext(ctx, `SELECT segment FROM tenant.account_classifications WHERE actor_id='201'`).Scan(&segmentAfterRefusal); err != nil || segmentAfterRefusal != "external_commercial" {
		t.Fatalf("batch refusal mutated an earlier subject: segment=%q err=%v", segmentAfterRefusal, err)
	}
	batch.Body.ActorIds = []string{"203"}
	result, err := sys.bffClient.BatchSetAccountClassifications(ctx, batch)
	if err != nil || result.GetUpdatedCount() != 1 {
		t.Fatalf("batch result=%v err=%v", result, err)
	}
	batch.Context = provisionCall(session, cookie, "classification-paid")
	batch.Body = &api.BatchSetAccountClassificationsRequest{ActorIds: []string{"202", "201"}, Segment: "external_commercial", Reason: "commercial batch"}
	result, err = sys.bffClient.BatchSetAccountClassifications(ctx, batch)
	if err != nil || result.GetUpdatedCount() != 2 {
		t.Fatalf("commercial batch=%v err=%v", result, err)
	}
	batch.Body.ActorIds = []string{"201", "202"}
	batchReplay, err := sys.bffClient.BatchSetAccountClassifications(ctx, batch)
	if err != nil || !proto.Equal(result, batchReplay) {
		t.Fatalf("commercial batch replay=%v err=%v", batchReplay, err)
	}
	if _, err := sys.bffClient.SetWorkspacePurchaseEligibility(ctx, &api.SetWorkspacePurchaseEligibilityRpcRequest{
		Context: provisionCall(session, cookie, "revoke-commercial-purchase"), TargetActorId: "201",
		Body: &api.SetWorkspacePurchaseEligibilityRequest{ConfirmationAccountId: "201", Enabled: false, Reason: "risk review"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sys.bffClient.SetLinkRelayEntitlement(ctx, &api.SetLinkRelayEntitlementRpcRequest{
		Context: provisionCall(session, cookie, "revoke-commercial-relay"), TargetActorId: "201",
		Body: &api.SetLinkRelayEntitlementRequest{ConfirmationAccountId: "201", Enabled: false, Reason: "risk review"},
	}); err != nil {
		t.Fatal(err)
	}

	req := &api.ListOperatorAccountsRpcRequest{
		Context: provisionCall(session, cookie, "list-by-segment"), Segment: "external_commercial", Search: "paid", Page: 1, PageSize: 1,
	}
	page, err := sys.bffClient.ListOperatorAccounts(ctx, req)
	if err != nil || page.GetTotal() != 2 || len(page.GetItems()) != 1 {
		t.Fatalf("filtered page=%v err=%v", page, err)
	}
	item := page.GetItems()[0]
	if item.GetActorId() != "201" || !item.GetSegmentExplicit() || item.GetClassificationNotes() != "preserve notes" ||
		item.GetWorkspacePurchaseEnabled() || !item.GetWorkspacePurchaseExplicit() || item.GetLinkRelayEnabled() || !item.GetLinkRelayExplicit() ||
		item.GetCloudAdoption() != "cloud_activated" {
		t.Fatalf("entitlement override projection=%v", item)
	}
	wantSummary := &api.OperatorAccountSegmentSummary{
		ExternalCommercialCount: 2, InternalStaffCount: 1, SandboxTestCount: 1,
		UnclassifiedCount: 48, UnclassifiedWithBalanceCount: 48, TotalGatewayUsers: 52,
	}
	if !proto.Equal(page.GetSummary(), wantSummary) {
		t.Fatalf("global summary=%v want=%v", page.GetSummary(), wantSummary)
	}
	req.Page = 2
	page, err = sys.bffClient.ListOperatorAccounts(ctx, req)
	if err != nil || page.GetTotal() != 2 || len(page.GetItems()) != 1 || page.GetItems()[0].GetActorId() != "202" ||
		!page.GetItems()[0].GetWorkspacePurchaseEnabled() || page.GetItems()[0].GetCloudAdoption() != "gateway_only_unactivated" {
		t.Fatalf("second filtered page=%v err=%v", page, err)
	}

	var audits int
	if err := sys.db.QueryRowContext(ctx, `SELECT count(*) FROM tenant.audit_events WHERE action='account.classification.batch_set' AND tenant_id IS NULL`).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("batch audits=%d err=%v", audits, err)
	}
}

func TestEnrollGatewayAccountReusesActorAndPersonalWalletPostgres(t *testing.T) {
	sys := newProvisioningSystem(t)
	ctx := t.Context()
	cookie, session := memberLogin(t, sys.client, "admin@example.test")
	for _, s := range []struct {
		id, revokedSQL string
	}{
		{"enroll-live-session", "NULL"},
		{"enroll-revoked-session", "now()"},
		{"agent:enroll-agent-session", "NULL"},
	} {
		if _, err := sys.tenantDB.ExecContext(ctx, `
			INSERT INTO tenant.sessions(id,session_hash,actor_id,tenant_id,gateway_session_ref,csrf_hash,expires_at,revoked_at,display_name)
			VALUES($1,$1,'201',NULL,$1,$1,now()+interval '1 hour',`+s.revokedSQL+`,'user-201@example.test')`, s.id); err != nil {
			t.Fatal(err)
		}
	}
	req := &api.EnrollGatewayAccountRpcRequest{
		Context: provisionCall(session, cookie, "enroll-201"), TargetActorId: "201",
		Body: &api.EnrollGatewayAccountRequest{
			ConfirmationAccountId: "201", Segment: "internal_staff", Name: proto.String("Internal customer"), Reason: "governance adoption",
		},
	}
	enrolled, err := sys.client.EnrollGatewayAccount(ctx, req)
	if err != nil || enrolled.GetTenantId() == "" || enrolled.GetActorId() != "201" || !enrolled.GetWalletBindingActive() ||
		enrolled.GetWorkspacePurchaseEnabled() || !enrolled.GetLinkRelayEnabled() || enrolled.GetCloudAdoption() != "cloud_activated" {
		t.Fatalf("internal enrollment=%v err=%v", enrolled, err)
	}
	replay, err := sys.client.EnrollGatewayAccount(ctx, req)
	if err != nil || !proto.Equal(enrolled, replay) {
		t.Fatalf("enrollment replay=%v err=%v", replay, err)
	}
	req.Body.Segment = "external_commercial"
	if _, err := sys.client.EnrollGatewayAccount(ctx, req); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("enrollment key reuse=%v", err)
	}
	req.Context = provisionCall(session, cookie, "enroll-commercial-201")
	commercial, err := sys.client.EnrollGatewayAccount(ctx, req)
	if err != nil || commercial.GetTenantId() != enrolled.GetTenantId() || commercial.GetAccountId() != enrolled.GetAccountId() ||
		!commercial.GetWorkspacePurchaseEnabled() || !commercial.GetLinkRelayEnabled() {
		t.Fatalf("commercial enrollment=%v err=%v", commercial, err)
	}
	if creates, _ := sys.gateway.counts(); creates != 0 {
		t.Fatalf("enrollment attempted %d Gateway user creations", creates)
	}

	var admission, storedSegment string
	var audits, bindings, overrides int
	if err := sys.tenantDB.QueryRowContext(ctx, `
		SELECT a.admission,c.segment,(SELECT count(*) FROM tenant.audit_events WHERE action='account.enroll' AND tenant_id=$1),
		       (SELECT count(*) FROM tenant.workspace_purchase_eligibility WHERE actor_id=a.actor_id)
		FROM tenant.customer_accounts a JOIN tenant.account_classifications c USING(actor_id)
		WHERE a.actor_id='201'`, enrolled.GetTenantId()).Scan(&admission, &storedSegment, &audits, &overrides); err != nil {
		t.Fatal(err)
	}
	if err := sys.gatewayDB.QueryRowContext(ctx, `SELECT count(*) FROM gateway.tenant_wallet_bindings WHERE billing_sub2api_user_id='201'`).Scan(&bindings); err != nil {
		t.Fatal(err)
	}
	if admission != "full_cloud_customer" || storedSegment != "external_commercial" || audits != 2 || bindings != 1 || overrides != 0 {
		t.Fatalf("stored admission=%s segment=%s audits=%d bindings=%d overrides=%d", admission, storedSegment, audits, bindings, overrides)
	}

	rows, err := sys.tenantDB.QueryContext(ctx, `SELECT id, COALESCE(tenant_id, '') FROM tenant.sessions WHERE actor_id='201' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	sessionTenants := map[string]string{}
	for rows.Next() {
		var sid, tid string
		if err := rows.Scan(&sid, &tid); err != nil {
			t.Fatal(err)
		}
		sessionTenants[sid] = tid
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if sessionTenants["enroll-live-session"] != enrolled.GetTenantId() ||
		sessionTenants["enroll-revoked-session"] != "" ||
		sessionTenants["agent:enroll-agent-session"] != "" {
		t.Fatalf("unexpected enrolled session tenant backfill: %+v (want %s only for enroll-live-session)", sessionTenants, enrolled.GetTenantId())
	}
}

func TestEnrollGatewayAccountRefusesWalletBoundOutsidePersonalTenantPostgres(t *testing.T) {
	sys := newProvisioningSystem(t)
	ctx := t.Context()
	cookie, session := memberLogin(t, sys.client, "admin@example.test")
	if _, err := sys.gatewayDB.ExecContext(ctx, `
		INSERT INTO gateway.tenant_wallet_bindings(id,tenant_id,billing_sub2api_user_id,delegation_ref,verification_evidence_ref,bound_at)
		VALUES ('existing-binding','other-tenant','201','delegated','verified',now())`); err != nil {
		t.Fatal(err)
	}
	_, err := sys.client.EnrollGatewayAccount(ctx, &api.EnrollGatewayAccountRpcRequest{
		Context: provisionCall(session, cookie, "enroll-foreign-wallet"), TargetActorId: "201",
		Body: &api.EnrollGatewayAccountRequest{ConfirmationAccountId: "201", Segment: "external_commercial", Reason: "governance adoption"},
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("foreign wallet enrollment=%v", err)
	}
	var count int
	if err := sys.tenantDB.QueryRowContext(ctx, `SELECT count(*) FROM tenant.tenant_members WHERE actor_id='201'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected Tenant membership count=%d err=%v", count, err)
	}
}
