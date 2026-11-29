package clients

import (
	"context"
	"fmt"

	api "opl-cloud/packages/contracts/go/api"
)

// The announcements belong to CloudIdentity, the owner of the identity the
// reader and the platform administrator are. The BFF forwards the live
// session reference and the caller's own intent; the owner resolves the
// reader, decides whether an announcement is readable and writes the receipt.
func (c *Clients) ListAnnouncements(ctx context.Context, call *api.CallContext, page, pageSize int) (*api.AnnouncementPage, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.ListAnnouncements(ctx, &api.ListAnnouncementsRpcRequest{Context: call, Page: int32(page), PageSize: int32(pageSize)})
}

func (c *Clients) MarkAnnouncementRead(ctx context.Context, call *api.CallContext, announcementID string) (*api.AnnouncementRead, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.MarkAnnouncementRead(ctx, &api.MarkAnnouncementReadRpcRequest{Context: call, AnnouncementId: announcementID})
}

func (c *Clients) ListOperatorAnnouncements(ctx context.Context, call *api.CallContext, page, pageSize int) (*api.AnnouncementPage, error) {
	if c.tenant == nil {
		return nil, fmt.Errorf("CloudIdentity: %w", ErrUpstreamUnconfigured)
	}
	return c.tenant.ListOperatorAnnouncements(ctx, &api.ListAnnouncementsRpcRequest{Context: call, Page: int32(page), PageSize: int32(pageSize)})
}
