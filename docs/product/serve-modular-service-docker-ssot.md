# OPL Serve 积木式单服务 Docker 目标架构与实施 SSOT

Owner: `one-person-lab-cloud`
Purpose: `serve_modular_service_docker_ssot`
State: `active_target_reference`（Phase C.1 基础契约与构建块已合入 `main`：`PR #1493` `9d3858a8`、`PR #1494` `43da1345`；第 1 节与第 9 节已按「Phase C.1 已落地 / Phase C.1 剩余接线 / Phase C.2 下一阶段」严格切分）
Paired upstream spec: `opl-meta-agent:docs/serve_manifest_and_harness_ssot.md`（契约 `opl.serve_manifest.v1` ↔ `opl.service_stack_profile.v1` 已落地并通过双向对齐校验）

本文档定义 **OPL Serve 积木式单服务 Docker** 的统一目标架构、契约边界、持久化方案与分期落地计划。目标是在不维护组合爆炸式 Dockerfile、不引入 DinD（Docker-in-Docker）、不新建第二套计费/订单/平台身份系统的前提下，把经 OMA / Foundry 评测通过的 Agent Package 一键封装、部署并运营为面向 C 端用户的单槽不可变容器服务。

---

## 1. 现状与规划边界

| 能力维度 | 当前实现现状（`main` 基线） | Phase C.1 剩余接线 / Phase C.2 下一阶段目标 |
| --- | --- | --- |
| Workspace 单槽与计费生命周期 | **已实现**：单 Workspace 最多 1 个当前应用槽位（`serve.agent_runtime_instances`），`tencent-tke-serverless`（`Air` / `Pro` / 区域门控 `Ultra`）30d/7d 封顶预付、整天 `stop_refund`、`24h` 热保留、COS `90d` 冷归档与 `Sub2API` / `Ledger` 闭环均已就绪（见 [status.md](../status.md)）。 | **复用零分叉**：每个对外积木式服务严格等价于 1 个 `Workspace` 单槽不可变 OCI 部署，不新增独立服务计费模型。 |
| BuildKit 不可变构建 | **三输入已上线 + C.1 Profile 基础块已合入（`PR #1494`）**：`Capability` + `Build` 线上冻结 `PackageVersionId + RuntimeVersionId + WebuiVersionId`（[runner.go](../../services/build/internal/build/runner.go) / [build_input.go](../../services/capability/catalog/build_input.go)）；[stack_profile.go](../../services/build/internal/build/stack_profile.go) 与 [service-stack-profile.v1.schema.json](../spec/service-stack-profile.v1.schema.json) 已落地 `ParseServiceStackProfile`、`BuildInputDigestWithProfile` 与 `FixedDockerfileWithProfile`（三输入字节级兼容已由单测验证）。 | **Phase C.1 剩余接线**：在 `internal.proto` 追加 `service_stack_profile` 字段，并将 `BuildInputDigestWithProfile` / `FixedDockerfileWithProfile` 接入 `capability/catalog/build_input.go` 与 `build/runner.go` 主链路。 |
| 服务访问入口与 Entitlement 门控 | **Serve 门控已上线 + `serve-auth-kit` Python 运行时已合入（`PR #1494`）**：`serve` 数据面（[access.go](../../services/serve/internal/delivery/access.go)）fail-closed 询问 `Workspace` Entitlement 裁决（`403` / `503`）并注入 `X-Opl-Console-*`；[runtime/serve-stack/](../../runtime/serve-stack/README.md) 已实现独立 SQLite WAL `auth.db`、`4` 种鉴权模式、配额限流与 `/_owner_admin` 路由处理器。 | **Phase C.1 剩余接线**：`delivery/{tke_adapter.go,access.go}` 挂载 `/var/lib/opl-serve/` 卷并打通 `/_owner_admin` 票据边界；**Phase C.2**：`OPL Console` 签发 `/_owner_admin` 一次性 SSO 票据。 |
| 隔离执行模型 | **本地受限原型已合入（`PR #1494`）**：线上 `tencent-tke-serverless` 运行于 TKE Super Node（`eklet`），`local-docker` 用于自托管 Linux；`runtime/serve-stack/serve_stack/code_exec.py` 已实现 `none`、`constrained_local`（无网 socket 防护 + rlimit + 超时回收）及 `OpenSandboxHTTPAdapter` 客户端契约。 | **Phase C.2 下一阶段**：在 `services/fabric/internal/fabric/` 落地 `opensandbox_fabric` 适配器（同 Workspace Namespace 旁挂 `eklet` Super Node OpenSandbox Pod、复用 `PodSecurityGroup` + `eNP`、idle TTL 回收与孤儿 Pod 清扫），并打通执行秒数计量与 `Workspace`/`Ledger` 归口账单。 |
| Hosted WebUI 模板 | **4+1 模板清单已冻结（`PR #1494` + 本轮收尾）**：[webui/cloud-agent/](../../webui/cloud-agent/) 提供基础对话/模型配置 UI；`runtime/serve-stack/serve_stack/templates/` 已齐备全部 5 份 `opl.serve_template.v1` 清单（`medical-consult`、`research-studio`、`chat-copilot`、`task-report`、`headless-api`）与 `MedicalReviewQueue` / `PHIRedactor`。 | **Phase C.1 剩余接线**：`webui/cloud-agent/` 落地 4+1 完整前端页面打包；**Phase C.2**：`OPL Console` 积木式发布向导（导入 OMA `serve_manifest.json` 的 `stack_profile_projection`）与完整 `research-studio` 交互界面。 |
| 持久化目录契约 | **卷生命周期已上线 + 运行时目录约束已合入（`PR #1494`）**：PVC / project-quota 卷按稳定应用身份挂载（见 [tkeapply/runtime.go](../../services/internal/tkeapply/runtime.go)）；`runtime/serve-stack` 已实现 `/var/lib/opl-serve/` `tenants/<uid>/` 防穿越、SQLite WAL 与升级前在线备份快照。 | **Phase C.1 剩余接线**：`services/serve/internal/delivery/tke_adapter.go` 将 `/var/lib/opl-serve/` 持久化契约接入 TKE 挂载模板与升级切流流程。 |
| 上游 OMA 导出链路 | **已合入上游基线（`PR #31` / `PR #32`）**：`opl-meta-agent` 已落地 `contracts/serve-manifest.v1.schema.json` 与 `oma_toolkit.py export-serve-manifest`，可确定性导出 `stack_profile_projection`。 | **Phase C.2 下一阶段**：在 `OPL Console` 发布向导中消费 OMA `serve_manifest.json` 的 `stack_profile_projection` 自动预填配置。 |

