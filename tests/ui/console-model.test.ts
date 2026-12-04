import assert from "node:assert/strict";
import test from "node:test";

import { parseConsoleRoute } from "../../apps/console-ui/src/app/console-router.ts";
import {
  adminMenu,
  apiMenu,
  customerMenu,
  formatCount,
  formatUsdMicros,
  hasSufficientWorkspaceLaunchBalance,
  safeSameOriginReturnTo
} from "../../apps/console-ui/src/console-model.ts";
import {
  heuristicClassificationSuggestion,
  parseOperatorSegmentFilter,
  segmentLabel
} from "../../apps/console-ui/src/app/operator-account-controller-model.ts";

const staticConsoleRoutes = [
  ["/", "public.home", "public", "OPL Cloud", false, null],
  ["/login", "public.login", "public", "登录", false, null],
  ["/403", "public.forbidden", "public", "无权访问", false, null],
  ["/console", "customer.overview", "customer", "概览", true, "customer.overview"],
  ["/console/overview", "customer.overview", "customer", "概览", true, "customer.overview"],
  ["/console/workspaces", "customer.workspaces", "customer", "工作空间", true, "customer.workspaces"],
  ["/console/workspaces/new", "customer.workspace-new", "customer", "工作空间", true, "customer.workspaces"],
  ["/console/api", "customer.api.overview", "customer", "OPL Gateway", true, "customer.api"],
  ["/console/api/usage", "customer.api.usage", "customer", "OPL Gateway", true, "customer.api"],
  ["/console/api/keys", "customer.api.keys", "customer", "OPL Gateway", true, "customer.api"],
  ["/console/billing", "customer.billing", "customer", "费用", true, "customer.billing"],
  ["/console/announcements", "customer.announcements", "customer", "消息", true, "customer.announcements"],
  ["/admin", "admin.overview", "admin", "运维概览", true, "admin.overview"],
  ["/admin/overview", "admin.overview", "admin", "运维概览", true, "admin.overview"],
  ["/admin/accounts", "admin.accounts", "admin", "用户与权限", true, "admin.accounts"],
  ["/admin/billing", "admin.billing", "admin", "计费复核", true, null],
  ["/admin/resources", "admin.resources", "admin", "资源状态", true, "admin.resources"],
  ["/admin/receipts", "admin.receipts", "admin", "流水与回执", true, "admin.receipts"],
  ["/admin/system", "admin.system", "admin", "系统状态", true, "admin.system"],
  ["/admin/services", "admin.services", "admin", "服务与 OIDC 接入", true, "admin.system"],
  ["/admin/announcements", "admin.announcements", "admin", "公告管理", true, "admin.system"]
] as const;

test("Console route owner describes every static product route", () => {
  for (const [path, kind, surface, title, requiresSession, navigationId] of staticConsoleRoutes) {
    const route = parseConsoleRoute(path);
    assert.ok(route, `missing route: ${path}`);
    assert.deepEqual({
      kind: route.kind,
      path: route.path,
      surface: route.surface,
      title: route.title,
      requiresSession: route.requiresSession,
      navigationId: route.navigationId
    }, { kind, path, surface, title, requiresSession, navigationId });
  }
});

test("Console route owner parses one decoded Workspace detail segment", () => {
  assert.deepEqual(parseConsoleRoute("/console/workspaces/ws%20alpha"), {
    kind: "customer.workspace-detail",
    path: "/console/workspaces/ws%20alpha",
    surface: "customer",
    title: "工作空间",
    requiresSession: true,
    navigationId: "customer.workspaces",
    workspaceId: "ws alpha"
  });
});

test("Console route owner normalizes aliases and trailing slashes", () => {
  assert.equal(parseConsoleRoute("/console/")?.path, "/console");
  assert.equal(parseConsoleRoute("/admin/announcements///")?.path, "/admin/announcements");
  assert.deepEqual(parseConsoleRoute("/console/gateway"), parseConsoleRoute("/console/api"));
  assert.deepEqual(parseConsoleRoute("/console/gateway/keys/"), parseConsoleRoute("/console/api/keys"));
});

