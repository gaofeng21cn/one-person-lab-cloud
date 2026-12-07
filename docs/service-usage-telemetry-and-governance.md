# Companion Service Usage Telemetry & Centralized Access Governance

Owner: `one-person-lab-cloud`
Purpose: `service_usage_telemetry_and_governance_plan`
State: `active_target_reference`

This document defines the phased implementation plan for per-service, per-actor
usage telemetry (adoption, frequency, and duration), fail-closed onboarding
defaults for new companion services, and retirement of residual application-side
static email/subject allowlists across the OPL Cloud ecosystem. Entitlement
authority and discovery mechanics remain owned by
[service-entitlements-and-discovery.md](service-entitlements-and-discovery.md),
runtime configuration decoupling remains owned by
[runtime-configuration-and-decoupling.md](runtime-configuration-and-decoupling.md),
account segmentation remains owned by
[user-governance-and-billing-segmentation.md](product/user-governance-and-billing-segmentation.md),
and open delivery tracking lives in [roadmap.md](roadmap.md).

## 1. Background & Problem Statement

OPL Cloud (`CloudIdentity` in `services/gateway-integration`, `opl_tenant`
schema) is the single authentication and entitlement authority for downstream
companion services (`service_catalog`, `service_entitlements`, `oidc_clients`)
and already collects coarse feature-flag telemetry in
`tenant.feature_usage_daily` (migration `0019_feature_flags_and_usage_telemetry.sql`).

Operating real companion services against shared identity reveals three gaps:

1. **Coarse Usage Visibility ("Entitled" vs. "Actually Used")**:
   - `tenant.feature_usage_daily` aggregates only top-level feature flags
     (`oidc_provider`, `companion_service_grants`), not individual `service_id`
     entries or per-user breakdowns.
   - `tenant.oidc_clients.last_used_at` records only one global timestamp per
     client, without user identity, call frequency, or active days.
   - In Console `/admin/services` and `/admin/accounts`, operators can see who
     is *entitled* (including default-open services such as
     `active_gateway_default_with_overrides`), but cannot tell which accounts
     actually use a service versus hold unused default/manual access.
2. **Missing Duration & Session Granularity**:
   - Cloud as an IdP observes token issuance (`IssueServiceGrant`,
     `ExchangeOIDCCode`), not when a WebSocket relay disconnects, a web console
     session idles out, or an MCP tool loop completes.
   - Companion services with always-on daemon/host peers (for example remote
     desktop hosts or router sync agents) must separate **background host online
     duration** from **interactive client usage duration** so passive daemon
     uptime does not look like active human adoption.
3. **Overly Broad Onboarding Defaults & Residual Static Allowlists**:
   - `AdminServiceOidcManager.tsx` (`emptyServiceForm`) currently initializes new
     catalog entries with `admissionMode = "active_gateway_default_with_overrides"`,
     meaning newly added services immediately admit all active Gateway accounts
     unless the operator remembers to switch to `allowlist_only`.
   - Some downstream portals and operations dashboards still gate access via
     static allowlist environment variables (such as allowed-email or
     allowed-subject lists) instead of delegating both admission and role
     claims (`opl_role`) to OPL Cloud `allowlist_only` entitlements.

## 2. Goals & Design Principles

- **Single Cloud Authority, Zero App-Side Hard Allowlists**: Every companion
  service and operator portal registers a `service_id` in
  `tenant.service_catalog` and binds its OIDC client (`service_id`) or grant
  audience to Cloud. Services rely on Cloud's admission check and signed role
  claims (`role` / `opl_role`) instead of maintaining independent email/subject
  allowlists.
- **Fail-Closed Default for New Services**: Creating a new service in Console
  defaults to `admission_mode = "allowlist_only"` and optionally grants explicit
  access (role `admin` or `user`) only to the creating operator for initial
  development and testing. Expanding access to broader segments happens later in
  Console with zero code changes or redeploys.