> **关键约束**：本文档标注为「Phase C.1 剩余接线」与「Phase C.2 下一阶段」的 proto 字段、BuildKit/Serve 接线、4+1 前端页面、`opensandbox_fabric` 适配器与 Console 向导在完成接线并经验证前，不得在 [status.md](../status.md) 中宣称为已上线能力；开放缺口统一登记在 [roadmap.md](../roadmap.md)。

---

## 2. 平台单槽等价性与复用边界

在 `OPL Cloud` 视角下，**每 1 个对外发布的 OPL Serve 积木式单服务 = 1 个 `Workspace` 的单槽不可变 OCI 部署**。

1. **完全复用现有控制面与计费链路**：
   - 订单报价、套餐档位（`Air` / `Pro` / `Ultra`）、`stop_refund` 整天退费、COS 冷归档与下载、`PlanChange`、删除对账、`Ledger` 回执与 `Sub2API` 模型计费全部由既有 `ResourceCatalog` / `Workspace` / `Fabric` / `Gateway` / `Ledger` 承担（参见 [architecture.md](../architecture.md) 与 [decisions.md](../decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)）。
   - `Serve` 的访问入口（[access.go](../../services/serve/internal/delivery/access.go)）继续以 `Workspace` 的 Entitlement 裁决作为唯一平台准入门控：`permitted` 放行，`closed` 返回 `403`，未接线或读取失败返回 `503`。Serve 不存储订阅期限，也不绕开该门控。
2. **禁止并行第二套服务编排**：
   - 更新 Agent Package、切换 WebUI 模板、变更认证策略或调整配额，均通过生成新的 3+1 不可变 OCI 摘要并在同一 `Workspace` 槽位执行原子替换（`DrainDelivery` → 就绪探测 → 路由切换）完成，不在 Workspace 旁创建影子“AgentService”或额外收费容器。
   - 若需要更大算力/显存（如从 Tier A `Air` 升至 Tier B `Pro`），复用既有 D17 `PlanChange` 升配流程。
3. **跨源控制台回跳事实不变**：
   - 继续由 Serve 权威注入 `X-Opl-Console-Url` 与 `X-Opl-Console-Workspace-Id`（剥离调用方伪造头），供 `/_owner_admin` 或开发者入口回跳 `OPL Console`。

---

## 3. 3+1 冻结 BuildKit 输入与单参数化构建

### 3.1 输入模型

在现有三输入（参见 [agent-package-runtime-webui-chain.md](../implementation/agent-package-runtime-webui-chain.md)）基础上，新增第 4 个声明式 JSON 输入 **`ServiceStackProfile`**（Schema 已落地：[service-stack-profile.v1.schema.json](../spec/service-stack-profile.v1.schema.json)，`$id: "urn:opl:service-stack-profile:v1"`，`schema_version: "opl.service_stack_profile.v1"`）：

