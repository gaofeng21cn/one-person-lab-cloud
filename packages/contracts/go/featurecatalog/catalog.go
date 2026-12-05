// Package featurecatalog is the single source of truth for optional modular
// product capabilities across Cloud owners, BFF and Console.
package featurecatalog

import "strings"

const (
	CategoryBilling   = "billing"
	CategoryWorkspace = "workspace"
	CategoryAuth      = "auth"
	CategoryDesktop   = "desktop"
	CategoryPlatform  = "platform"
)

const (
	GatewayAPIKeys             = "gateway_api_keys"
	UsageArchiveExport         = "usage_archive_export"
	BillingAndReceipts         = "billing_and_receipts"
	WorkspacesAndAgents        = "workspaces_and_agents"
	AgentPublishing            = "agent_publishing"
	RuntimeCatalogManagement   = "runtime_catalog_management"
	OIDCProvider               = "oidc_provider"
	OIDCDynamicRegistration    = "oidc_dynamic_registration"
	CompanionServiceGrants     = "companion_service_grants"
	AgentLocalCredentials      = "agent_local_credentials"
	RestrictedSoftwareDelivery = "restricted_software_delivery"
	LinkRelayEntitlements      = "link_relay_entitlements"
	Announcements              = "announcements"
	TenantGovernance           = "tenant_governance"
	SystemSelfUpdate           = "system_self_update"
)

// Spec describes one modular optional capability exposed by Cloud.
type Spec struct {
	Key            string
	DisplayName    string
	Description    string
	Category       string
	DefaultEnabled bool
	EnvVar         string
	ParentKey      string
}

// EnvVar returns the canonical process environment variable name for a feature key.
func EnvVar(key string) string {
	return "OPL_FEATURE_" + strings.ToUpper(strings.TrimSpace(key))
}

var canonicalSpecs = []Spec{
	{
		Key:            GatewayAPIKeys,
		DisplayName:    "Gateway 密钥与用量",
		Description:    "管理个人 API 密钥、模型分组、实时用量汇总与调用明细。",
		Category:       CategoryBilling,
		DefaultEnabled: true,
		EnvVar:         EnvVar(GatewayAPIKeys),
	},
	{
		Key:            UsageArchiveExport,
		DisplayName:    "用量归档导出",
		Description:    "读取历史用量归档并导出脱敏 CSV。",
		Category:       CategoryBilling,
		DefaultEnabled: true,
		EnvVar:         EnvVar(UsageArchiveExport),
	},
	{
		Key:            BillingAndReceipts,
		DisplayName:    "费用账单与回执",
		Description:    "查看工作空间/租户消费流水、趋势图与审计回执记录。",
		Category:       CategoryBilling,
		DefaultEnabled: true,
		EnvVar:         EnvVar(BillingAndReceipts),
	},
	{
		Key:            WorkspacesAndAgents,
		DisplayName:    "工作空间与托管运行",
		Description:    "启用工作空间生命周期、运行实例观测、配额报价与云端访问入口。",
		Category:       CategoryWorkspace,
		DefaultEnabled: true,
		EnvVar:         EnvVar(WorkspacesAndAgents),
	},
	{
		Key:            AgentPublishing,
		DisplayName:    "智能体发布与构建",
		Description:    "启用智能体命名空间管理、版本上传与云端容器构建发布链路。",
		Category:       CategoryWorkspace,
		DefaultEnabled: true,
		EnvVar:         EnvVar(AgentPublishing),
		ParentKey:      WorkspacesAndAgents,
	},
	{
		Key:            RuntimeCatalogManagement,
		DisplayName:    "运行基座与资源目录",
		Description:    "管理工作空间基础镜像策略、计算/存储规格及价格退款策略目录。",
		Category:       CategoryWorkspace,
		DefaultEnabled: true,
		EnvVar:         EnvVar(RuntimeCatalogManagement),
		ParentKey:      WorkspacesAndAgents,
	},
	{
		Key:            OIDCProvider,
		DisplayName:    "OIDC 身份提供方",
		Description:    "启用 OAuth 2.1 / OIDC 授权、令牌与用户信息端点。",
		Category:       CategoryAuth,
		DefaultEnabled: true,
		EnvVar:         EnvVar(OIDCProvider),
	},
	{
		Key:            OIDCDynamicRegistration,
		DisplayName:    "OIDC 动态客户端注册",
		Description:    "允许受控 RFC 7591 公共客户端动态注册。",
		Category:       CategoryAuth,
		DefaultEnabled: true,
		EnvVar:         EnvVar(OIDCDynamicRegistration),
		ParentKey:      OIDCProvider,
	},
	{
		Key:            CompanionServiceGrants,
		DisplayName:    "配套服务授权",
		Description:    "为已批准的配套服务签发短期访问授权。",
		Category:       CategoryAuth,
		DefaultEnabled: true,
		EnvVar:         EnvVar(CompanionServiceGrants),
	},
	{
		Key:            AgentLocalCredentials,
		DisplayName:    "Agent 本机连接凭证",
		Description:    "允许用户签发、查看和撤销 Agent 连接凭证。",
		Category:       CategoryDesktop,
		DefaultEnabled: true,
		EnvVar:         EnvVar(AgentLocalCredentials),
	},
	{
		Key:            RestrictedSoftwareDelivery,
		DisplayName:    "受限软件交付",
		Description:    "向已授权用户交付受限软件包。",
		Category:       CategoryDesktop,
		DefaultEnabled: true,
		EnvVar:         EnvVar(RestrictedSoftwareDelivery),
	},
	{
		Key:            LinkRelayEntitlements,
		DisplayName:    "Link Relay 权益",
		Description:    "读取用户可用的 Link Relay 加速权益。",
		Category:       CategoryDesktop,
		DefaultEnabled: true,
		EnvVar:         EnvVar(LinkRelayEntitlements),
	},
	{
		Key:            Announcements,
		DisplayName:    "平台公告",
		Description:    "向已登录用户展示平台公告和已读状态。",
		Category:       CategoryPlatform,
		DefaultEnabled: true,
		EnvVar:         EnvVar(Announcements),
	},
	{
		Key:            TenantGovernance,
		DisplayName:    "租户与成员治理",
		Description:    "管理租户生命周期（启停/恢复）、成员邀请与后台钱包调账。",
		Category:       CategoryPlatform,
		DefaultEnabled: true,
		EnvVar:         EnvVar(TenantGovernance),
	},
	{
		Key:            SystemSelfUpdate,
		DisplayName:    "系统在线更新",
		Description:    "通过管理控制台检查实例版本并触发安全升级、回滚或重启。",
		Category:       CategoryPlatform,
		DefaultEnabled: true,
		EnvVar:         EnvVar(SystemSelfUpdate),
	},
}

var specIndex = func() map[string]Spec {
	m := make(map[string]Spec, len(canonicalSpecs))
	for _, spec := range canonicalSpecs {
		m[spec.Key] = spec
	}
	return m
}()

// Specs returns a fresh copy of all modular capabilities in canonical order.
func Specs() []Spec {
	out := make([]Spec, len(canonicalSpecs))
	copy(out, canonicalSpecs)
	return out
}

// ByKey resolves a canonical capability definition by key.
func ByKey(key string) (Spec, bool) {
	spec, ok := specIndex[key]
	return spec, ok
}
