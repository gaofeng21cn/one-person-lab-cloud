# User Governance, Account Segmentation, And Balance Boundaries

Owner: `one-person-lab-cloud`
Purpose: `user_governance_and_billing_segmentation_design`
State: `implemented`

This design document defines the canonical user classification, commercial
billing segmentation, balance governance, and operator surface convergence
model for OPL Cloud after the retirement of the legacy Control Plane.
It reconciles how Gateway (`Sub2API`) subjects, `CloudIdentity` (`opl_tenant`)
accounts/entitlements, and commercial customer balance totals relate without
conflating identity existence, commercial revenue, and internal test credits.

## 1. Historical Context: Why Account & Balance Semantics Drifted

Understanding the current operator UX anomalies requires separating three
distinct stages of OPL Cloud's evolution:

1. **Retained Control Plane Dual-Track Era**:
   - The legacy `Control Plane` maintained its own `accounts` table containing
     only explicitly registered legacy billing accounts (for example, 3 legacy
     accounts whose balances totaled `$673.14`).
   - Meanwhile, the upstream `Sub2API` / OPL Gateway directory already held
     many active users (early testers, internal team accounts, API-only users)
     who never existed in the Control Plane `accounts` table.
   - As a result, operator overview metrics under-counted real Gateway users,
     and `/admin/accounts` vs `/admin/tenants` evolved separately around CP
     accounts vs `opl_tenant` tenants.
2. **Gateway-First Identity Root & Fail-Closed Entitlements**:
   - `CloudIdentity` (`services/gateway-integration`, `opl_tenant`) became the
     single identity and entitlement authority using the immutable numeric
     Gateway subject ID (`actor_id`, mapped in `gateway.identity_mappings`).
   - Cloud capability gates were unified under fail-closed tables in
     `opl_tenant`:
     - `tenant.platform_admins` (and bootstrap `OPL_PLATFORM_ADMIN_SUBJECTS`)
     - `tenant.workspace_purchase_eligibility`
     - `tenant.link_relay_entitlements`
     - `tenant.package_entitlements`
     - `tenant.service_entitlements`
     - `tenant.customer_accounts` (accounts explicitly opened by Cloud
       `ProvisionOperatorAccount` with `admission IN ('full_cloud_customer',
       'gateway_only')`)
     - `tenant.tenants` & `tenant.tenant_members` (personal 1:1 Tenant holding
       the `gateway` wallet binding for paid Cloud operations).
3. **Control Plane S10 Retirement (`operator_native.go`)**:
   - Retiring `services/control-plane` replaced the legacy CP overview bridge
     with `apps/console-bff/internal/httpapi/operator_native.go`, which lists
     every page of `Sub2API` users via `ListOperatorAccounts` and sums
     `WalletUsdMicros`, `KeyCount`, and `ActualCostUsdMicros` indiscriminately.
   - Because internal staff, QA accounts, and test accounts holding tens of
     thousands of dollars of synthetic test credits live in the same `Sub2API`
     directory, an unfiltered sum across all Gateway users distorts commercial
     liability and API spend metrics, triggers unnecessary directory N+1 scans,
     and leaves `/admin/accounts` (directory + entitlements) detached from
     `/admin/tenants` (tenant lifecycle + wallet adjustment).

## 2. Three Orthogonal User Dimensions & Segment-Based Default Templates

Every person or service subject visible to OPL Cloud must be modeled along
three distinct axes without conflating identity existence, commercial revenue,
and runtime authorization:

| Axis | Source Of Truth | Allowed Values | Purpose |
| --- | --- | --- | --- |
| **1. Identity & Cloud Adoption** (Derived) | `Sub2API` directory + `opl_tenant` (`customer_accounts`, `tenants`, entitlement tables) | `cloud_activated` (has `customer_accounts` or active personal `tenant` + wallet binding or explicit Cloud entitlement) vs `gateway_only_unactivated` (exists only in `Sub2API` directory) | Controls whether the user uses Cloud billing/Workspaces or only upstream Gateway; determines whether Cloud wallet/tenant actions are immediately available. |
| **2. Commercial Account Segment** (Explicit Owner Fact) | Proposed canonical table `tenant.account_classifications` in `opl_tenant` | `external_commercial` \| `internal_staff` \| `sandbox_test` \| `unclassified` (mutually exclusive) | Controls financial reporting, overview balance/spend pools, external customer cohort visibility, **and the default template for standard commercial self-service capabilities**. |
| **3. Product Entitlements & Per-User Overrides** (Fail-Closed Gates) | Existing `opl_tenant` tables (`platform_admins`, `workspace_purchase_eligibility`, `link_relay_entitlements`, `package_entitlements`, `service_entitlements`) | Per-capability boolean / scoped overrides | Enforces runtime authorization (`Workspace` purchase, `Link Relay`, `NetFleet`, restricted Software Center packages, admin delegation) and explicit per-user overrides. |