| 输入 | 字段 / 来源 | 所有者 | 说明 |
| --- | --- | --- | --- |
| 1 | `packageVersionId` (`PackageVersionId`) | `Capability` | 不可变 Agent Package ZIP 及其对象摘要（`opl.package.v2`）。 |
| 2 | `runtimeVersionId` (`RuntimeVersionId`) | `Runtime Control` | 已批准的 Runtime OCI 摘要、`runtimeAbiVersion` 与基础 `buildRecipe`。 |
| 3 | `webuiVersionId` (`WebuiVersionId`) | `Capability` | 已批准的 WebUI 制品摘要；在积木式模式下对应 4+1 标准模板之一。 |
| +1 | `serviceStackProfile` (`ServiceStackProfile`) | `Capability` 冻结 / `Build` 复验 | 声明式 JSON 配置，描述模板选择、隔离档位、`CodeExec Adapter`、`serve-auth-kit` 鉴权配额、医学复核门控与持久化子目录约定。 |

### 3.2 `SnapshotDigest` 参与规则与向后兼容

- 现行 `BuildInputSnapshot`（[internal.proto](../../packages/contracts/proto/internal.proto)）的 `1..15` 号字段保持不变。
- Phase C.1 在 `BuildInputSnapshot` 与 `DeploymentDescriptor` 中新增可选字段（`service_stack_profile` 与 `service_stack_profile_digest`），**严格向后兼容**：
  - 既有不含 `service_stack_profile` 的三输入快照继续按现有字节序列计算 `SnapshotDigest`，不破坏历史记录与存量测试。
  - 当 `service_stack_profile` 存在时，先按 JSON Schema 校验并拒绝未知关键越权字段、路径穿越、密钥字面量与不兼容组合（例如 `medical_review_gate.enabled: true` 但 `phi_redaction_level != "strict_phi"`，或 `isolation_tier: "tier_a_shared_process"` 但 `code_exec.adapter != "none"`），再经 `publicjson.Marshal`（[codec.go](../../packages/contracts/go/publicjson/codec.go)）参与 `BuildInputDigestBytes` 规范化序列化，确保 `Capability`、`Build` 与审计方独立重算得到完全一致的 `SnapshotDigest`。
  - 跨语言一致性约定：OMA 导出的 `stack_profile_projection` 仅作输入载荷，Cloud 在入库冻结时以自身 `publicjson.Marshal` 重新计算权威 `service_stack_profile_digest`，不信任上游预计算的原始空白/转义敏感哈希。
  - 与现行规则一致，`package_claim_id` / `runtime_claim_id` / `webui_claim_id` 仍排除在 `SnapshotDigest` 计算之外。

### 3.3 禁止组合爆炸：单一参数化 BuildKit Recipe

严禁按 `WebUI 模板 × 鉴权模式 × 隔离档位` 维护几十份独立 Dockerfile。Phase C.1 延续 `BuildKit --network=none`、`--provenance=false`、`--sbom=false` 隔离原则，拒绝客户自带 Dockerfile 与任意构建脚本，采用**单一参数化 BuildKit recipe**：

- 当 `service_stack_profile` 为空时，沿用现有 `FixedDockerfile(in)` 输出（字节级完全不变）。
- 当 `service_stack_profile` 存在时，`FixedDockerfile` 按确定性模板将经校验的 `service-stack-profile.json` 作为只读配置上下文挂载写入 `/etc/opl-serve/stack-profile.json`（权限 `0444`），并以 digest 校验一致后由运行时启动器按声明装配 WebUI 模板、`serve-auth-kit` 与 `CodeExec Adapter`（Tier B `constrained_local` 运行时依赖统一收敛在批准的 Runtime 镜像层中）。
- 所有秘密凭证（上游模型 API Key、`/_owner_admin` 签发密钥、`external_oidc` client secret 等）**严禁**写入 `ServiceStackProfile` 或 OCI 镜像层，一律经 `Fabric.BindSecret`/`RebindSecret` 在运行时注入。

---

## 4. `ServiceStackProfile` v1 规范（双仓唯一共享契约）

本节定义 `opl.service_stack_profile.v1` 的规范字段与校验约束；`opl-meta-agent:docs/serve_manifest_and_harness_ssot.md` 中的 `stack_profile_projection` 必须逐字段与本节保持一致。JSON Schema 已落地于 [service-stack-profile.v1.schema.json](../spec/service-stack-profile.v1.schema.json)（`PR #1494` `43da1345`）。

