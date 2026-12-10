// How source health reads in the UI: states in words, a base's "% fresh" and
// its per-state breakdown,
// filtering a base's sources by state, and the review interval setting. Pure
// so it can be tested without rendering. The rule itself lives in the daemon;
// these helpers only present what it reports.

import type { BaseHealth, HealthCounts, HealthState, RefreshReport, SourceHealth } from "@/lib/api/knowledge";

// HEALTH_STATES lists the states from best to worst.
export const HEALTH_STATES: readonly HealthState[] = ["fresh", "aging", "stale", "update_available", "error"];

const STATE_TEXT: Record<HealthState, string> = {
  fresh: "Fresh",
  aging: "Aging",
  stale: "Stale",
  update_available: "Update available",
  error: "Error",
};

// healthText names a state, capitalised for a table.
export function healthText(state: HealthState): string {
  return STATE_TEXT[state] ?? state;
}

// healthTotal is the number of sources that have a state.
export function healthTotal(c: HealthCounts): number {
  return HEALTH_STATES.reduce((n, s) => n + (c[s] ?? 0), 0);
}

// HealthSegment is one state's share of a health bar.
export interface HealthSegment {
  state: HealthState;
  count: number;
  // percent of the sources with a state, for the segment's width.
  percent: number;
}

// healthSegments splits a base's sources into the states that have any, best
// first, for a health bar; empty when no source has a state.
export function healthSegments(c: HealthCounts): HealthSegment[] {
  const total = healthTotal(c);
  if (total === 0) return [];
  return HEALTH_STATES.filter((s) => (c[s] ?? 0) > 0).map((s) => ({ state: s, count: c[s], percent: (c[s] * 100) / total }));
}

// healthLines is a health bar's tooltip: one line per state with sources,
// "Fresh: 263 (82%)", whole percentages rounded down except that a state with
// any source shows at least "<1%".
export function healthLines(c: HealthCounts): string[] {
  return healthSegments(c).map(({ state, count, percent }) => {
    const pct = percent < 1 ? "<1%" : `${Math.floor(percent)}%`;
    return `${healthText(state)}: ${count} (${pct})`;
  });
}

// ageText is an age in days: "0 days", "1 day", "25 days".
export function ageText(days: number): string {
  return `${days} ${days === 1 ? "day" : "days"}`;
}

// dueText says when a source is (or was) due for review, from its due time
// formatted by the caller (e.g. absoluteTime).
export function dueText(h: SourceHealth, formattedDue: string): string {
  if (h.state === "error") return "The last ingest, check or refresh failed";
  if (h.state === "update_available") return "The origin changed since this was ingested: refresh it";
  return h.state === "stale" ? `Review overdue since ${formattedDue}` : `Review due ${formattedDue}`;
}

// countByState counts sources per state; sources without one are skipped.
export function countByState(sources: { health?: SourceHealth }[]): HealthCounts {
  const c: HealthCounts = { fresh: 0, aging: 0, stale: 0, update_available: 0, error: 0 };
  for (const s of sources) {
    if (s.health) c[s.health.state]++;
  }
  return c;
}

// filterByState keeps the sources in the chosen states: choosing a state adds
// its sources to those shown, and choosing none shows every source. Sources
// without a state (still ingesting) show only when nothing is chosen, so a
// filter never shows rows the user did not ask for.
export function filterByState<T extends { health?: SourceHealth }>(sources: T[], shown: ReadonlySet<HealthState>): T[] {
  if (shown.size === 0) return sources;
  return sources.filter((s) => s.health && shown.has(s.health.state));
}

// autoCheckText says how often ragd checks sources on its own: "Checked
// automatically every 24 hours", "… every 3 days", or that it does not.
export function autoCheckText(hours: number): string {
  if (hours <= 0) return "Automatic checks are off";
  if (hours === 1) return "Checked automatically every hour";
  if (hours > 24 && hours % 24 === 0) return `Checked automatically every ${hours / 24} days`;
  return `Checked automatically every ${hours} hours`;
}

// intervalText describes a base's review interval:
// "Review every 14 days (this base)" or "Review every 30 days (default)".
export function intervalText(h: Pick<BaseHealth, "review_interval_days" | "interval_overridden">): string {
  return `Review every ${ageText(h.review_interval_days)} (${h.interval_overridden ? "this base" : "default"})`;
}

export const MIN_REVIEW_DAYS = 1;
export const MAX_REVIEW_DAYS = 3650;

// parseIntervalInput reads the interval field: a whole number of days in the
// allowed range, or an error to show beside the field.
export function parseIntervalInput(text: string): { days: number } | { error: string } {
  const t = text.trim();
  const message = `Enter a whole number of days from ${MIN_REVIEW_DAYS} to ${MAX_REVIEW_DAYS}.`;
  if (!/^\d+$/.test(t)) return { error: message };
  const days = Number(t);
  if (days < MIN_REVIEW_DAYS || days > MAX_REVIEW_DAYS) return { error: message };
  return { days };
}