- **Privacy-Preserving Daily Aggregates (Never a Request Log)**: Mirroring
  `tenant.feature_usage_daily`, `CloudIdentity` stores daily per-`(bucket_date,
  service_id, actor_id)` counters and duration totals in `Asia/Shanghai`
  calendar buckets—never raw request logs, IP addresses, message contents, or
  device names.
- **Fail-Open Telemetry**: Usage instrumentation and Phase 2 downstream usage
  reporting must never block, delay, or fail OAuth2/OIDC logins, `service-grant`
  issuance, or companion data-plane traffic.
- **Native Placement in Existing Console Surfaces**: Do not add a new top-level
  navigation tab. Integrate service-level adoption into `/admin/services` and
  user-level per-service activity into `/admin/accounts` Inspector.

## 3. Target Data Model (`services/gateway-integration/migrations/`)

> **Migration Numbering Note**: Verify the highest existing migration file on
> the target integration branch before creating the SQL file (`main` ends at
> `0020_passkeys.sql`, while concurrent feature branches may already use
> `0021_*`/`0022_*`). Assign the next sequential prefix
> `NNNN_service_usage_telemetry.sql`.

### 3.1 `tenant.service_usage_daily` (Phase 1 + Phase 2 Columns)

```sql
CREATE TABLE tenant.service_usage_daily (
  bucket_date DATE NOT NULL,
  service_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  grant_issue_count BIGINT NOT NULL DEFAULT 0,
  oidc_login_count BIGINT NOT NULL DEFAULT 0,
  oidc_refresh_count BIGINT NOT NULL DEFAULT 0,
  session_count BIGINT NOT NULL DEFAULT 0,
  client_active_seconds BIGINT NOT NULL DEFAULT 0,
  host_online_seconds BIGINT NOT NULL DEFAULT 0,
  first_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (bucket_date, service_id, actor_id),
  CHECK (service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
  CHECK (actor_id <> '' AND actor_id = btrim(actor_id)),
  CHECK (grant_issue_count >= 0),
  CHECK (oidc_login_count >= 0),
  CHECK (oidc_refresh_count >= 0),
  CHECK (session_count >= 0),
  CHECK (client_active_seconds >= 0),
  CHECK (host_online_seconds >= 0)
);

CREATE INDEX idx_service_usage_daily_service_date
  ON tenant.service_usage_daily (service_id, bucket_date DESC);

CREATE INDEX idx_service_usage_daily_actor_service
  ON tenant.service_usage_daily (actor_id, service_id, bucket_date DESC);
```

Column semantics:
- `grant_issue_count`: successful `IssueServiceGrant` calls (Phase 1).
- `oidc_login_count`: successful `ExchangeOIDCCode` (`grant_type=authorization_code`)
  calls where the client is linked to `service_id` (Phase 1).
- `oidc_refresh_count`: successful `ExchangeOIDCCode` (`grant_type=refresh_token`)
  calls where the client is linked to `service_id` (Phase 1).
- `session_count`: interactive downstream sessions reported by the companion
  service (Phase 2).
- `client_active_seconds`: interactive user/client/web/mobile/MCP usage duration
  reported by the companion service (Phase 2).
- `host_online_seconds`: background host/agent/router daemon uptime reported by
  the companion service, kept strictly separate from `client_active_seconds`
  (Phase 2).

### 3.2 Phase 2 Idempotency & Ingest Auth Extensions

Add in the same migration (or a follow-up Phase 2 migration if splitting PRs):

1. `ALTER TABLE tenant.service_catalog ADD COLUMN telemetry_token_sha256 TEXT NOT NULL DEFAULT '';`
   (stores only the SHA-256 hex digest of an optional per-service ingest bearer
   token, matching `tenant.oidc_clients.client_secret_sha256`).
2. `tenant.service_usage_report_batches`:
   ```sql
   CREATE TABLE tenant.service_usage_report_batches (
     service_id TEXT NOT NULL,
     reporter_id TEXT NOT NULL,
     window_start TIMESTAMPTZ NOT NULL,
     window_end TIMESTAMPTZ NOT NULL,
     record_count INTEGER NOT NULL DEFAULT 0,
     received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
     PRIMARY KEY (service_id, reporter_id, window_start, window_end),
     CHECK (service_id ~ '^[a-z][a-z0-9_]{1,63}$'),
     CHECK (reporter_id <> '' AND reporter_id = btrim(reporter_id)),
     CHECK (window_end > window_start),
     CHECK (record_count >= 0)
   );
   ```