```json
{
  "schema_version": "opl.service_stack_profile.v1",
  "webui_template": "medical-consult",
  "isolation_tier": "tier_a_shared_process",
  "code_exec": {
    "adapter": "none",
    "network_egress": "none",
    "max_exec_seconds": 30,
    "max_memory_mb": 512
  },
  "auth": {
    "mode": "invite_code",
    "owner_admin_path": "/_owner_admin",
    "quotas": {
      "max_requests_per_day": 50,
      "max_tokens_per_day": 100000,
      "max_storage_mb_per_user": 100,
      "max_concurrent_sessions_per_user": 2,
      "max_upload_mb": 20,
      "retention_days": 90
    },
    "oidc": {
      "issuer_url": null,
      "client_id": null,
      "client_secret_ref": null
    }
  },
  "medical_review_gate": {
    "enabled": true,
    "disclaimer_required": true,
    "phi_redaction_level": "strict_phi",
    "review_states": [
      "draft",
      "needs_review",
      "accepted",
      "rejected",
      "unsafe",
      "unknown",
      "superseded"
    ],
    "require_human_signoff_before_release": true
  },
  "persistence": {
    "root_path": "/var/lib/opl-serve",
    "tenant_isolation": "directory_and_sqlite_wal",
    "required_subdirs": ["tenants", "migrations", "audit", "cache"],
    "backup_before_upgrade": true
  },
  "branding": {
    "title_zh": "<服务中文名称>",
    "title_en": "<Service Display Name>",
    "summary_zh": "<服务简介>",
    "summary_en": "<Service summary>",
    "disclaimer_text_zh": "<免责声明（医疗模板必填）>",
    "disclaimer_text_en": "<Disclaimer (required for medical-consult)>"
  },
  "source_manifest_ref": {
    "schema_version": "opl.serve_manifest.v1",
    "package_id": "<package-id>",
    "package_version": "<semver>",
    "package_digest": "sha256:<64-hex>",
    "foundry_eval_passed": true
  }
}
```

### 字段不变量与 fail-closed 规则

1. `schema_version` 固定为 `"opl.service_stack_profile.v1"`；未知扩展字段在消费侧向前兼容忽略或仅允许显式声明的安全元数据，但核心安全/路径/鉴权字段严格类型校验。
2. `isolation_tier` 只能取 `"tier_a_shared_process"` 或 `"tier_b_code_exec"`：
   - 为 `"tier_a_shared_process"` 时，`code_exec.adapter` 必须为 `"none"`；
   - 为 `"tier_b_code_exec"` 时，`code_exec.adapter` 必须为 `"constrained_local"` 或 `"opensandbox_fabric"`。
3. `auth.mode` 只能取 `"public_demo"`、`"invite_code"`、`"email_password"`、`"external_oidc"`；为 `"external_oidc"` 时 `auth.oidc.issuer_url`（必须 `https://`）与 `client_id` 必填，且密钥只允许填 Secret 引用名 `client_secret_ref`，严禁明文 secret。
4. `auth.owner_admin_path` 默认且固定推荐 `"/_owner_admin"`，禁止指向 `/` 或与模板业务静态路径重叠。
5. `webui_template == "medical-consult"` 时，`medical_review_gate.enabled` 必须为 `true`，`disclaimer_required` 必须为 `true`，`phi_redaction_level` 必须为 `"strict_phi"`，`require_human_signoff_before_release` 必须为 `true`，且 `branding.disclaimer_text_zh` / `branding.disclaimer_text_en` 至少一项非空。
6. `persistence.root_path` 固定为 `"/var/lib/opl-serve"`，禁止绝对路径覆盖为 `/`、`/etc` 或包含 `..`。

---

## 5. 禁 DinD 双档隔离架构

严禁在 Workspace 容器内挂载 `/var/run/docker.sock`、开启 `privileged: true` 或运行 DinD，以避免容器逃逸与宿主机/集群权限扩散。

