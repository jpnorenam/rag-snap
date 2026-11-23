import { test } from "node:test";
import assert from "node:assert/strict";
import { sourceSummary, splitBases } from "./sourcePicker";

const bases = [
  { name: "docs" },
  { name: "lxd", subscription: { state: "synced" as const } },
  { name: "notes" },
  { name: "maas", subscription: { state: "failed" as const } },
];

test("bases split into custom sources and Google Drive, in order", () => {
  const { custom, drive } = splitBases(bases);
  assert.deepEqual(custom.map((b) => b.name), ["docs", "notes"]);
  assert.deepEqual(drive.map((b) => b.name), ["lxd", "maas"]);
});

test("the summary names the selection by kind", () => {
  assert.equal(sourceSummary(["maas", "docs"], bases, 2), "Custom: docs · Google Drive: maas · kapa.ai: 2 groups");
  assert.equal(sourceSummary(["lxd"], bases, 1), "Google Drive: lxd · kapa.ai: 1 group");
  assert.equal(sourceSummary([], bases, 0), "No sources selected");
});

test("the summary shortens long selections and skips unknown names", () => {
  const many = ["a", "b", "c", "d", "e"].map((name) => ({ name }));
  assert.equal(sourceSummary(["a", "b", "c", "d", "e", "gone"], many, 0), "Custom: a, b, c and 2 more");
});
