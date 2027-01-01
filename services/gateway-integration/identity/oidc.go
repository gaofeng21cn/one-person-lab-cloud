package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

const (
	oidcAuthCodeTTL     = 5 * time.Minute
	oidcIDTokenTTL      = 5 * time.Minute
	oidcAccessTokenTTL  = 1 * time.Hour
	oidcRefreshTokenTTL = 30 * 24 * time.Hour
)

var (
	oidcPKCEPattern     = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)
	oidcHexSHA256Regexp = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// OIDCClientConfig defines one relying party admitted by OPL_OIDC_CLIENTS_JSON.
type OIDCClientConfig struct {
	ClientID           string     `json:"client_id"`
	DisplayName        string     `json:"display_name,omitempty"`
	ClientSecret       string     `json:"client_secret,omitempty"`
	ClientSecretSHA256 string     `json:"client_secret_sha256,omitempty"`
	RedirectURIs       []string   `json:"redirect_uris"`
	Scopes             []string   `json:"scopes"`
	ServiceID          string     `json:"service_id"`
	Public             bool       `json:"public"`
	RegistrationSource string     `json:"-"`
	OwnerActorID       string     `json:"-"`
	Enabled            *bool      `json:"enabled,omitempty"`
	ConfigSource       string     `json:"-"`
	ExpiresAt          *time.Time `json:"-"`
	LastUsedAt         *time.Time `json:"-"`
	UpdatedBy          string     `json:"-"`
	UpdatedAt          time.Time  `json:"-"`
}

// OIDCAuthCodeRecord represents one stored single-use OIDC authorization code.
type OIDCAuthCodeRecord struct {
	CodeHash            string
	ClientID            string
	ActorID             int64
	RedirectURI         string
	Scope               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	SessionID           string
	ExpiresAt           time.Time
}

// OIDCAccessTokenRecord represents one stored OIDC opaque access token.
type OIDCAccessTokenRecord struct {
	TokenHash string
	ClientID  string
	ActorID   int64
	Scope     string
	SessionID string
	ExpiresAt time.Time
}

// OIDCRefreshTokenRecord represents one stored OAuth 2.1 rotating refresh token.
type OIDCRefreshTokenRecord struct {
	TokenHash string
	FamilyID  string
	ClientID  string
	ActorID   int64
	Scope     string
	SessionID string
	ExpiresAt time.Time
}

// OIDCSubjectProfile carries verified identity claims for one OPL Cloud actor.
type OIDCSubjectProfile struct {
	ActorID                   int64
	Email                     string
	NotificationEmail         string
	NotificationEmailVerified bool
	Name                      string
	PreferredUsername         string
}

// OIDCBackend abstracts OIDC persistence and subject/entitlement resolution so
// production uses PostgreSQL (tenant schema) while unit and E2E tests can run
// the exact same OIDC protocol engine in-process without external mocks.
type OIDCBackend interface {
	SaveAuthCode(ctx context.Context, rec OIDCAuthCodeRecord) error
	ConsumeAuthCode(ctx context.Context, codeHash string, now time.Time) (OIDCAuthCodeRecord, bool, error)
	SaveAccessToken(ctx context.Context, rec OIDCAccessTokenRecord) error
	LookupAccessToken(ctx context.Context, tokenHash string, now time.Time) (OIDCAccessTokenRecord, bool, error)
	SaveRefreshToken(ctx context.Context, rec OIDCRefreshTokenRecord) error
	ConsumeRefreshToken(ctx context.Context, tokenHash string, now time.Time) (OIDCRefreshTokenRecord, bool, error)
	ResolveSessionSubject(ctx context.Context, rawSessionCookie string) (sessionRef string, profile OIDCSubjectProfile, ok bool, err error)
	ResolveSubjectByActorID(ctx context.Context, actorID int64) (OIDCSubjectProfile, bool, error)
	EvaluateServiceAdmission(ctx context.Context, actorID int64, email, serviceID string, now time.Time) (allowed bool, role string, limits map[string]any, err error)
}

// OIDCProvider signs RS256 ID tokens, serves JWKS, and executes OIDC 1.0 flows.
type OIDCProvider struct {
	priv      *rsa.PrivateKey
	kid       string
	issuer    string
	extraJWKs []*api.OIDCJWK
	clients   map[string]OIDCClientConfig
	backend   OIDCBackend
}

type additionalOIDCPublicKeyEntry struct {
	Kid       string `json:"kid"`
	Kty       string `json:"kty"`
	N         string `json:"n"`
	E         string `json:"e"`
	PublicKey string `json:"public_key"`
}

func isNativeCustomOIDCRedirectURI(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw || len(trimmed) > 512 || strings.Contains(trimmed, "*") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if u.Host != "oauth" || u.Path != "/callback" {
		return false
	}
	return u.Scheme == "opllink" || u.Scheme == "cn.onepersonlab.opl.link"
}

func validOIDCRedirectURI(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw || len(trimmed) > 512 {
		return false
	}
	if strings.Contains(trimmed, "*") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		return host == "127.0.0.1" || host == "localhost"
	}
	return false
}

func validOIDCRedirectURIForClient(raw string, public bool) bool {
	if validOIDCRedirectURI(raw) {
		return true
	}
	return public && isNativeCustomOIDCRedirectURI(raw)
}

// ParseOIDCClientsJSON validates and normalizes OPL_OIDC_CLIENTS_JSON.
func ParseOIDCClientsJSON(raw string) (map[string]OIDCClientConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]OIDCClientConfig{}, nil
	}
	var list []OIDCClientConfig
	if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
		return nil, fmt.Errorf("invalid OPL_OIDC_CLIENTS_JSON: %w", err)
	}
	clients := make(map[string]OIDCClientConfig, len(list))
	for _, item := range list {
		id := strings.TrimSpace(item.ClientID)
		if id == "" || len(id) > 128 || id != item.ClientID {
			return nil, fmt.Errorf("invalid OIDC client_id %q", item.ClientID)
		}
		if _, dup := clients[id]; dup {
			return nil, fmt.Errorf("duplicate OIDC client_id %q", id)
		}
		if len(item.RedirectURIs) == 0 {
			return nil, fmt.Errorf("OIDC client %q requires at least one redirect_uri", id)
		}
		redirects := make([]string, 0, len(item.RedirectURIs))
		for _, uri := range item.RedirectURIs {
			if !validOIDCRedirectURIForClient(uri, item.Public) {
				if !item.Public && isNativeCustomOIDCRedirectURI(uri) {
					return nil, fmt.Errorf("confidential OIDC client %q cannot use native custom-scheme redirect_uri %q", id, uri)
				}
				return nil, fmt.Errorf("OIDC client %q has invalid redirect_uri %q", id, uri)
			}
			if !slices.Contains(redirects, uri) {
				redirects = append(redirects, uri)
			}
		}
		scopes := make([]string, 0, len(item.Scopes))
		for _, sc := range item.Scopes {
			s := strings.TrimSpace(sc)
			if s != "" && !slices.Contains(scopes, s) {
				scopes = append(scopes, s)
			}
		}
		if len(scopes) == 0 {
			scopes = []string{"openid", "profile", "email"}
		}
		serviceID := strings.TrimSpace(item.ServiceID)
		if serviceID != "" && !serviceIDPattern.MatchString(serviceID) {
			return nil, fmt.Errorf("OIDC client %q has invalid service_id %q", id, serviceID)
		}
		secretHash := strings.ToLower(strings.TrimSpace(item.ClientSecretSHA256))
		if secretHash != "" && !oidcHexSHA256Regexp.MatchString(secretHash) {
			return nil, fmt.Errorf("OIDC client %q client_secret_sha256 must be 64 hex characters", id)
		}
		if secretHash == "" && item.ClientSecret != "" {
			secretHash = hash(item.ClientSecret)
		}
		item.ClientSecret = ""
		if !item.Public && secretHash == "" {
			return nil, fmt.Errorf("confidential OIDC client %q requires client_secret_sha256 (or client_secret)", id)
		}
		clients[id] = OIDCClientConfig{
			ClientID:           id,
			DisplayName:        strings.TrimSpace(item.DisplayName),
			ClientSecretSHA256: secretHash,
			RedirectURIs:       redirects,
			Scopes:             scopes,
			ServiceID:          serviceID,
			Public:             item.Public,
			Enabled:            item.Enabled,
		}
	}
	return clients, nil
}

func parseRSAPrivateKeyPEM(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(raw)))
	if block == nil {
		return nil, errors.New("invalid PEM block for OIDC RSA signing private key")
	}
	var rsaKey *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS1 RSA private key: %w", err)
		}
		rsaKey = parsed
	default:
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			pkcs1, err2 := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err2 != nil {
				return nil, fmt.Errorf("parse PKCS8 RSA private key: %w", err)
			}
			rsaKey = pkcs1
		} else {
			typed, ok := parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("OIDC signing private key must be RSA")
			}
			rsaKey = typed
		}
	}
	if rsaKey.N == nil || rsaKey.N.BitLen() < 2048 {
		return nil, errors.New("OIDC RSA signing key must be at least 2048 bits")
	}
	if err := rsaKey.Validate(); err != nil {
		return nil, fmt.Errorf("invalid RSA signing key: %w", err)
	}
	return rsaKey, nil
}