Grant `SELECT, INSERT, UPDATE, DELETE` on both tables to `opl_tenant_writer`.

## 4. Phase 1: Cloud-Side Telemetry, Safe Defaults & Console UI

Phase 1 delivers immediate adoption visibility inside `one-person-lab-cloud` with
**zero changes required in downstream companion repositories**.

### 4.1 Backend Instrumentation (`services/gateway-integration/identity/`)

1. **Buffered Daily Aggregator**:
   - Add a non-blocking buffered telemetry aggregator inside `identity` (mirroring
     `apps/console-bff/internal/httpapi/feature_flags.go`'s 15-second batch flush
     and graceful shutdown drain, plus a direct synchronous flush helper for tests).
   - Bucket dates use `time.FixedZone("Asia/Shanghai", 8*60*60)` (`YYYY-MM-DD`)
     to stay consistent with `loadFeatureUsageStats` in `feature_flags.go`.
   - Upsert SQL sets:
     - `grant_issue_count = tenant.service_usage_daily.grant_issue_count + EXCLUDED.grant_issue_count`
     - `oidc_login_count = tenant.service_usage_daily.oidc_login_count + EXCLUDED.oidc_login_count`
     - `oidc_refresh_count = tenant.service_usage_daily.oidc_refresh_count + EXCLUDED.oidc_refresh_count`
     - `first_used_at = LEAST(tenant.service_usage_daily.first_used_at, EXCLUDED.first_used_at)`
     - `last_used_at = GREATEST(tenant.service_usage_daily.last_used_at, EXCLUDED.last_used_at)`
   - Errors are logged and dropped so auth never fails due to telemetry I/O.
2. **Event Hooks**:
   - `IssueServiceGrant` (`service_entitlements.go`): after `signJWT` succeeds,
     enqueue `(serviceID, actorID, grantIssue=1, now)`.
   - `ExchangeOIDCCode` (`oidc.go`): after token issuance succeeds and
     `client.ServiceID != ""`, enqueue `(client.ServiceID, actorID, oidcLogin=1, now)`
     for `authorization_code` or `(client.ServiceID, actorID, oidcRefresh=1, now)`
     for `refresh_token`. Note: update `exchangeOIDCRefreshToken` (or return the
     resolved `actorID`) so refresh grants record `actorID` without extra lookups.

### 4.2 Fail-Closed New-Service Onboarding Default

1. **Console Form Default (`apps/console-ui/src/pages/AdminServiceOidcManager.tsx`)**:
   - Change `emptyServiceForm().admissionMode` from
     `"active_gateway_default_with_overrides"` to `"allowlist_only"`.
   - When creating a new service (`!editingExisting`) with `admissionMode === "allowlist_only"`,
     show a checked-by-default checkbox: `"同时授权当前管理员用于开发测试"`
     ("Grant access to current operator for dev/testing").
2. **Atomic/Immediate Operator Self-Grant**:
   - Either pass `grantCallerAccess: boolean` in `UpsertServiceCatalogEntryRequest`
     (handled inside `UpsertServiceCatalogEntry` in `runtime_catalog_oidc.go` by
     upserting `(callerActorID, serviceID, enabled=true, role="admin", reason="initial_operator_dev_grant")`
     into `tenant.service_entitlements` in the same transaction) or have the
     Console handler follow `createOperatorService` with `setServiceEntitlement`.
     Keeping it in `UpsertServiceCatalogEntry` guarantees atomicity even if the
     browser closes mid-request.

### 4.3 Contracts, RPCs & BFF Endpoints

Update `packages/contracts/proto/internal.proto` (plus `generate_policy.py` if
new `AuthorizationActionEnum` values are introduced, `docs/spec/target/03_api_contract_complete.yaml`,
and generated artifacts via `npm run generate:openapi` / Go codegen):

