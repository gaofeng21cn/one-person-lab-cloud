<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-cloud-logo-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-cloud-logo.webp" />
    <img src="assets/branding/opl-cloud-logo.webp" alt="OPL Cloud logo" width="132" decoding="async" />
  </picture>
</p>

<p align="center">
  <a href="./README.md"><strong>English</strong></a> | <a href="./README.zh-CN.md">中文</a>
</p>

<h1 align="center">OPL Cloud</h1>

<p align="center"><strong>Keep complex One Person Lab work moving in the cloud</strong></p>
<p align="center">AI access · Online workbenches · Agent services · Governed resources · Continuous evidence</p>

<!--
Owner: `one-person-lab-cloud`
Purpose: `public_cloud_entry`
State: `active_public_entry`
Machine boundary: Human-readable product and architecture entry. This repository also owns the Cloud implementation, but documentation, source, tests, or builds do not prove deployed service state, billing truth, release status, domain conclusions, or owner acceptance.
-->

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-cloud-overview-v2-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-cloud-overview-v2.webp" />
    <img src="assets/branding/opl-cloud-overview-v2.webp" alt="OPL Cloud carries work from local projects into online continuation, private data, remote compute, shared review, and service delivery" width="100%" decoding="async" loading="lazy" />
  </picture>
</p>

## Why OPL Cloud

Research, grants, presentations, books, and Agent development rarely finish in
one session or on one machine. Work may start locally, then need private data,
remote compute, and human review before becoming a service that others can use.
When those stages live in unrelated tools, project state, permissions, cost,
and evidence gradually fall out of sync.

OPL Cloud keeps those needs in one OPL work chain:

- continue a local OPL App project in an online OPL Workspace;
- use approved models, data sources, software environments, storage, and compute
  without moving the owner's authority;
- publish an exact, verified Agent Revision as an API, embed, or hosted UI;
- keep approval, usage, provenance, review, and continuation connected to the
  original work;
- leave professional judgment with the responsible domain Agent and human owner.

OPL Cloud is the fourth product layer in the stable OPL ecology and is under active implementation:
`OPL Base` supplies the Framework Host, `OPL App` supplies the local workbench,
`OPL Packages` supply installable capabilities, and Cloud adds online Workspace,
governance, hosted resources, collaboration, and Agent services. Cloud consumes
their owner references; it does not replace Base, publish Packages, or acquire
the scoped Framework or Studio Host authority.

## Product Model

| User need | Product surface | Responsibility |
| --- | --- | --- |
| AI access and usage | **OPL Gateway** | Model access, routing, provider policy, and usage signals |
| Online project work | **OPL Workspace** | Zero or more independent cloud workbenches per account |
| External Agent use | **OPL Serve** | Per-Workspace delivery, immutable revisions, deployments, API, Embed, and Hosted UI |
| Account governance | **OPL Console** | Account policy, approvals, quota, billing, and managed-resource policy |
| Data, tools, and compute | **OPL Fabric** | Connect, Compute, Storage, Environments, and execution adapters |
| Evidence continuity | **OPL Ledger** | Receipts, provenance, review, and continuation refs |

Package owners retain stable identity, capabilities, entrypoints, and exact
published revisions. Configured native carriers retain physical installation,
update, removal, and fresh installed/callable readback. OPL Framework aggregates
discovery, carrier delegation, Package state, and shared execution semantics;
OPL Runway owns Invocation and Session execution lifecycle; domain Agents retain
professional policy, quality, artifact, and delivery authority. Cloud surfaces
consume those owner and carrier references without creating competing truth.

## MVP Focus

The current public-beta focus is a streamlined **OPL Console** for managing
online Workspaces, account quota and balance, and usage—delivering either the
default **OPL App** workbench (with its native UI) or a built and published
**Agent** service through the same Workspace chain. The public-beta flow
supports zero-balance registration, administrator top-up, and controlled
Workspace purchases; self-service customer payment and top-up remain deferred.

<details>
  <summary><strong>Implementation and runtime adapter details</strong></summary>

- **Stateless Console BFF, 10 In-Process Go Owners & Wallet Authority**:
  Authentication, Workspace, Quote, Publisher/Build, Serve delivery, Billing,
  and Operator workflows route through the stateless `Console BFF` (`/api/v2/*`)
  to the 10 isolated domain owners composed inside `opl-cloud` (legacy
  `services/control-plane` is retired). External wallet authority (`Sub2API`)
  remains the owner of spendable balance and usage records; see
  [architecture](docs/architecture.md) and [current capability](docs/status.md).
