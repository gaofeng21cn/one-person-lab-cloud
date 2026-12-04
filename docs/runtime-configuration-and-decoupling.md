# Runtime Configuration Decoupling & Self-Service OAuth 2.1 Integration

Owner: `one-person-lab-cloud`
Purpose: `runtime_configuration_and_decoupling_target_plan`
State: `active_target_reference`

This document defines the target architecture and phased delivery plan for
decoupling OPL Cloud's companion-service onboarding, OAuth 2.1 / OIDC client
registry, restricted package catalog, and operator/console configuration from
code edits, product releases, and deployment restarts. Companion service
entitlement mechanics remain owned by
[service-entitlements-and-discovery.md](service-entitlements-and-discovery.md)
and restricted Software Center delivery remains owned by
[software-package-entitlements.md](software-package-entitlements.md); open
execution tracking lives in [roadmap.md](roadmap.md).

## 1. Background & Problem Statement

OPL Cloud already implements an environment-variable baseline for companion
services and identity federation (`OPL_SERVICE_CATALOG_JSON`,
`OPL_OIDC_CLIENTS_JSON`, `OPL_SOFTWARE_PACKAGES_JSON`, `OPL_SEGMENT_*`), plus
standard OAuth 2.1 / OIDC 1.0 endpoints (`/.well-known/oauth-authorization-server`,
`/.well-known/openid-configuration`, `/.well-known/jwks.json`,
`/oauth2/authorize`, `/oauth2/token`, `/oauth2/userinfo`, with PKCE `S256` and
rotating `refresh_token` grants).

However, onboarding real downstream applications and remote MCP integrations
exposes three structural coupling bottlenecks:

1. **Deployment-Time Restart Bottleneck**: Adding a new companion service,
   registering or updating an OAuth 2.1 client redirect URI, rotating a client
   secret, or publishing a new restricted package version still requires editing
   deployment environment variables and running a full install/upgrade pipeline
   to restart processes.
2. **End-User Self-Service Gap for Remote MCP / OAuth 2.1 Clients**: Modern AI
   clients (such as Gemini Cloud MCP) generate per-user or per-connection OAuth
   redirect URIs (for example `user_bound_custom-mcp-*`). Requiring a Cloud
   operator to manually edit `OPL_OIDC_CLIENTS_JSON` for every user/app
   instance prevents self-hosted downstream applications and end users from
   completing MCP OAuth onboarding independently.
3. **Residual Hardcoded Service & Instance Assumptions in Code and UI**:
   - Backend (`services/gateway-integration/identity/`):
     `oidc.go` reads `OPL_OIDC_CLIENTS_JSON` only once at process startup in
     `ConfigureOIDCFromEnv`; `service_entitlements.go` reads
     `OPL_SERVICE_CATALOG_JSON` once at startup alongside hardcoded
     `builtinCoreServices` and a service-specific `LinkRelayServiceID` branch;
     `account_classifications.go` still embeds an instance-specific default
     domain in `DefaultSegmentDefaultRules`.
   - BFF (`apps/console-bff/internal/httpapi/software_store.go`): reads
     `OPL_SOFTWARE_PACKAGES_JSON` statically from process environment.
   - Console UI (`apps/console-ui/src/`): five locations hardcode fixed
     service IDs (`llm_gateway`, `link_remote`, `link_relay`, `netfleet_cloud`)
     or static copy/types (`app/console-controller-types.ts`,
     `pages/AdminPages.tsx`, `components/admin/AdminAccountInspector.tsx`,
     `pages/DesktopCapabilitiesPage.tsx`,
     `app/use-operator-account-controller.ts`), and
     `app/operator-account-controller-model.ts` (`heuristicClassificationSuggestion`)
     hardcodes internal email domain patterns and balance thresholds.

## 2. Goals & Design Principles

- **Zero-Release Service & Client Onboarding**: Registering a new companion
  service, updating its admission policy or UI metadata, or adding/rotating an
  OAuth 2.1 client takes effect at runtime with **zero code edits, zero Cloud
  releases, and zero pod/container restarts**.
- **PostgreSQL Single-Writer Authority with Bootstrap Seed Compatibility**:
  `CloudIdentity` (`services/gateway-integration`, `opl_tenant` schema) owns the
  runtime configuration tables with audit logging and idempotency keys. Existing
  deployment env vars remain supported as deterministic startup bootstrap seeds
  and read fallbacks so existing instances upgrade with zero downtime.
- **Self-Service MCP OAuth 2.1 Onboarding**: Support controlled RFC 7591
  Dynamic Client Registration (`POST /oauth2/register`) gated by per-service
  redirect host allowlists and PKCE `S256`, complemented by self-service
  credential management in Console / downstream apps for non-DCR clients.
