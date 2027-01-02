import assert from "node:assert/strict";
import { mkdirSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import type { Page } from "playwright";

import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { viteClientWithoutHmrTransport } from "../../tools/console-browser-qa.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

interface BrowserAudit {
  consoleErrors: string[];
  pageErrors: string[];
}

async function installBrowserAudit(page: Page, origin: string): Promise<BrowserAudit> {
  const audit: BrowserAudit = { consoleErrors: [], pageErrors: [] };
  page.on("pageerror", (error) => audit.pageErrors.push(error.stack || error.message));
  page.on("console", (message) => {
    if (message.type() === "error") audit.consoleErrors.push(message.text());
  });
  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin === origin && url.pathname === "/@vite/client") {
      await route.fulfill({
        status: 200,
        contentType: "application/javascript",
        body: viteClientWithoutHmrTransport
      });
      return;
    }
    if (url.origin === origin || url.protocol === "data:" || url.protocol === "blob:") {
      await route.continue();
      return;
    }
    await route.abort("blockedbyclient");
  });
  return audit;
}

const sampleOmaManifest = JSON.stringify({
  schema_version: "opl.serve_manifest.v1",
  stack_profile_projection: {
    schema_version: "opl.service_stack_profile.v1",
    webui_template: "medical-consult",
    isolation_tier: "tier_a_shared_process",
    code_exec: { adapter: "none", network_egress: "none", max_exec_seconds: 30, max_memory_mb: 512 },
    auth: {
      mode: "public_demo",
      owner_admin_path: "/_owner_admin",
      quotas: { max_requests_per_day: 30, max_tokens_per_day: 80000, max_storage_mb_per_user: 100, max_concurrent_sessions_per_user: 2, max_upload_mb: 20, retention_days: 90 },
      oidc: { issuer_url: null, client_id: null, client_secret_ref: null }
    },
    medical_review_gate: {
      enabled: false,
      disclaimer_required: false,
      phi_redaction_level: "none",
      review_states: ["draft"],
      require_human_signoff_before_release: false
    },
    persistence: {
      root_path: "/var/lib/opl-serve",
      tenant_isolation: "directory_and_sqlite_wal",
      required_subdirs: ["tenants", "migrations", "audit", "cache"],
      backup_before_upgrade: true
    },
    branding: {
      title_zh: "临床循证咨询服务",
      title_en: "Clinical Evidence Service",
      summary_zh: "面向受控协作的咨询与复核",
      summary_en: "Controlled clinical review service",
      disclaimer_text_zh: "",
      disclaimer_text_en: ""
    },
    source_manifest_ref: {
      schema_version: "opl.serve_manifest.v1",
      package_id: "clinical-qa",
      package_version: "1.2.0",
      package_digest: "sha256:" + "d".repeat(64),
      foundry_eval_passed: true
    }
  }
});

