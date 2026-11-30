"use client";

import { useEffect, useMemo, useRef } from "react";
import { isTerminal } from "@/lib/api/operations";
import { isSubscriptionOp } from "@/lib/api/subscriptions";
import { reloadPhase } from "@/lib/knowledgeChanges";
import { parseTimestamp } from "@/lib/relativeTime";
import { subscriptionOpName } from "@/lib/subscriptionState";
import { useOperations } from "@/lib/useOperations";

// useKnowledgeChanges calls onChange when a subscription's sync starts or
// ends, or another knowledge operation (ingest, check, refresh, import) ends,
// while the screen is open (from this tab, another tab, or the CLI through the
// daemon), so a screen showing bases' sync state and source health can reload
// its knowledge list. It watches the shared operations feed, never polls, and
// ignores operations that ended before the screen opened. onChange should be
// memoized (useCallback).
//
// It returns the subscriptions with a running sync operation. Screens pass it
// to withRunningSyncs, because a list reloaded as a sync starts can still read
// "synced": the daemon announces the operation before the sync records its
// state.
export function useKnowledgeChanges(onChange: () => void): string[] {
  const { operations } = useOperations();
  const mountedAt = useRef(Date.now());
  // seen maps an operation id to the last phase reported for it.
  const seen = useRef<Map<string, "running" | "done">>(new Map());

  useEffect(() => {
    let changed = false;
    for (const op of operations) {
      const phase = reloadPhase(op);
      if (!phase) continue;
      if (seen.current.get(op.id) === phase) continue;
      seen.current.set(op.id, phase);
      if (parseTimestamp(op.updated_at).getTime() < mountedAt.current - 1000) continue;
      changed = true;
    }
    if (changed) onChange();
  }, [operations, onChange]);

  const running = operations
    .filter((op) => isSubscriptionOp(op) && !isTerminal(op))
    .map((op) => subscriptionOpName(op.resources))
    .filter((n): n is string => n !== null)
    .sort()
    .join("\n");
  return useMemo(() => (running ? running.split("\n") : []), [running]);
}
