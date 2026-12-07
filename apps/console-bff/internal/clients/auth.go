package clients

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

func (c *Clients) LoginContext(ctx context.Context) (*api.LoginContext, string, error) {
	if c.tenant == nil {
		return nil, "", fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	var header metadata.MD
	out, e := c.tenant.GetLoginContext(ctx, &api.GetLoginContextRpcRequest{}, grpc.Header(&header))
	return out, cookie(header), e
}
func (c *Clients) Login(ctx context.Context, challenge string, input *api.LoginRequest) (*api.Session, string, error) {
	if c.tenant == nil {
		return nil, "", fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	var header metadata.MD
	out, e := c.tenant.Login(ctx, &api.LoginRpcRequest{Context: &api.CallContext{SessionId: &challenge}, Body: input}, grpc.Header(&header))
	return out, cookie(header), e
}
func (c *Clients) Logout(ctx context.Context, ref string) error {
	if c.tenant == nil {
		return fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	_, e := c.tenant.Logout(ctx, &api.LogoutRpcRequest{Context: &api.CallContext{SessionId: &ref}})
	return e
}
func (c *Clients) BeginPasskeyLogin(ctx context.Context) (*api.PasskeyOptionsResponse, string, error) {
	if c.tenant == nil {
		return nil, "", fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	var header metadata.MD
	out, e := c.tenant.BeginPasskeyLogin(ctx, &api.BeginPasskeyLoginRpcRequest{}, grpc.Header(&header))
	return out, cookie(header), e
}
func (c *Clients) FinishPasskeyLogin(ctx context.Context, challenge string, body *api.FinishPasskeyLoginRequest) (*api.Session, string, error) {
	if c.tenant == nil {
		return nil, "", fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	var header metadata.MD
	out, e := c.tenant.FinishPasskeyLogin(ctx, &api.FinishPasskeyLoginRpcRequest{ChallengeId: challenge, Body: body}, grpc.Header(&header))
	return out, cookie(header), e
}
func (c *Clients) ListPasskeys(ctx context.Context) (*api.PasskeyListResponse, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.ListPasskeys(ctx, &api.ListPasskeysRpcRequest{Context: CallContext(ctx)})
}
func (c *Clients) BeginPasskeyRegistration(ctx context.Context, body *api.BeginPasskeyRegistrationRequest) (*api.PasskeyOptionsResponse, string, error) {
	if c.tenant == nil {
		return nil, "", fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	var header metadata.MD
	out, e := c.tenant.BeginPasskeyRegistration(ctx, &api.BeginPasskeyRegistrationRpcRequest{Context: CallContext(ctx), Body: body}, grpc.Header(&header))
	return out, cookie(header), e
}
func (c *Clients) FinishPasskeyRegistration(ctx context.Context, challenge string, body *api.FinishPasskeyRegistrationRequest) (*api.PasskeyCredential, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.FinishPasskeyRegistration(ctx, &api.FinishPasskeyRegistrationRpcRequest{Context: CallContext(ctx), ChallengeId: challenge, Body: body})
}
func (c *Clients) DeletePasskey(ctx context.Context, passkeyID string) error {
	if c.tenant == nil {
		return fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	_, e := c.tenant.DeletePasskey(ctx, &api.DeletePasskeyRpcRequest{Context: CallContext(ctx), PasskeyId: passkeyID})
	return e
}
func (c *Clients) GetNotificationEmail(ctx context.Context) (*api.NotificationEmailState, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.GetNotificationEmail(ctx, &api.GetNotificationEmailRpcRequest{Context: CallContext(ctx)})
}
func (c *Clients) StartNotificationEmailVerification(ctx context.Context, body *api.StartNotificationEmailVerificationRequest) (*api.NotificationEmailState, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.StartNotificationEmailVerification(ctx, &api.StartNotificationEmailVerificationRpcRequest{Context: CallContext(ctx), Body: body})
}
func (c *Clients) ConfirmNotificationEmailVerification(ctx context.Context, body *api.ConfirmNotificationEmailVerificationRequest) (*api.NotificationEmailState, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.ConfirmNotificationEmailVerification(ctx, &api.ConfirmNotificationEmailVerificationRpcRequest{Context: CallContext(ctx), Body: body})
}
func (c *Clients) DeleteNotificationEmail(ctx context.Context) error {
	if c.tenant == nil {
		return fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	_, e := c.tenant.DeleteNotificationEmail(ctx, &api.DeleteNotificationEmailRpcRequest{Context: CallContext(ctx)})
	return e
}
func cookie(header metadata.MD) string {
	v := header.Get(owneridentity.SessionCookieHeader)
	if len(v) != 1 {
		return ""
	}
	return v[0]
}
