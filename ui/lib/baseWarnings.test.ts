import { test } from "node:test";
import assert from "node:assert/strict";
import { baseHref, baseWarnings, healthChipText, healthLineText, type HealthWarning } from "./baseWarnings";

// The same cases are tested in cmd/cli/basic/knowledge/warnings_test.go; keep
// them in step.
const health = (fresh: number, aging: number, stale: number, update_available: number, error: number) => ({
  review_interval_days: 30,
  interval_overridden: false,
  counts: { fresh, aging, stale, update_available, error },
});
const bases = [
  { name: "docs", source_health: health(10, 1, 2, 1, 0) },
  { name: "aging", source_health: health(12, 2, 0, 0, 0) },
  { name: "broken", source_health: health(0, 0, 0, 0, 1) },
  { name: "empty", source_health: health(0, 0, 0, 0, 0) },
  { name: "commercial", subscription: { state: "syncing" as const, synced_at: "2026-11-20 09:00:00" } },
  { name: "telco", subscription: { state: "failed" as const } },
  { name: "devices", subscription: { state: "synced" as const, synced_at: "2026-11-20 09:00:00" } },
  { name: "old", legacy: true },
  { name: "nohealth" },
];

test("stale and update-available sources warn with their counts", () => {
  assert.deepEqual(baseWarnings(["docs"], bases), [
    { kind: "health", name: "docs", total: 14, stale: 2, update_available: 1, error: 0 },
  ]);
});

test("aging alone, synced, legacy, empty and unknown bases do not warn", () => {
  assert.deepEqual(baseWarnings(["aging", "devices", "old", "empty", "nohealth", "missing"], bases), []);
});

test("a failed ingest warns", () => {
  assert.deepEqual(baseWarnings(["broken"], bases), [
    { kind: "health", name: "broken", total: 1, stale: 0, update_available: 0, error: 1 },
  ]);
});

test("a syncing or failed subscription warns about its sync, never its health", () => {
  assert.deepEqual(baseWarnings(["commercial"], bases), [
    { kind: "sync", name: "commercial", state: "syncing", syncedAt: "2026-11-20 09:00:00" },
  ]);
});

test("sync warnings come first, each kind in selection order, without repeats", () => {
  assert.deepEqual(
    baseWarnings(["broken", "telco", "docs", "commercial", "docs"], bases).map((w) => `${w.kind}:${w.name}`),
    ["sync:telco", "sync:commercial", "health:broken", "health:docs"]
  );
});

test("a health warning reads as the CLI words it, and its chip names the worst state", () => {
  const w = (stale: number, update_available: number, error: number, total: number): HealthWarning => ({
    kind: "health",
    name: "docs",
    total,
    stale,
    update_available,
    error,
  });
  assert.equal(healthLineText(w(2, 1, 0, 14)), "2 of 14 sources stale, 1 with an update available");
  assert.equal(healthLineText(w(0, 0, 1, 1)), "1 of 1 source failed to ingest");
  assert.equal(healthLineText(w(0, 2, 1, 5)), "2 of 5 sources with an update available, 1 failed to ingest");
  assert.equal(healthChipText(w(3, 0, 0, 9)), "3 stale");
  assert.equal(healthChipText(w(2, 1, 0, 14)), "1 update available");
  assert.equal(healthChipText(w(2, 1, 1, 14)), "1 error");
});

test("a base links to its detail on the Knowledge page", () => {
  assert.equal(baseHref("docs"), "/knowledge/?kb=docs");
  assert.equal(baseHref("a b"), "/knowledge/?kb=a%20b");
});
