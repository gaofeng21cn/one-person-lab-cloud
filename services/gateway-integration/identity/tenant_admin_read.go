package identity

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// The administrator's tenant reads.
//
// A personal customer owns exactly one Tenant, so suspending that Tenant is
// what suspends the customer account. The administrator can only act on a
// Tenant it can name, and the only place a Tenant id is published is the
// Tenant owner's own read: the contract's listTenants and getAdminTenant.
//
// The owner owns both facts. It authorizes the platform administrator again
// before it reads a row, and it answers with the same Tenant projection the
// member's own read uses, so the two reads can never disagree about one
// Tenant.

// tenantRow is one row of tenant.tenants.
//
// The columns are exactly the ones the owner's own Tenant read selects. The
// Tenant's billing subject is not on this row: it lives in the Gateway owner's
// wallet binding, which is a different owner's table.
type tenantRow struct {
	id      string
	name    string
	status  string
	restore sql.NullTime
	created time.Time
	updated time.Time
}

// message projects the row into the contract's Tenant message.
//
// It is the one projection the owner uses, so the administrator's read and the
// member's own read cannot disagree about the same Tenant. The asset custody
// status is the owner's own constant, and the public contract requires it, so
// it is never left at its zero value.
func (row tenantRow) message() *api.Tenant {
	out := &api.Tenant{
		Id:                 row.id,
		Name:               row.name,
		AssetCustodyStatus: api.TenantAssetCustodyStatusEnum_TENANT_ASSET_CUSTODY_STATUS_ENUM_TENANT_OWNED,
	}
	out.Status = api.TenantStatusEnum(api.TenantStatusEnum_value["TENANT_STATUS_ENUM_"+strings.ToUpper(row.status)])
	if row.restore.Valid {
		out.RestoreUntil = timestamppb.New(row.restore.Time)
	}
	out.CreatedAt = timestamppb.New(row.created)
	out.UpdatedAt = timestamppb.New(row.updated)
	return out
}

// scanTenantRow reads the owner's own Tenant projection from one row.
func scanTenantRow(scanner interface{ Scan(dest ...any) error }) (tenantRow, error) {
	var row tenantRow
	err := scanner.Scan(&row.id, &row.name, &row.status, &row.restore, &row.created, &row.updated)
	return row, err
}

// ListTenants answers the platform administrator's tenant list.
//
// The list is platform-scoped: it names every Tenant of the installation, so
// only a platform administrator may read it and the owner authorizes the
// action before it reads a row. The page is ordered by the Tenant id, so the
// cursor is the last id of the page the caller already received.
func (s *Service) ListTenants(ctx context.Context, r *api.ListTenantsRpcRequest) (*api.TenantPage, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	c := r.GetContext()
	if c == nil || c.GetScope().GetPlatform() == nil || strings.TrimSpace(c.GetActorId()) == "" || c.GetSessionId() == "" || strings.TrimSpace(c.GetRequestId()) == "" {
		return nil, denied()
	}
	decision, e := s.AuthorizeAction(ctx, &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_TENANT,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_LISTTENANTS,
		Resource:      &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT},
		RequestId:     c.GetRequestId(),
	})
	if e != nil {
		return nil, e
	}
	if decision.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED {
		return nil, status.Error(codes.PermissionDenied, "platform administrator authorization required")
	}
	n := pageLimit(r.GetQueryLimit())
	rows, e := s.DB.QueryContext(ctx, `SELECT id,name,status,restore_until,created_at,updated_at FROM tenant.tenants WHERE id>$1 ORDER BY id LIMIT $2`, r.GetQueryCursor(), n+1)
	if e != nil {
		return nil, persistence(e)
	}
	defer rows.Close()
	out := &api.TenantPage{}
	for rows.Next() {
		row, rowErr := scanTenantRow(rows)
		if rowErr != nil {
			return nil, persistence(rowErr)
		}
		out.Items = append(out.Items, row.message())
	}
	if e = rows.Err(); e != nil {
		return nil, persistence(e)
	}
	if len(out.Items) > n {
		out.Items = out.Items[:n]
		out.NextCursor = proto.String(out.Items[n-1].Id)
	}
	return out, nil
}

// GetAdminTenant answers the platform administrator's read of one Tenant.
//
// The read is authorized against the exact Tenant the request names, so a
// platform administrator reads a Tenant by its own id rather than by a
// remembered position in a list.
func (s *Service) GetAdminTenant(ctx context.Context, r *api.GetAdminTenantRpcRequest) (*api.Tenant, error) {
	if e := peer(ctx, owneridentity.ConsoleBFF); e != nil {
		return nil, e
	}
	c := r.GetContext()
	if c == nil || c.GetScope().GetPlatform() == nil || strings.TrimSpace(c.GetActorId()) == "" || c.GetSessionId() == "" || strings.TrimSpace(c.GetRequestId()) == "" {
		return nil, denied()
	}
	tenantID := strings.TrimSpace(r.GetTenantId())
	decision, e := s.AuthorizeAction(ctx, &api.AuthorizationRequest{
		Scope:         c.GetScope(),
		ActorId:       c.GetActorId(),
		SessionId:     c.SessionId,
		AudienceOwner: api.OwnerEnum_OWNER_ENUM_TENANT,
		Action:        api.AuthorizationActionEnum_AUTHORIZATION_ACTION_ENUM_GETADMINTENANT,
		Resource:      &api.AuthorizationResource{Kind: api.AuthorizationResourceKind_AUTHORIZATION_RESOURCE_KIND_TENANT, Id: proto.String(tenantID)},
		RequestId:     c.GetRequestId(),
	})
	if e != nil {
		return nil, e
	}
	if decision.GetResult() != api.AuthorizationResult_AUTHORIZATION_RESULT_ALLOWED {
		return nil, status.Error(codes.PermissionDenied, "platform administrator authorization required")
	}
	if tenantID == "" {
		return nil, status.Error(codes.InvalidArgument, "a tenant id is required")
	}
	row, e := scanTenantRow(s.DB.QueryRowContext(ctx, `SELECT id,name,status,restore_until,created_at,updated_at FROM tenant.tenants WHERE id=$1`, tenantID))
	if e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return nil, status.Error(codes.NotFound, "tenant not found")
		}
		return nil, persistence(e)
	}
	return row.message(), nil
}
