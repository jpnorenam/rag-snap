import { test } from "node:test";
import assert from "node:assert/strict";
import {
  healthLines,
  autoCheckText,
  checkAllText,
  pendingUpdatesText,
  healthSegments,
  ageText,
  countByState,
  dueText,
  filterByState,
  healthText,
  intervalText,
  parseIntervalInput,
  summarizeHealth,
  refreshable,
  reportText,
  failureText,
} from "./sourceHealth";
import type { HealthState } from "./api/knowledge";

const sources = [
  { source_id: "a", health: { state: "fresh" as const, age_days: 2, due_at: "" } },
  { source_id: "b", health: { state: "stale" as const, age_days: 45, due_at: "" } },
  { source_id: "c", health: { state: "aging" as const, age_days: 25, due_at: "" } },
  { source_id: "d" },
];

test("states read as words", () => {
  assert.equal(healthText("aging"), "Aging");
  assert.equal(healthText("error"), "Error");
});

test("ages and due dates read naturally", () => {
  assert.equal(ageText(0), "0 days");
  assert.equal(ageText(1), "1 day");
  assert.equal(ageText(25), "25 days");
  assert.equal(dueText({ state: "aging", age_days: 25, due_at: "" }, "1 Dec 2026"), "Review due 1 Dec 2026");
  assert.equal(dueText({ state: "stale", age_days: 45, due_at: "" }, "9 Oct 2026"), "Review overdue since 9 Oct 2026");
  assert.equal(dueText({ state: "error", age_days: 1, due_at: "" }, "x"), "The last ingest, check or refresh failed");
});

test("sources are counted per state, skipping those without one", () => {
  assert.deepEqual(countByState(sources), { fresh: 1, aging: 1, stale: 1, update_available: 0, error: 0 });
});

test("filtering adds the chosen states and, once filtering, drops sources without one", () => {
  // Nothing chosen: every source, including the one still ingesting.
  assert.equal(filterByState(sources, new Set()).length, 4);
  assert.deepEqual(filterByState(sources, new Set<HealthState>(["stale"])).map((s) => s.source_id), ["b"]);
  // Choosing another state adds its sources.
  assert.deepEqual(
    filterByState(sources, new Set<HealthState>(["stale", "fresh"])).map((s) => s.source_id).sort(),
    ["a", "b"]
  );
  assert.deepEqual(filterByState(sources, new Set<HealthState>(["error"])), []);
});

test("the interval reads with whose it is", () => {
  assert.equal(intervalText({ review_interval_days: 14, interval_overridden: true }), "Review every 14 days (this base)");
  assert.equal(intervalText({ review_interval_days: 30, interval_overridden: false }), "Review every 30 days (default)");
});

test("the interval field accepts whole days in range only", () => {
  assert.deepEqual(parseIntervalInput(" 14 "), { days: 14 });
  assert.deepEqual(parseIntervalInput("3650"), { days: 3650 });
  for (const bad of ["", "0", "3651", "1.5", "-3", "two weeks"]) {
    assert.ok("error" in parseIntervalInput(bad), bad);
  }
});

test("the Status summary counts bases by worst state, sources and subscriptions", () => {
  const h = (counts: { fresh: number; aging: number; stale: number; error: number }, worst?: "fresh" | "aging" | "stale" | "error") => ({
    review_interval_days: 30,
    interval_overridden: false,
    counts: { ...counts, update_available: 0 },
    worst,
  });
  const s = summarizeHealth([
    { source_health: h({ fresh: 12, aging: 1, stale: 1, error: 0 }, "stale") },
    { source_health: h({ fresh: 3, aging: 0, stale: 0, error: 0 }, "fresh") },
    { source_health: h({ fresh: 0, aging: 0, stale: 0, error: 0 }) },
    { subscription: { state: "synced" } },
    { subscription: { state: "failed" } },
    { legacy: true },
  ]);
  assert.equal(s.customBases, 3);
  assert.deepEqual(s.basesByWorst, { fresh: 1, aging: 0, stale: 1, update_available: 0, error: 0 });
  assert.equal(s.basesWithoutSources, 1);
  assert.deepEqual(s.sources, { fresh: 15, aging: 1, stale: 1, update_available: 0, error: 0 });
  assert.deepEqual(s.subscriptions, { synced: 1, syncing: 0, failed: 1 });
});

