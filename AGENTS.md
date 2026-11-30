# OPL Cloud Development Rules

`one-person-lab-cloud` (`gaofeng21cn/one-person-lab-cloud`) is the single Cloud
product repository. `opl-cloud` is the package, image, service and runner name.
Instance, Sub2API and Framework remain separate authorities.

## Scope And Completion

- Before editing, identify the outcome, canonical owner, callers, verified Git
  base, write set and completion evidence; no separate governance form is needed.
- Complete authorized inspection, implementation and verification autonomously.
  Ask only when an unresolved decision changes scope, authority or irreversible
  effects; skills must not add duplicate approvals or mandatory checkpoints.
- Keep one bounded objective. Include adjacent fixes only when they are needed
  for that objective's acceptance. Record unrelated findings without starting
  another Issue, PR review or cleanup task unless the user extends the scope.
- Finish when the requested outcome and necessary checks are satisfied. Report
  actual changes, evidence and remaining limitations; a plan or source pass is
  not completion of a requested runtime outcome.
- Parallelize independent owner/write sets; serialize overlapping files, shared
  contracts, canonical `main` and production changes. Bound delegated tasks and
  close agents after integration. Coordinate existing workspace changes; a new
  worktree is not an ordinary prerequisite.
- Follow [the PR flow](DEV_GUIDE.md#ordinary-pull-request-flow) for PR delivery.
  Keep commit, push, PR, merge, publish and deployment actions within the user's
  authorization; passing checks or technical review grants no further authority.
  `main` branch protection forbids direct pushes, not owner PR merges: when the
  repository owner authorizes landing, pushing or aligning changes to `main`,
  read back live branch protection and PR status, wait for all required checks
  to pass (`mergeStateStatus: CLEAN`), and when `required_approving_review_count`
  is `0`, merge via normal `gh pr merge --delete-branch` (never `--admin` or
  bypassing protection) and fast-forward local `main` to `origin/main`. Pause
  at an open PR only if approving reviews are actually required
  (`required_approving_review_count > 0`), required checks fail, or the user
  explicitly asked to stop before merging.
- New GitHub-visible text is English: commits, PRs, Issues, comments and Release
  notes. Replies to another person's text use that person's language; existing
  historical text and original quotations retain their language.

## Read For The Current Task

Use [docs/README.md](docs/README.md#entrypoints-and-consumers) to locate the owner;
read the relevant sections rather than loading every linked document.

| Task | Required reference |
| --- | --- |
| Change a module or its callers | [Target topology](docs/architecture.md#repository-and-instance-topology), [module & caller map](docs/implementation-architecture.md#physical-module-and-dependency-map), and [machine contracts](docs/spec/README.md) |
| Change billing, Workspace, Fabric, Ledger, Gateway, deployment or E2E | Owning sections in [architecture](docs/architecture.md), [invariants](docs/invariants.md), and the current [machine contracts](packages/contracts/README.md) |
| Resolve conflicting intent or evidence | [Decisions](docs/decisions.md), the owning source/contracts, relevant Git history and authoritative readback |
| Change documentation | [Documentation hierarchy](docs/README.md) and [lifecycle policy](docs/policies/docs-lifecycle-policy.md) |
| Build a Candidate or handle Release evidence | [Release operations](docs/runtime/release.md) and the current distribution contract |

The latest user decision sets intent. Distinguish target, implementation,
runtime/production evidence, history and unknowns; reconcile conflicts in their
canonical owner and consumers. Issues, PRs and session claims are inputs.
Update [status](docs/status.md) and [roadmap](docs/roadmap.md) when evidence or
acceptance changes; preserve open external obligations. Completed plans and
transcripts belong in Git history.

## Ownership And Implementation

- Apply Framework's [engineering boundary policy](https://github.com/gaofeng21cn/one-person-lab/blob/main/docs/policies/engineering-boundary-policy.md): justify retained and new restrictions with a reachable failure and the smallest affected operation. Old code, contracts, tests, or keywords alone do not prove necessity. Keep identity, authorization, concurrency, money, and irreversible-operation controls at their actual boundary.

- Trace the real input-to-owner path before fixing a bug. Repair the deepest
  failing owner with the smallest complete change and verify the real consumer.
- Keep one writer per fact. Move a live capability and its callers together;
  retire the old write path while preserving persisted data and historical
  obligations. The retired Control Plane is migration history, not a second writer.
- Keep DTOs, state machines and retry policy with their owner; consumers use thin
  typed clients. Provider behavior stays behind Fabric adapters. Cross-owner
  changes update the owning contract, affected consumers and boundary tests.
- Keep the single root Go module at `go.mod` (`module opl-cloud`), proto in
  `packages/contracts/proto/` and generated Go under `packages/contracts/go/`. Consumers use
  the same Cloud commit, schema hashes and locked tools; keep `go.mod`/`go.sum`
  in sync with the contract.
- Shared infrastructure needs two current callers and stays policy-free. New
  abstractions, dependencies, services or gates need a demonstrated capability
  gap or reachable failure, a caller and a bounded owner. Follow adopted typed
  coordination; add no second wallet, Gateway, registry, lock, business authority
  or orchestration framework.
- Fix the cause within the current owner. Preserve unknown or failed readback;
  do not add fallbacks, compatibility branches or weaker assertions to hide it.

<!-- CODEGRAPH_START -->
## CodeGraph And Context Use

- Use the existing `.codegraph/` index for code definitions, callers, impact and
  covering tests before changing shared symbols; use `rg` for literal text.
  Refresh the existing index after updating source. Keep it untracked.
- Read relevant symbols/ranges and reuse them until inputs change. Batch
  independent reads; retain decisive errors/results rather than full files,
  repeated diffs or entire logs. Keep diagnostic output in temporary/ignored storage.
- Use existing wait/watch commands for long checks; avoid model turns merely
  polling unchanged status. Return compact results with failures visible.
- Compaction/handoff retains the objective, exact base/head, changed paths,
  verified results, unresolved failures and next action; continue the task.
<!-- CODEGRAPH_END -->

<!-- TESTING_RULES_START -->
## Verification

Start with the verified base for this change:

```bash
npm run verify:local:focused -- --base <verified-base-ref>
```

- For source behavior changes without changed tests, declare existing owner
  targets with repeated `--test <file>`. Missing targets are refused. Use current
  typed DTOs/structs; update affected tests with production type changes.
- At generic persistence or untrusted JSON boundaries, test the real decoder and
  rejection behavior. Test owner behavior and real consumers, not duplicate
  contract JSON or assertions that retired files remain absent.
- `npm run verify:local` is the exhaustive CI gate. Run it locally only when the
  affected boundary or requested verification requires it. Use
  `npm run verify:local:full` for affected persistence, schema, capacity,
  Local-Docker or retained/cross-service behavior as described in
  [Pre-Commit Checks](DEV_GUIDE.md#pre-commit-checks).
- Behavior evidence requires executed tests, zero failures, skips and TODOs;
  compilation alone is not behavior evidence. Record failed or unavailable
  checks and their reasons. Re-run affected checks after relevant changes;
  broaden testing only for new failures or unresolved risks.
- PR delivery requires actual CI for its current revision. Source checks,
  fixture/SQL tests, runtime qualification and Instance deployment prove distinct
  layers; report each only at the layer actually verified.
<!-- TESTING_RULES_END -->

## High-Consequence Boundaries

- Production-private access stays in `opl-instance-medopl` protected workflows
  and authorized runners. Never connect the local machine directly to production
  private networks or dispatch Instance deployment from this repository.
  A proposed Cloud-owned protected entry grants no access before its actual
  authorized implementation and evidence consumers exist.
- Sub2API/Gateway owns spendable balance, effective Keys, Groups, routing and
  usage. Cloud owns approved mappings and coordination, not a second authority.
- Ordinary CI, release and E2E are read-only for real money and provider
  resources. Charges, purchases, renewals and deletion need separate explicit
  authorization and a bounded owner workflow; verification code must not clean
  customer resources or add a public test-billing mode.
- Legacy CVM/CBS procurement on the transitional `tencent-tke` adapter remains
  restricted to approved prepaid monthly policy (never `POSTPAID_BY_HOUR` for
  CVM NodePools). On the converged `tencent-tke-serverless` adapter (TKE Super
  Node Pods + per-Pod `CLOUD_BSSD` + the 7-day hot retention and 90-day private
  COS archive), pay-as-you-go
  serverless resources are permitted only through bounded Workspace-owned
  operations backed by upfront ceiling prepayment (or explicitly authorized
  protected Instance qualification) with per-tenant quotas, capacity preflight,
  and reconciliation fences; ordinary CI and read-only verification remain
  strictly non-spending. Secrets stay in approved secret stores and authorized
  runtime boundaries.
- Workspace entitlement (`Workspace.status`: `active` / `suspended` / `expired` /
  `deleting` / `deleted`) and data custody (`attached` / `hot_retained` /
  `archived_cold` / `purged`) are orthogonal facts: a suspended entitlement
  keeps its data, and a purged Workspace can still carry an entitlement record.
  Operations do not borrow each other's authority — `StopWorkspace` covers
  compute termination and the compute settlement refund only, `ReviveWorkspace`
  needs its own confirmed charge, and `ArchiveWorkspace` / `PurgeWorkspace`
  each need their own durable resource-specific obligation.
- Every destructive data release (the retained `CLOUD_BSSD` after a verified COS
  archive, the COS object after 90 days) follows the fixed order: persist the
  `archive_obligation` / `purge_obligation` naming the exact `volume_id` /
  `archive_ref` before provider dispatch, confirm absence through provider
  readback, write the immutable Ledger receipt, and only then report
  `archived_cold` / `purged`. Never release first and record afterwards, and
  never treat a missing receipt as success. The 7-day hot disk and 90-day
  archive are covered by the customer's storage charge, so a stop refund returns
  unused compute days only and is never described as zero-cost retention.

## Release And Instance Boundary

Cloud publishes a portable product; Instance owns installation configuration,
Secrets, deployment, rollback and deployment receipts. Before a Candidate or
Release action, read [release operations](docs/runtime/release.md).

- A write-access collaborator may build a replaceable Candidate from the exact
  head of its pushed, workflow-admitted branch, self-attributed. The build guard
  has no actor allowlist; publication has separate authority.
- Formal Release requires the qualified exact source on canonical `main` and
  promotes the same Candidate digest without rebuilding. The repository owner
  and `RenDeHuang` may dispatch it directly. The main-only daily continuation
  may dispatch it through `github-actions[bot]` with its verified parent run and
  frozen canonical tag; the original publisher stays the actor.
  Local development, Candidate construction and retries authorize neither
  formal publication nor Instance deployment.

<!-- RECEIPT_RULES_START -->
## Receipt And Evidence Persistence

Record ordinary local verification in the PR; no separate source-check JSON is
required. Host runs retain host receipts. Preserve qualification/release schemas
and checks until producers and consumers migrate together. Bind source SHA,
image digest, timestamp, workflow provenance and actual owner readback. Append
receipts; never overwrite attempts or include credentials, raw Keys, customer
data or private addresses. Cloud owns source/business evidence, Instance owns
installation/deployment evidence; Cloud-only success leaves Instance obligations open.
<!-- RECEIPT_RULES_END -->