- **Strict Boundary Between Business Config and Security Secrets**: Runtime UI
  and DB tables manage non-secret catalogs, client public metadata, and
  one-way secret hashes—never cryptographic signing keys, cluster credentials,
  or internal trust anchors.
- **Instance-Neutral Product Codebase**: Remove instance-specific domain names
  and fixed service lists from shared Go/TypeScript product code so every Cloud
  instance customizes branding and rules solely via configuration.

## 3. Decoupling Inventory & Security Red Lines

| Priority | Domain | Current Coupling Location | Target Runtime Store | Activation & Governance Boundary |
| --- | --- | --- | --- | --- |
| `P0` | OIDC / OAuth 2.1 Clients | `services/gateway-integration/identity/oidc.go` (`OPL_OIDC_CLIENTS_JSON` loaded once) | `tenant.oidc_clients` + BFF/UI `/admin` client manager | Instant runtime lookup (short cache/invalidation); hashes secret once; plaintext shown once on issue/rotate |
| `P0` | Companion Service Catalog & Console Service Lists | `services/gateway-integration/identity/service_entitlements.go` + 5 UI files in `apps/console-ui/src/` | `tenant.service_catalog` + metadata projection into `/api/v2/account/entitlements` & `/api/v2/operator/*` | Dynamic batch capability selection, capability icons, inspector switches, and customer labels with zero enum hardcoding |
| `P0` | Self-Service MCP OAuth Onboarding | Manual operator `OPL_OIDC_CLIENTS_JSON` edits per user callback | Controlled `POST /oauth2/register` (RFC 7591) gated by `tenant.service_catalog` | Per-service `allow_dcr` toggle, HTTPS redirect host allowlist, public+PKCE `S256` enforcement, rate limit, expiry TTL |
| `P1` | Restricted Software Packages | `apps/console-bff/internal/httpapi/software_store.go` (`OPL_SOFTWARE_PACKAGES_JSON`) | `tenant.software_packages` (or CloudIdentity/Capability catalog sync) | Update package versions/SHA-256 via Admin UI or release webhook without restarting Cloud; keep digest/registry host validation |
| `P1` | Segment Defaults & UI Heuristics | `services/gateway-integration/identity/account_classifications.go` + `apps/console-ui/src/app/operator-account-controller-model.ts` | `tenant.instance_settings` (`segment_classification_rules`) | Remove hardcoded domain literals and `$1,000` constant from frontend; serve active rules from BFF |
| `P2` | Console Branding & Dynamic Customer App Launcher | `apps/console-ui/src/layout/ConsoleShell.tsx`, `app/console-router.ts`, `pages/CustomerPages.tsx` | `tenant.instance_settings` (`console_branding`) + `tenant.service_catalog` (`homepage_url`, `show_in_console`) | Render entitled companion apps dynamically in customer workspace overview; configurable console title/support links |

### Non-Runtime Security Red Lines (Keep Deployment-Managed)

The following materials **must remain outside runtime admin DB edits and Console
UI** to preserve Tier-0/Tier-1 security and financial isolation:

- OIDC RS256 signing private keys (`OPL_OIDC_SIGNING_PRIVATE_KEY*`) and Ed25519
  grant signing private keys (`OPL_GRANT_SIGNING_PRIVATE_KEY*`).
- Inter-owner mTLS PKI (`OPL_GRPC_*`), `OPL_*_PEER_TOKENS`, and
  `OPL_SESSION_SIGNING_KEY`.
- Database DSNs/passwords (`*_DATABASE_URL`), `Sub2API` delegated admin
  credentials, OCI registry tokens (`OPL_SOFTWARE_REGISTRY_TOKEN`), and cloud
  provider credentials (`TENCENTCLOUD_*`, kubeconfigs).
- TKE node/network isolation fences, Workspace pricing/settlement invariants
  ([invariants.md](invariants.md)), and bootstrap root admins
  (`OPL_PLATFORM_ADMIN_SUBJECTS`).

## 4. Target Data Model, Runtime Resolution & Consistency

New migrations belong to `services/gateway-integration/migrations/` (continuing
from `0018_*`) under single-writer ownership of `CloudIdentity`:

1. **`tenant.service_catalog`**:
   - Columns: `service_id` (PK, `^[a-z][a-z0-9_]{1,63}$`), `display_name`,
     `description`, `default_origin`, `audience`, `admission_mode`,
     `default_limits_json`, `homepage_url`, `icon_key`, `show_in_console`,
     `allow_dcr`, `dcr_allowed_redirect_hosts_json`, `enabled`, `sort_order`,
     `updated_by`, `updated_at`.
   - `default_limits_json` carries optional extensible display/policy metadata
     without breaking forward compatibility.
