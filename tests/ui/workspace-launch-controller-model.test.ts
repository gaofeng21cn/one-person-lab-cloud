import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import {
  canCreateAgentQuote,
  canCreateAgentWorkspace,
  operationPollDelayMs
} from "../../apps/console-ui/src/app/workspace-launch-controller-model.ts";

const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url)).replace(/\/$/, "");
const consoleUiRoot = join(repositoryRoot, "apps/console-ui/src");

function consoleUiSources(directory = consoleUiRoot): Array<{ path: string; text: string }> {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const full = join(directory, entry.name);
    if (entry.isDirectory()) return consoleUiSources(full);
    if (!/\.(ts|tsx)$/.test(entry.name)) return [];
    return [{ path: full.slice(repositoryRoot.length + 1), text: readFileSync(full, "utf8") }];
  });
}

test("Agent launch stays closed until every owner readback is available", () => {
  const base = {
    sourceReady: true,
    hasName: true,
    hasCapabilityVersion: true,
    hasComputePlan: true,
    hasStoragePlan: true,
    modelSelectionsReady: true,
    walletReadbackReady: true,
    walletSufficient: true,
    quoteReady: false,
    quoteCurrent: false
  } as const;
  assert.equal(canCreateAgentQuote(base), true);
  assert.equal(canCreateAgentWorkspace(base, true), false);
  assert.equal(canCreateAgentWorkspace({ ...base, quoteReady: true, quoteCurrent: true }, false), false);
  assert.equal(canCreateAgentWorkspace({ ...base, quoteReady: true, quoteCurrent: true }, true), true);
});

test("Agent operation polling uses the owner's exact pollAfterSeconds", () => {
  assert.equal(operationPollDelayMs(1), 1000);
  assert.equal(operationPollDelayMs(300), 300000);
  assert.throws(() => operationPollDelayMs(undefined), /invalid_operation_poll_after_seconds/);
  assert.throws(() => operationPollDelayMs(0), /invalid_operation_poll_after_seconds/);
});

// The Console has one track. Every request it names is the owner surface the
// Console BFF serves; a path outside it has no owner and would answer 404.
test("no Console source names a route outside the owner's own surface", () => {
  const offenders = consoleUiSources().flatMap(({ path, text }) =>
    [...text.matchAll(/["'`](\/api\/[^"'`\s]*)/g)]
      .map((match) => match[1])
      // "/api/" is the Console's own same-origin API base, not a route.
      .filter((literal) => literal !== "/api/" && !literal.startsWith("/api/v2"))
      .map((literal) => `${path}: ${literal}`)
  );

  assert.deepEqual(offenders, [], "the Console reaches the owners through /api/v2 only");
});
