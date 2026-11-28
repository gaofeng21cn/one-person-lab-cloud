package identity_test

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	api "opl-cloud/packages/contracts/go/api"
	"opl-cloud/packages/contracts/go/owneridentity"
)

// TestTenantAdminReadPostgresLifecycle proves the administrator's tenant reads
// over the real owner's own facts: the list is empty before any Tenant exists,
// it names the Tenant once one does, its cursor walks the whole list, the
// single read answers for the Tenant it names and refuses an unknown one, and a
// customer is never a platform administrator.
func TestTenantAdminReadPostgresLifecycle(t *testing.T) {
	sys := tenantSuspensionSystem(t)
	ctx := t.Context()
	adminCookie, _ := memberLogin(t, sys.bffClient, "admin@example.test")
	customerCookie, _ := memberLogin(t, sys.bffClient, "customer@example.test")
	adminSession := owneridentity.SessionReference(adminCookie)
	customerSession := owneridentity.SessionReference(customerCookie)

	// The installation has no Tenant yet, so the administrator's list is empty
	// and names no cursor.
	t.Run("empty list", func(t *testing.T) {
		page, err := sys.bffClient.ListTenants(ctx, &api.ListTenantsRpcRequest{
			Context: platformCall("103", adminSession, "req-list-empty", "idem-list-empty"),
		})
		if err != nil {
			t.Fatalf("ListTenants: %v", err)
		}
		if len(page.GetItems()) != 0 {
			t.Fatalf("the empty installation returned tenants: %+v", page.GetItems())
		}
		if page.NextCursor != nil {
			t.Fatalf("an empty page named a cursor: %q", page.GetNextCursor())
		}
	})

	if _, err := sys.db.ExecContext(ctx, `
		INSERT INTO tenant.tenants(id,name) VALUES('tenant-alpha','Alpha customer');
		INSERT INTO tenant.tenants(id,name) VALUES('tenant-beta','Beta customer');
		INSERT INTO tenant.tenants(id,name) VALUES('tenant-gamma','Gamma customer');
		INSERT INTO tenant.tenant_members(id,tenant_id,actor_id,role) VALUES('member-alpha','tenant-alpha','201','owner')`); err != nil {
		t.Fatal(err)
	}

	// The list names every Tenant of the installation, with the owner's own
	// status projection.
	t.Run("one tenant and the whole list", func(t *testing.T) {
		page, err := sys.bffClient.ListTenants(ctx, &api.ListTenantsRpcRequest{
			Context: platformCall("103", adminSession, "req-list-all", "idem-list-all"),
		})
		if err != nil {
			t.Fatalf("ListTenants: %v", err)
		}
		if len(page.GetItems()) != 3 {
			t.Fatalf("the list named %d tenants: %+v", len(page.GetItems()), page.GetItems())
		}
		first := page.GetItems()[0]
		if first.GetId() != "tenant-alpha" || first.GetName() != "Alpha customer" {
			t.Fatalf("the first tenant is not the first by id: %+v", first)
		}
		if first.GetStatus() != api.TenantStatusEnum_TENANT_STATUS_ENUM_ACTIVE {
			t.Fatalf("the tenant status is not the owner's own projection: %+v", first)
		}
		if first.GetAssetCustodyStatus() != api.TenantAssetCustodyStatusEnum_TENANT_ASSET_CUSTODY_STATUS_ENUM_TENANT_OWNED {
			t.Fatalf("the tenant carries no asset custody status: %+v", first)
		}
		if first.GetCreatedAt() == nil || first.GetUpdatedAt() == nil {
			t.Fatalf("the tenant carries no timestamps: %+v", first)
		}
	})

	// The cursor walks the list: the page after the cursor continues where the
	// previous page ended and the last page names no cursor.
	t.Run("cursor paging", func(t *testing.T) {
		first, err := sys.bffClient.ListTenants(ctx, &api.ListTenantsRpcRequest{
			Context:    platformCall("103", adminSession, "req-list-page-1", "idem-list-page-1"),
			QueryLimit: proto.Int32(2),
		})
		if err != nil {
			t.Fatalf("ListTenants: %v", err)
		}
		if len(first.GetItems()) != 2 {
			t.Fatalf("the first page named %d tenants: %+v", len(first.GetItems()), first.GetItems())
		}
		if first.GetItems()[0].GetId() != "tenant-alpha" || first.GetItems()[1].GetId() != "tenant-beta" {
			t.Fatalf("the first page is not ordered by id: %+v", first.GetItems())
		}
		if first.GetNextCursor() != "tenant-beta" {
			t.Fatalf("the first page named the wrong cursor: %q", first.GetNextCursor())
		}
		second, err := sys.bffClient.ListTenants(ctx, &api.ListTenantsRpcRequest{
			Context:     platformCall("103", adminSession, "req-list-page-2", "idem-list-page-2"),
			QueryCursor: proto.String(first.GetNextCursor()),
			QueryLimit:  proto.Int32(2),
		})
		if err != nil {
			t.Fatalf("ListTenants: %v", err)
		}
		if len(second.GetItems()) != 1 || second.GetItems()[0].GetId() != "tenant-gamma" {
			t.Fatalf("the second page is not the rest of the list: %+v", second.GetItems())
		}
		if second.NextCursor != nil {
			t.Fatalf("the last page named a cursor: %q", second.GetNextCursor())
		}
	})

	// The single read answers for the Tenant it names.
	t.Run("get admin tenant hit", func(t *testing.T) {
		tenant, err := sys.bffClient.GetAdminTenant(ctx, &api.GetAdminTenantRpcRequest{
			Context:  platformCall("103", adminSession, "req-get-tenant", "idem-get-tenant"),
			TenantId: "tenant-beta",
		})
		if err != nil {
			t.Fatalf("GetAdminTenant: %v", err)
		}
		if tenant.GetId() != "tenant-beta" || tenant.GetName() != "Beta customer" {
			t.Fatalf("the read named another tenant: %+v", tenant)
		}
		if tenant.GetStatus() != api.TenantStatusEnum_TENANT_STATUS_ENUM_ACTIVE {
			t.Fatalf("the read carries another status: %+v", tenant)
		}
	})

	// A Tenant that does not exist is not found, not an empty Tenant.
	t.Run("get admin tenant not found", func(t *testing.T) {
		tenant, err := sys.bffClient.GetAdminTenant(ctx, &api.GetAdminTenantRpcRequest{
			Context:  platformCall("103", adminSession, "req-get-absent", "idem-get-absent"),
			TenantId: "tenant-absent",
		})
		if status.Code(err) != codes.NotFound {
			t.Fatalf("an unknown tenant was read: %+v err=%v", tenant, err)
		}
	})

	// A customer is not a platform administrator, so neither read is served.
	t.Run("a customer is refused", func(t *testing.T) {
		if _, err := sys.bffClient.ListTenants(ctx, &api.ListTenantsRpcRequest{
			Context: platformCall("201", customerSession, "req-customer-list", "idem-customer-list"),
		}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("a customer listed the tenants: %v", err)
		}
		if _, err := sys.bffClient.GetAdminTenant(ctx, &api.GetAdminTenantRpcRequest{
			Context:  platformCall("201", customerSession, "req-customer-get", "idem-customer-get"),
			TenantId: "tenant-alpha",
		}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("a customer read a tenant: %v", err)
		}
	})
}