2. **`tenant.oidc_clients`**:
   - Columns: `client_id` (PK), `display_name`, `client_secret_sha256`,
     `redirect_uris_json`, `scopes_json`, `service_id` (nullable reference to
     catalog), `public` (`boolean`), `registration_source` (`'operator'` |
     `'dcr'` | `'user_self_service'`), `owner_actor_id` (nullable), `enabled`,
     `expires_at` (nullable, used for idle DCR client GC), `last_used_at`,
     `updated_by`, `updated_at`.
3. **`tenant.software_packages`**:
   - Columns: `package_id` (PK), `display_name`, `summary`, `version`,
     `sha256`, `size_bytes`, `filename`, `registry_host`, `repository`,
     `blob_digest`, `blob_url`, `enabled`, `updated_by`, `updated_at`.
   - Preserves strict SHA-256 and `https://` / trusted OCI registry validation
     defined in `software_store.go`.
4. **`tenant.instance_settings`**:
   - Key-value (`setting_key` PK, `value_json` JSONB, `updated_by`, `updated_at`)
     restricted to an explicit allowlist of non-secret keys:
     `segment_classification_rules` and `console_branding`.

### Merge Precedence & Cache Semantics

- **Precedence (`DB Overrides Env > Env Seed > Minimal Core Fallback`)**:
  - An explicit DB row (including `enabled = false` tombstones) always wins over
    startup environment variables (`OPL_SERVICE_CATALOG_JSON`,
    `OPL_OIDC_CLIENTS_JSON`, `OPL_SOFTWARE_PACKAGES_JSON`).
  - Missing DB entries fall back cleanly to valid startup env definitions (or at
    startup are idempotently seeded with `ON CONFLICT DO NOTHING` when an
    instance opts into DB-backed catalogs) so existing deployments do not break.
- **Hot Consistency**: Mutating RPCs write PostgreSQL inside a transaction, emit
  operator audit events, and immediately invalidate local in-memory read caches
  (if any). Under multi-replica BFF/owner deployments, reads query `CloudIdentity`
  direct/via short-TTL cache (`<= 10s` or direct keyed SQL lookup) so operator
  changes apply within seconds without restarts.

## 5. OAuth 2.1 Self-Service & Controlled DCR Design

To ensure end users connecting third-party AI/MCP clients to multi-tenant
companion apps (such as MailX MCP) can complete onboarding without operator
intervention:

1. **Primary Zero-Config Path — Controlled RFC 7591 DCR (`POST /oauth2/register`)**:
   - When at least one enabled service has `allow_dcr = true`,
     `GET /.well-known/oauth-authorization-server` advertises
     `registration_endpoint: "<cloud-origin>/oauth2/register"`.
   - Every dynamically registered client **must**:
     - Bind explicitly (via `scope` / resource / explicit client metadata or
       service-scoped registration URL) to an enabled `service_id` that sets
       `allow_dcr = true`;
     - Declare `token_endpoint_auth_method: "none"` (`public: true`) and enforce
       PKCE `S256` on `/oauth2/authorize` (preventing unauthorized confidential
       credential minting);
     - Supply `redirect_uris` containing only exact canonical `https://` URLs
       (or `http://127.0.0.1` / `http://localhost` for native CLI loopback)
       whose host matches `dcr_allowed_redirect_hosts_json` for that service (for
       example `oauth-redirect.googleusercontent.com`, `claude.ai`, `chatgpt.com`);
       wildcards and fragments remain rejected.
   - Enforce per-IP rate limits, bounded JSON payload size, bounded URI/scope
     counts, and idle `expires_at` / automatic cleanup of unused DCR clients.
2. **Secondary Fallback Path — Non-DCR Static / App-Side Self-Service**:
   - **Confidential Clients vs Standard OAuth Flows**: Maintain strict PKCE
     `S256` verification by default for public/MCP clients while documenting
     explicit per-client compatibility flags only if a verified confidential
     client (`client_secret_sha256` authenticated over TLS) cannot emit PKCE.
   - **Downstream App Self-Service Surface (e.g., MailX Web UI)**: Companion
     applications remain the user-facing UX owner for their own **Settings →
     MCP** pane: showing the MCP endpoint URL, OAuth 2.1 auto-discovery status,
     one-click token/snippet tools for manual bearer clients, and direct links
     or guided flows to Cloud self-service / OAuth linking so users never need
     SSH, GitHub Secrets, or Cloud operator intervention.

## 6. API, Contract & Console UI Surface