### Fail-Closed Financial, Classification & Default-Entitlement Invariants

1. **Zero Silent Mixing of Internal/Test Credits**: Only accounts explicitly
   classified as `external_commercial` contribute to the **External Customer
   Balance Pool** and **External Customer API Spend** shown on the operator
   overview.
2. **Default Classification Rules (Fail-Closed)**:
   - Bootstrap or delegated `platform_admins` default to `internal_staff`
     unless explicitly overridden by a platform administrator.
   - Accounts opened via `ProvisionOperatorAccount` require an explicit segment
     selection (`external_commercial`, `internal_staff`, or `sandbox_test`).
   - Existing pre-classification `Sub2API` users with no row in
     `tenant.account_classifications` resolve as `unclassified`. They remain
     visible and manageable under the `待分类` / `全部 Gateway 用户` views and
     **never** auto-enter `external_commercial` totals.
3. **Approved Segment-to-Entitlement Default Policy (With Explicit Exceptions)**:
   - **`external_commercial` (`OPL Cloud 客户`) — Real Paying Customers**:
     - Because `external_commercial` users pay with real funds and Workspace
       launches require upfront ceiling prepayment, admission into
       `external_commercial` **defaults to opening the standard commercial
       self-service bundle**: `OPL Gateway API`, `Workspace` new purchase, and
       standard multi-tenant companion services (`link_relay`, `netfleet_cloud`,
       converged under a proposed `commercial_customer_default_with_overrides`
       mode in `services/gateway-integration/identity/service_entitlements.go`).
     - Operators retain per-user explicit revoke/override (`enabled = false` or
       custom `limits_json`) for risk control or suspension.
     - **Three Mandatory `allowlist_only` Exceptions (NEVER Auto-Opened)**:
       1. `platform_admins` (operator delegation)
       2. Restricted private software packages (`tenant.package_entitlements`,
          such as `occ`)
       3. Scarce, high-risk, or beta capacity (e.g., quota-limited GPU tiers or
          custom origin overrides)
   - **`internal_staff` (`内部团队`), `sandbox_test` (`测试与沙盒`), and
     `unclassified` (`待分类 / 纯 API 试用`)**:
     - Upstream `OPL Gateway API` remains usable; however, real-cost cloud
       resources (`Workspace` new purchase) and platform companion services
       (`link_relay`, `netfleet_cloud`) stay **fail-closed (default off)** so
       synthetic test credits or trial grants cannot generate real cloud
       compute/storage spend.
     - Classifying someone as `internal_staff` or `sandbox_test` isolates
       their balance from commercial metrics without preventing an operator from
       explicitly granting `Workspace`, `Link Relay`, or `NetFleet` per user with
       an audit reason.
     - Conversely, manually granting a permission to an `unclassified`,
       `internal_staff`, or `sandbox_test` user does **not** promote them into
       `external_commercial`.

## 3. Target Data Model & Ownership (`CloudIdentity` / `opl_tenant`)

`CloudIdentity` (`services/gateway-integration`, `opl_tenant` schema) already
owns `customer_accounts`, `tenants`, `platform_admins`, and all entitlement
tables. It is the single canonical owner for account commercial classification:

```sql
CREATE TABLE tenant.account_classifications (
  actor_id      text PRIMARY KEY,
  segment       text NOT NULL CHECK (segment IN (
                  'external_commercial',
                  'internal_staff',
                  'sandbox_test',
                  'unclassified'
                )),
  billing_group text NOT NULL DEFAULT '',
  notes         text NOT NULL DEFAULT '',
  reason        text NOT NULL,
  updated_by    text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
```

- **Single Writer**: `TenantProductService` (`SetAccountClassification` / batch
  classification mutation) updates `tenant.account_classifications`, records a
  `tenant.audit_events` entry, and enforces `Idempotency-Key` in one
  `opl_tenant` transaction.