func rsaPublicJWK(pub *rsa.PublicKey, kid string) (*api.OIDCJWK, error) {
	if pub == nil || pub.N == nil || pub.N.BitLen() < 2048 || pub.E <= 0 {
		return nil, errors.New("OIDC RSA public key must be at least 2048 bits")
	}
	nBytes := pub.N.Bytes()
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	resolvedKid := strings.TrimSpace(kid)
	if resolvedKid == "" {
		spki, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(spki)
		resolvedKid = "opl-oidc-" + hex.EncodeToString(sum[:6])
	}
	return &api.OIDCJWK{
		Kty: "RSA",
		Alg: "RS256",
		Use: "sig",
		Kid: resolvedKid,
		N:   base64.RawURLEncoding.EncodeToString(nBytes),
		E:   base64.RawURLEncoding.EncodeToString(eBytes),
	}, nil
}

func parseAdditionalOIDCPublicKeys(raw string) ([]*api.OIDCJWK, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var entries []additionalOIDCPublicKeyEntry
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
			return nil, fmt.Errorf("invalid OPL_OIDC_ADDITIONAL_PUBLIC_KEYS JSON: %w", err)
		}
		out := make([]*api.OIDCJWK, 0, len(entries))
		for _, item := range entries {
			if strings.TrimSpace(item.PublicKey) != "" {
				jwk, err := parseSingleRSAPublicPEM(item.PublicKey, item.Kid)
				if err != nil {
					return nil, err
				}
				out = append(out, jwk)
				continue
			}
			if strings.ToUpper(strings.TrimSpace(item.Kty)) != "RSA" || strings.TrimSpace(item.N) == "" || strings.TrimSpace(item.E) == "" {
				return nil, errors.New("additional OIDC JWK entry requires public_key PEM or RSA n/e")
			}
			nBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(item.N))
			if err != nil {
				return nil, fmt.Errorf("decode additional OIDC JWK n: %w", err)
			}
			eBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(item.E))
			if err != nil || len(eBytes) == 0 || len(eBytes) > 4 {
				return nil, errors.New("invalid additional OIDC JWK exponent")
			}
			eBig := new(big.Int).SetBytes(eBytes)
			if !eBig.IsInt64() || eBig.Int64() < 3 || eBig.Int64() > (1<<31-1) || eBig.Int64()%2 == 0 {
				return nil, errors.New("invalid additional OIDC JWK exponent")
			}
			eVal := int(eBig.Int64())
			pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: eVal}
			jwk, err := rsaPublicJWK(pub, item.Kid)
			if err != nil {
				return nil, err
			}
			out = append(out, jwk)
		}
		return out, nil
	}

	rest := []byte(trimmed)
	var out []*api.OIDCJWK
	for len(strings.TrimSpace(string(rest))) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("invalid PEM block in OPL_OIDC_ADDITIONAL_PUBLIC_KEYS")
		}
		pub, err := parseRSAPublicDER(block)
		if err != nil {
			return nil, err
		}
		jwk, err := rsaPublicJWK(pub, "")
		if err != nil {
			return nil, err
		}
		out = append(out, jwk)
	}
	return out, nil
}

func parseSingleRSAPublicPEM(raw, kid string) (*api.OIDCJWK, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(raw)))
	if block == nil {
		return nil, errors.New("invalid PEM block for additional OIDC RSA public key")
	}
	pub, err := parseRSAPublicDER(block)
	if err != nil {
		return nil, err
	}
	return rsaPublicJWK(pub, kid)
}

func parseRSAPublicDER(block *pem.Block) (*rsa.PublicKey, error) {
	if block.Type == "RSA PUBLIC KEY" {
		return x509.ParsePKCS1PublicKey(block.Bytes)
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKIX RSA public key: %w", err)
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("OIDC additional public key must be RSA")
	}
	return pub, nil
}