// KnowledgeHealthSummary is the Status page's knowledge health: custom bases
// by their worst state (and how many have no sources with a state), sources
// per state across them, and subscribed bases by sync state.
export interface KnowledgeHealthSummary {
  customBases: number;
  basesByWorst: HealthCounts;
  basesWithoutSources: number;
  sources: HealthCounts;
  subscriptions: Record<"synced" | "syncing" | "failed", number>;
}

// summarizeHealth folds the knowledge list into the Status page summary.
// Legacy bases (no health, no subscription) are not counted.
export function summarizeHealth(
  bases: { source_health?: BaseHealth; subscription?: { state: "synced" | "syncing" | "failed" }; legacy?: boolean }[]
): KnowledgeHealthSummary {
  const zero = (): HealthCounts => ({ fresh: 0, aging: 0, stale: 0, update_available: 0, error: 0 });
  const out: KnowledgeHealthSummary = {
    customBases: 0,
    basesByWorst: zero(),
    basesWithoutSources: 0,
    sources: zero(),
    subscriptions: { synced: 0, syncing: 0, failed: 0 },
  };
  for (const b of bases) {
    if (b.subscription) {
      out.subscriptions[b.subscription.state]++;
      continue;
    }
    if (b.legacy || !b.source_health) continue;
    out.customBases++;
    const h = b.source_health;
    if (h.worst) out.basesByWorst[h.worst]++;
    else out.basesWithoutSources++;
    for (const s of HEALTH_STATES) out.sources[s] += h.counts[s] ?? 0;
  }
  return out;
}

// refreshable reports whether a source can be checked and refreshed: it came
// from a web page or a repository, not an upload.
export function refreshable(src: { origin?: { kind: string } }): boolean {
  const kind = src.origin?.kind;
  return kind === "url" || kind === "github" || kind === "gitea";
}

// reportText summarises a finished check or refresh:
// "Checked docs: 7 up to date, 2 update available, 1 new file upstream."
export function reportText(r: RefreshReport): string {
  const parts: string[] = [];
  const add = (n: number | undefined, what: string) => {
    if (n) parts.push(`${n} ${what}`);
  };
  if (r.action === "refresh") {
    add(r.updated, "updated");
    add(r.added, "added");
    add(r.removed, "removed");
    add(r.unchanged, "unchanged");
  } else {
    add(r.up_to_date, "up to date");
    add(r.update_available, "update available");
    add(r.removed_upstream, "removed upstream");
    if (r.added_upstream) parts.push(`${r.added_upstream} new file${r.added_upstream === 1 ? "" : "s"} upstream`);
  }
  add(r.skipped, "skipped (uploaded files)");
  add(r.failed, "failed");
  const verb = r.action === "refresh" ? "Refreshed" : "Checked";
  return `${verb} ${r.base}: ${parts.length ? parts.join(", ") : "nothing to do"}.`;
}

// checkAllText summarises a check of every base: "Checked 4 bases: updates
// are waiting in docs and maas." Each base's updates are its changed and
// removed sources and its new repository files.
export function checkAllText(reports: RefreshReport[]): string {
  const n = reports.length;
  const checked = `Checked ${n} base${n === 1 ? "" : "s"}`;
  if (n === 0) return "No base could be checked.";
  const waiting = reports
    .filter((r) => (r.update_available ?? 0) + (r.removed_upstream ?? 0) + (r.added_upstream ?? 0) > 0)
    .map((r) => r.base)
    .sort();
  if (waiting.length === 0) return `${checked}: everything is up to date.`;
  const names =
    waiting.length === 1 ? waiting[0] : `${waiting.slice(0, -1).join(", ")} and ${waiting[waiting.length - 1]}`;
  return `${checked}: updates are waiting in ${names}. Open a base to update it.`;
}

// failureText names one failure of a report: the source, or the repository
// ingest, and the error.
export function failureText(f: { source?: string; group?: string; error: string }): string {
  return `${f.source ?? `repository ingest ${f.group}`}: ${f.error}`;
}

// pendingUpdatesText says what the last checks found to apply: "3 sources
// changed upstream and 2 new files are waiting.", or null when nothing is.
export function pendingUpdatesText(changed: number, newFiles: number): string | null {
  const parts: string[] = [];
  if (changed > 0) parts.push(`${changed} source${changed === 1 ? "" : "s"} changed upstream`);
  if (newFiles > 0) parts.push(`${newFiles} new file${newFiles === 1 ? " is" : "s are"} waiting`);
  if (parts.length === 0) return null;
  return `${parts.join(" and ")}. Nothing changes here until you choose Update all.`;
}