| 档位 | `isolation_tier` | 典型占比与场景 | 隔离机制 | 计费归口 |
| --- | --- | --- | --- | --- |
| **Tier A** | `tier_a_shared_process` | ~80% 场景（问诊咨询、知识问答、结构化报告、审批流） | 单容器内 SQLite WAL 逻辑多租户（行级 `tenant_uid` 强制作用域）+ `/var/lib/opl-serve/tenants/<uid>/` 目录隔离（`0700`、禁符号链接与 `..` 穿越）。 | 同一 Workspace 套餐日封顶费 + `Sub2API` Token 消耗 |
| **Tier B（MVP）** | `tier_b_code_exec` + `constrained_local` | 需受限 Python/绘图/统计脚本执行的轻中负载服务 | 经可插拔 `CodeExec Adapter` 拉起容器内受限无网子进程：独立临时目录、`network=none`（无外网 socket）、`rlimit` CPU/内存/文件数/超时限制、`no_new_privs` / seccomp 默认拒绝危险 syscall、只读 rootfs + 执行完毕立即清理 scratch。 | 同一 Workspace 套餐日封顶费 + `Sub2API` Token 消耗 |
| **Tier B（TKE 弹性）** | `tier_b_code_exec` + `opensandbox_fabric` | 重型代码执行、不受信任脚本、隔离生图/科研分析 | 经 `Fabric` 在**同一 Workspace Kubernetes Namespace** 内旁挂按需创建的 OpenSandbox Pod（TKE `eklet` Super Node micro-VM 边界），严格绑定同一 `PodSecurityGroup` 与出站策略，带 idle TTL 自动回收与孤儿 Pod 清扫。 | 执行秒数精确计量并归口同一开发者 `Workspace` 账单与 `Ledger` 回执（Phase C.2） |

### `CodeExec Adapter` 接口边界

业务 Agent 代码与 WebUI 模板不感知底层执行器类型，仅调用本地统一执行契约（`submit(tenant_uid, code_bundle, inputs, limits) -> {stdout, stderr, artifacts, exit_code, duration_ms, truncated}`）：
- Tier A 模板调用该接口时直接 fail-closed 返回 `CODE_EXEC_DISABLED`；
- Tier B 根据 `stack-profile.json` 路由到 `constrained_local`（Phase C.1）或 `opensandbox_fabric`（Phase C.2）；
- 所有输出产物先经大小与 MIME 白名单核验，再原子落盘至 `/var/lib/opl-serve/tenants/<uid>/artifacts/`，绝不直接暴露沙箱内部文件系统或Pod IP。

---

## 6. 标准化 4+1 WebUI 模板目录

所有模板均作为 `OPL Serve` 官方维护的 `WebuiVersionId` 制品目录发布，消费统一的服务内部 API 与 `stack-profile.json`，严禁前端模板内嵌开发者服务密钥或模型 Provider Key。

| 模板 ID (`webui_template`) | 适用场景 | 核心交互与内置能力 | 默认隔离档位 |
| --- | --- | --- | --- |
| `medical-consult` | 医疗科普、分诊咨询、病例摘要与循证复核（对接 [medical-agent-platform.md](../medical-agent-platform.md)） | 内置 **MAP 复核队列**（主流程 `draft -> needs_review -> accepted`，完整保留 `rejected` / `unsafe` / `unknown` / `superseded` 终态）；强制顶部/底部免责声明横幅；PHI 脱敏结构化日志与审计留痕；未获授权复核的高风险结论不得对外标为已采纳或已发布。 | `tier_a_shared_process`（显式声明绘图/统计才升级 Tier B） |
| `research-studio` | 科研数据分析、多文件上传、图表产出与报告协作 | 多源文档/表格上传、分阶段运行进度、图表与中间表预览、引用溯源与打包导出。 | 按需 Tier A 或 Tier B |
| `chat-copilot` | 对话式顾问、SOP 助手、团队知识库问答 | 有状态多轮会话、SSE 流式输出、中断/重试、附件上传与历史会话管理（可演进自 [webui/cloud-agent/](../../webui/cloud-agent/)）。 | `tier_a_shared_process` |
| `task-report` | 批处理/异步任务提交与结构化报告交付 | 表单化输入校验、异步 `invocation_ref` 进度轮询/Webhook 状态、制品/报告预览与下载。 | 按需 Tier A 或 Tier B |
| `headless-api` | 纯 API / Embed 嵌入后端、上游业务系统集成 | 无面向 C 端交互 SPA，仅暴露健康探针、契约 OpenAPI 摘要与受鉴权调用/会话 API。 | `tier_a_shared_process` |

---

## 7. 内置 `serve-auth-kit` 与 `/_owner_admin`

### 7.1 C 端身份零污染红线

`serve-auth-kit` 是运行在单个 Serve 容器内的独立 C 端认证与配额组件，其身份与状态**完全落于独立持久卷 `/var/lib/opl-serve/auth.db`**：
- **严禁读写平台 `CloudIdentity`（`opl_tenant` PostgreSQL）**，严禁共享平台 Cookie 域、Session Secret 或 `actor_id` 命名空间。
- C 端用户主键采用服务内局部不透明 ID（格式 `usr_<ulid>`），跨服务之间无关联、不可猜测。

### 7.2 支持的 4 种认证模式

