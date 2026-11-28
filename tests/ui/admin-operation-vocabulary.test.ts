import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { parse } from "yaml";

import {
  adminOperationKinds,
  adminOperationObservations,
  adminOperationOwners,
  adminOperationStatuses
} from "../../apps/console-ui/src/api/admin-operation-vocabulary.ts";

// The contract drift guard for the Console's own Operation vocabulary.
//
// The Console refuses an operation whose owner, kind, status or observation the
// published contract cannot name. That refusal is only safe while the Console's
// vocabulary is the contract's vocabulary: a contract that gains a value must
// reach the Console, not turn a legal operation into an unreadable one.
//
// This test compares the Console's vocabulary with the published contract value
// by value, so a contract that moves ahead of the Console turns this test red
// instead of silently refusing a legal operation.

const contractPath = new URL("../../docs/spec/target/03_api_contract_complete.yaml", import.meta.url);
const contract = parse(readFileSync(contractPath, "utf8"));
const schemas = contract.components.schemas;

test("the Console's owner vocabulary is the contract's owner vocabulary", () => {
  assert.deepEqual([...adminOperationOwners], schemas.OperationOwner.enum);
});

test("the Console's kind vocabulary is the contract's kind vocabulary", () => {
  assert.deepEqual([...adminOperationKinds], schemas.OperationKind.enum);
});

test("the Console's status vocabulary is the contract's operation status vocabulary", () => {
  assert.deepEqual([...adminOperationStatuses], schemas.Operation.properties.status.enum);
});

test("the Console's observation vocabulary is the contract's operation observation vocabulary", () => {
  assert.deepEqual([...adminOperationObservations], schemas.Operation.properties.observationResult.enum);
});
