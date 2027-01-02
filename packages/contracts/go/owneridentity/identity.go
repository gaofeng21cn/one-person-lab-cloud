package owneridentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	api "opl-cloud/packages/contracts/go/api"
)

// SessionReference is a non-bearer identifier for typed owner coordination.
// Only TenantProductService accepts the original browser credential; owner
// persistence and authorization contexts carry this reference, never the cookie.
func SessionReference(cookie string) string {
	h := sha256.Sum256([]byte(cookie))
	return "session_" + hex.EncodeToString(h[:])
}

// SessionCookieHeader is private gRPC response metadata between CloudIdentity
// and the BFF. The BFF delivers it only as an HttpOnly cookie, never in JSON.
const SessionCookieHeader = "x-opl-session-cookie"

// SessionExpiresHeader carries an updated RFC3339 session expiration timestamp
// from CloudIdentity to the BFF when an authenticated browser session slides
// forward (such as during GET /oauth2/authorize SSO).
const SessionExpiresHeader = "x-opl-session-expires-at"

// OutboundInterceptor presents the calling owner's identity and token on every
// outbound call. The target verifies the token against its own allowlist.
func OutboundInterceptor(owner interface{ String() string }, token string) grpc.UnaryClientInterceptor {
	ownerName := owner.String()
	return func(ctx context.Context, method string, request, reply any, conn *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(outboundIdentity(ctx, ownerName, token), method, request, reply, conn, opts...)
	}
}

func outboundStreamInterceptor(owner Service, token string) grpc.StreamClientInterceptor {
	ownerName := owner.String()
	return func(ctx context.Context, desc *grpc.StreamDesc, conn *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(outboundIdentity(ctx, ownerName, token), desc, conn, method, opts...)
	}
}

func outboundIdentity(ctx context.Context, owner, token string) context.Context {
	if peers := metadata.ValueFromOutgoingContext(ctx, PeerHeader); len(peers) == 1 && peers[0] == owner {
		if tokens := metadata.ValueFromOutgoingContext(ctx, TokenHeader); len(tokens) == 1 && tokens[0] == token {
			return ctx
		}
	}
	md, ok := metadata.FromOutgoingContext(ctx)
	if !ok || len(md) == 0 {
		return metadata.NewOutgoingContext(ctx, metadata.MD{
			PeerHeader:  {owner},
			TokenHeader: {token},
		})
	}
	// FromOutgoingContext returns a copy; overwrite our lowercase headers in place.
	md[PeerHeader] = []string{owner}
	md[TokenHeader] = []string{token}
	return metadata.NewOutgoingContext(ctx, md)
}

// ValidateDecision binds an uncached CloudIdentity response to the exact typed
// authorization request. An ALLOWED flag alone is never authority.
func ValidateDecision(request *api.AuthorizationRequest, decision *api.AuthorizationDecision, now time.Time) error {
	if request == nil || decision == nil || decision.GetIssuer() != api.AuthorizationIssuer_AUTHORIZATION_ISSUER_CLOUD_IDENTITY || decision.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED {
		return fmt.Errorf("CloudIdentity did not allow the request")
	}
	if strings.TrimSpace(request.GetActorId()) == "" || request.GetActorId() != decision.GetActorId() || !proto.Equal(request.GetScope(), decision.GetScope()) || request.GetAudienceOwner() != decision.GetAudienceOwner() || request.GetAction() != decision.GetAction() || !proto.Equal(request.GetResource(), decision.GetResource()) || request.GetSessionId() != decision.GetSessionId() || request.GetAcceptedOperationGrantId() != decision.GetAcceptedOperationGrantId() {
		return fmt.Errorf("CloudIdentity decision does not match actor, scope, session, grant, audience, action and resource")
	}
	if decision.GetPermissionVersion() <= 0 || decision.GetIssuedAt() == nil || decision.GetExpiresAt() == nil || decision.GetIssuedAt().CheckValid() != nil || decision.GetExpiresAt().CheckValid() != nil || decision.GetIssuedAt().AsTime().After(now) || !decision.GetExpiresAt().AsTime().After(now) || !decision.GetExpiresAt().AsTime().After(decision.GetIssuedAt().AsTime()) {
		return fmt.Errorf("CloudIdentity decision has invalid permission version or lifetime")
	}
	return nil
}