| `auth.mode` | 适用场景 | 行为与安全约束 |
| --- | --- | --- |
| `public_demo` | 公开演示、低成本体验页 | 自动签发短周期 `HttpOnly` 匿名会话 Cookie，强制启用每日请求/Token 限额与滥用限速，禁止持久化敏感业务文件或高成本 Tier B 无上限执行。 |
| `invite_code` | 内测、科研合作方、门诊随访受控投放 | 仅接受 `/_owner_admin` 签发且未撤销/未过期/未超次数的邀请码兑换为局部 `usr_<ulid>` 会话；支持一键吊销。 |
| `email_password` | 独立小型对外服务、无自有 SSO 的团队 | 邮箱规范化存储，密码采用 `Argon2id`（或标准 `scrypt`）加随机盐哈希写入 `auth.db`；登录失败限速，会话 Cookie 设 `HttpOnly` + `SameSite=Lax` + `Secure`。 |
| `external_oidc` | 医院/高校/企业已有 IdP（OIDC） | 强制 Authorization Code + PKCE `S256`；`client_secret` 经 `Fabric.BindSecret` 引用注入（`client_secret_ref`），严禁写入 `stack-profile.json` 或镜像；按 `(issuer, sub)` 映射局部 `usr_<ulid>`。 |

### 7.3 按 C 端用户配额与限流

在每次模型调用或上传前，由 `serve-auth-kit` 基于 `auth.db` 原子校验并扣减配额，超限直接返回 HTTP `429` 或 `413`（不得穿透到开发者 `Sub2API` 钱包产生失控消耗）：
- `max_requests_per_day`（UTC 日窗口请求上限）
- `max_tokens_per_day`（输入+输出 Token 累计上限，按模型回读精确记账，预占超额拒绝）
- `max_storage_mb_per_user`（`tenants/<uid>/` 目录磁盘硬配额）
- `max_concurrent_sessions_per_user`（防并发刷量）
- `max_upload_mb` 与 `retention_days`（单文件上限与自动清理周期）

### 7.4 `/_owner_admin` 服务主理人管理面

- 挂载路径固定为 `/_owner_admin`（由 `auth.owner_admin_path` 声明），**与 C 端 `serve-auth-kit` Cookie 完全隔离**；仅接受由 `Serve` / `Fabric` Secret 绑定注入的短期管理票据或主理人专属会话（Phase C.2 支持从 `OPL Console` 一键 SSO 签发一次性票据）。
- 核心能力：
  1. 邀请码创建、配额绑定与撤销；
  2. C 端用户列表、状态启停、配额覆写与合规删除/导出；
  3. 每日请求/Token/存储消耗汇总与异常告警；
  4. 当 `medical_review_gate.enabled == true` 时，承载授权复核员的 `draft -> needs_review -> accepted / rejected / unsafe / superseded` 复核队列操作与审计导出；
  5. 运行中只读 `stack-profile.json` 摘要、当前 OCI digest 与 `/var/lib/opl-serve/` 存储水位查看。

---

## 8. `/var/lib/opl-serve/` 无损升级持久化契约

单服务容器必须将 `/var/lib/opl-serve/` 整体挂载到所属 Workspace 的唯一持久卷（`tencent-tke-serverless` 为按需 `CLOUD_BSSD` PVC，`local-docker` 为 Linux project-quota 目录），禁止将用户状态写入容器可写层或按镜像 tag / digest / attempt ID 命名挂载子目录。

```text
/var/lib/opl-serve/
├── service.db            # SQLite WAL: 会话、调用记录、消息、MAP 复核队列、业务状态
├── auth.db               # SQLite WAL: serve-auth-kit 用户、邀请码、配额账本、OIDC 绑定
├── tenants/
│   └── <uid>/            # mode 0700，服务端生成 <uid>，严格拒绝 .. 与符号链接
│       ├── uploads/      # C 端原始上传文件（带配额校验）
│       ├── artifacts/    # 生成报告/图表/导出制品
│       └── tmp/          # 会话级临时文件，定期清扫
├── migrations/           # 仅前进（forward-only）SQLite 迁移台账与升级前原子快照
│   ├── service.db.bak-<prev-digest-short>
│   └── auth.db.bak-<prev-digest-short>
├── audit/                # 只追加、经 PHI 脱敏的操作与复核审计日志（按体积/天数轮转）
└── cache/                # 可重建临时缓存（冷归档打包时可选排除）
```

### 升级、模板切换与冷热流转规则

