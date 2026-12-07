<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-cloud-logo-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-cloud-logo.webp" />
    <img src="assets/branding/opl-cloud-logo.webp" alt="OPL Cloud 标志" width="132" decoding="async" />
  </picture>
</p>

<p align="center">
  <a href="./README.md">English</a> | <a href="./README.zh-CN.md"><strong>中文</strong></a>
</p>

<h1 align="center">OPL Cloud</h1>

<p align="center"><strong>让 One Person Lab 的复杂工作在云端持续推进</strong></p>
<p align="center">AI 接入 · 在线工作空间 · 智能体服务 · 受控资源 · 连续证据</p>

<!--
Owner: `one-person-lab-cloud`
Purpose: `public_cloud_entry`
State: `active_public_entry`
Machine boundary: 面向读者的产品与架构入口。本仓库同时持有 Cloud 实现，但文档、源码、测试或构建本身都不能证明部署状态、账单事实、发布状态、领域结论或负责人验收。
-->

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-cloud-overview-v2-dark.webp" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-cloud-overview-v2.webp" />
    <img src="assets/branding/opl-cloud-overview-v2.webp" alt="OPL Cloud 将本地项目、在线延续、私有数据、远程计算、协作审阅和服务交付连接为一条工作链" width="100%" decoding="async" loading="lazy" />
  </picture>
</p>

## 为什么需要 OPL Cloud

科研、基金申请、汇报、书籍和智能体开发，很少能在一次会话或一台设备上完成。工作往往从本机开始，随后需要私有数据、远程算力和人工审阅，最后还可能成为可供他人调用的服务。如果这些环节分散在互不相通的工具里，项目状态、权限、成本和证据很快就会彼此脱节。

OPL Cloud 把这些环节留在同一条 OPL 工作链中：

- 将本机 OPL App 项目延续到云端 OPL Workspace；
- 在不转移原负责人权限的前提下，使用获准的模型、数据源、软件环境、存储和算力；
- 将经过验证的精确智能体版本发布为 API、嵌入组件或托管界面；
- 让审批、用量、来源、审阅和后续入口始终与原项目相连；
- 把专业判断留给相应的领域智能体和人类负责人。

OPL Cloud 是稳定 OPL 生态体系中的第四层：
`OPL Base` 提供 Framework 宿主，`OPL App` 提供本地工作台，`OPL Packages` 提供可安装专业能力，OPL Cloud 则补齐在线工作空间、账户治理、托管算力存储、协作与智能体服务交付。OPL Cloud 只消费各层各自维护的权威引用，不替代 OPL Base，不代替各包仓库发布制品，也不越界获取 Framework 或 Studio 宿主权限。

## 产品模型

| 用户需求 | 产品模块 | 主要职责 |
| --- | --- | --- |
| AI 接入与用量 | **OPL Gateway** | 模型接入、路由、服务商策略和用量信号 |
| 在线项目工作 | **OPL Workspace** | 让每个账户拥有零个或多个相互独立的云端工作空间 |
| 智能体对外服务 | **OPL Serve** | 管理工作空间交付、不可变版本、部署、API、嵌入组件和托管界面 |
| 账户治理 | **OPL Console** | 管理账户策略、审批、额度、账单和受管资源策略 |
| 数据、工具与算力 | **OPL Fabric** | 提供连接、计算、存储、运行环境和执行适配器 |
| 证据连续性 | **OPL Ledger** | 保存回执、来源、审阅记录和继续工作的引用 |

各软件包仓库维护自身的稳定身份、能力、入口和精确发布版本；配置好的原生载体负责实际安装、更新、移除及实时可调用性回读。OPL Framework 负责发现、载体委托、软件包状态投影与共享执行语义；OPL Runway 负责调用与会话执行生命周期；领域智能体继续持有专业策略、质量结论、产物与交付权威。OPL Cloud 消费这些权威引用，不建立竞争性的第二事实源。

## 当前聚焦与运行时底座

当前聚焦于提供精简统一的 **OPL Console**，一站式管理在线工作空间（Workspace）、账户额度/余额、运行时服务目录与用量，并通过同一条工作空间链交付默认 **OPL App** 工作台或已构建发布的标准 **Agent** 服务（支持零余额注册、管理员钱包调账与三档按日封顶 Serverless 关机退费；客户在线自助充值通道属后续扩展）。

<details>
  <summary><strong>实现架构与运行时算力适配器细节</strong></summary>

- **无状态 Console BFF、单二进制 10-Owner 组合后端与钱包权威**：
  身份鉴权、工作空间生命周期、报价与升降配、Publisher 构建、Serve 交付、原生账单及运营治理统一经无状态 `Console BFF`（`/api/v2/*`）路由至单二进制 `opl-cloud` 内的 10 个数据库角色物理隔离 Go 领域 Owner（历史 `services/control-plane` 已彻底退役清零）。外部钱包权威（`Sub2API`）继续持有可用余额与模型计费明细；详见[架构与职责边界](docs/architecture.md)和[当前状态](docs/status.md)。