- **Serverless & Local Workspace Providers (`tencent-tke-serverless`, `local-docker`)**:
  `Fabric` supports Tencent TKE Super Node pure-container workspaces (with
  whole-day stop-refund and verified COS cold archiving) as well as a
  `local-docker` Linux provider enforcing `ext4`/`XFS` project quotas.

</details>

Source capability, a public Product Release, and a concrete deployment instance
are three distinct evidence layers. Portable Cloud Product Releases and
deployment bundles are published on
[GitHub Releases](https://github.com/gaofeng21cn/one-person-lab-cloud/releases),
while each concrete instance maintains its own configuration and deployment
evidence. See [current capability](docs/status.md) for verified implementation
and runtime facts, [installation](docs/installation.md) for the exact
public-release boundary, [architecture](docs/architecture.md) for system
ownership boundaries, and the [roadmap](docs/roadmap.md) for open end-to-end
outcomes.

## One Continuous Work Chain

```text
Local OPL App project
-> continue in an online OPL Workspace when needed
-> use approved Gateway and Fabric capabilities
-> return results and review to the workbench
-> preserve review and continuation refs in Ledger
-> publish an exact Agent Revision through OPL Serve when the service is ready
```

Each account may own zero or more independent OPL Workspaces. Every Workspace
has its own stable identity, URL, runtime, resource binding, billing period,
credentials, and receipts. OPL Cloud imposes no fixed product-level Workspace
limit; every creation remains subject to balance, provider capacity, quota, and
policy. Each Workspace has at most one current application selection; Serve owns
its delivery and access state. API, Embed, and Hosted UI address that same current
Agent when an Agent is selected, while prior deployments remain history.

## Repository Boundary

`one-person-lab-cloud` is the single OPL Cloud product and implementation
repository. It owns the public vision, target architecture, whitepaper, roadmap,
Console UI/BFF, the 10 domain owners (Capability, Build, Runtime Control,
Workspace, Resource Catalog, Serve, Gateway/CloudIdentity, Fabric, Ledger),
machine contracts, portable 3-container installation assets, GHCR images, GitHub
Releases, and reusable provider adapters. `opl-cloud` remains the short identifier
for npm packages, images, binaries, services, namespaces, environment variables,
and runner labels; it is not a second repository.

Concrete deployment instances (for example, hosted production deployments) own
their domains, cloud/cluster selection, enabled subset of Cloud-defined plans,
production environments and secrets, deployment workflows, image pins,
rollback, and receipts. Cloud Resource Catalog is the sole owner of plans and
versioned pricing policies; instances cannot override pricing independently.
Each instance consumes an immutable Cloud product SHA and image digest without
copying product source.
A design, contract, generated artifact, passing test, or published image does
not prove that an instance is deployed or ready.

Capability, health, security, billing, release, and acceptance claims require
fresh implementation, machine-contract, runtime, and owner evidence. The
[roadmap](docs/roadmap.md) is the only current owner of open Cloud gaps and next
steps; it is not a readiness dashboard.

## Start Here

- [Read the OPL Cloud whitepaper](https://gaofeng21cn.github.io/one-person-lab/latest/whitepapers/opl-cloud-whitepaper.html)
- [Documentation and owner map](docs/README.md)
- [Architecture and authority boundaries](docs/architecture.md)
- [Current implementation capability](docs/status.md)
- [Public Release and Candidate installation boundaries](docs/installation.md)
- [Current gaps and next steps](docs/roadmap.md)
- [Workspace identity and external SaaS boundary](docs/workspace-identity-and-external-saas-boundary.md)

<details>
  <summary><strong>Development and operations</strong></summary>

### Repository Layout

```text
one-person-lab-cloud/
  apps/                Console user interface and Console BFF
  assets/              Public brand and user-journey assets
  contracts/           Whitepaper artifact profile
  deploy/              Portable installation and reusable adapter templates
  docs/                Product, implementation, planning, and provenance docs
  packages/contracts/  Current machine contracts
  scripts/             Whitepaper build and publication-request wrappers
  services/            10 isolated Go domain owners and shared PostgreSQL/mTLS helpers
  tools/               Local, product-release, and reusable verification tools
```

Technical documentation starts at [docs/README.md](docs/README.md). Keep product
target, current implementation, instance configuration, and external owner truth
distinct; do not establish another Cloud writer.

### Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request. The live
branch settings decide whether a change uses a direct owner-authorized push or a
protected PR path. Production and deployment claims still require their separate
authorization and evidence gates.

### Minimum Checks

```bash
node --experimental-strip-types scripts/build-opl-cloud-whitepaper.ts
npm test
npm run typecheck
npm run build
git diff --check
```

The whitepaper build proves artifact rendering only. Publication must use the
approved workflow and public exact-byte readback described in the
[whitepaper delivery evidence](docs/delivery/whitepapers/README.md).

</details>
