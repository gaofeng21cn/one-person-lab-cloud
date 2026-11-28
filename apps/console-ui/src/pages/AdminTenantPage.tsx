import { RefreshCw } from "lucide-react";

import type { AdminTenantDTO } from "../api/dtos.ts";
import { cloudIdentity } from "../app/console-identity.ts";
import type { TenantLifecycleController } from "../app/console-controller-types.ts";
import { tenantLifecycleAction } from "../app/tenant-lifecycle-controller-model.ts";
import { SourceState } from "../components/source/SourceState.tsx";
import { Alert, Badge, Button } from "../components/ui/index.ts";
import { formatDate } from "../console-model.ts";

// The administrator's tenant page.
//
// A personal customer owns exactly one Tenant, so the Tenant's status is the
// customer's account status. The row shows the Tenant's own facts and nothing
// else: the tenant's billing subject is not on the Tenant row, so the Console
// never shows a customer field it has not read from the owner.

function tenantStatusLabel(status: string) {
  return ({
    active: "正常",
    suspended: "已停用",
    deleting: "删除中",
    deleted: "已删除"
  } as Record<string, string>)[status] || status || "暂不可用";
}

function tenantStatusTone(status: string): "danger" | "secondary" | "success" | "warning" {
  if (status === "active") return "success";
  if (status === "suspended") return "danger";
  if (status === "deleting") return "warning";
  return "secondary";
}

function TenantRow({ controller, tenant }: { controller: TenantLifecycleController; tenant: AdminTenantDTO }) {
  const action = tenantLifecycleAction(tenant.status);
  const busy = controller.busyTenantIds.includes(tenant.id);
  return (
    <tr data-state={tenant.status}>
      <td><code className="account-subject-chip">{tenant.id}</code></td>
      <td><strong>{tenant.name}</strong></td>
      <td>
        <Badge color={tenantStatusTone(tenant.status)}>
          <span aria-hidden="true" className={`ss-dot ${tenant.status === "active" ? "ss-dot--ok" : tenant.status === "suspended" ? "ss-dot--bad" : "ss-dot--muted"}`} />
          {tenantStatusLabel(tenant.status)}
        </Badge>
      </td>
      <td>{formatDate(tenant.createdAt, true)}</td>
      <td>
        <div className="table-actions">
          {action === "suspend" ? (
            <Button busy={busy} color="danger" onClick={() => void controller.suspend(tenant.id)} size="sm" variant="outline">停用</Button>
          ) : null}
          {action === "reenable" ? (
            <Button busy={busy} onClick={() => void controller.reenable(tenant.id)} size="sm" variant="outline">恢复</Button>
          ) : null}
        </div>
      </td>
    </tr>
  );
}

function TenantTable({ controller, tenants }: { controller: TenantLifecycleController; tenants: AdminTenantDTO[] }) {
  return (
    <div aria-label="租户列表" className="table-wrap" role="region" tabIndex={0}>
      <table className="ops-table admin-tenant-table">
        <thead><tr><th>租户 ID</th><th>名称</th><th>状态</th><th>创建时间</th><th>操作</th></tr></thead>
        <tbody>{tenants.map((tenant) => <TenantRow controller={controller} key={tenant.id} tenant={tenant} />)}</tbody>
      </table>
    </div>
  );
}

export function AdminTenantPage({ controller }: { controller: TenantLifecycleController }) {
  const tenants = controller.tenants.value?.available ? controller.tenants.value.data.items : [];
  const nextCursor = controller.tenants.value?.available ? controller.tenants.value.data.nextCursor : undefined;
  return (
    <section className="admin-dashboard" data-slide="A-TEN-01">
      <section className="panel">
        <div className="panel-title">
          <div><h2>租户管理</h2><span>{tenants.length ? `${tenants.length} 个租户` : ""}</span></div>
          <div className="table-actions">
            <Button onClick={() => void controller.refresh()} size="sm" variant="outline"><RefreshCw aria-hidden size={16} />刷新</Button>
          </div>
        </div>
        {cloudIdentity ? (
          <SourceState
            empty={tenants.length === 0}
            emptyDescription="当前没有租户。"
            emptyTitle="暂无租户"
            error={controller.tenants.error}
            loading={controller.tenants.loading}
            onRetry={() => void controller.refresh()}
            source={controller.tenants.value}
            unavailableTitle="租户列表暂不可用"
          >
            {() => (
              <>
                <TenantTable controller={controller} tenants={tenants} />
                {nextCursor ? (
                  <div className="table-actions">
                    <Button onClick={() => void controller.loadMore()} size="sm" variant="outline">加载更多租户</Button>
                  </div>
                ) : null}
              </>
            )}
          </SourceState>
        ) : (
          <Alert
            color="info"
            description="当前构建直连 Control Plane，没有可以读取或停用租户的租户所有者。此处不提供任何替代路由。"
            title="租户管理仅在 Cloud 身份 Console 中可用"
          />
        )}
      </section>
    </section>
  );
}
