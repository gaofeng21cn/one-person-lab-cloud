package identity

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
	"opl-cloud/services/internal/postgresmigrate"
)

const (
	passkeyChallengeTTL = 5 * time.Minute
	maxPasskeyLabelLen  = 80
)

type storedPasskey struct {
	ID              string
	CredentialID    string
	PublicKey       []byte
	AttestationType string
	AAGUID          string
	SignCount       int64
	CloneWarning    bool
	Transports      []string
	BackupEligible  bool
	BackupState     bool
	Label           string
	CreatedAt       time.Time
	LastUsedAt      sql.NullTime
}

type passkeyUser struct {
	actorID     string
	email       string
	displayName string
	credentials []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte {
	return actorWebAuthnHandle(u.actorID)
}

func (u *passkeyUser) WebAuthnName() string {
	return u.email
}

func (u *passkeyUser) WebAuthnDisplayName() string {
	return u.displayName
}

func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	return u.credentials
}

func actorWebAuthnHandle(actorID string) []byte {
	return []byte("opl-actor:" + actorID)
}

func parseActorWebAuthnHandle(handle []byte) (string, bool) {
	actorID, ok := strings.CutPrefix(string(handle), "opl-actor:")
	if !ok || strings.TrimSpace(actorID) == "" {
		return "", false
	}
	return actorID, true
}

func encodeActorWebAuthnHandle(actorID string) string {
	return base64.RawURLEncoding.EncodeToString(actorWebAuthnHandle(actorID))
}

func parsePasskeyConfigFromEnv(getenv func(string) string) (*webauthn.Config, error) {
	if getenv == nil {
		return nil, nil
	}
	var publicHost, publicOrigin string
	if rawPublic := strings.TrimSpace(getenv("OPL_PUBLIC_URL")); rawPublic != "" {
		parsed, err := url.Parse(rawPublic)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || strings.TrimSpace(parsed.Host) == "" {
			return nil, fmt.Errorf("OPL_PUBLIC_URL must be a valid HTTP/HTTPS origin for WebAuthn")
		}
		publicHost = parsed.Hostname()
		publicOrigin = strings.ToLower(parsed.Scheme) + "://" + parsed.Host
	}

	rpID := strings.TrimSpace(getenv("OPL_WEBAUTHN_RP_ID"))
	if rpID == "" && publicHost != "" && net.ParseIP(publicHost) == nil {
		rpID = publicHost
	}
	var origins []string
	if rawOrigins := strings.TrimSpace(getenv("OPL_WEBAUTHN_RP_ORIGINS")); rawOrigins != "" {
		for _, item := range strings.Split(rawOrigins, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				origins = append(origins, trimmed)
			}
		}
	} else if publicOrigin != "" {
		origins = []string{publicOrigin}
	}

	if rpID == "" || len(origins) == 0 {
		return nil, nil
	}

	rpDisplayName := strings.TrimSpace(getenv("OPL_WEBAUTHN_RP_DISPLAY_NAME"))
	if rpDisplayName == "" {
		rpDisplayName = "OPL Cloud"
	}

	return &webauthn.Config{
		RPID:                  rpID,
		RPDisplayName:         rpDisplayName,
		RPOrigins:             origins,
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationPreferred,
		},
	}, nil
}

// ConfigurePasskeysFromEnv enables WebAuthn / Passkey authentication using
// OPL_PUBLIC_URL and optional OPL_WEBAUTHN_* overrides. When neither a domain-based
// OPL_PUBLIC_URL nor an explicit OPL_WEBAUTHN_RP_ID is supplied (including bare IP
// origins such as https://127.0.0.1:8189), passkeys stay unconfigured without blocking startup.
func (s *Service) ConfigurePasskeysFromEnv(getenv func(string) string) error {
	if s == nil {
		return nil
	}
	cfg, err := parsePasskeyConfigFromEnv(getenv)
	if err != nil {
		return err
	}
	if cfg == nil {
		s.webauthn = nil
		s.webauthnRPID = ""
		s.webauthnRPDisplayName = ""
		s.webauthnOrigins = nil
		return nil
	}
	wa, err := webauthn.New(cfg)
	if err != nil {
		return fmt.Errorf("configure WebAuthn relying party: %w", err)
	}
	s.webauthn = wa
	s.webauthnRPID = cfg.RPID
	s.webauthnRPDisplayName = cfg.RPDisplayName
	s.webauthnOrigins = append([]string(nil), cfg.RPOrigins...)
	return nil
}

func sanitizePasskeyLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "通行密钥"
	}
	if utf8.RuneCountInString(trimmed) <= maxPasskeyLabelLen {
		return trimmed
	}
	runes := []rune(trimmed)
	return string(runes[:maxPasskeyLabelLen])
}

func formatAAGUID(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) == 16 {
		h := hex.EncodeToString(raw)
		return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
	}
	return hex.EncodeToString(raw)
}

func parseAAGUID(value string) []byte {
	cleaned := strings.ReplaceAll(strings.TrimSpace(value), "-", "")
	if cleaned == "" {
		return nil
	}
	b, err := hex.DecodeString(cleaned)
	if err != nil {
		return nil
	}
	return b
}

func passkeyDeviceType(backupEligible bool) string {
	if backupEligible {
		return "multiDevice"
	}
	return "singleDevice"
}

func passkeyToProto(rec storedPasskey) *api.PasskeyCredential {
	out := &api.PasskeyCredential{
		Id:           rec.ID,
		CredentialId: rec.CredentialID,
		Label:        rec.Label,
		Aaguid:       rec.AAGUID,
		DeviceType:   passkeyDeviceType(rec.BackupEligible),
		BackedUp:     rec.BackupState,
		Transports:   append([]string(nil), rec.Transports...),
		CreatedAt:    timestamppb.New(rec.CreatedAt),
	}
	if rec.LastUsedAt.Valid {
		out.LastUsedAt = timestamppb.New(rec.LastUsedAt.Time)
	}
	return out
}

func passkeyDisplayName(subject GatewayIdentity, actorID string) string {
	if name := strings.TrimSpace(subject.Username); name != "" {
		return name
	}
	if email := strings.TrimSpace(subject.Email); email != "" {
		return email
	}
	return actorID
}

func toWebAuthnCredentials(records []storedPasskey) []webauthn.Credential {
	out := make([]webauthn.Credential, 0, len(records))
	for _, rec := range records {
		credID, err := base64.RawURLEncoding.DecodeString(rec.CredentialID)
		if err != nil || len(credID) == 0 {
			continue
		}
		transports := make([]protocol.AuthenticatorTransport, 0, len(rec.Transports))
		for _, t := range rec.Transports {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				transports = append(transports, protocol.AuthenticatorTransport(trimmed))
			}
		}
		out = append(out, webauthn.Credential{
			ID:              credID,
			PublicKey:       rec.PublicKey,
			AttestationType: rec.AttestationType,
			Transport:       transports,
			Flags: webauthn.CredentialFlags{
				UserPresent:    true,
				UserVerified:   true,
				BackupEligible: rec.BackupEligible,
				BackupState:    rec.BackupState,
			},
			Authenticator: webauthn.Authenticator{
				AAGUID:       parseAAGUID(rec.AAGUID),
				SignCount:    uint32(rec.SignCount),
				CloneWarning: rec.CloneWarning,
			},
		})
	}
	return out
}