// NewOIDCProvider constructs a standard RS256 OIDC 1.0 provider.
func NewOIDCProvider(privateKeyPEM, kidRaw, issuerRaw, additionalPublicKeysRaw string, clients map[string]OIDCClientConfig, backend OIDCBackend) (*OIDCProvider, error) {
	priv, err := parseRSAPrivateKeyPEM(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	issuer := strings.TrimRight(strings.TrimSpace(issuerRaw), "/")
	if !validGrantIssuerOrigin(issuer) {
		return nil, errors.New("OPL_PUBLIC_URL must be a canonical HTTPS origin (or loopback HTTP origin) for OIDC issuer")
	}
	activeJWK, err := rsaPublicJWK(&priv.PublicKey, kidRaw)
	if err != nil {
		return nil, err
	}
	extras, err := parseAdditionalOIDCPublicKeys(additionalPublicKeysRaw)
	if err != nil {
		return nil, err
	}
	copiedClients := make(map[string]OIDCClientConfig, len(clients))
	for k, v := range clients {
		copiedClients[k] = v
	}
	return &OIDCProvider{
		priv:      priv,
		kid:       activeJWK.GetKid(),
		issuer:    issuer,
		extraJWKs: extras,
		clients:   copiedClients,
		backend:   backend,
	}, nil
}

// ConfigureOIDCFromEnv loads optional OIDC IdP settings from environment variables.
// When no signing key is configured, nil is returned so OIDC endpoints fail closed
// with 503 oidc_unconfigured while leaving existing Cloud features unaffected.
func ConfigureOIDCFromEnv(getenv func(string) string) (*OIDCProvider, error) {
	clients, err := ParseOIDCClientsJSON(getenv("OPL_OIDC_CLIENTS_JSON"))
	if err != nil {
		return nil, err
	}
	privateKey := strings.TrimSpace(getenv("OPL_OIDC_SIGNING_PRIVATE_KEY"))
	if privateKey == "" {
		if keyFile := strings.TrimSpace(getenv("OPL_OIDC_SIGNING_PRIVATE_KEY_FILE")); keyFile != "" {
			raw, readErr := os.ReadFile(keyFile)
			if readErr != nil {
				return nil, fmt.Errorf("read OPL_OIDC_SIGNING_PRIVATE_KEY_FILE: %w", readErr)
			}
			privateKey = string(raw)
		}
	}
	if strings.TrimSpace(privateKey) == "" {
		return nil, nil
	}
	return NewOIDCProvider(
		privateKey,
		getenv("OPL_OIDC_SIGNING_KEY_ID"),
		getenv("OPL_PUBLIC_URL"),
		getenv("OPL_OIDC_ADDITIONAL_PUBLIC_KEYS"),
		clients,
		nil,
	)
}

// ConfigureOIDC attaches an OIDCProvider to CloudIdentity, defaulting its persistence
// backend to the Tenant PostgreSQL schema when no explicit backend was injected.
func (s *Service) ConfigureOIDC(provider *OIDCProvider) {
	if provider != nil {
		if provider.backend == nil {
			provider.backend = &postgresOIDCBackend{svc: s}
		} else if mb, ok := provider.backend.(*MemoryOIDCBackend); ok && mb.svc == nil {
			mb.svc = s
		}
	}
	s.oidcProvider = provider
	s.invalidateRuntimeConfigCache()
}

func (p *OIDCProvider) signIDToken(claims map[string]any) (string, error) {
	headerBytes, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": p.kid,
	})
	if err != nil {
		return "", err
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.priv, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (p *OIDCProvider) jwks() (*api.OIDCJWKSResponse, error) {
	primary, err := rsaPublicJWK(&p.priv.PublicKey, p.kid)
	if err != nil {
		return nil, err
	}
	keys := make([]*api.OIDCJWK, 0, 1+len(p.extraJWKs))
	keys = append(keys, primary)
	for _, extra := range p.extraJWKs {
		if extra.GetKid() == p.kid {
			continue
		}
		keys = append(keys, proto.Clone(extra).(*api.OIDCJWK))
	}
	return &api.OIDCJWKSResponse{Keys: keys}, nil
}

func randomURLToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type oidcSessionRefValidator interface {
	IsSessionRefActive(ctx context.Context, sessionRef string, actorID int64) (bool, error)
}

type oidcAuthCodePeeker interface {
	PeekAuthCode(ctx context.Context, codeHash string, now time.Time) (OIDCAuthCodeRecord, bool, error)
}

type oidcClientScopedRefreshBackend interface {
	PeekRefreshTokenForClient(ctx context.Context, tokenHash, clientID string, now time.Time) (OIDCRefreshTokenRecord, bool, error)
	ConsumeRefreshTokenForClient(ctx context.Context, tokenHash, clientID string, now time.Time) (OIDCRefreshTokenRecord, bool, error)
}

type oidcRevocationBackend interface {
	RevokeSessionAuthCodes(ctx context.Context, sessionRef string, now time.Time)
	RevokeActorTokens(ctx context.Context, actorID int64, now time.Time)
}

func oidcScopeHas(scopeRaw, target string) bool {
	return slices.Contains(strings.Fields(scopeRaw), target)
}

func normalizeOIDCScopes(raw string, allowed []string) []string {
	if strings.TrimSpace(raw) == "" {
		return slices.Clone(allowed)
	}
	fields := strings.Fields(strings.TrimSpace(raw))
	var out []string
	for _, f := range fields {
		if len(allowed) > 0 && !slices.Contains(allowed, f) {
			return nil
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// GetOIDCMetadata returns standard OIDC 1.0 Discovery metadata.
func (s *Service) GetOIDCMetadata(ctx context.Context, _ *api.GetOIDCMetadataRpcRequest) (*api.OIDCMetadataResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "oidc_provider"); err != nil {
		return nil, err
	}
	if s.oidcProvider == nil {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	iss := s.oidcProvider.issuer
	dcrEnabled, err := s.hasDCREnabledService(ctx)
	if err != nil {
		return nil, err
	}
	if !dcrEnabled {
		dcrEnabled = false
	}
	if dynamicRegistration, err := s.featureEnabled(ctx, "oidc_dynamic_registration"); err != nil {
		return nil, err
	} else if !dynamicRegistration {
		dcrEnabled = false
	}
	var registrationEndpoint *string
	if dcrEnabled {
		registrationEndpoint = proto.String(iss + "/oauth2/register")
	}
	return &api.OIDCMetadataResponse{
		Issuer:                            iss,
		RegistrationEndpoint:              registrationEndpoint,
		AuthorizationEndpoint:             iss + "/oauth2/authorize",
		TokenEndpoint:                     iss + "/oauth2/token",
		UserinfoEndpoint:                  iss + "/oauth2/userinfo",
		JwksUri:                           iss + "/.well-known/jwks.json",
		ResponseTypesSupported:            []string{"code"},
		SubjectTypesSupported:             []string{"public"},
		IdTokenSigningAlgValuesSupported:  []string{"RS256"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		ScopesSupported:                   []string{"openid", "profile", "email", "offline_access"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post", "none"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		ClaimsSupported: []string{
			"iss", "sub", "aud", "iat", "exp", "nonce",
			"email", "email_verified", "notification_email", "notification_email_verified",
			"name", "preferred_username",
			"opl_role", "opl_limits",
		},
	}, nil
}

// GetOIDCJWKS returns active and rotation-overlap RSA public keys for RS256 ID tokens.
func (s *Service) GetOIDCJWKS(ctx context.Context, _ *api.GetOIDCJWKSRpcRequest) (*api.OIDCJWKSResponse, error) {
	if err := peer(ctx, owneridentity.ConsoleBFF); err != nil {
		return nil, err
	}
	if err := s.requireFeature(ctx, "oidc_provider"); err != nil {
		return nil, err
	}
	if s.oidcProvider == nil {
		return nil, status.Error(codes.FailedPrecondition, "oidc_unconfigured")
	}
	resp, err := s.oidcProvider.jwks()
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to build OIDC JWKS")
	}
	return resp, nil
}

type oidcSlidingSessionBackend interface {
	SlideSessionIfDue(ctx context.Context, sessionRef string, now time.Time) (newExpiresAt time.Time, renewed bool, err error)
}

// AuthorizeOIDCRequest validates client_id, exact redirect_uri, PKCE S256, live session,
// and service_entitlements before issuing a single-use authorization code.
func (s *Service) AuthorizeOIDCRequest(ctx context.Context, r *api.AuthorizeOIDCRequestRpcRequest) (*api.AuthorizeOIDCResponse, error) {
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
	clientID := strings.TrimSpace(r.GetClientId())
	redirectURI := r.GetRedirectUri()
	now := time.Now().UTC()
	client, ok, lookupErr := s.lookupActiveOIDCClient(ctx, clientID, now)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if !ok || !slices.Contains(client.RedirectURIs, redirectURI) {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "invalid_request",
			ErrorDescription: "invalid client_id or redirect_uri",
		}, nil
	}
	if r.GetResponseType() != "code" {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "unsupported_response_type",
			ErrorDescription: "response_type must be code",
		}, nil
	}
	if r.GetCodeChallengeMethod() != "S256" || !oidcPKCEPattern.MatchString(r.GetCodeChallenge()) {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "invalid_request",
			ErrorDescription: "PKCE code_challenge with S256 method is required",
		}, nil
	}
	scopes := normalizeOIDCScopes(r.GetScope(), client.Scopes)
	if scopes == nil {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "invalid_scope",
			ErrorDescription: "scope must match allowed client scopes",
		}, nil
	}
	if strings.EqualFold(strings.TrimSpace(r.GetAccessType()), "offline") &&
		slices.Contains(client.Scopes, "offline_access") &&
		!slices.Contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	if len(r.GetNonce()) > 512 || len(r.GetState()) > 4096 {
		return &api.AuthorizeOIDCResponse{
			ClientValid:      false,
			ErrorCode:        "invalid_request",
			ErrorDescription: "state or nonce exceeds maximum length",
		}, nil
	}

	rawSession := strings.TrimSpace(r.GetSessionId())
	if rawSession == "" {
		return &api.AuthorizeOIDCResponse{
			ClientValid:   true,
			RequiresLogin: true,
		}, nil
	}
	sessionRef, profile, validSession, err := p.backend.ResolveSessionSubject(ctx, rawSession)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "CloudIdentity session lookup unavailable")
	}
	if !validSession || profile.ActorID <= 0 {
		return &api.AuthorizeOIDCResponse{
			ClientValid:   true,
			RequiresLogin: true,
		}, nil
	}
	if slider, ok := p.backend.(oidcSlidingSessionBackend); ok && sessionRef != "" {
		if newExpires, renewed, slideErr := slider.SlideSessionIfDue(ctx, sessionRef, now); slideErr == nil && renewed && !newExpires.IsZero() {
			_ = grpc.SetHeader(ctx, metadata.Pairs(owneridentity.SessionExpiresHeader, newExpires.UTC().Format(time.RFC3339)))
		}
	}

	if client.ServiceID != "" {
		allowed, _, _, err := p.backend.EvaluateServiceAdmission(ctx, profile.ActorID, profile.Email, client.ServiceID, now)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return &api.AuthorizeOIDCResponse{
				ClientValid:      true,
				Allowed:          false,
				ErrorCode:        "access_denied",
				ErrorDescription: "account is not entitled to use this service",
			}, nil
		}
	}

	rawCode, err := randomURLToken(32)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate authorization code")
	}
	rec := OIDCAuthCodeRecord{
		CodeHash:            hash(rawCode),
		ClientID:            client.ClientID,
		ActorID:             profile.ActorID,
		RedirectURI:         redirectURI,
		Scope:               strings.Join(scopes, " "),
		Nonce:               r.GetNonce(),
		CodeChallenge:       r.GetCodeChallenge(),
		CodeChallengeMethod: "S256",
		SessionID:           sessionRef,
		ExpiresAt:           now.Add(oidcAuthCodeTTL),
	}
	if err := p.backend.SaveAuthCode(ctx, rec); err != nil {
		return nil, status.Error(codes.Unavailable, "failed to persist authorization code")
	}
	return &api.AuthorizeOIDCResponse{
		ClientValid: true,
		Allowed:     true,
		ActorId:     strconv.FormatInt(profile.ActorID, 10),
		Code:        rawCode,
	}, nil
}

func (s *Service) authenticateOIDCClient(ctx context.Context, r *api.ExchangeOIDCCodeRpcRequest, now time.Time) (OIDCClientConfig, error) {
	client, ok, err := s.lookupActiveOIDCClient(ctx, r.GetClientId(), now)
	if err != nil {
		return OIDCClientConfig{}, err
	}
	if !ok {
		return OIDCClientConfig{}, status.Error(codes.Unauthenticated, "invalid_client")
	}
	secret := r.GetClientSecret()
	if !client.Public {
		if secret == "" || subtle.ConstantTimeCompare([]byte(client.ClientSecretSHA256), []byte(hash(secret))) != 1 {
			return OIDCClientConfig{}, status.Error(codes.Unauthenticated, "invalid_client")
		}
	} else if client.ClientSecretSHA256 != "" && secret != "" {
		if subtle.ConstantTimeCompare([]byte(client.ClientSecretSHA256), []byte(hash(secret))) != 1 {
			return OIDCClientConfig{}, status.Error(codes.Unauthenticated, "invalid_client")
		}
	}
	return client, nil
}

func (p *OIDCProvider) resolveOIDCSubject(ctx context.Context, actorID int64, client OIDCClientConfig, now time.Time) (OIDCSubjectProfile, string, map[string]any, error) {
	profile, active, err := p.backend.ResolveSubjectByActorID(ctx, actorID)
	if err != nil {
		return OIDCSubjectProfile{}, "", nil, status.Error(codes.Unavailable, "failed to verify subject status")
	}
	if !active || profile.ActorID != actorID {
		return OIDCSubjectProfile{}, "", nil, status.Error(codes.PermissionDenied, "invalid_grant")
	}
	role := "user"
	var limits map[string]any
	if client.ServiceID != "" {
		var allowed bool
		allowed, role, limits, err = p.backend.EvaluateServiceAdmission(ctx, profile.ActorID, profile.Email, client.ServiceID, now)
		if err != nil {
			return OIDCSubjectProfile{}, "", nil, err
		}
		if !allowed {
			return OIDCSubjectProfile{}, "", nil, status.Error(codes.PermissionDenied, "access_denied")
		}
	}
	if limits == nil {
		limits = map[string]any{}
	}
	return profile, role, limits, nil
}