1. **Service-Level Summary**:
   - BFF: `GET /api/v2/operator/services/usage-summary?windowDays=7|30|90|180` (default `30`).
   - Returns `{ windowDays, items: [...] }`, one item per catalog `serviceId`:
     - `serviceId`
     - `entitledUserCount`: active Gateway accounts that currently pass effective admission for `serviceId`
     - `activeUserCount`: distinct `actor_id` with any usage event (`grant_issue_count + oidc_login_count + oidc_refresh_count + session_count + client_active_seconds + host_online_seconds > 0`) in the window
     - `entitledUnusedCount`: `max(0, entitledUserCount - activeUserCount)` (computed via exact set difference on active accounts)
     - `totalAuthEvents`: sum of `grant_issue_count + oidc_login_count + oidc_refresh_count`
     - `totalSessions`, `totalClientActiveSeconds`, `totalHostOnlineSeconds`
     - `lastUsedAt` (nullable RFC3339)
     - `hasDurationTelemetry`: boolean (`totalClientActiveSeconds > 0 || totalHostOnlineSeconds > 0`)
2. **Per-Service User Breakdown**:
   - BFF: `GET /api/v2/operator/services/{serviceId}/usage-users?windowDays=30&usageFilter=all|active|unused&segment=&hideTestAccounts=false&search=&page=1&pageSize=50`
   - Combines Gateway active directory users (`s.Gateway.ListUsers`),
     `tenant.account_classifications`, `tenant.service_entitlements` /
     `tenant.link_relay_entitlements`, and aggregated `tenant.service_usage_daily`
     rows for `serviceId`:
     - `actorId`, `email`, `displayName`, `segment`, `accountStatus`
     - `entitled` (effective boolean), `entitlementSource` (`"explicit_enabled"` | `"default_enabled"` | `"explicit_disabled"` | `"not_entitled"`), `role`
     - `activeDays` (count of distinct `bucket_date` with activity in window)
     - `authEvents`, `grantIssues`, `oidcLogins`, `oidcRefreshes`
     - `sessionCount`, `clientActiveSeconds`, `hostOnlineSeconds`
     - `firstUsedAt`, `lastUsedAt`
   - Note: `usageFilter=active` shows users with `authEvents > 0 || sessionCount > 0 || clientActiveSeconds > 0 || hostOnlineSeconds > 0` (even if entitlement was later revoked); `usageFilter=unused` shows `entitled === true` with zero activity in the window.
3. **Per-Account Projection (`ServiceEntitlementReadback`)**:
   - Add optional 30-day usage summary fields (`usage_30d_auth_events`,
     `usage_30d_active_days`, `usage_30d_client_active_seconds`,
     `usage_30d_host_online_seconds`, `last_used_at`) to `ServiceEntitlementReadback`
     in `internal.proto`, populated inside `ListServiceEntitlements` (`service_entitlements.go`)
     and serialized in `serializeServiceEntitlementReadback` (`operator_service_entitlements.go`).
   - Because `readOperatorAccounts` (`operator_accounts.go`) already calls
     `projectOperatorServiceEntitlements`, `/admin/accounts` Inspector receives
     per-service usage metrics with zero additional HTTP round-trips.

### 4.4 Console UI Integration (`apps/console-ui/src/`)

1. **`/admin/services` (`AdminServiceOidcManager.tsx` & `AdminPages.tsx`)**:
   - Add a `SegmentedControl` for statistical window (`近 7 天`, `近 30 天`,
     `近 90 天`, `近 180 天`, default `30`).
   - Add a **「近 N 天使用」** column in the Services table displaying:
     - `活跃 X / 授权 Y 人` (distinguishing active users from entitled-only users)
     - `登录/授权 M 次` (and `客户端活跃 X.Xh` when `hasDurationTelemetry` is true)
     - `最近活跃：<time>` or `暂无使用记录`
   - Add a **「使用明细」** row action opening a slide-over drawer/modal for
     that service:
     - Top filter tabs: `实际使用` (`active`), `仅授权未使用` (`unused`), `全部` (`all`).
     - Optional segment selector & `"隐藏测试/其他账号"` toggle (`segment !== "other" && segment !== "sandbox_test"`).
     - Table columns: 用户（邮箱/名称/分组）、授权状态（默认开放 / 手动开启 / 未授权 / 已停用）、活跃天数、登录与签发次数、使用时长（主展示 `clientActiveSeconds`，若有后台挂机则补充 `宿主在线 hostOnlineSeconds`）、最近使用时间、快捷操作（停用/授权）。