func (s *Service) loadUserPasskeys(ctx context.Context, actorID string) ([]storedPasskey, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, credential_id, public_key, attestation_type, aaguid, sign_count, clone_warning,
		       transports, backup_eligible, backup_state, label, created_at, last_used_at
		FROM tenant.user_passkeys
		WHERE actor_id=$1 AND revoked_at IS NULL
		ORDER BY created_at DESC`, actorID)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()

	var list []storedPasskey
	for rows.Next() {
		var rec storedPasskey
		if err := rows.Scan(
			&rec.ID, &rec.CredentialID, &rec.PublicKey, &rec.AttestationType, &rec.AAGUID,
			&rec.SignCount, &rec.CloneWarning, postgresmigrate.StringArrayScanner(&rec.Transports),
			&rec.BackupEligible, &rec.BackupState, &rec.Label, &rec.CreatedAt, &rec.LastUsedAt,
		); err != nil {
			return nil, persistence(err)
		}
		if rec.Transports == nil {
			rec.Transports = []string{}
		}
		list = append(list, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, persistence(err)
	}
	return list, nil
}

func (s *Service) savePasskeyChallenge(ctx context.Context, purpose, actorID string, data *webauthn.SessionData) (string, error) {
	if data == nil {
		return "", status.Error(codes.Internal, "missing passkey challenge state")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", status.Error(codes.Internal, "encode passkey challenge state")
	}
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM tenant.passkey_challenges WHERE expires_at < now()`)
	id := randomID()
	expiresAt := time.Now().Add(passkeyChallengeTTL)
	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO tenant.passkey_challenges(id, purpose, actor_id, session_data, expires_at)
		VALUES($1, $2, $3, $4::jsonb, $5)`,
		id, purpose, actorID, string(raw), expiresAt,
	); err != nil {
		return "", persistence(err)
	}
	return id, nil
}

func (s *Service) consumePasskeyChallenge(ctx context.Context, challengeID, purpose, actorID string) (webauthn.SessionData, error) {
	if strings.TrimSpace(challengeID) == "" {
		return webauthn.SessionData{}, status.Error(codes.Unauthenticated, "passkey challenge required")
	}
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `
		UPDATE tenant.passkey_challenges
		SET consumed_at = now()
		WHERE id=$1 AND purpose=$2 AND ($3='' OR actor_id=$3) AND consumed_at IS NULL AND expires_at>now()
		RETURNING session_data`,
		challengeID, purpose, actorID,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return webauthn.SessionData{}, status.Error(codes.Unauthenticated, "passkey challenge missing or expired")
	}
	if err != nil {
		return webauthn.SessionData{}, persistence(err)
	}
	var out webauthn.SessionData
	if err := json.Unmarshal(raw, &out); err != nil {
		return webauthn.SessionData{}, status.Error(codes.Internal, "corrupt passkey challenge state")
	}
	return out, nil
}

func (s *Service) BeginPasskeyLogin(ctx context.Context, _ *api.BeginPasskeyLoginRpcRequest) (*api.PasskeyOptionsResponse, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	if s.webauthn == nil {
		return nil, status.Error(codes.Unavailable, "passkeys are not configured")
	}
	assertion, sessionData, err := s.webauthn.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationPreferred),
	)
	if err != nil {
		return nil, status.Error(codes.Internal, "begin passkey login")
	}
	rawOptions, err := json.Marshal(assertion.Response)
	if err != nil {
		return nil, status.Error(codes.Internal, "marshal passkey login options")
	}
	challengeID, err := s.savePasskeyChallenge(ctx, "authenticate", "", sessionData)
	if err != nil {
		return nil, err
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(owneridentity.SessionCookieHeader, challengeID)); err != nil {
		return nil, err
	}
	return &api.PasskeyOptionsResponse{
		OptionsJson: string(rawOptions),
		RpId:        s.webauthnRPID,
	}, nil
}

func (s *Service) FinishPasskeyLogin(ctx context.Context, r *api.FinishPasskeyLoginRpcRequest) (*api.Session, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	if s.webauthn == nil {
		return nil, status.Error(codes.Unavailable, "passkeys are not configured")
	}
	rawCred := strings.TrimSpace(r.GetBody().GetCredentialJson())
	if rawCred == "" {
		return nil, status.Error(codes.InvalidArgument, "credential_json is required")
	}
	sessionData, err := s.consumePasskeyChallenge(ctx, r.GetChallengeId(), "authenticate", "")
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(rawCred))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid passkey assertion payload")
	}
	credIDB64 := base64.RawURLEncoding.EncodeToString(parsed.RawID)
	var passkeyRecordID, actorID string
	err = s.DB.QueryRowContext(ctx, `
		SELECT id, actor_id
		FROM tenant.user_passkeys
		WHERE credential_id=$1 AND revoked_at IS NULL`,
		credIDB64,
	).Scan(&passkeyRecordID, &actorID)
	if err == sql.ErrNoRows {
		return nil, status.Error(codes.NotFound, "passkey credential not found")
	}
	if err != nil {
		return nil, persistence(err)
	}

	subject, err := s.activeSubject(ctx, actorID)
	if err != nil {
		return nil, err
	}
	records, err := s.loadUserPasskeys(ctx, actorID)
	if err != nil {
		return nil, err
	}
	user := &passkeyUser{
		actorID:     actorID,
		email:       subject.Email,
		displayName: passkeyDisplayName(subject, actorID),
		credentials: toWebAuthnCredentials(records),
	}
	_, validatedCred, err := s.webauthn.ValidatePasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
		if len(userHandle) > 0 {
			handleActor, ok := parseActorWebAuthnHandle(userHandle)
			if !ok || handleActor != actorID {
				return nil, fmt.Errorf("passkey user handle mismatch")
			}
		}
		if !bytes.Equal(rawID, parsed.RawID) {
			return nil, fmt.Errorf("passkey credential id mismatch")
		}
		return user, nil
	}, sessionData, parsed)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "passkey verification failed")
	}

	if _, err := s.DB.ExecContext(ctx, `
		UPDATE tenant.user_passkeys
		SET sign_count=$2, clone_warning=$3, backup_eligible=$4, backup_state=$5, last_used_at=now()
		WHERE id=$1`,
		passkeyRecordID,
		int64(validatedCred.Authenticator.SignCount),
		validatedCred.Authenticator.CloneWarning,
		validatedCred.Flags.BackupEligible,
		validatedCred.Flags.BackupState,
	); err != nil {
		return nil, persistence(err)
	}

	out, _, _, err := s.issueSession(ctx, actorID, subject.Email, r.GetBody().RememberMe)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) ListPasskeys(ctx context.Context, r *api.ListPasskeysRpcRequest) (*api.PasskeyListResponse, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	records, err := s.loadUserPasskeys(ctx, session.GetActorId())
	if err != nil {
		return nil, err
	}
	items := make([]*api.PasskeyCredential, 0, len(records))
	for _, rec := range records {
		items = append(items, passkeyToProto(rec))
	}
	return &api.PasskeyListResponse{
		Enabled:    s.webauthn != nil,
		RpId:       s.webauthnRPID,
		UserHandle: encodeActorWebAuthnHandle(session.GetActorId()),
		Items:      items,
	}, nil
}

func (s *Service) BeginPasskeyRegistration(ctx context.Context, r *api.BeginPasskeyRegistrationRpcRequest) (*api.PasskeyOptionsResponse, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	if s.webauthn == nil {
		return nil, status.Error(codes.Unavailable, "passkeys are not configured")
	}
	subject, err := s.activeSubject(ctx, session.GetActorId())
	if err != nil {
		return nil, err
	}
	records, err := s.loadUserPasskeys(ctx, session.GetActorId())
	if err != nil {
		return nil, err
	}
	creds := toWebAuthnCredentials(records)
	exclusions := make([]protocol.CredentialDescriptor, 0, len(creds))
	for _, cred := range creds {
		exclusions = append(exclusions, cred.Descriptor())
	}
	user := &passkeyUser{
		actorID:     session.GetActorId(),
		email:       subject.Email,
		displayName: passkeyDisplayName(subject, session.GetActorId()),
		credentials: creds,
	}
	creation, sessionData, err := s.webauthn.BeginRegistration(
		user,
		webauthn.WithExclusions(exclusions),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationPreferred,
		}),
	)
	if err != nil {
		return nil, status.Error(codes.Internal, "begin passkey registration")
	}
	rawOptions, err := json.Marshal(creation.Response)
	if err != nil {
		return nil, status.Error(codes.Internal, "marshal passkey registration options")
	}
	challengeID, err := s.savePasskeyChallenge(ctx, "register", session.GetActorId(), sessionData)
	if err != nil {
		return nil, err
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs(owneridentity.SessionCookieHeader, challengeID)); err != nil {
		return nil, err
	}
	return &api.PasskeyOptionsResponse{
		OptionsJson: string(rawOptions),
		RpId:        s.webauthnRPID,
	}, nil
}

func (s *Service) FinishPasskeyRegistration(ctx context.Context, r *api.FinishPasskeyRegistrationRpcRequest) (*api.PasskeyCredential, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	if s.webauthn == nil {
		return nil, status.Error(codes.Unavailable, "passkeys are not configured")
	}
	rawCred := strings.TrimSpace(r.GetBody().GetCredentialJson())
	if rawCred == "" {
		return nil, status.Error(codes.InvalidArgument, "credential_json is required")
	}
	sessionData, err := s.consumePasskeyChallenge(ctx, r.GetChallengeId(), "register", session.GetActorId())
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes([]byte(rawCred))
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid passkey registration payload")
	}
	subject, err := s.activeSubject(ctx, session.GetActorId())
	if err != nil {
		return nil, err
	}
	records, err := s.loadUserPasskeys(ctx, session.GetActorId())
	if err != nil {
		return nil, err
	}
	user := &passkeyUser{
		actorID:     session.GetActorId(),
		email:       subject.Email,
		displayName: passkeyDisplayName(subject, session.GetActorId()),
		credentials: toWebAuthnCredentials(records),
	}
	cred, err := s.webauthn.CreateCredential(user, sessionData, parsed)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "passkey registration verification failed")
	}

	transports := make([]string, 0, len(cred.Transport))
	for _, t := range cred.Transport {
		if trimmed := strings.TrimSpace(string(t)); trimmed != "" {
			transports = append(transports, trimmed)
		}
	}
	rec := storedPasskey{
		ID:              randomID(),
		CredentialID:    base64.RawURLEncoding.EncodeToString(cred.ID),
		PublicKey:       cred.PublicKey,
		AttestationType: cred.AttestationType,
		AAGUID:          formatAAGUID(cred.Authenticator.AAGUID),
		SignCount:       int64(cred.Authenticator.SignCount),
		CloneWarning:    cred.Authenticator.CloneWarning,
		Transports:      transports,
		BackupEligible:  cred.Flags.BackupEligible,
		BackupState:     cred.Flags.BackupState,
		Label:           sanitizePasskeyLabel(r.GetBody().GetLabel()),
	}
	if err := s.DB.QueryRowContext(ctx, `
		INSERT INTO tenant.user_passkeys(
			id, actor_id, credential_id, public_key, attestation_type, aaguid,
			sign_count, clone_warning, transports, backup_eligible, backup_state, label
		)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING created_at`,
		rec.ID, session.GetActorId(), rec.CredentialID, rec.PublicKey, rec.AttestationType,
		rec.AAGUID, rec.SignCount, rec.CloneWarning, rec.Transports, rec.BackupEligible,
		rec.BackupState, rec.Label,
	).Scan(&rec.CreatedAt); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, status.Error(codes.AlreadyExists, "passkey already registered")
		}
		return nil, persistence(err)
	}
	return passkeyToProto(rec), nil
}

func (s *Service) DeletePasskey(ctx context.Context, r *api.DeletePasskeyRpcRequest) (*emptypb.Empty, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	passkeyID := strings.TrimSpace(r.GetPasskeyId())
	if passkeyID == "" {
		return nil, status.Error(codes.InvalidArgument, "passkey_id is required")
	}
	res, err := s.DB.ExecContext(ctx, `
		UPDATE tenant.user_passkeys
		SET revoked_at = now()
		WHERE id=$1 AND actor_id=$2 AND revoked_at IS NULL`,
		passkeyID, session.GetActorId(),
	)
	if err != nil {
		return nil, persistence(err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return nil, persistence(err)
	}
	if rows == 0 {
		return nil, status.Error(codes.NotFound, "passkey not found")
	}
	return &emptypb.Empty{}, nil
}