func (p *OIDCProvider) issueOIDCIDToken(now time.Time, client OIDCClientConfig, profile OIDCSubjectProfile, role string, limits map[string]any, nonce, scope string) (string, error) {
	idClaims := map[string]any{
		"iss":        p.issuer,
		"sub":        strconv.FormatInt(profile.ActorID, 10),
		"aud":        client.ClientID,
		"iat":        now.Unix(),
		"exp":        now.Add(oidcIDTokenTTL).Unix(),
		"opl_role":   role,
		"opl_limits": limits,
	}
	if oidcScopeHas(scope, "email") {
		idClaims["email"] = profile.Email
		idClaims["email_verified"] = profile.Email != ""
		if profile.NotificationEmailVerified && profile.NotificationEmail != "" {
			idClaims["notification_email"] = profile.NotificationEmail
			idClaims["notification_email_verified"] = true
		} else {
			idClaims["notification_email_verified"] = false
		}
	}
	if oidcScopeHas(scope, "profile") {
		idClaims["name"] = profile.Name
		idClaims["preferred_username"] = profile.PreferredUsername
	}
	if nonce != "" {
		idClaims["nonce"] = nonce
	}
	idToken, err := p.signIDToken(idClaims)
	if err != nil {
		return "", status.Error(codes.Internal, "failed to sign id_token")
	}
	return idToken, nil
}

func (p *OIDCProvider) issueOIDCAccessToken(ctx context.Context, now time.Time, client OIDCClientConfig, actorID int64, scope, sessionID string) (string, error) {
	rawAccessToken, err := randomURLToken(32)
	if err != nil {
		return "", status.Error(codes.Internal, "failed to generate access token")
	}
	if err := p.backend.SaveAccessToken(ctx, OIDCAccessTokenRecord{
		TokenHash: hash(rawAccessToken),
		ClientID:  client.ClientID,
		ActorID:   actorID,
		Scope:     scope,
		SessionID: strings.TrimSpace(sessionID),
		ExpiresAt: now.Add(oidcAccessTokenTTL),
	}); err != nil {
		return "", status.Error(codes.Unavailable, "failed to persist access token")
	}
	return rawAccessToken, nil
}

func (p *OIDCProvider) issueOIDCRefreshToken(ctx context.Context, now time.Time, client OIDCClientConfig, actorID int64, scope, familyID, sessionID string) (string, error) {
	if familyID == "" {
		var err error
		familyID, err = randomURLToken(16)
		if err != nil {
			return "", status.Error(codes.Internal, "failed to generate refresh token family")
		}
	}
	rawRefreshToken, err := randomURLToken(32)
	if err != nil {
		return "", status.Error(codes.Internal, "failed to generate refresh token")
	}
	if err := p.backend.SaveRefreshToken(ctx, OIDCRefreshTokenRecord{
		TokenHash: hash(rawRefreshToken),
		FamilyID:  familyID,
		ClientID:  client.ClientID,
		ActorID:   actorID,
		Scope:     scope,
		SessionID: strings.TrimSpace(sessionID),
		ExpiresAt: now.Add(oidcRefreshTokenTTL),
	}); err != nil {
		return "", status.Error(codes.Unavailable, "failed to persist refresh token")
	}
	return rawRefreshToken, nil
}

func oidcScopeSet(raw string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, item := range strings.Fields(raw) {
		out[item] = struct{}{}
	}
	return out
}

func resolveEffectiveOIDCRefreshScopes(refreshScopeRaw, requestedScopeRaw string, clientScopesList []string) (string, error) {
	refreshScopes := strings.Fields(refreshScopeRaw)
	var effectiveScopes []string
	if requestedScope := strings.TrimSpace(requestedScopeRaw); requestedScope != "" {
		grantedScopes := oidcScopeSet(refreshScopeRaw)
		clientScopes := oidcScopeSet(strings.Join(clientScopesList, " "))
		for _, item := range strings.Fields(requestedScope) {
			if _, granted := grantedScopes[item]; !granted {
				return "", status.Error(codes.InvalidArgument, "invalid_request")
			}
			if _, allowed := clientScopes[item]; !allowed {
				return "", status.Error(codes.InvalidArgument, "invalid_request")
			}
			if !slices.Contains(effectiveScopes, item) {
				effectiveScopes = append(effectiveScopes, item)
			}
		}
		if len(effectiveScopes) == 0 {
			return "", status.Error(codes.InvalidArgument, "invalid_request")
		}
	} else {
		effectiveScopes = slices.Clone(refreshScopes)
	}
	return strings.Join(effectiveScopes, " "), nil
}

