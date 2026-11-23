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

// listNames joins up to max names, then says how many more.
function listNames(names: string[], max = 3): string {
  if (names.length <= max) return names.join(", ");
  return `${names.slice(0, max).join(", ")} and ${names.length - max} more`;
}

// sourceSummary is the one-line summary shown beside the collapsed picker:
// the selected bases by kind, and the kapa.ai group count. Selected names no
// longer listed are left out.
export function sourceSummary(selected: string[], bases: Base[], kapaGroups: number): string {
  const byName = new Map(bases.map((b) => [b.name, b]));
  const picked = selected.filter((n) => byName.has(n));
  const custom = picked.filter((n) => !byName.get(n)?.subscription);
  const drive = picked.filter((n) => byName.get(n)?.subscription);
  const parts: string[] = [];
  if (custom.length) parts.push(`Custom: ${listNames(custom)}`);
  if (drive.length) parts.push(`Google Drive: ${listNames(drive)}`);
  if (kapaGroups) parts.push(`kapa.ai: ${kapaGroups} group${kapaGroups === 1 ? "" : "s"}`);
  return parts.length ? parts.join(" · ") : "No sources selected";
}
