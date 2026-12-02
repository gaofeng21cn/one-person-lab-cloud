# OPL Cloud Development Rules

`one-person-lab-cloud` (`gaofeng21cn/one-person-lab-cloud`) is the Cloud product
repository (`opl-cloud` package, image, service and runner). Instance
(`opl-instance-medopl`), Sub2API and Framework remain separate authorities.

## Scope And Ownership

- Keep one bounded objective. Trace input-to-owner, fix the deepest failing
  owner with the smallest complete change and verify the real consumer.
- Use [docs/README.md](docs/README.md#entrypoints-and-consumers) to locate the
  relevant section in [architecture](docs/architecture.md),
  [implementation-architecture](docs/implementation-architecture.md),
  [invariants](docs/invariants.md), [decisions](docs/decisions.md),
  [contracts](packages/contracts/README.md) or [release](docs/runtime/release.md);
  update [status](docs/status.md) and [roadmap](docs/roadmap.md) when acceptance
  or evidence changes.
- Check live branch protection before choosing direct `main` push vs
  [PR flow](DEV_GUIDE.md#ordinary-pull-request-flow). New GitHub-visible text
  (commits, PRs, Issues, releases) must be English.
- Apply Framework's
  [engineering boundary policy](https://github.com/gaofeng21cn/one-person-lab/blob/main/docs/policies/engineering-boundary-policy.md):
  keep identity, authorization, concurrency, money and irreversible-operation
  controls at their real boundary; do not invent speculative boundaries.
- Keep one writer per fact, DTOs/state machines/retry policy with their owner,
  provider SDKs isolated behind Fabric adapters, and one root `go.mod`
  (`module opl-cloud`) with `packages/contracts/proto/` and `packages/contracts/go/`.
- Shared internals require >=2 callers and stay policy-free. Add no second
  wallet, Gateway, registry, lock or orchestration framework. Preserve failed or
  unknown readbacks without hiding them behind fallbacks or weaker assertions.

<!-- CODEGRAPH_START -->
## CodeGraph And Context

- Use `.codegraph/` for symbols/callers and `rg` for literals; refresh
  `.codegraph/` after edits and keep it untracked.
<!-- CODEGRAPH_END -->

<!-- TESTING_RULES_START -->
## Verification

Start with `npm run verify:local:focused -- --base <verified-base-ref>`.

- `--test <file>` narrows focused checks; missing explicit targets are refused.
  Test real decoders, rejection behavior, owners and consumers (not duplicate
  contract JSON or file-absence assertions).
- Run `npm run verify:local` or `npm run verify:local:full` when persistence,
  schema, capacity, Local-Docker or cross-service boundaries require it
  ([Pre-Commit Checks](DEV_GUIDE.md#pre-commit-checks)).
- Require executed tests with zero failures, skips or TODOs. Report source,
  SQL/fixture, runtime qualification and Instance deployment separately.
<!-- TESTING_RULES_END -->

## High-Consequence Boundaries

- **Instance & Private Access**: `opl-instance-medopl` owns production-private
  access, Secrets, deployment, rollback and deployment receipts. Never connect
  locally to production private nets or dispatch Instance deploys from here.
- **Money & Gateway**: Sub2API/Gateway owns spendable balance, effective Keys,
  Groups, routing and usage; Cloud owns approved mappings/coordination, never a
  second spend authority.
- **Non-Spending CI**: Ordinary CI, release and E2E are read-only for real money
  and provider resources. Real charges, purchases, renewals and deletions require
  explicit authorization and bounded owner workflows; never clean customer
  resources in tests or add a public test-billing mode.
- **Compute Procurement (`tencent-tke` & `tencent-tke-serverless`)**: Legacy
  CVM/CBS on `tencent-tke` stays monthly prepaid (never `POSTPAID_BY_HOUR` for
  CVM NodePools). On `tencent-tke-serverless` (TKE Super Node Pods + per-Pod
  `CLOUD_BSSD` + COS cold archive), pay-as-you-go serverless resources are
  permitted only via bounded Workspace-owned operations backed by upfront
  ceiling prepayment (or explicitly authorized protected Instance qualification)
  with per-tenant quotas, capacity preflight and reconciliation fences. Secrets
  stay in approved secret stores.

## Release And Evidence Boundary

- Formal Releases publish forward from qualified `main` via
  `release-opl-cloud-image.yml` (Clean Host `local-v2` before immutable GHCR
  tags, Release assets and attestations); `build-opl-cloud-candidate.yml`
  handles ad-hoc Candidates. Public Cloud Releases never gate on private
  Instance `deployment_verified` receipts.

<!-- RECEIPT_RULES_START -->
- **Minimal Evidence**: Local development and ordinary PR checks require **no**
  receipt JSON files; record verification in the PR or summary. Retain minimal
  redacted receipts (source SHA, image digest, timestamp, workflow provenance and
  owner readback; append-only, without credentials, raw Keys, customer data or
  private addresses) **only** for real Releases, host qualifications and
  money/provider-resource mutations.
<!-- RECEIPT_RULES_END -->