func (p *OIDCProvider) exchangeOIDCRefreshToken(ctx context.Context, r *api.ExchangeOIDCCodeRpcRequest, client OIDCClientConfig) (*api.ExchangeOIDCCodeResponse, int64, error) {
	rawRefreshToken := strings.TrimSpace(r.GetRefreshToken())
	if rawRefreshToken == "" {
		return nil, 0, status.Error(codes.InvalidArgument, "invalid_request")
	}
	now := time.Now().UTC()
	tokenHash := hash(rawRefreshToken)

	var refreshRec OIDCRefreshTokenRecord
	var scope string
	var profile OIDCSubjectProfile
	var role string
	var limits map[string]any

	if scoped, ok := p.backend.(oidcClientScopedRefreshBackend); ok {
		peeked, found, peekErr := scoped.PeekRefreshTokenForClient(ctx, tokenHash, client.ClientID, now)
		if peekErr != nil {
			return nil, 0, status.Error(codes.Unavailable, "failed to read refresh token")
		}
		if !found {
			_, _, err := scoped.ConsumeRefreshTokenForClient(ctx, tokenHash, client.ClientID, now)
			if err != nil {
				return nil, 0, status.Error(codes.Unavailable, "failed to consume refresh token")
			}
			return nil, 0, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		var scopeErr error
		scope, scopeErr = resolveEffectiveOIDCRefreshScopes(peeked.Scope, r.GetScope(), client.Scopes)
		if scopeErr != nil {
			return nil, 0, scopeErr
		}
		var subjErr error
		profile, role, limits, subjErr = p.resolveOIDCSubject(ctx, peeked.ActorID, client, now)
		if subjErr != nil {
			return nil, 0, subjErr
		}
		consumedRec, consumed, consumeErr := scoped.ConsumeRefreshTokenForClient(ctx, tokenHash, client.ClientID, now)
		if consumeErr != nil {
			return nil, 0, status.Error(codes.Unavailable, "failed to consume refresh token")
		}
		if !consumed {
			return nil, 0, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		refreshRec = consumedRec
	} else {
		consumedRec, consumed, err := p.backend.ConsumeRefreshToken(ctx, tokenHash, now)
		if err != nil {
			return nil, 0, status.Error(codes.Unavailable, "failed to consume refresh token")
		}
		if !consumed || consumedRec.ClientID != client.ClientID {
			return nil, 0, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		refreshRec = consumedRec
		scope, err = resolveEffectiveOIDCRefreshScopes(refreshRec.Scope, r.GetScope(), client.Scopes)
		if err != nil {
			return nil, 0, err
		}
		profile, role, limits, err = p.resolveOIDCSubject(ctx, refreshRec.ActorID, client, now)
		if err != nil {
			return nil, 0, err
		}
	}
	rawAccessToken, err := p.issueOIDCAccessToken(ctx, now, client, profile.ActorID, scope, refreshRec.SessionID)
	if err != nil {
		return nil, 0, err
	}
	rawNewRefreshToken, err := p.issueOIDCRefreshToken(ctx, now, client, profile.ActorID, scope, refreshRec.FamilyID, refreshRec.SessionID)
	if err != nil {
		return nil, 0, err
	}
	var idToken string
	if slices.Contains(strings.Fields(scope), "openid") {
		idToken, err = p.issueOIDCIDToken(now, client, profile, role, limits, "", scope)
		if err != nil {
			return nil, 0, err
		}
	}
	return &api.ExchangeOIDCCodeResponse{
		AccessToken:  rawAccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(oidcAccessTokenTTL.Seconds()),
		IdToken:      idToken,
		Scope:        scope,
		RefreshToken: rawNewRefreshToken,
	}, profile.ActorID, nil
}

// ExchangeOIDCCode atomically consumes a single-use authorization code or
// rotating refresh token, verifies the client and live authorization, then
// issues opaque bearer tokens and an RS256 id_token when the scope requests it.
func (s *Service) ExchangeOIDCCode(ctx context.Context, r *api.ExchangeOIDCCodeRpcRequest) (*api.ExchangeOIDCCodeResponse, error) {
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
	grantType := r.GetGrantType()
	if grantType != "authorization_code" && grantType != "refresh_token" {
		return nil, status.Error(codes.InvalidArgument, "unsupported_grant_type")
	}
	now := time.Now().UTC()
	client, err := s.authenticateOIDCClient(ctx, r, now)
	if err != nil {
		return nil, err
	}
	if grantType == "refresh_token" {
		resp, refreshedActorID, exErr := p.exchangeOIDCRefreshToken(ctx, r, client)
		if exErr == nil {
			s.touchOIDCClientUsage(ctx, client, now)
			if client.ServiceID != "" && refreshedActorID > 0 {
				s.recordServiceOIDCRefresh(client.ServiceID, strconv.FormatInt(refreshedActorID, 10), now)
			}
		}
		return resp, exErr
	}

	rawCode := strings.TrimSpace(r.GetCode())
	redirectURI := r.GetRedirectUri()
	verifier := r.GetCodeVerifier()
	if rawCode == "" || redirectURI == "" || !oidcPKCEPattern.MatchString(verifier) {
		return nil, status.Error(codes.InvalidArgument, "invalid_request")
	}
	codeHash := hash(rawCode)
	var codeRec OIDCAuthCodeRecord
	var profile OIDCSubjectProfile
	var role string
	var limits map[string]any

	validateAuthCode := func(candidate OIDCAuthCodeRecord) error {
		if candidate.ClientID != client.ClientID || candidate.RedirectURI != redirectURI || candidate.CodeChallengeMethod != "S256" {
			return status.Error(codes.PermissionDenied, "invalid_grant")
		}
		expectedChallenge := pkceS256Challenge(verifier)
		if subtle.ConstantTimeCompare([]byte(expectedChallenge), []byte(candidate.CodeChallenge)) != 1 {
			return status.Error(codes.PermissionDenied, "invalid_grant")
		}
		if candidate.SessionID != "" {
			if validator, ok := p.backend.(oidcSessionRefValidator); ok {
				sessActive, sessErr := validator.IsSessionRefActive(ctx, candidate.SessionID, candidate.ActorID)
				if sessErr != nil {
					return status.Error(codes.Unavailable, "failed to verify originating session")
				}
				if !sessActive {
					return status.Error(codes.PermissionDenied, "invalid_grant")
				}
			}
		}
		var subjErr error
		profile, role, limits, subjErr = p.resolveOIDCSubject(ctx, candidate.ActorID, client, now)
		return subjErr
	}

	if peeker, hasPeeker := p.backend.(oidcAuthCodePeeker); hasPeeker {
		peeked, found, peekErr := peeker.PeekAuthCode(ctx, codeHash, now)
		if peekErr != nil {
			return nil, status.Error(codes.Unavailable, "failed to read authorization code")
		}
		if !found {
			return nil, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		if valErr := validateAuthCode(peeked); valErr != nil {
			return nil, valErr
		}
		consumedRec, consumed, consumeErr := p.backend.ConsumeAuthCode(ctx, codeHash, now)
		if consumeErr != nil {
			return nil, status.Error(codes.Unavailable, "failed to consume authorization code")
		}
		if !consumed {
			return nil, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		codeRec = consumedRec
	} else {
		consumedRec, consumed, consumeErr := p.backend.ConsumeAuthCode(ctx, codeHash, now)
		if consumeErr != nil {
			return nil, status.Error(codes.Unavailable, "failed to consume authorization code")
		}
		if !consumed {
			return nil, status.Error(codes.PermissionDenied, "invalid_grant")
		}
		if valErr := validateAuthCode(consumedRec); valErr != nil {
			return nil, valErr
		}
		codeRec = consumedRec
	}

	rawAccessToken, err := p.issueOIDCAccessToken(ctx, now, client, profile.ActorID, codeRec.Scope, codeRec.SessionID)
	if err != nil {
		return nil, err
	}
	var rawRefreshToken string
	if slices.Contains(strings.Fields(codeRec.Scope), "offline_access") && slices.Contains(client.Scopes, "offline_access") {
		rawRefreshToken, err = p.issueOIDCRefreshToken(ctx, now, client, profile.ActorID, codeRec.Scope, "", codeRec.SessionID)
		if err != nil {
			return nil, err
		}
	}
	var idToken string
	if slices.Contains(strings.Fields(codeRec.Scope), "openid") {
		idToken, err = p.issueOIDCIDToken(now, client, profile, role, limits, codeRec.Nonce, codeRec.Scope)
		if err != nil {
			return nil, err
		}
	}

	s.touchOIDCClientUsage(ctx, client, now)
	if client.ServiceID != "" && profile.ActorID > 0 {
		s.recordServiceOIDCLogin(client.ServiceID, strconv.FormatInt(profile.ActorID, 10), now)
	}
	return &api.ExchangeOIDCCodeResponse{
		AccessToken:  rawAccessToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(oidcAccessTokenTTL.Seconds()),
		IdToken:      idToken,
		Scope:        codeRec.Scope,
		RefreshToken: rawRefreshToken,
	}, nil
}

// GetOIDCUserInfo validates a Bearer access_token and returns live OIDC UserInfo claims.
func (s *Service) GetOIDCUserInfo(ctx context.Context, r *api.GetOIDCUserInfoRpcRequest) (*api.OIDCUserInfoResponse, error) {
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
	role := "user"
	var limits map[string]any
	if client.ServiceID != "" {
		var allowed bool
		allowed, role, limits, err = p.backend.EvaluateServiceAdmission(ctx, profile.ActorID, profile.Email, client.ServiceID, now)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, status.Error(codes.Unauthenticated, "invalid_token")
		}
	}
	limitsStruct, err := limitsToStruct(limits)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to encode opl_limits")
	}
	resp := &api.OIDCUserInfoResponse{
		Sub:       strconv.FormatInt(profile.ActorID, 10),
		OplRole:   role,
		OplLimits: limitsStruct,
	}
	if oidcScopeHas(tokenRec.Scope, "email") {
		resp.Email = profile.Email
		resp.EmailVerified = profile.Email != ""
		if profile.NotificationEmailVerified && profile.NotificationEmail != "" {
			resp.NotificationEmail = profile.NotificationEmail
			resp.NotificationEmailVerified = true
		}
	}
	if oidcScopeHas(tokenRec.Scope, "profile") {
		resp.Name = profile.Name
		resp.PreferredUsername = profile.PreferredUsername
	}
	return resp, nil
}

type postgresOIDCBackend struct {
	svc *Service
}

func (b *postgresOIDCBackend) SaveAuthCode(ctx context.Context, rec OIDCAuthCodeRecord) error {
	if b.svc == nil || b.svc.DB == nil {
		return errors.New("tenant DB unavailable")
	}
	_, _ = b.svc.DB.ExecContext(ctx, `DELETE FROM tenant.oidc_auth_codes WHERE expires_at <= now() - interval '10 minutes'`)
	_, err := b.svc.DB.ExecContext(ctx, `
		INSERT INTO tenant.oidc_auth_codes(
			code_hash, client_id, actor_id, redirect_uri, scope, nonce,
			code_challenge, code_challenge_method, session_id, expires_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		rec.CodeHash, rec.ClientID, rec.ActorID, rec.RedirectURI, rec.Scope, rec.Nonce,
		rec.CodeChallenge, rec.CodeChallengeMethod, rec.SessionID, rec.ExpiresAt,
	)
	return err
}

func (b *postgresOIDCBackend) PeekAuthCode(ctx context.Context, codeHash string, _ time.Time) (OIDCAuthCodeRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCAuthCodeRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCAuthCodeRecord
	rec.CodeHash = codeHash
	err := b.svc.DB.QueryRowContext(ctx, `
		SELECT client_id, actor_id, redirect_uri, scope, nonce, code_challenge, code_challenge_method, session_id, expires_at
		FROM tenant.oidc_auth_codes
		WHERE code_hash = $1 AND consumed_at IS NULL AND expires_at > NOW()`,
		codeHash,
	).Scan(
		&rec.ClientID, &rec.ActorID, &rec.RedirectURI, &rec.Scope, &rec.Nonce,
		&rec.CodeChallenge, &rec.CodeChallengeMethod, &rec.SessionID, &rec.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OIDCAuthCodeRecord{}, false, nil
	}
	if err != nil {
		return OIDCAuthCodeRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) ConsumeAuthCode(ctx context.Context, codeHash string, _ time.Time) (OIDCAuthCodeRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCAuthCodeRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCAuthCodeRecord
	rec.CodeHash = codeHash
	err := b.svc.DB.QueryRowContext(ctx, `
		UPDATE tenant.oidc_auth_codes
		SET consumed_at = NOW()
		WHERE code_hash = $1 AND consumed_at IS NULL AND expires_at > NOW()
		RETURNING client_id, actor_id, redirect_uri, scope, nonce, code_challenge, code_challenge_method, session_id, expires_at`,
		codeHash,
	).Scan(
		&rec.ClientID, &rec.ActorID, &rec.RedirectURI, &rec.Scope, &rec.Nonce,
		&rec.CodeChallenge, &rec.CodeChallengeMethod, &rec.SessionID, &rec.ExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OIDCAuthCodeRecord{}, false, nil
	}
	if err != nil {
		return OIDCAuthCodeRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) SaveAccessToken(ctx context.Context, rec OIDCAccessTokenRecord) error {
	if b.svc == nil || b.svc.DB == nil {
		return errors.New("tenant DB unavailable")
	}
	_, _ = b.svc.DB.ExecContext(ctx, `DELETE FROM tenant.oidc_access_tokens WHERE expires_at <= now() - interval '1 hour'`)
	_, err := b.svc.DB.ExecContext(ctx, `
		INSERT INTO tenant.oidc_access_tokens(token_hash, client_id, actor_id, scope, session_id, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6)`,
		rec.TokenHash, rec.ClientID, rec.ActorID, rec.Scope, nullString(rec.SessionID), rec.ExpiresAt,
	)
	return err
}

func (b *postgresOIDCBackend) LookupAccessToken(ctx context.Context, tokenHash string, _ time.Time) (OIDCAccessTokenRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCAccessTokenRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCAccessTokenRecord
	var sessionID sql.NullString
	rec.TokenHash = tokenHash
	err := b.svc.DB.QueryRowContext(ctx, `
		SELECT client_id, actor_id, scope, session_id, expires_at
		FROM tenant.oidc_access_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`,
		tokenHash,
	).Scan(&rec.ClientID, &rec.ActorID, &rec.Scope, &sessionID, &rec.ExpiresAt)
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	if errors.Is(err, sql.ErrNoRows) {
		return OIDCAccessTokenRecord{}, false, nil
	}
	if err != nil {
		return OIDCAccessTokenRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) SaveRefreshToken(ctx context.Context, rec OIDCRefreshTokenRecord) error {
	if b.svc == nil || b.svc.DB == nil {
		return errors.New("tenant DB unavailable")
	}
	_, _ = b.svc.DB.ExecContext(ctx, `DELETE FROM tenant.oidc_refresh_tokens WHERE expires_at <= now() - interval '24 hours'`)
	_, err := b.svc.DB.ExecContext(ctx, `
		INSERT INTO tenant.oidc_refresh_tokens(token_hash, family_id, client_id, actor_id, scope, session_id, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		rec.TokenHash, rec.FamilyID, rec.ClientID, rec.ActorID, rec.Scope, nullString(rec.SessionID), rec.ExpiresAt,
	)
	return err
}

func (b *postgresOIDCBackend) PeekRefreshTokenForClient(ctx context.Context, tokenHash, clientID string, _ time.Time) (OIDCRefreshTokenRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCRefreshTokenRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCRefreshTokenRecord
	var sessionID sql.NullString
	rec.TokenHash = tokenHash
	err := b.svc.DB.QueryRowContext(ctx, `
		SELECT family_id, client_id, actor_id, scope, session_id, expires_at
		FROM tenant.oidc_refresh_tokens
		WHERE token_hash = $1
			AND client_id = $2
			AND consumed_at IS NULL
			AND revoked_at IS NULL
			AND expires_at > NOW()`,
		tokenHash, clientID,
	).Scan(&rec.FamilyID, &rec.ClientID, &rec.ActorID, &rec.Scope, &sessionID, &rec.ExpiresAt)
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	if errors.Is(err, sql.ErrNoRows) {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if err != nil {
		return OIDCRefreshTokenRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) ConsumeRefreshTokenForClient(ctx context.Context, tokenHash, clientID string, _ time.Time) (OIDCRefreshTokenRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCRefreshTokenRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCRefreshTokenRecord
	var sessionID sql.NullString
	rec.TokenHash = tokenHash
	err := b.svc.DB.QueryRowContext(ctx, `
		UPDATE tenant.oidc_refresh_tokens
		SET consumed_at = NOW()
		WHERE token_hash = $1
			AND client_id = $2
			AND consumed_at IS NULL
			AND revoked_at IS NULL
			AND expires_at > NOW()
		RETURNING family_id, client_id, actor_id, scope, session_id, expires_at`,
		tokenHash, clientID,
	).Scan(&rec.FamilyID, &rec.ClientID, &rec.ActorID, &rec.Scope, &sessionID, &rec.ExpiresAt)
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	if errors.Is(err, sql.ErrNoRows) {
		var familyID string
		var actorID int64
		replayErr := b.svc.DB.QueryRowContext(ctx, `
			SELECT family_id, actor_id FROM tenant.oidc_refresh_tokens
			WHERE token_hash = $1 AND client_id = $2 AND consumed_at IS NOT NULL`,
			tokenHash, clientID,
		).Scan(&familyID, &actorID)
		if replayErr == nil && familyID != "" {
			_, _ = b.svc.DB.ExecContext(ctx, `
				UPDATE tenant.oidc_refresh_tokens
				SET revoked_at = NOW()
				WHERE family_id = $1 AND revoked_at IS NULL`, familyID)
			_, _ = b.svc.DB.ExecContext(ctx, `
				UPDATE tenant.oidc_access_tokens
				SET revoked_at = NOW()
				WHERE client_id = $1 AND actor_id = $2 AND revoked_at IS NULL`, clientID, actorID)
		}
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if err != nil {
		return OIDCRefreshTokenRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) ConsumeRefreshToken(ctx context.Context, tokenHash string, _ time.Time) (OIDCRefreshTokenRecord, bool, error) {
	if b.svc == nil || b.svc.DB == nil {
		return OIDCRefreshTokenRecord{}, false, errors.New("tenant DB unavailable")
	}
	var rec OIDCRefreshTokenRecord
	var sessionID sql.NullString
	rec.TokenHash = tokenHash
	err := b.svc.DB.QueryRowContext(ctx, `
		UPDATE tenant.oidc_refresh_tokens
		SET consumed_at = NOW()
		WHERE token_hash = $1
			AND consumed_at IS NULL
			AND revoked_at IS NULL
			AND expires_at > NOW()
		RETURNING family_id, client_id, actor_id, scope, session_id, expires_at`,
		tokenHash,
	).Scan(&rec.FamilyID, &rec.ClientID, &rec.ActorID, &rec.Scope, &sessionID, &rec.ExpiresAt)
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	if errors.Is(err, sql.ErrNoRows) {
		var familyID, clientID string
		var actorID int64
		replayErr := b.svc.DB.QueryRowContext(ctx, `
			SELECT family_id, client_id, actor_id FROM tenant.oidc_refresh_tokens
			WHERE token_hash = $1 AND consumed_at IS NOT NULL`,
		tokenHash,
		).Scan(&familyID, &clientID, &actorID)
		if replayErr == nil && familyID != "" {
			_, _ = b.svc.DB.ExecContext(ctx, `
				UPDATE tenant.oidc_refresh_tokens
				SET revoked_at = NOW()
				WHERE family_id = $1 AND revoked_at IS NULL`, familyID)
			_, _ = b.svc.DB.ExecContext(ctx, `
				UPDATE tenant.oidc_access_tokens
				SET revoked_at = NOW()
				WHERE client_id = $1 AND actor_id = $2 AND revoked_at IS NULL`, clientID, actorID)
		}
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if err != nil {
		return OIDCRefreshTokenRecord{}, false, err
	}
	return rec, true, nil
}

func (b *postgresOIDCBackend) SlideSessionIfDue(ctx context.Context, sessionRef string, _ time.Time) (time.Time, bool, error) {
	if b.svc == nil || b.svc.DB == nil || strings.TrimSpace(sessionRef) == "" {
		return time.Time{}, false, nil
	}
	var currentExpires time.Time
	var ttlSeconds sql.NullInt64
	err := b.svc.DB.QueryRowContext(ctx, `
		SELECT expires_at, session_ttl_seconds
		FROM tenant.sessions
		WHERE id = $1 AND revoked_at IS NULL AND expires_at > now()`, sessionRef).
		Scan(&currentExpires, &ttlSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	newExpires, renewed := b.svc.slideStoredSessionIfDue(ctx, sessionRef, currentExpires, ttlSeconds)
	return newExpires, renewed, nil
}

func (b *postgresOIDCBackend) IsSessionRefActive(ctx context.Context, sessionRef string, actorID int64) (bool, error) {
	if strings.TrimSpace(sessionRef) == "" {
		return false, nil
	}
	sess, _, _, err := b.svc.session(ctx, sessionRef)
	if err != nil {
		switch status.Code(err) {
		case codes.Unauthenticated, codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition:
			return false, nil
		default:
			return false, err
		}
	}
	gotActor, parseErr := strconv.ParseInt(strings.TrimSpace(sess.GetActorId()), 10, 64)
	return parseErr == nil && gotActor == actorID, nil
}

func (b *postgresOIDCBackend) ResolveSessionSubject(ctx context.Context, rawSessionCookie string) (string, OIDCSubjectProfile, bool, error) {
	if isAgentSession(rawSessionCookie) || strings.HasPrefix(rawSessionCookie, agentCredentialPrefix) {
		return "", OIDCSubjectProfile{}, false, nil
	}
	ref := owneridentity.SessionReference(rawSessionCookie)
	sess, _, _, err := b.svc.session(ctx, ref)
	if err != nil {
		switch status.Code(err) {
		case codes.Unauthenticated, codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition:
			return "", OIDCSubjectProfile{}, false, nil
		default:
			return "", OIDCSubjectProfile{}, false, err
		}
	}
	actorID, parseErr := strconv.ParseInt(strings.TrimSpace(sess.GetActorId()), 10, 64)
	if parseErr != nil || actorID <= 0 {
		return "", OIDCSubjectProfile{}, false, nil
	}
	profile, ok, err := b.ResolveSubjectByActorID(ctx, actorID)
	if err != nil || !ok {
		return "", OIDCSubjectProfile{}, false, err
	}
	if profile.Email == "" && strings.Contains(sess.GetDisplayName(), "@") {
		profile.Email = strings.ToLower(strings.TrimSpace(sess.GetDisplayName()))
	}
	if profile.Name == "" {
		profile.Name = sess.GetDisplayName()
	}
	if profile.PreferredUsername == "" {
		profile.PreferredUsername = profile.Email
	}
	return ref, profile, true, nil
}

func (b *postgresOIDCBackend) ResolveSubjectByActorID(ctx context.Context, actorID int64) (OIDCSubjectProfile, bool, error) {
	actorStr := strconv.FormatInt(actorID, 10)
	binding, err := b.svc.userBinding(ctx, actorStr)
	if err != nil {
		switch status.Code(err) {
		case codes.NotFound, codes.FailedPrecondition, codes.Unauthenticated:
			return OIDCSubjectProfile{}, false, nil
		default:
			return OIDCSubjectProfile{}, false, err
		}
	}
	subject, err := b.svc.Gateway.liveDirectoryIdentity(ctx, binding.Sub2APIUserID)
	if err != nil {
		if status.Code(err) == codes.NotFound || status.Code(err) == codes.Unauthenticated {
			return OIDCSubjectProfile{}, false, nil
		}
		return OIDCSubjectProfile{}, false, err
	}
	if subject.Status != "active" {
		return OIDCSubjectProfile{}, false, nil
	}
	email := strings.ToLower(strings.TrimSpace(subject.Email))
	customerDisplayName := ""
	if strings.TrimSpace(subject.Username) == "" && b.svc.DB != nil {
		var dbDisplayName sql.NullString
		if scanErr := b.svc.DB.QueryRowContext(ctx, `SELECT COALESCE(display_name, '') FROM tenant.customer_accounts WHERE actor_id=$1`, actorStr).Scan(&dbDisplayName); scanErr == nil {
			customerDisplayName = dbDisplayName.String
		}
	}
	notifEmail, notifVerified, notifErr := b.svc.lookupVerifiedNotificationEmail(ctx, actorStr)
	if notifErr != nil {
		return OIDCSubjectProfile{}, false, notifErr
	}
	return OIDCSubjectProfile{
		ActorID:                   actorID,
		Email:                     email,
		NotificationEmail:         notifEmail,
		NotificationEmailVerified: notifVerified,
		Name:                      resolveOIDCDisplayName(subject.Username, customerDisplayName, email),
		PreferredUsername:         email,
	}, true, nil
}

func resolveOIDCDisplayName(gatewayUsername, customerDisplayName, email string) string {
	if name := strings.TrimSpace(gatewayUsername); name != "" {
		return name
	}
	if name := strings.TrimSpace(customerDisplayName); name != "" {
		return name
	}
	if at := strings.IndexByte(email, '@'); at > 0 {
		return email[:at]
	}
	return email
}

func (b *postgresOIDCBackend) EvaluateServiceAdmission(ctx context.Context, actorID int64, email, serviceID string, now time.Time) (bool, string, map[string]any, error) {
	actorStr := strconv.FormatInt(actorID, 10)
	allCatalog, activeCatalog, _, catErr := b.svc.mergedServiceCatalog(ctx)
	if catErr != nil {
		return false, "", nil, catErr
	}
	entry, hasCatalog := activeCatalog[serviceID]
	if !hasCatalog {
		if _, tombstoned := allCatalog[serviceID]; tombstoned {
			return false, "", nil, nil
		}
	}
	admissionMode := AdmissionAllowlistOnly
	var baseLimits map[string]any
	baseOrigin := "https://service.invalid"
	if hasCatalog {
		admissionMode = entry.AdmissionMode
		baseLimits = cloneAndMergeLimits(entry.DefaultLimits, nil)
		if entry.DefaultOrigin != "" {
			baseOrigin = entry.DefaultOrigin
		}
	}

	var rowEnabled bool
	var rowRole string
	var rowOrigin sql.NullString
	var rowLimitsRaw []byte
	var rowExpiresAt sql.NullTime
	scanErr := b.svc.DB.QueryRowContext(ctx, `
		SELECT enabled, role, origin_override, limits_json, expires_at
		FROM tenant.service_entitlements
		WHERE actor_id=$1 AND service_id=$2`, actorStr, serviceID).
		Scan(&rowEnabled, &rowRole, &rowOrigin, &rowLimitsRaw, &rowExpiresAt)

	if serviceID == LinkRelayServiceID {
		relayEnabled, _, _, relayErr := b.svc.readActorLinkRelayEntitlement(ctx, actorStr, email)
		if relayErr != nil {
			return false, "", nil, relayErr
		}
		role := "user"
		limits := baseLimits
		if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
			return false, "", nil, persistence(scanErr)
		}
		if scanErr == nil {
			if !rowEnabled || (rowExpiresAt.Valid && !rowExpiresAt.Time.After(now)) {
				return false, "", nil, nil
			}
			var err error
			role, _, limits, err = applyServiceEntitlementOverrides(rowRole, rowOrigin, rowLimitsRaw, baseOrigin, role, limits)
			if err != nil {
				return false, "", nil, err
			}
		}
		if !relayEnabled {
			return false, "", nil, nil
		}
		return true, role, limits, nil
	}

	switch {
	case errors.Is(scanErr, sql.ErrNoRows):
		var segment string
		if admissionModeRequiresSegment(admissionMode) {
			var err error
			segment, _, err = b.svc.readActorEffectiveSegment(ctx, actorStr, email)
			if err != nil {
				return false, "", nil, err
			}
		}
		if !defaultServiceAdmission(admissionMode, segment) {
			return false, "", nil, nil
		}
		return true, "user", baseLimits, nil
	case scanErr != nil:
		return false, "", nil, persistence(scanErr)
	default:
		if !rowEnabled || (rowExpiresAt.Valid && !rowExpiresAt.Time.After(now)) {
			return false, "", nil, nil
		}
		role, _, limits, err := applyServiceEntitlementOverrides(rowRole, rowOrigin, rowLimitsRaw, baseOrigin, "user", baseLimits)
		if err != nil {
			return false, "", nil, err
		}
		return true, role, limits, nil
	}
}

// MemoryOIDCEntitlement represents one service_entitlements override in MemoryOIDCBackend.
type MemoryOIDCEntitlement struct {
	Enabled   bool
	Role      string
	Limits    map[string]any
	ExpiresAt time.Time
}

// MemoryOIDCSubject represents one OPL Cloud subject in MemoryOIDCBackend.
type MemoryOIDCSubject struct {
	Profile OIDCSubjectProfile
	Active  bool
	Segment string
}

// MemoryOIDCBackend is a concurrency-safe in-memory OIDCBackend used by unit
// tests and self-contained E2E harnesses to exercise the real OIDCProvider and
// Console BFF gRPC stack without requiring an external PostgreSQL daemon.
type memoryOIDCSession struct {
	actorID   int64
	expiresAt time.Time
	ttl       time.Duration
}

type MemoryOIDCBackend struct {
	mu           sync.Mutex
	svc          *Service
	catalog      map[string]ServiceCatalogEntry
	subjects     map[int64]MemoryOIDCSubject
	sessions     map[string]memoryOIDCSession
	entitlements map[string]MemoryOIDCEntitlement
	codes        map[string]struct {
		rec      OIDCAuthCodeRecord
		consumed bool
	}
	tokens map[string]struct {
		rec     OIDCAccessTokenRecord
		revoked bool
	}
	refreshTokens map[string]struct {
		rec      OIDCRefreshTokenRecord
		consumed bool
		revoked  bool
	}
}

// NewMemoryOIDCBackend constructs an in-memory OIDCBackend seeded with a service catalog.
func NewMemoryOIDCBackend(catalog map[string]ServiceCatalogEntry) *MemoryOIDCBackend {
	copied := make(map[string]ServiceCatalogEntry, len(catalog))
	for k, v := range catalog {
		copied[k] = v
	}
	return &MemoryOIDCBackend{
		catalog:      copied,
		subjects:     make(map[int64]MemoryOIDCSubject),
		sessions:     make(map[string]memoryOIDCSession),
		entitlements: make(map[string]MemoryOIDCEntitlement),
		codes: make(map[string]struct {
			rec      OIDCAuthCodeRecord
			consumed bool
		}),
		tokens: make(map[string]struct {
			rec     OIDCAccessTokenRecord
			revoked bool
		}),
		refreshTokens: make(map[string]struct {
			rec      OIDCRefreshTokenRecord
			consumed bool
			revoked  bool
		}),
	}
}

// PutSubject registers or updates a test/E2E subject.
func (m *MemoryOIDCBackend) PutSubject(subject MemoryOIDCSubject) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subjects[subject.Profile.ActorID] = subject
}

// PutSession binds a raw opl_console_session cookie value to an actor ID.
func (m *MemoryOIDCBackend) PutSession(rawCookie string, actorID int64) {
	m.PutSessionWithWindow(rawCookie, actorID, time.Now().Add(defaultPersistentSessionTTL), defaultPersistentSessionTTL)
}

// PutSessionWithWindow binds a raw opl_console_session cookie value with explicit expiry and sliding TTL.
func (m *MemoryOIDCBackend) PutSessionWithWindow(rawCookie string, actorID int64, expiresAt time.Time, ttl time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[owneridentity.SessionReference(rawCookie)] = memoryOIDCSession{
		actorID:   actorID,
		expiresAt: expiresAt,
		ttl:       ttl,
	}
}

// SessionExpiresAt returns the stored session expiry in the in-memory backend.
func (m *MemoryOIDCBackend) SessionExpiresAt(rawCookie string) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[owneridentity.SessionReference(rawCookie)]
	if !ok {
		return time.Time{}, false
	}
	return sess.expiresAt, true
}

// SlideSessionIfDue extends a persistent session when less than half of its window remains.
func (m *MemoryOIDCBackend) SlideSessionIfDue(_ context.Context, sessionRef string, now time.Time) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionRef]
	if !ok {
		return time.Time{}, false, nil
	}
	window := sess.ttl
	if window <= 0 {
		window = defaultPersistentSessionTTL
	}
	if window <= shortSessionTTL || sess.expiresAt.IsZero() {
		return sess.expiresAt, false, nil
	}
	remaining := sess.expiresAt.Sub(now)
	if remaining <= 0 || remaining >= window/2 {
		return sess.expiresAt, false, nil
	}
	sess.expiresAt = now.Add(window)
	m.sessions[sessionRef] = sess
	return sess.expiresAt, true, nil
}

// DeleteSession revokes a raw opl_console_session cookie value from the in-memory store
// and immediately marks any unconsumed OIDC authorization codes bound to that session as consumed.
func (m *MemoryOIDCBackend) DeleteSession(rawCookie string) {
	ref := owneridentity.SessionReference(rawCookie)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, ref)
	for k, v := range m.codes {
		if v.rec.SessionID == ref && !v.consumed {
			v.consumed = true
			m.codes[k] = v
		}
	}
}

func (m *MemoryOIDCBackend) RevokeSessionAuthCodes(_ context.Context, sessionRef string, _ time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.codes {
		if v.rec.SessionID == sessionRef && !v.consumed {
			v.consumed = true
			m.codes[k] = v
		}
	}
	for k, v := range m.tokens {
		if v.rec.SessionID == sessionRef && !v.revoked {
			v.revoked = true
			m.tokens[k] = v
		}
	}
	for k, v := range m.refreshTokens {
		if v.rec.SessionID == sessionRef && !v.revoked {
			v.revoked = true
			m.refreshTokens[k] = v
		}
	}
}

func (m *MemoryOIDCBackend) RevokeActorTokens(_ context.Context, actorID int64, _ time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.codes {
		if v.rec.ActorID == actorID && !v.consumed {
			v.consumed = true
			m.codes[k] = v
		}
	}
	for k, v := range m.tokens {
		if v.rec.ActorID == actorID && !v.revoked {
			v.revoked = true
			m.tokens[k] = v
		}
	}
	for k, v := range m.refreshTokens {
		if v.rec.ActorID == actorID && !v.revoked {
			v.revoked = true
			m.refreshTokens[k] = v
		}
	}
}

// IsSessionRefActive checks whether a previously resolved sessionRef remains active for actorID.
func (m *MemoryOIDCBackend) IsSessionRefActive(_ context.Context, sessionRef string, actorID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	got, ok := m.sessions[sessionRef]
	if !ok || got.actorID != actorID {
		return false, nil
	}
	if !got.expiresAt.IsZero() && !got.expiresAt.After(time.Now()) {
		return false, nil
	}
	return true, nil
}

// SetEntitlement sets an explicit service entitlement row for (actorID, serviceID).
func (m *MemoryOIDCBackend) SetEntitlement(actorID int64, serviceID string, ent MemoryOIDCEntitlement) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strconv.FormatInt(actorID, 10) + ":" + serviceID
	m.entitlements[key] = ent
}

func (m *MemoryOIDCBackend) SaveAuthCode(_ context.Context, rec OIDCAuthCodeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[rec.CodeHash] = struct {
		rec      OIDCAuthCodeRecord
		consumed bool
	}{rec: rec}
	return nil
}

func (m *MemoryOIDCBackend) PeekAuthCode(_ context.Context, codeHash string, now time.Time) (OIDCAuthCodeRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.codes[codeHash]
	if !ok || entry.consumed || !entry.rec.ExpiresAt.After(now) {
		return OIDCAuthCodeRecord{}, false, nil
	}
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) ConsumeAuthCode(_ context.Context, codeHash string, now time.Time) (OIDCAuthCodeRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.codes[codeHash]
	if !ok || entry.consumed || !entry.rec.ExpiresAt.After(now) {
		return OIDCAuthCodeRecord{}, false, nil
	}
	entry.consumed = true
	m.codes[codeHash] = entry
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) SaveAccessToken(_ context.Context, rec OIDCAccessTokenRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[rec.TokenHash] = struct {
		rec     OIDCAccessTokenRecord
		revoked bool
	}{rec: rec}
	return nil
}

func (m *MemoryOIDCBackend) LookupAccessToken(_ context.Context, tokenHash string, now time.Time) (OIDCAccessTokenRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.tokens[tokenHash]
	if !ok || entry.revoked || !entry.rec.ExpiresAt.After(now) {
		return OIDCAccessTokenRecord{}, false, nil
	}
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) SaveRefreshToken(_ context.Context, rec OIDCRefreshTokenRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refreshTokens[rec.TokenHash] = struct {
		rec      OIDCRefreshTokenRecord
		consumed bool
		revoked  bool
	}{rec: rec}
	return nil
}

func (m *MemoryOIDCBackend) PeekRefreshTokenForClient(_ context.Context, tokenHash, clientID string, now time.Time) (OIDCRefreshTokenRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.refreshTokens[tokenHash]
	if !ok || entry.rec.ClientID != clientID || entry.consumed || entry.revoked || !entry.rec.ExpiresAt.After(now) {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) ConsumeRefreshTokenForClient(_ context.Context, tokenHash, clientID string, now time.Time) (OIDCRefreshTokenRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.refreshTokens[tokenHash]
	if !ok || entry.rec.ClientID != clientID {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if entry.consumed {
		for k, v := range m.refreshTokens {
			if v.rec.FamilyID == entry.rec.FamilyID && !v.revoked {
				v.revoked = true
				m.refreshTokens[k] = v
			}
		}
		for k, v := range m.tokens {
			if v.rec.ClientID == clientID && v.rec.ActorID == entry.rec.ActorID && !v.revoked {
				v.revoked = true
				m.tokens[k] = v
			}
		}
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if entry.revoked || !entry.rec.ExpiresAt.After(now) {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	entry.consumed = true
	m.refreshTokens[tokenHash] = entry
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) ConsumeRefreshToken(_ context.Context, tokenHash string, now time.Time) (OIDCRefreshTokenRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.refreshTokens[tokenHash]
	if !ok {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if entry.consumed {
		for k, v := range m.refreshTokens {
			if v.rec.FamilyID == entry.rec.FamilyID && !v.revoked {
				v.revoked = true
				m.refreshTokens[k] = v
			}
		}
		for k, v := range m.tokens {
			if v.rec.ClientID == entry.rec.ClientID && v.rec.ActorID == entry.rec.ActorID && !v.revoked {
				v.revoked = true
				m.tokens[k] = v
			}
		}
		return OIDCRefreshTokenRecord{}, false, nil
	}
	if entry.revoked || !entry.rec.ExpiresAt.After(now) {
		return OIDCRefreshTokenRecord{}, false, nil
	}
	entry.consumed = true
	m.refreshTokens[tokenHash] = entry
	return entry.rec, true, nil
}

func (m *MemoryOIDCBackend) ResolveSessionSubject(_ context.Context, rawSessionCookie string) (string, OIDCSubjectProfile, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref := owneridentity.SessionReference(rawSessionCookie)
	sess, ok := m.sessions[ref]
	if !ok {
		return "", OIDCSubjectProfile{}, false, nil
	}
	if !sess.expiresAt.IsZero() && !sess.expiresAt.After(time.Now()) {
		return "", OIDCSubjectProfile{}, false, nil
	}
	subj, ok := m.subjects[sess.actorID]
	if !ok || !subj.Active {
		return "", OIDCSubjectProfile{}, false, nil
	}
	return ref, subj.Profile, true, nil
}

func (m *MemoryOIDCBackend) ResolveSubjectByActorID(_ context.Context, actorID int64) (OIDCSubjectProfile, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	subj, ok := m.subjects[actorID]
	if !ok || !subj.Active {
		return OIDCSubjectProfile{}, false, nil
	}
	return subj.Profile, true, nil
}

func (m *MemoryOIDCBackend) EvaluateServiceAdmission(ctx context.Context, actorID int64, _, serviceID string, now time.Time) (bool, string, map[string]any, error) {
	var svcEntry ServiceCatalogEntry
	var hasSvcCatalog, svcTombstoned bool
	if m.svc != nil {
		if allCat, activeCat, _, err := m.svc.mergedServiceCatalog(ctx); err == nil {
			if e, ok := activeCat[serviceID]; ok {
				svcEntry = e
				hasSvcCatalog = true
			} else if _, tomb := allCat[serviceID]; tomb {
				svcTombstoned = true
			}
		}
	}
	if svcTombstoned {
		return false, "", nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, hasCatalog := m.catalog[serviceID]
	if !hasCatalog && hasSvcCatalog {
		entry, hasCatalog = svcEntry, true
	}
	if !hasCatalog {
		entry, hasCatalog = builtinCoreServices[serviceID]
	}
	mode := AdmissionAllowlistOnly
	var baseLimits map[string]any
	if hasCatalog {
		mode = entry.AdmissionMode
		baseLimits = cloneAndMergeLimits(entry.DefaultLimits, nil)
	}
	subj := m.subjects[actorID]
	key := strconv.FormatInt(actorID, 10) + ":" + serviceID
	row, hasExplicit := m.entitlements[key]
	if !hasExplicit {
		if !defaultServiceAdmission(mode, subj.Segment) {
			return false, "", nil, nil
		}
		return true, "user", baseLimits, nil
	}
	if !row.Enabled || (!row.ExpiresAt.IsZero() && !row.ExpiresAt.After(now)) {
		return false, "", nil, nil
	}
	role := strings.TrimSpace(row.Role)
	if role == "" {
		role = "user"
	}
	return true, role, cloneAndMergeLimits(baseLimits, row.Limits), nil
}