2. **`/admin/accounts` (`AdminAccountInspector.tsx`)**:
   - Inside the「能力与权限」tab, under each service entitlement toggle
     (`OPL Gateway`, `OPL Link 直连`, `OPL Link 云端中转`, and dynamic companion
     services), render a compact muted subtitle:
     - Active user: `近 30 天 ${authEvents} 次（${activeDays} 天）· ${clientHours} · 最近 ${lastUsed}`
     - Entitled but unused: `已授权 · 近 30 天无使用记录`
     - Not entitled and unused: `未授权 · 暂无使用记录`

## 5. Phase 2: Downstream Duration Telemetry & Static Allowlist Retirement

Phase 2 adds accurate session/duration measurement from companion services and
removes residual static allowlists from downstream apps.

### 5.1 Telemetry Ingest API (`apps/console-bff` & `services/gateway-integration`)

1. **Per-Service Telemetry Ingest Token**:
   - Add `POST /api/v2/operator/services/{serviceId}/rotate-telemetry-token`
     (matching `rotateOperatorOidcClientSecretHandler` in `operator_runtime_config.go`),
     generating a random secret, storing only its SHA-256 hex digest in
     `tenant.service_catalog.telemetry_token_sha256`, and returning the
     plaintext secret once in the operator modal.
2. **Idempotent Ingest Endpoint**:
   - `POST /api/v2/companion/usage-reports` (excluded from browser session/CSRF
     cookies; `Cache-Control: no-store`; max body `64 KiB`; per-service & per-IP
     rate limit).
   - Authentication: `Authorization: Bearer <service_telemetry_token>` matched in
     constant time against `telemetry_token_sha256`.
   - Request payload:
     ```json
     {
       "service_id": "link_relay",
       "reporter_id": "relay-node-01",
       "window_start": "2026-12-07T04:00:00Z",
       "window_end": "2026-12-07T04:15:00Z",
       "records": [
         {
           "actor_id": "6",
           "session_count": 3,
           "client_active_seconds": 1840,
           "host_online_seconds": 900,
           "last_used_at": "2026-12-07T04:14:32Z"
         }
       ]
     }
     ```
   - Validation & idempotency:
     - Reject mismatched `service_id`, `window_end <= window_start`, windows
       longer than 24 hours, negative values, or absurd per-record seconds
       (`> 86400 * 32`).
     - Bucket date derived from `window_end` in `Asia/Shanghai`.
     - Inside a single transaction, insert `(service_id, reporter_id, window_start, window_end)`
       into `tenant.service_usage_report_batches` with `ON CONFLICT DO NOTHING`.
       Only if a new batch row is inserted (`RowsAffected == 1`), additively upsert
       `records` into `tenant.service_usage_daily`. Duplicate retries return
       `200 OK` with `{ "accepted": true, "deduplicated": true }`.

### 5.2 Companion Service Reporters (Downstream Repositories)

Each downstream service implements a small fail-open reporter (~80–150 lines)
flushing every 15 minutes and on graceful shutdown:

1. **Real-Time Relay Service (`opl-link`, `service/src/relay.ts`)**:
   - Cache `scope -> actorId` in memory when `CloudGrantVerifier.verify()`
     succeeds (avoid writing plaintext `actorId` into relay disk files).
   - Track active WebSocket lifetimes between `ws_hello_authenticated` and close:
     - `role === "client"` (Web or mobile): increment `client_active_seconds` and
       `session_count` on connect/disconnect/flush ticks.
     - `role === "host"`: increment `host_online_seconds` (never mixed with
       `client_active_seconds`).