test("Console entry aliases share all metadata with their canonical overview routes", () => {
  for (const [aliasPath, canonicalPath] of [
    ["/console", "/console/overview"],
    ["/admin", "/admin/overview"]
  ] as const) {
    const aliasRoute = parseConsoleRoute(aliasPath);
    const canonicalRoute = parseConsoleRoute(canonicalPath);
    assert.ok(aliasRoute);
    assert.ok(canonicalRoute);
    const { path: normalizedAliasPath, ...aliasMetadata } = aliasRoute;
    const { path: normalizedCanonicalPath, ...canonicalMetadata } = canonicalRoute;
    assert.equal(normalizedAliasPath, aliasPath);
    assert.equal(normalizedCanonicalPath, canonicalPath);
    assert.deepEqual(aliasMetadata, canonicalMetadata);
  }
});

test("Console route owner rejects unknown or malformed paths without guessing", () => {
  for (const path of [
    "/console/unknown",
    "/console/api/unknown",
    "/console/workspaces/ws-alpha/extra",
    "/console/workspaces/%E0%A4%A",
    "/console/workspaces/ws%2Falpha",
    "/admin/unknown"
  ]) {
    assert.equal(parseConsoleRoute(path), null, path);
  }
  assert.equal(parseConsoleRoute("/console/workspaces/new")?.kind, "customer.workspace-new");
  assert.equal("workspaceId" in (parseConsoleRoute("/console/workspaces/new") ?? {}), false);
});

test("Console navigation targets carry route-owner identities", () => {
  for (const item of [...customerMenu, ...adminMenu]) {
    assert.equal(parseConsoleRoute(item.path)?.navigationId, item.id, item.path);
  }
  for (const item of apiMenu) {
    assert.equal(parseConsoleRoute(item.path)?.kind, item.kind, item.path);
  }
});

test("customer navigation has exactly five task destinations in order", () => {
  assert.deepEqual(customerMenu.map(({ id, label, path, icon }) => ({ id, label, path, icon })), [
    { id: "customer.overview", label: "概览", path: "/console/overview", icon: "LayoutDashboard" },
    { id: "customer.agents", label: "智能体", path: "/console/agents", icon: "Bot" },
    { id: "customer.workspaces", label: "工作空间", path: "/console/workspaces", icon: "Database" },
    { id: "customer.api", label: "OPL Gateway", path: "/console/api", icon: "Server" },
    { id: "customer.billing", label: "费用", path: "/console/billing", icon: "ReceiptText" }
  ]);
});

test("customer mobile navigation has the same five tasks with a compact Gateway label", () => {
  const mobileLabels = customerMenu.map((item) => {
    const presentation = item as typeof item & { mobileLabel?: string };
    return presentation.mobileLabel ?? presentation.label;
  });
  assert.deepEqual(mobileLabels, ["概览", "智能体", "工作空间", "Gateway", "费用"]);
});

test("API navigation has exactly three customer task pages in order", () => {
  assert.deepEqual(apiMenu, [
    { kind: "customer.api.overview", label: "概览与接入", path: "/console/api" },
    { kind: "customer.api.keys", label: "API 密钥", path: "/console/api/keys" },
    { kind: "customer.api.usage", label: "调用明细", path: "/console/api/usage" }
  ]);
});

test("Workspace launch accepts balance equal to or greater than the server quote", async () => {
  assert.equal(hasSufficientWorkspaceLaunchBalance("52579999", 52_580_000), false);
  assert.equal(hasSufficientWorkspaceLaunchBalance("52580000", 52_580_000), true);
  assert.equal(hasSufficientWorkspaceLaunchBalance("52580001", 52_580_000), true);
});