test("Serve Stack Wizard imports OMA manifest, enforces medical-consult lockouts, validates digest, and generates owner-admin SSO ticket", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  const screenshotDir = process.env.OPL_WIZARD_SCREENSHOT_DIR || "";
  if (screenshotDir) {
    mkdirSync(screenshotDir, { recursive: true });
  }
  try {
    const context = await browser.newContext({ viewport: { width: 1280, height: 960 } });
    const page = await context.newPage();
    const audit = await installBrowserAudit(page, demo.origin);
    let validatedPayload: Record<string, unknown> | null = null;
    let ssoRequested = false;

    await page.route("**/api/v2/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      const p = url.pathname;
      if (p === "/api/v2/auth/session") {
        return route.fulfill({ json: { actorId: "user-1", tenantId: "acct-1", role: "owner", displayName: "Owner", permissions: [], csrfToken: "csrf-wiz", expiresAt: "2099-01-01T00:00:00Z" } });
      }
      if (p === "/api/v2/runtime/features") {
        return route.fulfill({ json: { features: {}, entries: [] } });
      }
      if (p === "/api/v2/workspaces/ws-wiz-1") {
        return route.fulfill({
          json: {
            id: "ws-wiz-1",
            name: "临床问答工作空间",
            computePlanId: "comp-air",
            storagePlanId: "stor-30g",
            runtimeVersionId: "rt-1",
            deliveryModel: "agent_saas",
            status: "active",
            resourceReadiness: "ready",
            applicationAvailability: "available",
            billingMode: "serverless_ceiling",
            tierCode: "air-2c4g-30g",
            region: "na-siliconvalley",
            dailyUSDMicros: "2000000",
            currentPeriodDays: 30,
            currentPeriodEnd: "2027-02-01T00:00:00Z",
            accessUrl: "https://svc.example.test/",
            modelConfigurationVersion: "1",
            createdAt: "2027-01-01T00:00:00Z",
            updatedAt: "2027-01-01T00:00:00Z",
            version: "1"
          }
        });
      }
      if (p === "/api/v2/workspaces/ws-wiz-1/access") {
        return route.fulfill({ json: { workspaceId: "ws-wiz-1", deploymentId: "dep-1", url: "https://svc.example.test/", authenticationMode: "application_login" } });
      }
      if (p === "/api/v2/workspaces/ws-wiz-1/deletion") return route.fulfill({ json: null });
      if (p === "/api/v2/workspaces/ws-wiz-1/credentials") return route.fulfill({ json: null });
      if (p === "/api/v2/workspaces/ws-wiz-1/default-app") return route.fulfill({ json: null });
      if (p === "/api/v2/delivery/ws-wiz-1") {
        return route.fulfill({
          json: {
            workspaceId: "ws-wiz-1",
            workspace: { owner: "workspace", state: "active", details: {} },
            capabilityVersion: { owner: "capability", state: "ready", details: {} },
            build: { owner: "build", state: "succeeded", details: {} },
            serve: { owner: "serve", state: "ready", details: {} }
          }
        });
      }
      if (p === "/api/v2/workspaces/ws-wiz-1/serve-stack/validate" && request.method() === "POST") {
        validatedPayload = request.postDataJSON() as Record<string, unknown>;
        return route.fulfill({
          json: {
            ok: true,
            source: "raw_profile",
            profile: validatedPayload,
            serviceStackProfileDigest: "sha256:" + "e".repeat(64)
          }
        });
      }
      if (p === "/api/v2/workspaces/ws-wiz-1/serve-stack/owner-admin-sso" && request.method() === "POST") {
        ssoRequested = true;
        return route.fulfill({
          json: {
            ok: true,
            ticket: "mock_single_use_ticket",
            targetPath: "/_owner_admin",
            redirectUrl: "https://svc.example.test/_owner_admin?owner_admin_ticket=mock_single_use_ticket",
            expiresAt: "2027-01-02T12:01:00Z",
            ttlSeconds: 60,
            singleUse: true
          }
        });
      }
      if (p === "/api/v2/workspaces") {
        return route.fulfill({ json: { items: [] } });
      }
      return route.fulfill({ status: 200, json: { items: [] } });
    });

    const loginResp = await page.request.post(`${demo.origin}/api/v2/auth/login`, {
      data: { username: CONSOLE_DEMO_CREDENTIALS.customer.email, password: CONSOLE_DEMO_CREDENTIALS.customer.password }
    });
    assert.equal(loginResp.ok(), true);

    await page.goto(`${demo.origin}/console/workspaces/ws-wiz-1`, { waitUntil: "networkidle" });
    const expandButton = page.getByRole("button", { name: "展开装配向导" });
    try {
      await expandButton.waitFor({ timeout: 10_000 });
    } catch (err) {
      const bodyText = await page.locator("body").innerText().catch(() => "");
      throw new Error(`wizard button missing; pageText=${bodyText.slice(0, 600)} consoleErrors=${JSON.stringify(audit.consoleErrors)} pageErrors=${JSON.stringify(audit.pageErrors)}`, { cause: err });
    }
    await expandButton.click();

    // Step 1: Import OMA serve_manifest.json.
    await page.locator("textarea[name='manifest_json']").fill(sampleOmaManifest);
    await page.getByRole("button", { name: "解析并预填" }).click();
    await page.getByText("已提取 OMA 服务清单投影").waitFor();

    // Step 2: Confirm medical-consult lock banner.
    await page.getByRole("button", { name: "下一步" }).click();
    await page.locator("[data-medical-lock-banner]").waitFor();
    assert.equal(await page.locator("[data-medical-lock-banner]").isVisible(), true);
    if (screenshotDir) {
      await page.locator("[data-serve-stack-wizard]").scrollIntoViewIfNeeded();
      await page.screenshot({ path: path.join(screenshotDir, "serve-stack-wizard-step2-medical.png"), fullPage: false });
    }

    // Step 3: Verify public_demo is disabled under medical-consult.
    await page.getByRole("button", { name: "下一步" }).click();
    const publicDemoRadio = page.locator("input[type='radio'][value='public_demo']");
    assert.equal(await publicDemoRadio.isDisabled(), true);

    // Step 4: Switch to opensandbox_fabric, validate digest, issue owner-admin SSO ticket.
    await page.getByRole("button", { name: "下一步" }).click();
    await page.locator("input[type='radio'][value='tier_b_sandbox']").check();
    await page.getByRole("button", { name: "校验配置并生成权威摘要" }).click();
    await page.locator("[data-authoritative-digest]").waitFor();
    assert.ok(validatedPayload);
    assert.equal((validatedPayload.code_exec as Record<string, unknown>).adapter, "opensandbox_fabric");

    await page.getByRole("button", { name: /打开服务管理台/ }).click();
    await page.locator("[data-owner-admin-sso-result]").waitFor();
    assert.equal(ssoRequested, true);
    const ssoText = await page.locator("[data-owner-admin-sso-result]").textContent();
    assert.ok(ssoText?.includes("https://svc.example.test/_owner_admin?owner_admin_ticket=mock_single_use_ticket"));
    if (screenshotDir) {
      await page.locator("[data-serve-stack-wizard]").scrollIntoViewIfNeeded();
      await page.screenshot({ path: path.join(screenshotDir, "serve-stack-wizard-step4-sso.png"), fullPage: false });
    }

    assert.deepEqual(audit.pageErrors, []);
    assert.deepEqual(audit.consoleErrors, []);
  } finally {
    await browser.close();
    await demo.close();
  }
});
