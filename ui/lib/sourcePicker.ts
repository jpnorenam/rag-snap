// How the source picker groups and summarises knowledge bases. Pure so it can
// be tested without rendering.

import type { SubscriptionSummary } from "@/lib/api/subscriptions";

interface Base {
  name: string;
  subscription?: SubscriptionSummary;
}

// splitBases separates bases built here (custom sources) from bases kept in
// step with a Google Drive archive, keeping their order.
export function splitBases<T extends Base>(bases: T[]): { custom: T[]; drive: T[] } {
  return {
    custom: bases.filter((b) => !b.subscription),
    drive: bases.filter((b) => b.subscription),
  };
}

// sourceSummary is the one-line summary shown beside the collapsed picker:
// how many sources are selected from each pool (custom bases, Google Drive
// bases, kapa.ai groups). Selected names no longer listed are not counted.
export function sourceSummary(selected: string[], bases: Base[], kapaGroups: number): string {
  const byName = new Map(bases.map((b) => [b.name, b]));
  const picked = selected.filter((n) => byName.has(n));
  const drive = picked.filter((n) => byName.get(n)?.subscription).length;
  const custom = picked.length - drive;
  const parts: string[] = [];
  if (custom) parts.push(`Custom: ${custom}`);
  if (drive) parts.push(`Google Drive: ${drive}`);
  if (kapaGroups) parts.push(`kapa.ai: ${kapaGroups}`);
  return parts.length ? parts.join(" · ") : "No sources selected";
}
