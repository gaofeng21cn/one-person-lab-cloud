package identity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	maxPushDevicesPerActor = 20
	maxPushDeviceNameRunes = 60
)

var pushDeviceIDPattern = regexp.MustCompile(`^[0-9A-Za-z._-]{1,64}$`)

func validatePushDeviceID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !pushDeviceIDPattern.MatchString(id) {
		return "", status.Error(codes.InvalidArgument, "valid device_id is required")
	}
	return id, nil
}

func sanitizePushDeviceName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "OPL Link iPhone"
	}
	if utf8.RuneCountInString(trimmed) <= maxPushDeviceNameRunes {
		return trimmed
	}
	return string([]rune(trimmed)[:maxPushDeviceNameRunes])
}

func validateAPNsToken(raw string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if len(norm) < 32 || len(norm) > 512 || len(norm)%2 != 0 {
		return "", status.Error(codes.InvalidArgument, "valid hex apns_token is required")
	}
	if _, err := hex.DecodeString(norm); err != nil {
		return "", status.Error(codes.InvalidArgument, "valid hex apns_token is required")
	}
	return norm, nil
}

func validateX25519PublicKeyBase64(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", status.Error(codes.InvalidArgument, "32-byte X25519 public_key is required")
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		decoded, err := enc.DecodeString(trimmed)
		if err == nil && len(decoded) == 32 {
			return base64.StdEncoding.EncodeToString(decoded), nil
		}
	}
	return "", status.Error(codes.InvalidArgument, "32-byte base64 X25519 public_key is required")
}

func (s *Service) resolveActorIDForGatewayUser(ctx context.Context, user GatewayIdentity) (string, error) {
	if user.ID <= 0 || strings.TrimSpace(user.Email) == "" {
		return "", status.Error(codes.Unauthenticated, "Gateway identity rejected")
	}
	subID := strconv.FormatInt(user.ID, 10)
	if s.GatewayStore != nil && s.GatewayStore.DB() != nil {
		var mappedActorID string
		err := s.GatewayStore.DB().QueryRowContext(ctx, `
			SELECT actor_id
			FROM gateway.identity_mappings
			WHERE sub2api_user_id=$1 AND revoked_at IS NULL
			ORDER BY updated_at DESC
			LIMIT 1`, subID).Scan(&mappedActorID)
		if err == nil && strings.TrimSpace(mappedActorID) != "" {
			if _, bindErr := s.GatewayStore.ReadUserExternalBinding(ctx, mappedActorID); bindErr != nil && status.Code(bindErr) == codes.FailedPrecondition {
				return "", status.Error(codes.PermissionDenied, "service_not_entitled")
			}
			return mappedActorID, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", status.Error(codes.Unavailable, "Gateway User binding persistence unavailable")
		}
		if _, bindErr := s.GatewayStore.ReadUserExternalBinding(ctx, subID); bindErr != nil {
			switch status.Code(bindErr) {
			case codes.NotFound:
			case codes.FailedPrecondition:
				return "", status.Error(codes.PermissionDenied, "service_not_entitled")
			default:
				return "", status.Error(codes.Unavailable, "Gateway User binding persistence unavailable")
			}
		}
	}
	return subID, nil
}

func (s *Service) authenticatePushDeviceBearer(ctx context.Context, rawBearer string, now time.Time) (string, string, error) {
	bearer := strings.TrimSpace(rawBearer)
	if bearer == "" {
		return "", "", status.Error(codes.Unauthenticated, "Bearer token required")
	}
	if p := s.oidcProvider; p != nil && p.backend != nil {
		if tokenRec, found, err := p.backend.LookupAccessToken(ctx, hash(bearer), now); err != nil {
			return "", "", status.Error(codes.Unavailable, "failed to verify access token")
		} else if found {
			client, ok, lookupErr := s.lookupActiveOIDCClient(ctx, tokenRec.ClientID, now)
			if lookupErr != nil {
				return "", "", lookupErr
			}
			if !ok {
				return "", "", status.Error(codes.Unauthenticated, "invalid_token")
			}
			profile, active, profErr := p.backend.ResolveSubjectByActorID(ctx, tokenRec.ActorID)
			if profErr != nil {
				return "", "", status.Error(codes.Unavailable, "failed to verify subject status")
			}
			if !active || profile.ActorID != tokenRec.ActorID {
				return "", "", status.Error(codes.Unauthenticated, "invalid_token")
			}
			if client.ServiceID != "" {
				allowed, _, _, admErr := p.backend.EvaluateServiceAdmission(ctx, profile.ActorID, profile.Email, client.ServiceID, now)
				if admErr != nil {
					return "", "", admErr
				}
				if !allowed {
					return "", "", status.Error(codes.Unauthenticated, "invalid_token")
				}
			}
			return strconv.FormatInt(profile.ActorID, 10), strings.TrimSpace(tokenRec.SessionID), nil
		}
	}
	if s.Gateway == nil {
		return "", "", status.Error(codes.Unauthenticated, "Gateway credentials rejected")
	}
	user, err := s.Gateway.AuthenticateBearer(ctx, bearer)
	if err != nil {
		return "", "", err
	}
	actorID, err := s.resolveActorIDForGatewayUser(ctx, user)
	return actorID, "", err
}

