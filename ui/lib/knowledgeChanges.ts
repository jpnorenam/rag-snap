// Which operations change what a screen shows about its knowledge bases, so
// it reloads the list. Pure so it can be tested without rendering.

import { isTerminal, type OperationView } from "@/lib/api/operations";
import { isSubscriptionOp } from "@/lib/api/subscriptions";

// reloadPhase is the phase of op a screen should reload on, or null to ignore
// it: a sync both as it starts ("running": the base reads as syncing) and as it
// ends, any other knowledge operation (ingest, check, refresh, import) only as
// it ends ("done"), when its effect on source health is written.
export function reloadPhase(op: OperationView): "running" | "done" | null {
  if (isSubscriptionOp(op)) return isTerminal(op) ? "done" : "running";
  if ((op.resources?.["knowledge"]?.length ?? 0) > 0) return isTerminal(op) ? "done" : null;
  return null;
}
