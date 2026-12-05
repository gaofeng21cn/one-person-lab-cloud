import assert from "node:assert/strict";
import test from "node:test";

import {
  buildUsageExportQuery,
  DEFAULT_RUNTIME_FEATURES,
  deleteOperatorFeatureOverride,
  exportOperatorAccountUsageCsv,
  exportPersonalGatewayUsageCsv,
  FEATURE_KEYS,
  getOperatorAccountUsageMonths,
  getPersonalGatewayUsageMonths,
  getRuntimeFeatures,
  listOperatorFeatures,
  loadRuntimeFeaturesOrDefault,
  normalizeFeatureStats,
  normalizeRuntimeFeatureMap,
  parseCsvDownloadFilename,
  upsertOperatorFeature
} from "../../apps/console-ui/src/api/features-api.ts";

const jsonResponse = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" }
  });

test("DEFAULT_RUNTIME_FEATURES enables 14 default capabilities and defaults usage_archive_export off until confirmed", () => {
  assert.equal(FEATURE_KEYS.length, 15);
  assert.equal(DEFAULT_RUNTIME_FEATURES.usage_archive_export, false);
  for (const key of FEATURE_KEYS) {
    if (key !== "usage_archive_export") {
      assert.equal(DEFAULT_RUNTIME_FEATURES[key], true, `${key} should default to true`);
    }
  }

  const normalized = normalizeRuntimeFeatureMap({
    usage_archive_export: true,
    announcements: false,
    agent_publishing: false
  });
  assert.equal(normalized.usage_archive_export, true);
  assert.equal(normalized.announcements, false);
  assert.equal(normalized.agent_publishing, false);
  assert.equal(normalized.gateway_api_keys, true);
  assert.equal(normalized.oidc_provider, true);
});

test("normalizeFeatureStats selects 30d/90d/180d call and unique actor metrics", () => {
  const sample = {
    calls30d: 12,
    uniqueActors30d: 3,
    calls90d: 45,
    uniqueActors90d: 8,
    calls180d: 99,
    uniqueActors180d: 14
  };
  assert.deepEqual(normalizeFeatureStats(sample, 30), { calls: 12, uniqueActors: 3 });
  assert.deepEqual(normalizeFeatureStats(sample, 90), { calls: 45, uniqueActors: 8 });
  assert.deepEqual(normalizeFeatureStats(sample, 180), { calls: 99, uniqueActors: 14 });
});

test("parseCsvDownloadFilename and buildUsageExportQuery sanitize filenames and query strings", () => {
  assert.equal(buildUsageExportQuery("2026-10"), "period=2026-10");
  assert.equal(buildUsageExportQuery("all", "71"), "period=all&keyId=71");
  assert.equal(parseCsvDownloadFilename('attachment; filename="gateway-usage-all.csv"', "fallback.csv"), "gateway-usage-all.csv");
  assert.equal(parseCsvDownloadFilename('attachment; filename="../etc/passwd.csv"', "fallback.csv"), "passwd.csv");
  assert.equal(parseCsvDownloadFilename('attachment; filename="invalid name?.exe"', "fallback.csv"), "fallback.csv");
  assert.equal(parseCsvDownloadFilename(null, "fallback.csv"), "fallback.csv");
});