- **Proto & Internal gRPC (`packages/contracts/proto/internal.proto`)**:
  - Add typed messages and RPCs under `TenantProductService` / OIDC service
    boundaries for: `ListServiceCatalog`, `UpsertServiceCatalogEntry`,
    `DeleteServiceCatalogEntry`, `ListOIDCClients`, `UpsertOIDCClient`,
    `RotateOIDCClientSecret`, `DeleteOIDCClient`, `RegisterOIDCClient` (DCR),
    `ListSoftwarePackages`, `UpsertSoftwarePackage`, `DeleteSoftwarePackage`,
    `GetInstanceSettings`, `UpdateInstanceSettings`.
  - Extend `ServiceEntitlementReadback` with catalog presentation fields
    (`display_name`, `description`, `homepage_url`, `icon_key`, `show_in_console`,
    `allow_dcr`, `sort_order`).
- **Console BFF (`apps/console-bff/internal/httpapi/`)**:
  - Operator routes (all protected by session + CSRF + `PLATFORM` authorization +
    idempotency key):
    - `GET / POST / PUT / DELETE /api/v2/operator/services{,/{serviceId}}`
    - `GET / POST / PUT / DELETE /api/v2/operator/oidc-clients{,/{clientId}}`
      and `POST /api/v2/operator/oidc-clients/{clientId}/rotate-secret`
    - `GET / POST / DELETE /api/v2/operator/software-packages{,/{packageId}}`
    - `GET / PUT /api/v2/operator/instance-settings`
    - Generalize batch capability actions to support any active `service_id`
      alongside `workspace_purchase` and `link_relay`.
  - Public / Authenticated read & protocol routes:
    - `POST /oauth2/register` (RFC 7591 DCR)
    - `GET /api/v2/console/config` (non-secret branding + instance rule summary)
    - Enrich `/api/v2/account/entitlements` and `/api/v2/operator/accounts`
      responses with service display metadata.
- **Console UI (`apps/console-ui/src/`)**:
  - Add an Operator integration surface (`/admin/services` or tab under system
    administration) for managing Service Catalog entries, DCR redirect host
    allowlists, and OIDC/OAuth 2.1 clients (with one-time secret display dialog).
  - Replace hardcoded `BatchAccountCapabilityKey`, `AccountCapabilityIcons`,
    `serviceEntitlementMeta`, `presentServiceName`, and `serviceDisplayName`
    with dynamic data driven by `services` metadata returned by BFF.
  - Render entitled services with `show_in_console: true` and `homepage_url` as
    dynamic launch cards on the customer console overview (`/console/overview`).

## 7. Phased Rollout Plan & Acceptance Criteria

1. **Wave 1 (`P0`) — Dynamic Service Catalog, Dynamic OIDC Clients, Controlled DCR & UI De-Hardcoding**:
   - Ship migrations for `tenant.service_catalog` and `tenant.oidc_clients`,
     env-seed fallback logic, RFC 7591 `POST /oauth2/register`, operator CRUD
     APIs/UI, and eliminate all 5 hardcoded service enumerations in `console-ui`.
   - **Acceptance**: Creating a new service and OAuth client in `/admin`, linking
     an MCP client via DCR and via static `client_id` + `client_secret`, and
     toggling per-user/batch admission in `/admin/accounts` all succeed with
     zero restarts or code edits; existing `OPL_SERVICE_CATALOG_JSON` and
     `OPL_OIDC_CLIENTS_JSON` deployments boot identically.
2. **Wave 2 (`P1`) — Dynamic Software Package Catalog & Instance Rule De-Hardcoding**:
   - Ship `tenant.software_packages` and `tenant.instance_settings`
     (`segment_classification_rules`), admin management API/UI, and remove
     private domain/threshold constants from `account_classifications.go` and
     `operator-account-controller-model.ts`.
   - **Acceptance**: Updating a software package digest/version at runtime
     reflects immediately in `/api/v2/software/entitlements` download metadata;
     heuristic suggestions honor instance-configured domains/thresholds.
3. **Wave 3 (`P2`) — Console Branding & Dynamic Customer App Launcher**:
   - Ship `console_branding` settings and customer overview dynamic companion
     app launcher cards driven by `show_in_console` and `homepage_url`.
   - **Acceptance**: Onboarding a new web companion app makes its card appear
     automatically for entitled users in `/console/overview` and hides it for
     unentitled users.

### Verification Gates Per Wave

Every implementation wave must pass before PR merge:
- Go unit & PostgreSQL integration tests across `services/gateway-integration/...`,
  `apps/console-bff/...`, and `services/capability/...` (as applicable).
- `npm run verify:generated-contracts`, `npm run verify:openapi`, and
  `npm run audit:go:deadcode`.
- `npm run lint`, `npm run test:audit:routes`, and `npm run verify:local -- --group source`.