test("update available reads in words and explains itself", () => {
  assert.equal(healthText("update_available"), "Update available");
  assert.equal(dueText({ state: "update_available", age_days: 2, due_at: "" }, "x"), "The origin changed since this was ingested: refresh it");
});

test("only URL and repository sources are refreshable", () => {
  assert.equal(refreshable({ origin: { kind: "url" } }), true);
  assert.equal(refreshable({ origin: { kind: "github" } }), true);
  assert.equal(refreshable({ origin: { kind: "gitea" } }), true);
  assert.equal(refreshable({ origin: { kind: "upload" } }), false);
  assert.equal(refreshable({}), false);
});

test("reports read as one sentence, with failures named", () => {
  assert.equal(
    reportText({ action: "check", base: "docs", up_to_date: 7, update_available: 2, added_upstream: 1, skipped: 1, failed: 0 }),
    "Checked docs: 7 up to date, 2 update available, 1 new file upstream, 1 skipped (uploaded files)."
  );
  assert.equal(
    reportText({ action: "refresh", base: "docs", updated: 2, added: 1, removed: 1, unchanged: 7, skipped: 0, failed: 1 }),
    "Refreshed docs: 2 updated, 1 added, 1 removed, 7 unchanged, 1 failed."
  );
  assert.equal(reportText({ action: "refresh", base: "docs", skipped: 0, failed: 0 }), "Refreshed docs: nothing to do.");
  assert.equal(failureText({ source: "pricing", error: "HTTP 503" }), "pricing: HTTP 503");
  assert.equal(failureText({ group: "5d41", error: "404" }), "repository ingest 5d41: 404");
});

test("a health bar splits the sources by state, best first, skipping empty states", () => {
  const counts = { fresh: 263, aging: 0, stale: 1, update_available: 21, error: 38 };
  const segs = healthSegments(counts);
  assert.deepEqual(segs.map((s) => s.state), ["fresh", "stale", "update_available", "error"]);
  assert.equal(Math.round(segs.reduce((n, s) => n + s.percent, 0)), 100);
  assert.deepEqual(healthLines(counts), ["Fresh: 263 (81%)", "Stale: 1 (<1%)", "Update available: 21 (6%)", "Error: 38 (11%)"]);
  assert.deepEqual(healthSegments({ fresh: 0, aging: 0, stale: 0, update_available: 0, error: 0 }), []);
});

test("pending updates say what a check found to apply", () => {
  assert.equal(pendingUpdatesText(0, 0), null);
  assert.equal(pendingUpdatesText(1, 0), "1 source changed upstream. Nothing changes here until you choose Update all.");
  assert.equal(
    pendingUpdatesText(3, 2),
    "3 sources changed upstream and 2 new files are waiting. Nothing changes here until you choose Update all."
  );
  assert.equal(pendingUpdatesText(0, 1), "1 new file is waiting. Nothing changes here until you choose Update all.");
});

test("checkAllText names the bases with updates waiting", () => {
  const r = (base: string, n = 0, added = 0) =>
    ({ action: "check" as const, base, up_to_date: 1, update_available: n, added_upstream: added, skipped: 0, failed: 0 });
  assert.equal(checkAllText([]), "No base could be checked.");
  assert.equal(checkAllText([r("docs")]), "Checked 1 base: everything is up to date.");
  assert.equal(
    checkAllText([r("maas", 2), r("docs"), r("api", 0, 1)]),
    "Checked 3 bases: updates are waiting in api and maas. Open a base to update it."
  );
});

test("autoCheckText reads the automatic interval", () => {
  assert.equal(autoCheckText(0), "Automatic checks are off");
  assert.equal(autoCheckText(1), "Checked automatically every hour");
  assert.equal(autoCheckText(24), "Checked automatically every 24 hours");
  assert.equal(autoCheckText(6), "Checked automatically every 6 hours");
  assert.equal(autoCheckText(72), "Checked automatically every 3 days");
});