func (s *Service) resolveActorByEmailForPushDevices(ctx context.Context, rawEmail string) (string, string, error) {
	normEmail, err := normalizeNotificationEmailAddress(rawEmail)
	if err != nil {
		return "", "", err
	}
	if s.Gateway != nil && s.Gateway.DirectoryConfigured() {
		gwUser, gwErr := s.Gateway.UserByEmail(ctx, normEmail)
		if gwErr != nil {
			if errors.Is(gwErr, ErrGatewayAccountUnknown) || status.Code(gwErr) == codes.NotFound {
				return "", "", status.Error(codes.NotFound, "account not found")
			}
			return "", "", gwErr
		}
		if gwUser.Status != "active" {
			return "", "", status.Error(codes.FailedPrecondition, "target account is not active")
		}
		actorID, mapErr := s.resolveActorIDForGatewayUser(ctx, gwUser)
		if mapErr != nil {
			return "", "", mapErr
		}
		canonical := strings.ToLower(strings.TrimSpace(gwUser.Email))
		if canonical == "" {
			canonical = normEmail
		}
		return actorID, canonical, nil
	}
	if s.DB != nil {
		row, found, custErr := s.readCustomerAccountByEmail(ctx, normEmail)
		if custErr != nil {
			return "", "", custErr
		}
		if found {
			return row.ActorID, strings.ToLower(strings.TrimSpace(row.Email)), nil
		}
	}
	return "", "", status.Error(codes.NotFound, "account not found")
}

func (s *Service) listPushDevicesForActor(ctx context.Context, actorID string) ([]*api.ClientPushDevice, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT device_id, name, apns_token, public_key, sandbox, updated_at
		FROM tenant.user_push_devices
		WHERE actor_id=$1
		ORDER BY updated_at DESC, device_id ASC`, actorID)
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	devices := make([]*api.ClientPushDevice, 0, 4)
	for rows.Next() {
		var item api.ClientPushDevice
		var updatedAt time.Time
		if scanErr := rows.Scan(&item.DeviceId, &item.Name, &item.ApnsToken, &item.PublicKey, &item.Sandbox, &updatedAt); scanErr != nil {
			return nil, persistence(scanErr)
		}
		item.UpdatedAt = timestamppb.New(updatedAt.UTC())
		devices = append(devices, &item)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, persistence(rowsErr)
	}
	return devices, nil
}

// UpsertClientPushDevice registers or refreshes a companion mobile device's APNs
// token and HPKE X25519 public key under the authenticated OPL account.
func (s *Service) UpsertClientPushDevice(ctx context.Context, r *api.UpsertClientPushDeviceRpcRequest) (*api.ClientPushDevice, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "companion_service_grants"); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	now := time.Now().UTC()
	actorID, sessionID, err := s.authenticatePushDeviceBearer(ctx, r.GetBearerToken(), now)
	if err != nil {
		return nil, err
	}
	body := r.GetBody()
	if body == nil {
		return nil, status.Error(codes.InvalidArgument, "push device body is required")
	}
	deviceID, err := validatePushDeviceID(body.GetDeviceId())
	if err != nil {
		return nil, err
	}
	apnsToken, err := validateAPNsToken(body.GetApnsToken())
	if err != nil {
		return nil, err
	}
	publicKey, err := validateX25519PublicKeyBase64(body.GetPublicKey())
	if err != nil {
		return nil, err
	}
	deviceName := sanitizePushDeviceName(body.GetName())
	sandbox := body.GetSandbox()

	var otherCount int
	if err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM tenant.user_push_devices
		WHERE actor_id=$1 AND device_id<>$2`, actorID, deviceID).Scan(&otherCount); err != nil {
		return nil, persistence(err)
	}
	if otherCount >= maxPushDevicesPerActor {
		return nil, status.Error(codes.ResourceExhausted, "push device limit reached for account")
	}

	var updatedAt time.Time
	if err := s.DB.QueryRowContext(ctx, `
		INSERT INTO tenant.user_push_devices (actor_id, device_id, name, apns_token, public_key, sandbox, session_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
		ON CONFLICT (actor_id, device_id) DO UPDATE SET
			name = EXCLUDED.name,
			apns_token = EXCLUDED.apns_token,
			public_key = EXCLUDED.public_key,
			sandbox = EXCLUDED.sandbox,
			session_id = EXCLUDED.session_id,
			updated_at = EXCLUDED.updated_at
		RETURNING updated_at`,
		actorID, deviceID, deviceName, apnsToken, publicKey, sandbox, nullString(sessionID), now,
	).Scan(&updatedAt); err != nil {
		return nil, persistence(err)
	}

	return &api.ClientPushDevice{
		DeviceId:  deviceID,
		Name:      deviceName,
		ApnsToken: apnsToken,
		PublicKey: publicKey,
		Sandbox:   sandbox,
		UpdatedAt: timestamppb.New(updatedAt.UTC()),
	}, nil
}