- **Projection Join**: `ListOperatorAccounts` overlays `segment`,
  `billing_group`, `notes`, `cloudAdoption` (`cloud_activated` vs
  `gateway_only_unactivated`), and `tenantId`/`walletBindingActive` onto every
  returned `OperatorGatewayAccount` DTO.

## 4. Balance Governance & Overview Metrics Semantics

### Overview Dashboard Metrics

Replace the ambiguous `"汇总余额"` (`Summary Balance`) card with explicit,
segment-scoped financial indicators:

1. **对外付费客户余额池 (`External Customer Balance Pool`)**:
   - Sum of `Sub2API` spendable USD balance across accounts where
     `segment = 'external_commercial'` (with explicit active/total commercial
     headcount caption, e.g. `"仅统计 18 位对外商业客户 · 不含内部/测试账户"`).
   - Fail-closed behavior: if any `external_commercial` account's balance fails
     readback, report the card as `unavailable` (never partial sum as full
     total).
2. **对外客户 API 实际消费 (`External Customer API Spend`)**:
   - Actual USD cost today and over the Gateway dashboard’s 30-day window, summed across
     `segment = 'external_commercial'`.
3. **待分类预警 (`Unclassified Accounts Notice`)**:
   - Surface a non-blocking triage badge/banner when `unclassified` accounts
     exist (especially those holding non-zero `Sub2API` balance), linking directly
     to `/admin/accounts?segment=unclassified`.
4. **Performance Advantage**:
   - Because `external_commercial` is typically a well-bounded subset of total
     `Sub2API` directory rows, reading Gateway details/keys/usage scoped to
     `external_commercial` actor IDs eliminates full-directory N+1 fan-out on
     every overview load.

### Single-Wallet Authority & Why OPL Cloud Avoids A Shadow "Cash vs Bonus" Split Ledger

Verified across live source and database migrations (`services/gateway-integration`,
`services/ledger`, and `services/workspace`), OPL Cloud intentionally enforces a
minimal three-layer monetary boundary with **zero duplicate balance book**:

1. **External `Sub2API` (Sole Spendable Wallet)**: Holds the user's single
   scalar USD `balance` and processes real-time LLM API deductions directly.
2. **`opl_gateway` (`services/gateway-integration`, `gateway.tenant_wallet_bindings`, `gateway.wallet_operations`)**:
   Stores **no balance column** (`0001_opl_gateway.sql`, `0004_admin_wallet_adjustment.sql`).
   It acts strictly as an idempotent command journal (`gateway_wallet.go`,
   `wallet_adjustment.go`): reserve operation -> dispatch single-shot
   `/api/v1/admin/users/{id}/balance` -> reconcile via `/balance-history`
   (`admin_balance`, `balance`) -> enforce cumulative refund caps and affiliate
   rebate checks.
3. **`opl_ledger` (`services/ledger`, `202607140001_evidence_ledger_hard_cut.sql`)**:
   Following the hard cut that dropped legacy `wallets`, `holds`, and
   `ledger_entries`, Ledger stores immutable `evidence_receipts` and
   `reconciliation_reports` (`block_new_workspaces` fuse) — never live spendable
   balances.

**Approved Risk-Control Decision — No OPL Cloud Shadow Cash/Bonus Ledger**:

- Because real-time LLM API calls deduct directly inside `Sub2API` from that
  single scalar `balance` without routing through OPL Cloud, building a shadow
  "cash balance vs API-only bonus" tracker in OPL Cloud would recreate a second
  wallet with unresolvable deduction-order ambiguity, concurrent streaming/launch
  race conditions, and refund split-brain risk.
- **Current Zero-Risk Isolation**: Restricting synthetic or promotional
  balances to LLM API usage is enforced **without extra accounting state** via
  account segment + fail-closed `workspace_purchase_enabled = false`
  (`services/workspace/internal/launch/purchase_eligibility.go`). Because
  `internal_staff`, `sandbox_test`, and `unclassified` (including pure API
  trial/gift accounts) fail closed at Workspace launch before any charge or TKE
  allocation, their `Sub2API` balance is structurally usable **only** for LLM
  API traffic.
- **Future Evolution Path (If Needed Later)**: If a paying
  `external_commercial` customer must hold real Workspace-eligible cash and
  API-only promo credits simultaneously, `Sub2API` USD `balance` remains 100%
  pure cash while API-only promotional credit is issued through `Sub2API`'s
  native non-balance mechanisms (such as `Sub2API` Subscriptions/quota packages,
  which `gateway_wallet.go` and `gateway_customer_reads.go` already isolate from
  `balance` / `admin_balance`), or native `Sub2API` multi-bucket support — never
  an OPL Cloud shadow balance ledger.