test("Feature flag and usage archive API clients call canonical BFF endpoints with CSRF and Idempotency-Key", async (t) => {
  const calls: Array<{ url: string; method: string; csrf?: string; idem?: string; body?: unknown }> = [];
  t.mock.method(globalThis, "fetch", async (input: string, options?: RequestInit) => {
    const headers = (options?.headers || {}) as Record<string, string>;
    calls.push({
      url: String(input),
      method: options?.method || "GET",
      csrf: headers["X-CSRF-Token"],
      idem: headers["Idempotency-Key"],
      body: typeof options?.body === "string" ? JSON.parse(options.body) : undefined
    });
    const url = String(input);
    if (url === "/api/v2/runtime/features") {
      return jsonResponse({
        features: { usage_archive_export: true, announcements: false },
        entries: []
      });
    }
    if (url.startsWith("/api/v2/operator/features?")) {
      return jsonResponse({
        items: [{
          featureKey: "usage_archive_export",
          displayName: "历史用量归档与账单导出",
          description: "支持客户与管理员按月查看及导出 12 列脱敏 CSV。",
          category: "billing",
          enabled: true,
          configSource: "default",
          prerequisiteMet: true,
          defaultEnabled: true,
          envVar: "OPL_FEATURE_USAGE_ARCHIVE_EXPORT",
          calls30d: 10,
          uniqueActors30d: 2,
          calls90d: 20,
          uniqueActors90d: 4,
          calls180d: 30,
          uniqueActors180d: 5
        }]
      });
    }
    if (url.startsWith("/api/v2/operator/features/")) {
      return jsonResponse({
        featureKey: "announcements",
        displayName: "平台公告",
        description: "公告中心",
        category: "platform",
        enabled: options?.method === "DELETE",
        configSource: options?.method === "DELETE" ? "default" : "database",
        prerequisiteMet: true,
        defaultEnabled: true,
        envVar: "OPL_FEATURE_ANNOUNCEMENTS",
        calls30d: 0,
        uniqueActors30d: 0,
        calls90d: 0,
        uniqueActors90d: 0,
        calls180d: 0,
        uniqueActors180d: 0
      });
    }
    if (url === "/api/v2/gateway/usage/months" || url === "/api/v2/operator/accounts/101/usage/months") {
      return jsonResponse({ currentMonth: "2026-12", archivedMonths: ["2026-11", "2026-10"] });
    }
    if (url.startsWith("/api/v2/gateway/usage/export?") || url.startsWith("/api/v2/operator/accounts/101/usage/export?")) {
      return new Response("\ufeff时间,API 密钥\n", {
        status: 200,
        headers: {
          "Content-Type": "text/csv; charset=utf-8",
          "Content-Disposition": 'attachment; filename="usage-export.csv"'
        }
      });
    }
    return jsonResponse({ code: "NOT_FOUND" }, 404);
  });

  const runtime = await getRuntimeFeatures();
  assert.equal(runtime.features.usage_archive_export, true);

  const loaded = await loadRuntimeFeaturesOrDefault();
  assert.equal(loaded.usage_archive_export, true);
  assert.equal(loaded.announcements, false);

  const opList = await listOperatorFeatures(90);
  assert.equal(opList.items.length, 1);

  const toggled = await upsertOperatorFeature("announcements", { enabled: false, reason: "停用公告" }, "csrf-f1", "idem-put-1");
  assert.equal(toggled.enabled, false);
  assert.equal(toggled.configSource, "database");

  const reset = await deleteOperatorFeatureOverride("announcements", "恢复默认", "csrf-f1", "idem-del-1");
  assert.equal(reset.enabled, true);
  assert.equal(reset.configSource, "default");

  const personalMonths = await getPersonalGatewayUsageMonths();
  assert.deepEqual(personalMonths.archivedMonths, ["2026-11", "2026-10"]);

  const opMonths = await getOperatorAccountUsageMonths("101");
  assert.deepEqual(opMonths.archivedMonths, ["2026-11", "2026-10"]);

  const personalCsv = await exportPersonalGatewayUsageCsv("all", "71");
  assert.equal(personalCsv, "usage-export.csv");

  const opCsv = await exportOperatorAccountUsageCsv("101", "2026-10");
  assert.equal(opCsv, "usage-export.csv");

  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.url}`),
    [
      "GET /api/v2/runtime/features",
      "GET /api/v2/runtime/features",
      "GET /api/v2/operator/features?windowDays=90",
      "PUT /api/v2/operator/features/announcements",
      "DELETE /api/v2/operator/features/announcements",
      "GET /api/v2/gateway/usage/months",
      "GET /api/v2/operator/accounts/101/usage/months",
      "GET /api/v2/gateway/usage/export?period=all&keyId=71",
      "GET /api/v2/operator/accounts/101/usage/export?period=2026-10"
    ]
  );
  assert.equal(calls[3]?.csrf, "csrf-f1");
  assert.equal(calls[3]?.idem, "idem-put-1");
  assert.deepEqual(calls[3]?.body, { enabled: false, reason: "停用公告" });
  assert.equal(calls[4]?.csrf, "csrf-f1");
  assert.equal(calls[4]?.idem, "idem-del-1");
  assert.deepEqual(calls[4]?.body, { reason: "恢复默认" });
});

test("loadRuntimeFeaturesOrDefault falls back safely when /api/v2/runtime/features is unavailable", async (t) => {
  t.mock.method(globalThis, "fetch", async () => jsonResponse({ code: "NOT_FOUND" }, 404));
  const fallback = await loadRuntimeFeaturesOrDefault();
  assert.deepEqual(fallback, DEFAULT_RUNTIME_FEATURES);
});
