import assert from "node:assert/strict";
import { test } from "node:test";
import { actionsFor, safeColor } from "./workflow.ts";
test("orders expose role/state-specific actions and honor revision limit", () => {
  const order = {
    status: "delivered",
    buyer_id: "buyer",
    creator_id: "maker",
    revision_count: 1,
    product_snapshot: { execution_mode: "manual", revision_limit: 1 },
  };
  assert.deepEqual(actionsFor(order, "buyer"), ["complete"]);
  assert.deepEqual(actionsFor(order, "stranger"), []);
  assert.deepEqual(actionsFor({ ...order, revision_count: 0 }, "buyer"), [
    "complete",
    "revise",
  ]);
  assert.deepEqual(actionsFor({ ...order, status: "review" }, "maker"), [
    "approve",
  ]);
  assert.deepEqual(
    actionsFor({ ...order, status: "cancel_requested" }, "maker"),
    ["cancelled"],
  );
  assert.equal(safeColor("url(javascript:bad)"), "#edf1fc");
});