### Wallet Adjustment & Tenant Convergence

1. **Why `/admin/tenants` And `/admin/accounts` Must Converge**:
   - In OPL Cloud's personal-tenant model (`1 customer account -> 1 personal
     Tenant`), `tenant.tenants` holds the customer's account lifecycle status
     (`active` / `suspended`) and the `gateway` wallet binding target used by
     `POST /api/v2/admin/tenants/{tenantId}/wallet-adjustments`.
   - Keeping `/admin/tenants` as a separate top-level admin page forces
     operators to jump between `/admin/accounts` (where emails, entitlements, and
     balances live) and `/admin/tenants` (which only displays opaque `tenant.id`
     and `name` without user email or permissions).
2. **Converged Flow Inside `/admin/accounts` Inspector Drawer**:
   - Every Cloud-activated user exposes their **商业分类**, **产品权限**,
     **余额操作（充值 / 扣减 / 业务退款 + 流水回执）**, and **账户生命周期
     （停用 / 恢复）** inside one unified Inspector Drawer on `/admin/accounts`.
   - `/admin/tenants` is retired as a primary navigation item (retained only as a
     redirect/alias or secondary view if multi-member enterprise tenants are
     introduced later).
3. **Handling Gateway-Only Accounts Without A Cloud Tenant Wallet**:
   - Pure `Sub2API` accounts that do not yet have a `tenant_id` /
     `wallet_binding` cannot participate in Cloud `Ledger`-backed wallet
     adjustments or Workspace billing until onboarded into Cloud.
   - Instead of silently showing a disabled button with confusing copy, the
     Inspector offers a clear status explanation and (subject to Decision Q3
     below) an explicit action to **admit/enroll the Gateway subject into OPL
     Cloud** (creating their `customer_accounts` record, personal `tenant`, and
     `gateway` wallet binding without duplicating the upstream `Sub2API` user).

## 5. Approved Product Decisions (Locked For Phase B)

All four bounded governance decisions below were confirmed by the repository
owner on `2026-11-30` and are locked for Phase B implementation:

1. **Decision Q1 — Default View Scope Of `/admin/accounts` (`Option A Approved`)**:
   - Default tab displays **`OPL Cloud 客户`** (`external_commercial`), with
     segmented filter tabs for **`待分类` (`unclassified`)**, **`内部与测试`
     (`internal_staff` + `sandbox_test`)**, and **`全部 Gateway 用户`**,
     keeping commercial operations focused while preserving full Gateway
     governance.
2. **Decision Q2 — Cold-Start Backfill For Existing Sub2API Subjects (`Option A Approved`)**:
   - Fail-closed backfill: existing subjects without a classification row start
     as `unclassified` (except `platform_admins` -> `internal_staff`). The UI
     surfaces heuristic tags (e.g., high test balance `>= $1,000` or internal
     email domains) as **explicit one-click batch confirmation suggestions** that
     never auto-commit silently.
3. **Decision Q3 — Gateway-Only Subject Enrollment Into Cloud Commercial Billing (`Option A Approved`)**:
   - Provide an explicit idempotent operator command (`EnrollGatewayAccount` /
     `"纳管为 Cloud 客户"`) that binds an existing `Sub2API` user to a
     `customer_accounts` record, personal `tenant`, `gateway` wallet binding,
     and chosen `segment` (`external_commercial` / `internal_staff` /
     `sandbox_test`) without duplicating the upstream `Sub2API` user.
4. **Decision Q4 — Default Entitlement Bundle & API-Only Balance Isolation (`Approved`)**:
   - Maintain single-wallet authority in `Sub2API` with **no** OPL Cloud shadow
     "cash vs bonus" ledger.
   - `external_commercial` accounts receive default admission for the standard
     commercial self-service bundle (`OPL Gateway API`, `Workspace` purchase,
     and standard companion services `link_relay` / `netfleet_cloud`) while
     preserving explicit per-user overrides and keeping `platform_admins`,
     restricted software packages (`occ`), and scarce/beta capacity strictly
     `allowlist_only`.
   - Non-commercial segments (`internal_staff`, `sandbox_test`, `unclassified`)
     keep `OPL Gateway API` usable while holding `Workspace` purchase and
     companion services fail-closed by default, guaranteeing synthetic/trial
     balances remain API-only until promoted or explicitly authorized.
