import { test } from "node:test";
import assert from "node:assert/strict";
import type { OperationView } from "./api/operations";
import { reloadPhase } from "./knowledgeChanges";

const op = (resources: Record<string, string[]>, status: string): OperationView => ({
  id: "1",
  class: "task",
  description: "",
  created_at: "",
  updated_at: "",
  status,
  status_code: status === "Running" ? 103 : 200,
  resources,
  metadata: {},
  may_cancel: false,
  err: "",
});

test("a sync reloads as it starts and as it ends", () => {
  const sync = { "knowledge-subscriptions": ["/1.0/knowledge-subscriptions/commercial"] };
  assert.equal(reloadPhase(op(sync, "Running")), "running");
  assert.equal(reloadPhase(op(sync, "Success")), "done");
});

test("an ingest, check or refresh reloads only once it ends, whatever the outcome", () => {
  const base = { knowledge: ["/1.0/knowledge/docs"] };
  assert.equal(reloadPhase(op(base, "Running")), null);
  assert.equal(reloadPhase(op(base, "Success")), "done");
  assert.equal(reloadPhase(op(base, "Failure")), "done");
});

test("other operations are ignored", () => {
  assert.equal(reloadPhase(op({ answer: ["/1.0/answer"] }, "Success")), null);
  assert.equal(reloadPhase(op({}, "Success")), null);
});