1. **SQLite 并发与持久化基线**：`service.db` 与 `auth.db` 均启用 `journal_mode=WAL`、`synchronous=NORMAL`、`busy_timeout>=5000`、`foreign_keys=ON`；慢 I/O 与模型网络请求严禁在写事务锁内执行。
2. **代码与状态物理分离**：升级 Agent Package（`PackageVersionId` 变更）或切换 WebUI 模板（`WebuiVersionId` / `webui_template` 变更）仅替换只读镜像层（`/app`、`/opt/opl-runtime`、`/opt/opl-webui`、`/etc/opl-serve/stack-profile.json`），绝不格式化、清空或重建 `/var/lib/opl-serve/`。
3. **升级前自动快照与回滚**：新容器启动迁移前，以 SQLite online backup API（或一致性检查点后原子 `fsync` 替换）生成 `migrations/*.db.bak-<prev-digest-short>`；仅执行**仅前进且向后兼容**的 schema 变更（新增可空列/新表，不删旧列）；若新版本在 `Serve` 路由切流前就绪检查失败，旧版本可无损恢复运行。
4. **模板切换零丢数**：例如将同一 Agent 的 `chat-copilot` 切换为 `task-report` 或 `research-studio` 时，`auth.db`（C 端用户与配额）、`tenants/<uid>/`（上传与产物）与 `service.db`（历史会话/调用记录）全部保留，新模板按通用消息/制品字段宽容读取并忽略未知模板私有字段。
5. **跨生命周期无损**：完美衔接既有 `Running -> Stopped (24h Hot Retention) -> Archived (90d COS tar.zst SHA-256 Verified Cold Retention) -> Restored` 状态机（见 [decisions.md](../decisions.md#serverless-pure-container-workspace-model-and-zero-loss-settlement)）；归档前对 SQLite 执行 `PASSIVE`/`TRUNCATE` checkpoint，防止未落盘 WAL 丢失。

---

## 9. 分期实施计划、改造文件清单与验收标准

### Phase C.1 已落地（`PR #1493` `9d3858a8`、`PR #1494` `43da1345` 及本轮收尾）

- **Schema 与 BuildKit 3+1 解析/构建基础**：[service-stack-profile.v1.schema.json](../spec/service-stack-profile.v1.schema.json)、[stack_profile.go](../../services/build/internal/build/stack_profile.go)（`ParseServiceStackProfile`、`ValidateServiceStackProfile`、`ServiceStackProfileDigest`、`BuildInputDigestWithProfile`、`FixedDockerfileWithProfile`）与 [stack_profile_test.go](../../services/build/internal/build/stack_profile_test.go)（保持既有三输入字节级向后兼容）。
- **Python 3.12 零外部依赖运行时构建块（`runtime/serve-stack/`）**：[README.md](../../runtime/serve-stack/README.md) 涵盖 `auth_kit.py`（SQLite WAL `/var/lib/opl-serve/auth.db`、4 种鉴权模式、并发日配额/存储/并发会话限流、`tenants/<uid>/` 防穿越、升级前在线备份快照、`/_owner_admin` 处理器）、`code_exec.py`（`none` / `constrained_local` / `OpenSandboxHTTPAdapter`）、`medical_review.py`（7 态 `MedicalReviewQueue` + `PHIRedactor`）、`templates.py` 与全部 5 份 `4+1` `template.json`（`medical-consult`、`research-studio`、`chat-copilot`、`task-report`、`headless-api`）及单元测试。
- **上游 OMA 导出基线（`opl-meta-agent` `PR #31` / `PR #32`）**：`contracts/serve-manifest.v1.schema.json`、`scripts/oma_toolkit.py export-serve-manifest` 与 `tests/serve-manifest.test.mjs`。

### Phase C.1 剩余接线（`one-person-lab-cloud`）

**目标**：将已合入的 `stack_profile.go` 与 `runtime/serve-stack/` 接入在线 `Capability` / `Build` / `Serve` 主链路与完整前端页面。

| 仓库 | 改造/新增文件清单 | 职责 |
| --- | --- | --- |
| `one-person-lab-cloud` | `packages/contracts/proto/internal.proto` + `packages/contracts/go/api/*`（修改/生成） | 为 `BuildInputSnapshot` 与 `DeploymentDescriptor` 追加可选 `service_stack_profile` 及 digest 字段（不改变既有 `1..15` 编号）。 |
| `one-person-lab-cloud` | `services/capability/catalog/build_input.go`（修改） | 校验 `ServiceStackProfile` 约束与兼容组合，存在时经 `BuildInputDigestWithProfile` 纳入 `buildInputDigest` 重算。 |
| `one-person-lab-cloud` | `services/build/internal/build/runner.go`、`services/build/internal/build/worker.go`（修改） | 主链路接入 `FixedDockerfileWithProfile`，写入只读 `/etc/opl-serve/stack-profile.json`（保持三输入旧快照字节级不变）；补全 BuildKit `--network=none` 接线单测。 |
| `one-person-lab-cloud` | `services/serve/internal/delivery/tke_adapter.go`、`services/serve/internal/delivery/access.go`（修改） | 挂载 `/var/lib/opl-serve/` 持久卷契约、保护 `/_owner_admin` 票据边界，保留 Entitlement Gate 与 `X-Opl-Console-*` 注入。 |
| `one-person-lab-cloud` | `webui/cloud-agent/`（修改/打包） | 基于已冻结的 4+1 模板清单完成 `medical-consult`、`research-studio`、`chat-copilot`、`task-report`、`headless-api` 完整前端页面打包与联调。 |

**Phase C.1 接线验收标准**：
1. `docs/spec/service-stack-profile.v1.schema.json` 与 `opl-meta-agent` `contracts/serve-manifest.v1.schema.json` 持续通过双向样例映射校验（覆盖全部 5 个模板、4 种鉴权模式、Tier A / Tier B 组合，并拒绝非法组合）。
2. `npm run verify:generated-contracts` 与 `services/build`、`services/capability`、`services/serve` 单元/回归测试全绿；既有三输入 `SnapshotDigest` 与 `FixedDockerfile` 行为零回归。
3. 模拟单容器升级（替换镜像/Package 版本）与模板切换（`chat-copilot` → `task-report`）实测：`/var/lib/opl-serve/auth.db` 用户、`service.db` 历史与 `tenants/<uid>/` 文件 **100% 保留零丢失**，且迁移前生成 `.bak-<prev-digest-short>` 快照。
4. `constrained_local` 负向安全测试证明：子进程无外网连通性、无法读写其他 `<uid>` 目录、无法逃逸出 scratch、超时/超内存强制终止回收。
5. `serve-auth-kit` 测试证明：4 种模式与日限次/限 Token/限存储配额正确触发 `429`/`413`，全链路零访问平台 `opl_tenant` 数据库。

### Phase C.2：下一阶段方案（TKE 旁挂 OpenSandbox 与 Console 发布向导）

**目标**：打通生产级 Tier B 弹性隔离（同 Namespace 旁挂 `eklet` Super Node OpenSandbox Pod + 执行秒数计量归口账单）与零门槛 `OPL Console` 积木式发布向导。

| 仓库 | 改造/新增文件清单 | 职责 |
| --- | --- | --- |
| `one-person-lab-cloud` | `services/fabric/internal/fabric/`（新增 `opensandbox_fabric` 适配器） | 在 Workspace 同一 Kubernetes Namespace 内按需创建/销毁 `eklet` Super Node OpenSandbox Pod，复用 `PodSecurityGroup` 与 `eNP` 隔离，内置 idle TTL 自动回收与孤儿 Pod 清扫。 |
| `one-person-lab-cloud` | `services/serve/internal/delivery/`（扩展） | 注入 `opensandbox_fabric` 内部连接凭证（经 Secret 引用），向 `Workspace` 汇总执行秒数。 |
| `one-person-lab-cloud` | `services/workspace/`、`services/ledger/`（扩展） | 将 OpenSandbox 执行秒数归口到同一开发者 `Workspace` 账单并写入不可变 `Ledger` 回执类型。 |
| `one-person-lab-cloud` | `apps/console-ui/src/components/workspaces/`、`apps/console-bff/`（扩展） | 积木式发布向导（导入 OMA `serve_manifest.json` 的 `stack_profile_projection` 预填表单 → 选 4+1 模板 / 鉴权与配额 / Tier A 或 B → 部署至单槽 Workspace）；签发 `/_owner_admin` 一次性 SSO 票据；补齐 `research-studio` 完整交互 UI。 |

**Phase C.2 验收标准**：
1. 在受保护 `tencent-tke-serverless` 集群完成端到端实测：同 Namespace 旁挂 OpenSandbox Pod 拉起、无 DinD、跨 Workspace 网络隔离（`eNP`/安全组）、idle TTL 自动回收且零孤儿 Pod 残留。
2. Tier B 代码执行秒数准确记入所属开发者 `Workspace` 账单与 `Ledger` 回执；`StopWorkspace` 后热保留与 COS 冷归档打包前完成 SQLite checkpoint，恢复后 C 端用户与数据完整可读。
3. Playwright 浏览器测试验证 Console 发布向导与 `/_owner_admin` SSO 跳转链路，全流程保持平台 `CloudIdentity` 与 C 端 `auth.db` 严格隔离。
4. 医学样例（`medical-consult`）完整演示 `draft -> needs_review -> accepted / rejected / unsafe` 复核闭环、免责声明展示与 PHI 脱敏日志核查。
