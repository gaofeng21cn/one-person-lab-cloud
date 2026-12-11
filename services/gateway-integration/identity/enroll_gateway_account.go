package identity

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/ownerstore"
)

const enrollGatewayAccountOperation = "EnrollGatewayAccount"

func (s *Service) EnrollGatewayAccount(ctx context.Context, r *api.EnrollGatewayAccountRpcRequest) (*api.EnrollGatewayAccountCommand, error) {
	call, actorID, body := r.GetContext(), r.GetTargetActorId(), r.GetBody()
	receipt, err := s.authorizePlatformAdminCall(ctx, call, api.OwnerEnum_OWNER_ENUM_TENANT,
		api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_ENROLLGATEWAYACCOUNT,
		api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_PLATFORM, actorID)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(call.GetIdempotencyKey())
	if key == "" {
		return nil, status.Error(codes.InvalidArgument, "idempotency key is required")
	}
	if _, err := validatePositiveActorID(actorID); err != nil {
		return nil, err
	}
	if body.GetConfirmationAccountId() != actorID {
		return nil, status.Error(codes.InvalidArgument, "confirmationAccountId must match the target account")
	}
	row, reason, err := canonicalClassification(body.GetSegment(), body.GetBillingGroup(), body.GetNotes(), body.GetReason())
	if err != nil {
		return nil, err
	}
	if row.segment == segmentUnclassified {
		return nil, status.Error(codes.InvalidArgument, "enrollment requires a classified segment")
	}
	name := strings.TrimSpace(body.GetName())
	if utf8.RuneCountInString(name) > maxAccountNameRunes || strings.ContainsRune(name, 0) {
		return nil, status.Error(codes.InvalidArgument, "name must be at most 100 characters without NUL characters")
	}
	canonical := &api.EnrollGatewayAccountRequest{
		ConfirmationAccountId: actorID, Segment: row.segment, Name: proto.String(name),
		BillingGroup: proto.String(row.billingGroup), Notes: proto.String(row.notes), Reason: reason,
	}
	raw, err := protojson.Marshal(canonical)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid enrollment request")
	}
	operationID := "enroll-" + shortDigest(call.GetActorId()+"\x00"+key)
	idempotency := ownerstore.IdempotencyInput{
		ID: "idem_" + operationID, TenantScope: "platform", ActorScope: call.GetActorId(),
		OperationName: enrollGatewayAccountOperation, IdempotencyKey: key, RequestSHA256: hash(string(raw)),
		ResourceID: actorID, ResponseStatus: 202,
	}
	out, err := s.enrollmentTransaction(ctx, idempotency, nil)
	if err != nil || out != nil {
		return out, err
	}

	identity, err := s.Gateway.directoryIdentity(ctx, actorID)
	if err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(identity.Email))
	if identity.Status != "active" || email == "" {
		return nil, status.Error(codes.FailedPrecondition, "enrollment requires an active Gateway subject with an email")
	}
	if s.GatewayStore == nil {
		return nil, status.Error(codes.Unavailable, "Gateway persistence is not configured")
	}
	if account, found, err := s.readCustomerAccountByEmail(ctx, email); err != nil {
		return nil, err
	} else if found && account.ActorID != actorID {
		return nil, status.Error(codes.FailedPrecondition, "the email belongs to a different Cloud account")
	}
	tenantID, err := s.resolveEnrollmentTenant(ctx, call, actorID, email, name)
	if err != nil {
		return nil, err
	}
	if _, err := s.GatewayStore.bindAuthenticatedUser(ctx, actorID, actorID, "", "", ""); err != nil {
		return nil, err
	}
	if err := s.ensureEnrollmentWallet(ctx, call, actorID, tenantID, receipt); err != nil {
		return nil, err
	}

	return s.enrollmentTransaction(ctx, idempotency, func(tx *sql.Tx) (*api.EnrollGatewayAccountCommand, error) {
		var accountID string
		err := tx.QueryRowContext(ctx, `
			INSERT INTO tenant.customer_accounts(id,actor_id,email,display_name,admission)
			VALUES($1,$2,$3,$4,$5)
			ON CONFLICT (actor_id) DO UPDATE SET
				admission=EXCLUDED.admission,
				display_name=CASE WHEN btrim(EXCLUDED.display_name) <> '' THEN EXCLUDED.display_name ELSE tenant.customer_accounts.display_name END,
				updated_at=now()
			RETURNING id`, provisionAccountID(email), actorID, email, name, accountAdmissionFullCloudCustomer).Scan(&accountID)
		if err != nil {
			return nil, persistence(err)
		}
		if err := upsertAccountClassification(ctx, tx, actorID, row, reason, call.GetActorId(), true); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE tenant.sessions SET tenant_id=$1,updated_at=now()
			WHERE actor_id=$2 AND tenant_id IS NULL AND revoked_at IS NULL AND id NOT LIKE 'agent:%'`,
			tenantID, actorID); err != nil {
			return nil, persistence(err)
		}
		purchase, relay, err := s.readBundleEntitlements(ctx, tx, actorID)
		if err != nil {
			return nil, err
		}
		if err := s.recordAudit(ctx, tx, auditEvent{
			tenantID: tenantID, actorID: call.GetActorId(), action: "account.enroll", resourceType: "account", resourceID: actorID,
			requestID: call.GetRequestId(), details: map[string]any{"segment": row.segment, "reason": reason}, outcome: "succeeded",
		}); err != nil {
			return nil, err
		}
		return &api.EnrollGatewayAccountCommand{
			OperationId: operationID, AccountId: accountID, ActorId: actorID, TenantId: tenantID,
			Status: "succeeded", Segment: row.segment, CloudAdoption: cloudActivated, WalletBindingActive: true,
			WorkspacePurchaseEnabled: purchase, LinkRelayEnabled: relay,
		}, nil
	})
}

// The first transaction reserves the request fingerprint. The final transaction
// commits the Tenant facts, audit and response together. The Gateway and Tenant
// creation steps run between these transactions and converge on retries.
func (s *Service) enrollmentTransaction(ctx context.Context, input ownerstore.IdempotencyInput, finish func(*sql.Tx) (*api.EnrollGatewayAccountCommand, error)) (*api.EnrollGatewayAccountCommand, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistence(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, input.ID); err != nil {
		return nil, persistence(err)
	}
	record, found, err := s.store.LookupIdempotency(ctx, tx, input)
	if errors.Is(err, ownerstore.ErrIdempotencyConflict) {
		return nil, owneridentity.WithErrorCode(status.Error(codes.AlreadyExists, "idempotency key reused with a different request"), api.ErrorCodeEnum_ERROR_CODE_ENUM_IDEMPOTENCY_CONFLICT)
	}
	if err != nil {
		return nil, persistence(err)
	}
	if found && record.ResponseStatus == 200 {
		out := &api.EnrollGatewayAccountCommand{}
		if err := protojson.Unmarshal(record.ResponseBody, out); err != nil {
			return nil, persistence(err)
		}
		return out, nil
	}
	if finish == nil {
		if !found {
			if err := s.store.RecordIdempotency(ctx, tx, input); err != nil {
				return nil, persistence(err)
			}
		}
		return nil, persistence(tx.Commit())
	}
	if !found {
		return nil, status.Error(codes.Unavailable, "enrollment reservation is absent")
	}
	out, err := finish(tx)
	if err != nil {
		return nil, err
	}
	body, err := protojson.Marshal(out)
	if err != nil {
		return nil, persistence(err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE tenant.idempotency_records SET response_status=200,response_body=$2 WHERE id=$1`, record.ID, body); err != nil {
		return nil, persistence(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	return out, nil
}

func (s *Service) enrollmentTenant(ctx context.Context, actorID string) (string, error) {
	var id, role, tenantStatus string
	err := s.DB.QueryRowContext(ctx, `
		SELECT t.id,m.role,t.status FROM tenant.tenant_members m JOIN tenant.tenants t ON t.id=m.tenant_id
		WHERE m.actor_id=$1 AND m.revoked_at IS NULL`, actorID).Scan(&id, &role, &tenantStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", persistence(err)
	}
	if role != "owner" || (tenantStatus != "active" && tenantStatus != "suspended") {
		return "", status.Error(codes.FailedPrecondition, "the Gateway subject does not own an eligible personal Tenant")
	}
	return id, nil
}

func (s *Service) resolveEnrollmentTenant(ctx context.Context, call *api.CallContext, actorID, email, name string) (string, error) {
	tenantID, err := s.enrollmentTenant(ctx, actorID)
	if err != nil {
		return "", err
	}
	walletBindings, err := s.GatewayStore.ReadActiveWalletBindingsBySubjects(ctx, []string{actorID})
	if err != nil {
		return "", persistence(err)
	}
	if bound := walletBindings[actorID]; bound != "" && bound != tenantID {
		return "", status.Error(codes.FailedPrecondition, "the Gateway subject has an active wallet binding outside its personal Tenant")
	}
	if tenantID != "" {
		return tenantID, nil
	}

	operation, err := s.CreateTenant(ctx, &api.CreateTenantRpcRequest{
		Context: derivedAccountCall(call, "enroll-tenant:"+actorID),
		Body: &api.CreateTenantRequest{
			Name: accountTenantName(name, email), OwnerGatewaySubjectId: actorID,
			BillingSub2ApiUserId: actorID, OwnerEmail: email,
		},
	})
	if err != nil {
		// The unique active membership constraint arbitrates concurrent
		// enrollments and Tenant creates from other administrators.
		if status.Code(err) == codes.Unavailable || status.Code(err) == codes.AlreadyExists {
			if current, readErr := s.enrollmentTenant(ctx, actorID); readErr != nil || current != "" {
				return current, readErr
			}
		}
		return "", err
	}
	current, err := s.enrollmentTenant(ctx, actorID)
	if err != nil {
		return "", err
	}
	if current == "" || current != operation.GetResourceId() {
		return "", status.Error(codes.FailedPrecondition, "the created Tenant is no longer owned by the Gateway subject")
	}
	return current, nil
}

func (s *Service) ensureEnrollmentWallet(ctx context.Context, call *api.CallContext, actorID, tenantID, receipt string) error {
	binding, err := s.GatewayStore.ReadActiveWalletBinding(ctx, tenantID)
	if errors.Is(err, ErrWalletBindingAbsent) {
		err = s.bindAccountWallet(ctx, call, "enroll-binding:"+tenantID, actorID, tenantID, receipt)
		if err == nil {
			return nil
		}
		if status.Code(err) != codes.Aborted {
			return err
		}
		// A concurrent bind can win the compare-and-set. Reuse only this actor's binding.
		binding, err = s.GatewayStore.ReadActiveWalletBinding(ctx, tenantID)
	}
	if errors.Is(err, ErrWalletBindingAbsent) {
		return status.Error(codes.FailedPrecondition, "the personal Tenant has wallet binding history requiring operator review")
	}
	if err != nil {
		return persistence(err)
	}
	if binding.BillingSub2APIUserID != actorID {
		return status.Error(codes.FailedPrecondition, "the personal Tenant wallet is bound to a different Gateway subject")
	}
	return nil
}
