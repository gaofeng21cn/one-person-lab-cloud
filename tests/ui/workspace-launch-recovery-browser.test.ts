import assert from "node:assert/strict";
import test from "node:test";

import { CONSOLE_DEMO_CREDENTIALS, startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { launchBrowser } from "../../tools/launch-browser.ts";

// The launch recovery queue and its recovery command belonged to the retired
// Control Plane product. Neither has an owner in the cloud, so the Console
// refuses the read by name instead of asking a route that no longer exists,
// and it never offers the recovery controls.
test("the billing review surface refuses the retired launch recovery and sends no command", { timeout: 60_000 }, async () => {
  const demo = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    for (const viewport of [{ width: 1280, height: 900 }, { width: 390, height: 844 }]) {
      const context = await browser.newContext({ viewport });
      const page = await context.newPage();
      const requests: string[] = [];
      page.on("request", (request) => { requests.push(`${request.method()} ${new URL(request.url()).pathname}`); });

      await page.goto(`${demo.origin}/login`, { waitUntil: "domcontentloaded" });
      await page.getByLabel("邮箱").fill(CONSOLE_DEMO_CREDENTIALS.admin.email);
      await page.getByLabel("密码").fill(CONSOLE_DEMO_CREDENTIALS.admin.password);
      await page.getByRole("button", { name: "登录", exact: true }).click();
      await page.waitForURL(/\/console\/overview$/);
      await page.goto(`${demo.origin}/admin/billing`, { waitUntil: "networkidle" });

      await page.getByText("复核数据暂不可用", { exact: true }).waitFor({ state: "visible" });
      await page.getByText("原因代码：control_plane_unavailable", { exact: true }).waitFor({ state: "visible" });
      // The retired queue and its recovery command have no owner: the Console
      // never asks for them and never offers their controls.
      assert.deepEqual(requests.filter((entry) => entry.includes("/api/operator/reconciliation") || entry.includes("/api/operator/workspace-launches")), []);
      assert.equal(await page.getByRole("button", { name: "查看证据", exact: true }).count(), 0);
      assert.equal(await page.getByRole("button", { name: "重新核对原开通结果", exact: true }).count(), 0);
      assert.equal(await page.getByRole("button", { name: "结束未完成开通并退款", exact: true }).count(), 0);
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
      await context.close();
    }
  } finally {
    await browser.close();
    await demo.close();
  }
});
