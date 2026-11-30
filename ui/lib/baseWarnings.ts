// Which selected knowledge bases need a warning where they are used (chat,
// search, answer), and how it reads. A subscribed base warns while it syncs
// or after a failed sync; a custom base warns when any source is stale, has an
// update available or failed to ingest. Fresh and aging sources never warn.
// Pure so it can be tested without rendering. The CLI applies the same rule
// (cmd/cli/basic/knowledge/warnings.go); both test the same cases.

import type { BaseHealth, HealthState } from "@/lib/api/knowledge";
import type { SubscriptionSummary } from "@/lib/api/subscriptions";
import { warnState, type WarnState } from "@/lib/subscriptionState";

// SyncWarning is a subscribed base that is syncing or failed to sync.
export interface SyncWarning {
  kind: "sync";
  name: string;
  state: WarnState;
  // syncedAt is the last successful sync, absent before the first one.
  syncedAt?: string;
}

// HealthWarning is a custom base with sources that need attention.
export interface HealthWarning {
  kind: "health";
  name: string;
  // total is the number of the base's sources with a health state.
  total: number;
  stale: number;
  update_available: number;
  error: number;
}

export type BaseWarning = SyncWarning | HealthWarning;

// WarnedState is a source state that warrants a warning.
export type WarnedState = Extract<HealthState, "stale" | "update_available" | "error">;

// healthWarning returns the warning a base's source health warrants, or null.
export function healthWarning(name: string, h?: BaseHealth | null): HealthWarning | null {
  if (!h) return null;
  const c = h.counts;
  const stale = c.stale ?? 0;
  const update_available = c.update_available ?? 0;
  const error = c.error ?? 0;
  if (stale + update_available + error === 0) return null;
  const total = (c.fresh ?? 0) + (c.aging ?? 0) + stale + update_available + error;
  return { kind: "health", name, total, stale, update_available, error };
}

// baseWarnings lists the selected bases that need a warning: sync warnings
// first, then health warnings, each in selection order. Legacy and unknown
// bases never warn.
export function baseWarnings(
  selected: string[],
  bases: { name: string; legacy?: boolean; subscription?: SubscriptionSummary; source_health?: BaseHealth }[]
): BaseWarning[] {
  const byName = new Map(bases.map((b) => [b.name, b]));
  const sync: SyncWarning[] = [];
  const health: HealthWarning[] = [];
  for (const name of new Set(selected)) {
    const b = byName.get(name);
    if (!b || b.legacy) continue;
    if (b.subscription) {
      const state = warnState(b.subscription);
      if (state) sync.push({ kind: "sync", name, state, syncedAt: b.subscription.synced_at });
      continue;
    }
    const w = healthWarning(name, b.source_health);
    if (w) health.push(w);
  }
  return [...sync, ...health];
}

// worstWarned is the worst warned state of a base and its count, for its chip:
// error, then update available, then stale.
export function worstWarned(w: HealthWarning): { state: WarnedState; count: number } {
  if (w.error) return { state: "error", count: w.error };
  if (w.update_available) return { state: "update_available", count: w.update_available };
  return { state: "stale", count: w.stale };
}

const CHIP_WORD: Record<WarnedState, string> = {
  stale: "stale",
  update_available: "update available",
  error: "error",
};

// healthChipText follows a base's name on its chip: "3 stale",
// "1 update available", "1 error".
export function healthChipText(w: HealthWarning): string {
  const { state, count } = worstWarned(w);
  return `${count} ${CHIP_WORD[state]}`;
}

// healthLineText is a base's banner line, as the CLI words it:
// "2 of 14 sources stale, 1 with an update available, 1 failed to ingest".
export function healthLineText(w: HealthWarning): string {
  const parts: string[] = [];
  if (w.stale) parts.push(`${w.stale} stale`);
  if (w.update_available) parts.push(`${w.update_available} with an update available`);
  if (w.error) parts.push(`${w.error} failed to ingest`);
  parts[0] = parts[0].replace(" ", ` of ${w.total} ${w.total === 1 ? "source" : "sources"} `);
  return parts.join(", ");
}

// baseHref links to a base's detail on the Knowledge page.
export function baseHref(name: string): string {
  return `/knowledge/?kb=${encodeURIComponent(name)}`;
}