2. **Multi-Tenant Web & MCP Services (for example MailX)**:
   - Attribute web session activity from OIDC `sub` (`actor_id`): each
     authenticated request or periodic heartbeat advances active span capped at
     `min(delta, 15m)` so idle open tabs do not inflate duration.
   - Count MCP tool calls / active session spans similarly and flush per 15m
     window.
3. **Portal / Control-Plane Services (for example Desk / NetFleet Web)**:
   - Measure active authenticated browser session spans (`min(delta, 15m)`)
     rather than automated router heartbeats.

### 5.3 Retiring Static App-Side Allowlists

1. Ensure every internal or single-owner portal has a `service_catalog` entry
   with `admission_mode = "allowlist_only"` and explicit entitlements in
   `tenant.service_entitlements` (setting `role = "admin"` for operators).
2. Configure the portal's OIDC client with its `service_id` so Cloud's
   `AuthorizeOIDCRequest` and `ExchangeOIDCCode` enforce `allowlist_only`
   admission before issuing tokens, and include the service's `role` (`opl_role`)
   in the ID token / UserInfo response.
3. Update downstream portal auth layers to authorize solely from verified OIDC
   admission + `opl_role === "admin"` (for admin-only portals), removing static
   `ALLOWED_*_EMAILS` / `ALLOW_SUBJECTS` variables from production configs
   (retaining at most an empty optional emergency override if required for
   disaster recovery when Cloud is unreachable).

## 6. Verification & Acceptance Criteria

### Local Verification Commands (`one-person-lab-cloud`)

- Backend & migrations:
  - `go test ./services/gateway-integration/... ./apps/console-bff/...`
  - Postgres migration isolation & query tests (`npm run verify:local:full` or
    focused `go test -tags=postgres ...` when local Postgres is configured)
- Contracts & product boundary:
  - `npm run generate:openapi` / `npm run verify:openapi`
  - `npm run verify:generated-contracts`
  - `npm run validate:product-boundary`
- Frontend & browser suites:
  - `npm run typecheck && npm run lint && npm run test:source`
  - `node tools/run-browser-suite.ts tests/ui/admin-services-oidc-browser.test.ts tests/ui/operator-account-controller-browser.test.ts`
- Focused gate before PR:
  - `npm run verify:local:focused -- --base origin/main`

### Acceptance Matrix

| Phase | Criterion | Observable Proof |
| --- | --- | --- |
| Phase 1 | New service defaults fail-closed | Creating a service via Console defaults to `allowlist_only`; checking self-grant immediately entitles only the creating operator without admitting other active accounts |
| Phase 1 | Cloud auth/grant telemetry recorded | `IssueServiceGrant` and `ExchangeOIDCCode` (for `service_id`-bound clients) increment daily counters in `tenant.service_usage_daily` without blocking auth on DB delay/error |
| Phase 1 | `/admin/services` shows adoption & user drill-down | Each service shows `active / entitled` counts and auth events; opening 「使用明细」 accurately filters `实际使用` vs `仅授权未使用` |
| Phase 1 | `/admin/accounts` shows per-user per-service usage | Account Inspector shows 30d call count, active days, duration (if present), and `lastUsedAt` right next to each service toggle |
| Phase 2 | Idempotent duration ingestion | `POST /api/v2/companion/usage-reports` rejects bad tokens/windows (`401`/`400`), accepts valid reports, and deduplicates exact `(service_id, reporter_id, window_start, window_end)` retries |
| Phase 2 | Client vs. host duration separation | Companion telemetry separates `client_active_seconds` from `host_online_seconds`; Console displays both clearly without conflating background daemon uptime with active human use |
| Phase 2 | Zero static allowlists in portals | Portals enforce access via Cloud `allowlist_only` + `opl_role` claim; revoking a user's entitlement in Console blocks subsequent OIDC logins without restarting the portal |