- **Serverless 纯容器与本地 Linux 适配器（`tencent-tke-serverless`、`local-docker`）**：
  `Fabric` 同时支持腾讯云 TKE 超级节点按需纯容器工作空间（含整日关机退费、24h 热保留与 SHA-256 校验 COS 冷归档）以及面向 Linux 主机的 `local-docker` 适配器（强制校验独立 `ext4`/`XFS` 挂载点的 project quota 配额隔离，不满足时显式拒绝就绪）。

</details>

源码能力、公开产品发布版本（Product Release）与具体生产实例分属三个独立证据层。可移植的 OPL Cloud 发布包托管于 [GitHub Releases](https://github.com/gaofeng21cn/one-person-lab-cloud/releases)，各具体部署实例独立维护配置与验收回执。请查阅[当前状态](docs/status.md)了解已验证能力，[安装说明](docs/installation.md)了解发布与部署边界，[架构说明](docs/architecture.md)了解模块归属，[路线图](docs/roadmap.md)了解尚未闭环的验收事项。

## 一条连续的工作链

```text
本机 OPL App 项目
-> 需要时延续到在线 OPL Workspace
-> 使用获准的 OPL Gateway 和 OPL Fabric 能力
-> 将结果与审阅带回工作台
-> 由 OPL Ledger 保留复查和继续工作的线索
-> 服务成熟后，通过 OPL Serve 发布精确的智能体版本
```

每个账户可拥有零个或多个相互独立的 OPL Workspace，各自具备稳定身份、访问地址、运行环境、资源绑定、账期、凭据和回执。每个工作空间至多绑定一个当前应用选择，由 Serve 持有访问门禁与路由状态；选择 Agent 时，API、嵌入组件与托管界面指向同一当前版本，历史部署保留为可追溯记录。

## 仓库与实例边界

`one-person-lab-cloud` 是 OPL Cloud 唯一的产品与实现仓库，持有公开愿景、目标架构、白皮书、路线图、Console UI/BFF、全部 10 个 Go 领域 Owner（Capability、Build、Runtime Control、Workspace、Resource Catalog、Serve、Gateway/CloudIdentity、Fabric、Ledger）、机器契约、可移植三容器部署模板、GHCR 镜像、GitHub Releases 与可复用算力适配器。`opl-cloud` 为二进制、镜像、包名与环境变量的统一短标识，并非另一仓库。

具体部署实例各自持有域名、云集群选型、启用的套餐子集、生产环境变量与密钥、部署工作流、镜像摘要锁定、回滚和回执。套餐定义与版本化定价策略唯一归属 Cloud `Resource Catalog`，部署实例不可私自篡改价格。任何设计、契约、单测或镜像发布本身都不自动证明生产实例已上线就绪；未闭环事项统一归口于[路线图](docs/roadmap.md)。

## 从这里开始

- [阅读 OPL Cloud 白皮书](https://gaofeng21cn.github.io/one-person-lab/latest/whitepapers/opl-cloud-whitepaper.html)
- [查看文档索引与权威归属](docs/README.md)
- [了解架构和职责边界](docs/architecture.md)
- [查看当前已经验证的能力](docs/status.md)
- [了解公开版本与候选版本的安装边界](docs/installation.md)
- [查看当前差距和下一步](docs/roadmap.md)
- [了解 Workspace 身份与外部 SaaS 边界](docs/workspace-identity-and-external-saas-boundary.md)

<details>
  <summary><strong>开发与运维</strong></summary>

### 仓库结构

```text
one-person-lab-cloud/
  apps/                Console 前端界面与无状态 Console BFF
  assets/              公开品牌资源与用户旅程示意图
  cmd/opl-cloud/       单二进制多模块组合入口与运维 CLI
  contracts/           白皮书产物配置
  deploy/              可移植三容器编排与算力适配器模板
  docs/                产品、实现架构、规划和历史决策文档
  packages/contracts/  Protobuf 与 OpenAPI 机器契约
  scripts/             白皮书构建与发布辅助脚本
  services/            10 个数据库角色隔离的 Go 领域 Owner 与共享库
  tools/               本地门禁、边界校验与生产资格验证工具
```

技术文档统一从[文档索引](docs/README.md)进入。提交拉取请求前请阅读[贡献指南](CONTRIBUTING.md)。

### 最小检查

```bash
node --experimental-strip-types scripts/build-opl-cloud-whitepaper.ts
npm test
npm run typecheck
npm run build
git diff --check
```

白皮书构建仅验证本地渲染；正式发布须经过受控工作流与公开逐字节回读，详见[白皮书交付证据](docs/delivery/whitepapers/README.md)。

</details>
