// How source health reads in the UI: states in words, a base's "% fresh" and
// its per-state breakdown,
// filtering a base's sources by state, and the review interval setting. Pure
// so it can be tested without rendering. The rule itself lives in the daemon;
// these helpers only present what it reports.

import type { BaseHealth, HealthCounts, HealthState, SourceHealth } from "@/lib/api/knowledge";

// HEALTH_STATES lists the states from best to worst.
export const HEALTH_STATES: readonly HealthState[] = ["fresh", "aging", "stale", "error"];

const STATE_TEXT: Record<HealthState, string> = {
  fresh: "Fresh",
  aging: "Aging",
  stale: "Stale",
  error: "Error",
};

// healthText names a state, capitalised for a table.
export function healthText(state: HealthState): string {
  return STATE_TEXT[state] ?? state;
}

// healthTotal is the number of sources that have a state.
export function healthTotal(c: HealthCounts): number {
  return c.fresh + c.aging + c.stale + c.error;
}

// freshPercent is the share of a base's sources that are fresh, "85% fresh",
// or null when no source has a state. It rounds down, so 100% means every
// source is fresh.
export function freshPercent(h?: BaseHealth | null): string | null {
  if (!h) return null;
  const total = healthTotal(h.counts);
  return total === 0 ? null : `${Math.floor((h.counts.fresh * 100) / total)}% fresh`;
}

// healthBreakdown lists a base's sources per state, for the tooltip of its
// summary: "12 fresh, 1 aging, 1 stale". States with no sources are left out.
export function healthBreakdown(h?: BaseHealth | null): string | null {
  if (!h) return null;
  const parts = HEALTH_STATES.filter((s) => h.counts[s] > 0).map((s) => `${h.counts[s]} ${s}`);
  return parts.length ? parts.join(", ") : null;
}

// ageText is an age in days: "0 days", "1 day", "25 days".
export function ageText(days: number): string {
  return `${days} ${days === 1 ? "day" : "days"}`;
}

// dueText says when a source is (or was) due for review, from its due time
// formatted by the caller (e.g. absoluteTime).
export function dueText(h: SourceHealth, formattedDue: string): string {
  if (h.state === "error") return "The last ingest failed";
  return h.state === "stale" ? `Review overdue since ${formattedDue}` : `Review due ${formattedDue}`;
}

// countByState counts sources per state; sources without one are skipped.
export function countByState(sources: { health?: SourceHealth }[]): HealthCounts {
  const c: HealthCounts = { fresh: 0, aging: 0, stale: 0, error: 0 };
  for (const s of sources) {
    if (s.health) c[s.health.state]++;
  }
  return c;
}

// filterByState keeps the sources whose state is not hidden. Sources without
// a state (still ingesting) stay visible only while nothing is hidden, so a
// filter never shows rows the user did not ask for.
export function filterByState<T extends { health?: SourceHealth }>(sources: T[], hidden: ReadonlySet<HealthState>): T[] {
  if (hidden.size === 0) return sources;
  return sources.filter((s) => s.health && !hidden.has(s.health.state));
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
  const zero = (): HealthCounts => ({ fresh: 0, aging: 0, stale: 0, error: 0 });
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
    for (const s of HEALTH_STATES) out.sources[s] += h.counts[s];
  }
  return out;
}