test("formatters preserve exact money and unavailable facts", () => {
  assert.equal(formatUsdMicros("9223372036854775807"), "$9,223,372,036,854.78");
  assert.equal(formatUsdMicros("-9223372036854775808"), "-$9,223,372,036,854.78");
  assert.equal(formatCount(undefined), "-");
  assert.equal(formatUsdMicros(undefined), "-");
});

test("Retired billing keeps a bookmarked route without a menu entry", () => {
  assert.equal(adminMenu.some(({ path }) => String(path) === "/admin/billing"), false);
  assert.equal(adminMenu.some(({ path }) => String(path) === "/admin/tenants"), false);
});

test("Operator segment filter parser and classification heuristics classify Gateway accounts accurately", () => {
  assert.equal(parseOperatorSegmentFilter(null), "external_commercial");
  assert.equal(parseOperatorSegmentFilter("other"), "other");
  assert.equal(parseOperatorSegmentFilter("internal_staff"), "internal_staff");
  assert.equal(parseOperatorSegmentFilter("unclassified"), "unclassified");
  assert.equal(parseOperatorSegmentFilter("internal_and_test"), "internal_and_test");
  assert.equal(parseOperatorSegmentFilter("invalid_segment"), "external_commercial");

  assert.equal(segmentLabel("external_commercial"), "OPL Cloud 客户");
  assert.equal(segmentLabel("internal_staff"), "内部用户");
  assert.equal(segmentLabel("other"), "其他");
  assert.equal(segmentLabel("sandbox_test"), "其他 · 测试");
  assert.equal(segmentLabel("unclassified"), "其他 · 未归类");

  const commercialIgnoredHint = heuristicClassificationSuggestion({
    email: "vip@vip.fenggaolab.org",
    segment: "unclassified",
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt: "2026-11-30T00:00:00Z", data: { userId: "0", currency: "USD", usdMicros: "0", status: "active" } }
  });
  assert.equal(commercialIgnoredHint, null);

  const staffDomainHint = heuristicClassificationSuggestion({
    email: "caidu@fenggaolab.org",
    segment: "unclassified",
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt: "2026-11-30T00:00:00Z", data: { userId: "3", currency: "USD", usdMicros: "0", status: "active" } }
  });
  assert.equal(staffDomainHint?.segment, "internal_staff");

  const internalHint = heuristicClassificationSuggestion({
    email: "ops@onepersonlab.com",
    segment: "unclassified",
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt: "2026-11-30T00:00:00Z", data: { userId: "1", currency: "USD", usdMicros: "0", status: "active" } }
  });
  assert.equal(internalHint?.segment, "internal_staff");

  const highBalanceHint = heuristicClassificationSuggestion({
    email: "someone@gmail.com",
    segment: "unclassified",
    wallet: { source: "sub2api", status: "available", available: true, fetchedAt: "2026-11-30T00:00:00Z", data: { userId: "2", currency: "USD", usdMicros: "5000000000", status: "active" } }
  });
  assert.equal(highBalanceHint?.segment, "other");
  assert.match(highBalanceHint?.badge ?? "", /高余额/);
});

test("safeSameOriginReturnTo permits relative OAuth2 authorize return paths and blocks open redirects", () => {
  const origin = "https://cloud.example.test";
  assert.equal(
    safeSameOriginReturnTo("/oauth2/authorize?client_id=mailx-web&response_type=code&state=abc", origin),
    "/oauth2/authorize?client_id=mailx-web&response_type=code&state=abc"
  );
  assert.equal(safeSameOriginReturnTo("//evil.example.test/oauth2/authorize", origin), "");
  assert.equal(safeSameOriginReturnTo("/\\evil.example.test/cb", origin), "");
  assert.equal(safeSameOriginReturnTo("https://evil.example.test/cb", origin), "");
  assert.equal(safeSameOriginReturnTo("javascript:alert(1)", origin), "");
  assert.equal(safeSameOriginReturnTo("/oauth2/authorize\r\nLocation: https://evil.test", origin), "");
});
