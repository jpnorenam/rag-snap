// How Drive subscriptions read in the UI: states and check results in words,
// the name an archive subscribes under, and which selected bases need a
// warning. Pure so it can be tested without rendering.

import type { GdriveArchive } from "@/lib/api/gdrive";
import type { CheckResult, SubscriptionState, SubscriptionSummary } from "@/lib/api/subscriptions";

const STATE_TEXT: Record<SubscriptionState, string> = {
  synced: "Synced",
  syncing: "Syncing",
  failed: "Sync failed",
};

// subscriptionStateText names a subscription state, capitalised for a table.
export function subscriptionStateText(state: SubscriptionState): string {
  return STATE_TEXT[state] ?? state;
}

const CHECK_TEXT: Record<CheckResult, string> = {
  up_to_date: "Up to date",
  update_available: "Update available",
  archive_missing: "Archive missing",
};

// checkResultText names a check result.
export function checkResultText(result?: CheckResult): string {
  return result ? (CHECK_TEXT[result] ?? result) : "Not checked";
}

// WarnState is a state that warrants a warning where the base is used.
export type WarnState = "syncing" | "failed";

// warnState returns the warning a base's subscription warrants, or null for a
// synced (or unsubscribed) base.
export function warnState(sub?: SubscriptionSummary | null): WarnState | null {
  if (sub?.state === "syncing" || sub?.state === "failed") return sub.state;
  return null;
}

// chipSuffixText is the word after a base's name on its chip.
export function chipSuffixText(state: WarnState): string {
  return state === "syncing" ? "syncing" : "sync failed";
}

// BaseWarning is one selected base that needs a warning.
export interface BaseWarning {
  name: string;
  state: WarnState;
  // syncedAt is the last successful sync, absent before the first one.
  syncedAt?: string;
}

// baseWarnings lists the selected bases whose subscription is syncing or
// failed, in selection order.
export function baseWarnings(
  selected: string[],
  bases: { name: string; subscription?: SubscriptionSummary }[]
): BaseWarning[] {
  const byName = new Map(bases.map((b) => [b.name, b]));
  const out: BaseWarning[] = [];
  for (const name of selected) {
    const state = warnState(byName.get(name)?.subscription);
    if (state) out.push({ name, state, syncedAt: byName.get(name)?.subscription?.synced_at });
  }
  return out;
}

// archiveStem is the knowledge base name an archive subscribes under by
// default, matching the CLI and daemon: the file name without .tar.gz/.tgz
// and a trailing -export.
export function archiveStem(name: string): string {
  return name.replace(/\.tar\.gz$/, "").replace(/\.tgz$/, "").replace(/-export$/, "");
}

// uploadedAt is when an archive was last uploaded or replaced: the later of
// its created and modified times, as the daemon picks the newest.
function uploadedAt(a: GdriveArchive): number {
  const t = [a.created, a.modified].map((s) => (s ? Date.parse(s) : NaN)).filter((n) => !Number.isNaN(n));
  return t.length ? Math.max(...t) : 0;
}

// newestByName keeps one archive per file name, the newest upload (ties to
// the larger id, as the daemon breaks them), so a folder holding several
// uploads of one archive offers it once.
export function newestByName(archives: GdriveArchive[]): GdriveArchive[] {
  const best = new Map<string, GdriveArchive>();
  for (const a of archives) {
    const cur = best.get(a.name);
    if (!cur || uploadedAt(a) > uploadedAt(cur) || (uploadedAt(a) === uploadedAt(cur) && a.id > cur.id)) {
      best.set(a.name, a);
    }
  }
  return archives.filter((a) => best.get(a.name) === a);
}

// isDriveFolderUrl reports whether a URL is a Drive folder link, the only kind
// a subscription accepts.
export function isDriveFolderUrl(url: string): boolean {
  return /drive\.google\.com\/drive\/(?:u\/\d+\/)?folders\/[\w-]+/.test(url.trim());
}

// subscriptionOpName is the subscription an operation subscribes to or syncs,
// from the resource the daemon attaches to it, or null.
export function subscriptionOpName(resources: Record<string, string[]> | undefined): string | null {
  const path = resources?.["knowledge-subscriptions"]?.[0];
  if (!path) return null;
  const name = path.slice(path.lastIndexOf("/") + 1);
  return name ? decodeURIComponent(name) : null;
}

// withRunningSyncs marks bases with a running sync operation as syncing. The
// daemon announces a sync's operation before the sync records its state, so
// a list loaded at that moment still says synced; the running operation is
// the earlier and surer signal.
export function withRunningSyncs<T extends { name: string; subscription?: SubscriptionSummary }>(
  bases: T[],
  syncing: string[]
): T[] {
  if (syncing.length === 0) return bases;
  return bases.map((b) =>
    b.subscription && syncing.includes(b.name) ? { ...b, subscription: { ...b.subscription, state: "syncing" } } : b
  );
}

// FolderGroup is the subscriptions that follow archives in one Drive folder.
export interface FolderGroup<T> {
  folderId: string;
  folderUrl: string;
  // label names the folder: its Drive name, or a stand-in from its id.
  label: string;
  named: boolean;
  subs: T[];
}

// groupByFolder groups subscriptions by their Drive folder, named folders
// first in name order, each group's subscriptions in name order.
export function groupByFolder<T extends { name: string; folder_id: string; folder_url: string; folder_name?: string }>(
  subs: T[]
): FolderGroup<T>[] {
  const groups = new Map<string, FolderGroup<T>>();
  for (const s of subs) {
    let g = groups.get(s.folder_id);
    if (!g) {
      g = { folderId: s.folder_id, folderUrl: s.folder_url, label: "", named: false, subs: [] };
      groups.set(s.folder_id, g);
    }
    if (!g.named && s.folder_name) {
      g.label = s.folder_name;
      g.named = true;
    }
    g.subs.push(s);
  }
  const out = [...groups.values()];
  for (const g of out) {
    if (!g.named) g.label = `Drive folder ${g.folderId.slice(0, 8)}…`;
    g.subs.sort((a, b) => a.name.localeCompare(b.name));
  }
  return out.sort((a, b) => Number(b.named) - Number(a.named) || a.label.localeCompare(b.label));
}
