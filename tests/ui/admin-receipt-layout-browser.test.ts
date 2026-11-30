import assert from "node:assert/strict";
import test from "node:test";
import { launchBrowser } from "../../tools/launch-browser.ts";
import { startConsoleDemoServer } from "../../tools/start-console-demo.ts";
import { cloudOperatorSession, fulfillJson, routeCloudConsole } from "./cloud-browser-session.ts";

test("Long receipt IDs and evidence keep their full details in both operator layouts", async (t) => {
  const server = await startConsoleDemoServer({ port: 0, log: false });
  const browser = await launchBrowser({ headless: true });
  try {
    const digest = "sha256:" + "bc".repeat(32);
    const receipt = {
      id: "deployment-receipt-" + "b".repeat(64), kind: "deployment", owner: "instance",
      outcome: "confirmed", artifactDigest: digest, createdAt: "2026-11-29T04:32:33Z",
      evidenceSummary: `Verified the installation and the source build with candidate image ${digest}. All services reported their expected versions and responded to the installation verifier.`
    };
    const adjustment = {
      id: "adjustment-" + "e".repeat(64), kind: "recharge", status: "confirmed",
      amountUSDMicros: "5000000", reason: "已按回执核实", receiptId: receipt.id,
      actorId: "operator-" + "d".repeat(32), createdAt: receipt.createdAt, updatedAt: receipt.createdAt
    };
    const page = await browser.newPage();
    await routeCloudConsole(page, {
      session: cloudOperatorSession,
      overrides: [async (route, path, method) => {
        if (method !== "GET") return false;
        if (path === "/api/v2/admin/receipts") await fulfillJson(route, { items: [receipt] });
        else if (path === "/api/v2/admin/receipts/" + receipt.id) await fulfillJson(route, receipt);
        else if (path === "/api/v2/admin/recharge-records") await fulfillJson(route, { items: [adjustment] });
        else return false;
        return true;
      }]
    });
    for (const width of [1440, 1024, 821, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(server.origin + "/admin/receipts");
      const detailButton = page.getByRole("button", { name: "查看详情", exact: true, includeHidden: true });
      await detailButton.waitFor();
      assert.equal(await detailButton.count(), 1);
      const list = page.locator(width === 390 ? ".operator-receipt-mobile-list" : ".operator-receipt-table");
      assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
      if (width === 1440) {
        const row = list.locator("tbody tr");
        const summary = await row.locator(".receipt-summary-cell").boundingBox();
        const action = await row.locator("td").last().boundingBox();
        const box = await row.boundingBox();
        assert.ok(summary && action && box);
        assert.ok(summary.width > 2 * action.width && box.height < 100);
        t.diagnostic(`Desktop receipt row ${Math.round(box.height)}px, evidence column ${Math.round(summary.width)}px, actions ${Math.round(action.width)}px.`);
      }
      await detailButton.click();
      const drawer = page.getByRole("dialog", { name: "回执详情" });
      await drawer.getByText(receipt.id, { exact: true }).waitFor();
      await drawer.getByText(receipt.evidenceSummary, { exact: true }).waitFor();
      assert.ok(await drawer.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
      assert.ok(await drawer.locator(".unifi-drawer__body").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
      await drawer.getByRole("button", { name: "关闭回执详情" }).click();
      await page.getByRole("tab", { name: "余额调账流水" }).click();
      const operation = page.getByText(adjustment.id, { exact: true });
      await operation.waitFor();
      assert.equal(await operation.count(), 1);
      assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    }
  } finally {
    await browser.close();
    await server.close();
  }
});
