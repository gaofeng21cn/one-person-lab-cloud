package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	notificationEmailChallengeTTL      = 10 * time.Minute
	notificationEmailResendCooldown    = 30 * time.Second
	notificationEmailWindowDuration    = 15 * time.Minute
	notificationEmailMaxWindowRequests = 5
	notificationEmailMaxAttempts       = 5
)

type notificationEmailLimits struct {
	actor, global int
}

func parseNotificationEmailLimit(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func (limits notificationEmailLimits) check(actorCount, globalCount int) error {
	actorLimit, globalLimit := limits.actor, limits.global
	if actorLimit == 0 {
		actorLimit = 10
	}
	if globalLimit == 0 {
		globalLimit = 80
	}
	if actorCount >= actorLimit || globalCount >= globalLimit {
		return status.Error(codes.ResourceExhausted, "daily verification email limit reached")
	}
	return nil
}

func normalizeNotificationEmailAddress(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || len(trimmed) > 254 || strings.ContainsAny(trimmed, "\r\n \t<>") {
		return "", status.Error(codes.InvalidArgument, "valid email address is required")
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || strings.ToLower(strings.TrimSpace(parsed.Address)) != trimmed {
		return "", status.Error(codes.InvalidArgument, "valid email address is required")
	}
	local, domain, ok := strings.Cut(trimmed, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", status.Error(codes.InvalidArgument, "valid email address is required")
	}
	return trimmed, nil
}

func generateNotificationEmailOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (s *Service) notificationEmailCodeMAC(challengeID, code string) string {
	return s.mac("notification-email-otp:" + challengeID + ":" + code)
}

func (s *Service) lookupVerifiedNotificationEmail(ctx context.Context, actorID string) (string, bool, error) {
	if s == nil || s.DB == nil || strings.TrimSpace(actorID) == "" {
		return "", false, nil
	}
	var email string
	err := s.DB.QueryRowContext(ctx, `
		SELECT email
		FROM tenant.user_notification_emails
		WHERE actor_id=$1`, actorID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, persistence(err)
	}
	cleaned := strings.ToLower(strings.TrimSpace(email))
	if cleaned == "" {
		return "", false, nil
	}
	return cleaned, true, nil
}

func (s *Service) readNotificationEmailState(ctx context.Context, actorID string, now time.Time) (*api.NotificationEmailState, error) {
	out := &api.NotificationEmailState{
		MailerConfigured: s.notificationEmailMailer != nil,
	}
	var verifiedEmail string
	var verifiedAt time.Time
	err := s.DB.QueryRowContext(ctx, `
		SELECT email, verified_at
		FROM tenant.user_notification_emails
		WHERE actor_id=$1`, actorID).Scan(&verifiedEmail, &verifiedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, persistence(err)
	}
	if err == nil && strings.TrimSpace(verifiedEmail) != "" {
		out.Email = verifiedEmail
		out.Verified = true
		out.VerifiedAt = timestamppb.New(verifiedAt.UTC())
	}

	var pendingEmail string
	var pendingExpiresAt time.Time
	pendErr := s.DB.QueryRowContext(ctx, `
		SELECT email, expires_at
		FROM tenant.notification_email_challenges
		WHERE actor_id=$1 AND consumed_at IS NULL AND expires_at > $2 AND attempts < max_attempts
		ORDER BY created_at DESC
		LIMIT 1`, actorID, now).Scan(&pendingEmail, &pendingExpiresAt)
	if pendErr != nil && !errors.Is(pendErr, sql.ErrNoRows) {
		return nil, persistence(pendErr)
	}
	if pendErr == nil && strings.TrimSpace(pendingEmail) != "" {
		out.PendingEmail = pendingEmail
		out.PendingExpiresAt = timestamppb.New(pendingExpiresAt.UTC())
	}
	return out, nil
}

// GetNotificationEmail returns the signed-in user's verified notification email
// and any active verification challenge without exposing verification secrets.
func (s *Service) GetNotificationEmail(ctx context.Context, r *api.GetNotificationEmailRpcRequest) (*api.NotificationEmailState, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	return s.readNotificationEmailState(ctx, session.GetActorId(), time.Now().UTC())
}

// StartNotificationEmailVerification dispatches a 6-digit single-use OTP to the
// requested notification email address for the signed-in user.
func (s *Service) StartNotificationEmailVerification(ctx context.Context, r *api.StartNotificationEmailVerificationRpcRequest) (*api.NotificationEmailState, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	if s.notificationEmailMailer == nil {
		return nil, status.Error(codes.FailedPrecondition, "notification_email_mailer_unconfigured")
	}
	targetEmail, err := normalizeNotificationEmailAddress(r.GetBody().GetEmail())
	if err != nil {
		return nil, err
	}

	code, err := generateNotificationEmailOTP()
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate verification code")
	}
	challengeID := randomID()
	codeHash := s.notificationEmailCodeMAC(challengeID, code)

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, persistence(err)
	}
	defer tx.Rollback()

	// Reserve a send under one short, cross-replica lock so concurrent actors
	// cannot both spend the last slot. Failed sends still count as attempts.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tenant:notification_email_quota',0))`); err != nil {
		return nil, persistence(err)
	}
	now := time.Now().UTC()
	var recentCount, dailyActorCount, dailyGlobalCount int
	var latestCreatedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE actor_id=$1 AND created_at > $2),
		       MAX(created_at) FILTER (WHERE actor_id=$1 AND created_at > $2),
		       COUNT(*) FILTER (WHERE actor_id=$1),
		       COUNT(*)
		FROM tenant.notification_email_challenges
		WHERE created_at > $3`,
		session.GetActorId(), now.Add(-notificationEmailWindowDuration), now.Add(-24*time.Hour),
	).Scan(&recentCount, &latestCreatedAt, &dailyActorCount, &dailyGlobalCount); err != nil {
		return nil, persistence(err)
	}
	if err := s.notificationEmailQuota.check(dailyActorCount, dailyGlobalCount); err != nil {
		return nil, err
	}
	if latestCreatedAt.Valid && now.Sub(latestCreatedAt.Time) < notificationEmailResendCooldown {
		return nil, status.Error(codes.ResourceExhausted, "please wait before requesting another verification code")
	}
	if recentCount >= notificationEmailMaxWindowRequests {
		return nil, status.Error(codes.ResourceExhausted, "too many verification code requests")
	}
	expiresAt := now.Add(notificationEmailChallengeTTL)
	if _, err := tx.ExecContext(ctx, `
		UPDATE tenant.notification_email_challenges
		SET consumed_at=$2
		WHERE actor_id=$1 AND consumed_at IS NULL`, session.GetActorId(), now); err != nil {
		return nil, persistence(err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tenant.notification_email_challenges
			(id, actor_id, email, code_hash, attempts, max_attempts, expires_at, created_at)
		VALUES ($1, $2, $3, $4, 0, $5, $6, $7)`,
		challengeID, session.GetActorId(), targetEmail, codeHash, notificationEmailMaxAttempts, expiresAt, now,
	); err != nil {
		return nil, persistence(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	if err := s.notificationEmailMailer.SendVerificationCode(ctx, targetEmail, code, notificationEmailChallengeTTL); err != nil {
		// The SMTP failure may itself be caused by request cancellation.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, cleanupErr := s.DB.ExecContext(cleanupCtx, `
			UPDATE tenant.notification_email_challenges SET consumed_at=$1
			WHERE id=$2 AND consumed_at IS NULL`, time.Now().UTC(), challengeID); cleanupErr != nil {
			slog.Warn("failed to consume unsent notification email challenge", "error", cleanupErr)
		}
		return nil, status.Errorf(codes.Unavailable, "failed to send verification email: %v", err)
	}
	return s.readNotificationEmailState(ctx, session.GetActorId(), now)
}

// ConfirmNotificationEmailVerification verifies the user's OTP and binds the
// verified notification email to their OPL Cloud account.
func (s *Service) ConfirmNotificationEmailVerification(ctx context.Context, r *api.ConfirmNotificationEmailVerificationRpcRequest) (*api.NotificationEmailState, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(r.GetBody().GetCode())
	if len(code) != 6 {
		return nil, status.Error(codes.InvalidArgument, "6-digit verification code is required")
	}
	for _, ch := range code {
		if ch < '0' || ch > '9' {
			return nil, status.Error(codes.InvalidArgument, "6-digit verification code is required")
		}
	}

	now := time.Now().UTC()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistence(err)
	}
	defer func() { _ = tx.Rollback() }()

	var challengeID, email, expectedHash string
	var attempts, maxAttempts int
	var expiresAt time.Time
	scanErr := tx.QueryRowContext(ctx, `
		SELECT id, email, code_hash, attempts, max_attempts, expires_at
		FROM tenant.notification_email_challenges
		WHERE actor_id=$1 AND consumed_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
		FOR UPDATE`, session.GetActorId()).
		Scan(&challengeID, &email, &expectedHash, &attempts, &maxAttempts, &expiresAt)
	if errors.Is(scanErr, sql.ErrNoRows) {
		return nil, status.Error(codes.FailedPrecondition, "no active verification challenge")
	}
	if scanErr != nil {
		return nil, persistence(scanErr)
	}
	if !expiresAt.After(now) {
		_, _ = tx.ExecContext(ctx, `UPDATE tenant.notification_email_challenges SET consumed_at=$2 WHERE id=$1`, challengeID, now)
		_ = tx.Commit()
		return nil, status.Error(codes.FailedPrecondition, "verification code expired")
	}
	if attempts >= maxAttempts {
		return nil, status.Error(codes.ResourceExhausted, "verification code attempt limit exceeded")
	}

	actualHash := s.notificationEmailCodeMAC(challengeID, code)
	if subtle.ConstantTimeCompare([]byte(expectedHash), []byte(actualHash)) != 1 {
		nextAttempts := attempts + 1
		if _, err := tx.ExecContext(ctx, `
			UPDATE tenant.notification_email_challenges
			SET attempts=$2, consumed_at=CASE WHEN $2 >= max_attempts THEN $3::timestamptz ELSE NULL END
			WHERE id=$1`, challengeID, nextAttempts, now); err != nil {
			return nil, persistence(err)
		}
		if err := tx.Commit(); err != nil {
			return nil, persistence(err)
		}
		if nextAttempts >= maxAttempts {
			return nil, status.Error(codes.ResourceExhausted, "verification code attempt limit exceeded")
		}
		return nil, status.Error(codes.InvalidArgument, "invalid verification code")
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE tenant.notification_email_challenges
		SET consumed_at=$2
		WHERE actor_id=$1 AND consumed_at IS NULL`, session.GetActorId(), now); err != nil {
		return nil, persistence(err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tenant.user_notification_emails (actor_id, email, verified_at, updated_at)
		VALUES ($1, $2, $3, $3)
		ON CONFLICT (actor_id) DO UPDATE SET
			email = EXCLUDED.email,
			verified_at = EXCLUDED.verified_at,
			updated_at = EXCLUDED.updated_at`,
		session.GetActorId(), email, now,
	); err != nil {
		return nil, persistence(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	return s.readNotificationEmailState(ctx, session.GetActorId(), now)
}

// DeleteNotificationEmail unbinds any verified or pending notification email
// for the signed-in user.
func (s *Service) DeleteNotificationEmail(ctx context.Context, r *api.DeleteNotificationEmailRpcRequest) (*emptypb.Empty, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	session, _, _, err := s.session(ctx, r.GetContext().GetSessionId())
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, persistence(err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM tenant.user_notification_emails WHERE actor_id=$1`, session.GetActorId()); err != nil {
		return nil, persistence(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tenant.notification_email_challenges SET consumed_at=$2 WHERE actor_id=$1 AND consumed_at IS NULL`, session.GetActorId(), now); err != nil {
		return nil, persistence(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, persistence(err)
	}
	return &emptypb.Empty{}, nil
}