// DeleteClientPushDevice removes one registered push device target for the authenticated account.
func (s *Service) DeleteClientPushDevice(ctx context.Context, r *api.DeleteClientPushDeviceRpcRequest) (*emptypb.Empty, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "companion_service_grants"); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	actorID, _, err := s.authenticatePushDeviceBearer(ctx, r.GetBearerToken(), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	deviceID, err := validatePushDeviceID(r.GetDeviceId())
	if err != nil {
		return nil, err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM tenant.user_push_devices WHERE actor_id=$1 AND device_id=$2`, actorID, deviceID); err != nil {
		return nil, persistence(err)
	}
	return &emptypb.Empty{}, nil
}

// ListOIDCPushDevices returns registered OPL Link push devices for the OIDC
// token owner, or for a target account email when requested by a platform admin.
func (s *Service) ListOIDCPushDevices(ctx context.Context, r *api.ListOIDCPushDevicesRpcRequest) (*api.OIDCPushDevicesResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "oidc_provider"); err != nil {
		return nil, err
	}
	p := s.oidcProvider
	if p == nil || p.backend == nil {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	if s.DB == nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity persistence unavailable")
	}
	rawToken := strings.TrimSpace(r.GetAccessToken())
	if rawToken == "" {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	now := time.Now().UTC()
	tokenRec, found, err := p.backend.LookupAccessToken(ctx, hash(rawToken), now)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "failed to read access token")
	}
	if !found {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	client, ok, lookupErr := s.lookupActiveOIDCClient(ctx, tokenRec.ClientID, now)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	profile, active, err := p.backend.ResolveSubjectByActorID(ctx, tokenRec.ActorID)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "failed to verify subject status")
	}
	if !active || profile.ActorID != tokenRec.ActorID {
		return nil, status.Error(codes.Unauthenticated, "invalid_token")
	}
	if client.ServiceID != "" {
		allowed, _, _, admErr := p.backend.EvaluateServiceAdmission(ctx, profile.ActorID, profile.Email, client.ServiceID, now)
		if admErr != nil {
			return nil, admErr
		}
		if !allowed {
			return nil, status.Error(codes.Unauthenticated, "invalid_token")
		}
	}

	callerActorID := strconv.FormatInt(profile.ActorID, 10)
	callerEmail := strings.ToLower(strings.TrimSpace(profile.Email))
	targetActorID := callerActorID
	targetEmail := callerEmail

	requestedEmail := strings.TrimSpace(r.GetTargetEmail())
	if requestedEmail != "" {
		normRequested, normErr := normalizeNotificationEmailAddress(requestedEmail)
		if normErr != nil {
			return nil, normErr
		}
		if normRequested != callerEmail {
			isAdmin, adminErr := s.isPlatformAdmin(ctx, callerActorID)
			if adminErr != nil {
				return nil, adminErr
			}
			if !isAdmin {
				return nil, status.Error(codes.PermissionDenied, "platform administrator privilege required to read another account's push devices")
			}
			resolvedActor, resolvedEmail, resErr := s.resolveActorByEmailForPushDevices(ctx, normRequested)
			if resErr != nil {
				return nil, resErr
			}
			targetActorID = resolvedActor
			targetEmail = resolvedEmail
		}
	}

	devices, err := s.listPushDevicesForActor(ctx, targetActorID)
	if err != nil {
		return nil, err
	}
	return &api.OIDCPushDevicesResponse{
		ActorId: targetActorID,
		Email:   targetEmail,
		Devices: devices,
	}, nil
}
