import { deleteSync, getSync, postAsync, postSync } from "./envelope";
import type { GdriveArchive } from "./gdrive";
import type { OperationView } from "./operations";

// SubscriptionState is a subscription's sync state.
export type SubscriptionState = "synced" | "syncing" | "failed";

// CheckResult is the outcome of checking a subscription against its folder.
export type CheckResult = "up_to_date" | "update_available" | "archive_missing";

// Subscription mirrors the daemon's subscriptionView. Times are UTC
// "YYYY-MM-DD HH:MM:SS".
export interface Subscription {
  name: string;
  folder_id: string;
  folder_url: string;
  // folder_name is the folder's name in Drive, absent when Drive could not
  // name it (or before the first check of an older subscription).
  folder_name?: string;
  archive_name: string;
  state: SubscriptionState;
  synced_file_id?: string;
  synced_md5?: string;
  synced_modified_at?: string;
  synced_exported_at?: string;
  synced_at?: string;
  sync_started_at?: string;
  last_check_result?: CheckResult;
  last_checked_at?: string;
  last_error?: string;
  created_at?: string;
}

// SubscriptionSummary is the subscription state attached to a knowledge base
// in the knowledge list and detail views.
export interface SubscriptionSummary {
  state: SubscriptionState;
  synced_at?: string;
  synced_modified_at?: string;
}

// SubscriptionCheck is one subscription's check result; result is absent
// when error is set.
export interface SubscriptionCheck {
  name: string;
  result?: CheckResult;
  archive?: GdriveArchive;
  error?: string;
}

const BASE = "/1.0/knowledge-subscriptions";

function path(name: string): string {
  return `${BASE}/${encodeURIComponent(name)}`;
}

export async function listSubscriptions(): Promise<Subscription[]> {
  return (await getSync<Subscription[] | null>(BASE)) ?? [];
}

// addSubscription subscribes to an archive in a Drive folder. A taken name,
// a missing archive or Drive trouble rejects synchronously; otherwise the
// first sync runs as the returned operation. An empty name lets the daemon
// derive it from the archive name.
export async function addSubscription(folderUrl: string, archive: string, name: string): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(BASE, {
    url: folderUrl,
    archive,
    name: name || undefined,
  });
  return metadata;
}

// checkSubscriptions checks the named subscriptions (all when names is empty)
// for newer archives and records the results.
export async function checkSubscriptions(names: string[] = []): Promise<SubscriptionCheck[]> {
  return (await postSync<SubscriptionCheck[] | null>(`${BASE}/check`, names.length ? { names } : {})) ?? [];
}

// syncSubscription starts a sync as an operation. A sync already running
// rejects with 409.
export async function syncSubscription(name: string, force = false): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(`${path(name)}/sync`, { force });
  return metadata;
}

// removeSubscription removes a subscription and deletes its base.
export async function removeSubscription(name: string): Promise<{ name: string; sources_removed: number }> {
  return deleteSync<{ name: string; sources_removed: number }>(path(name));
}

// isSubscriptionOp reports whether an operation subscribes to or syncs a
// subscription, from the resources the daemon attaches to it.
export function isSubscriptionOp(op: OperationView): boolean {
  return (op.resources?.["knowledge-subscriptions"]?.length ?? 0) > 0;
}
