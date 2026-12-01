// What a knowledge base allows, and how a source's origin and review fields
// read, derived from the daemon's flags and records. Pure so it can be tested
// without rendering.

import type { SourceMetadata, SourceOrigin } from "@/lib/api/knowledge";

// BaseState is what a base allows: a legacy (pre-v1) base can only be deleted;
// a read-only base can be opened and exported but not changed or deleted.
export type BaseState = "legacy" | "read-only" | "writable";

export interface BaseFlags {
  legacy?: boolean;
  read_only?: boolean;
}

export function baseState(b: BaseFlags): BaseState {
  if (b.legacy) return "legacy";
  if (b.read_only) return "read-only";
  return "writable";
}

// BaseActions lists the actions the UI offers for a base. The daemon refuses
// the others with 409 regardless; hiding them avoids offering a dead end.
export interface BaseActions {
  open: boolean;
  export: boolean;
  delete: boolean;
  ingest: boolean;
  forget: boolean;
  editLabel: boolean;
}

export function baseActions(state: BaseState): BaseActions {
  switch (state) {
    case "legacy":
      return { open: false, export: false, delete: true, ingest: false, forget: false, editLabel: false };
    case "read-only":
      return { open: true, export: true, delete: false, ingest: false, forget: false, editLabel: false };
    default:
      return { open: true, export: true, delete: true, ingest: true, forget: true, editLabel: true };
  }
}

// BASE_STATE_LABEL is the badge text for a base state; writable bases get none.
export const BASE_STATE_LABEL: Record<Exclude<BaseState, "writable">, string> = {
  legacy: "Legacy (v0)",
  "read-only": "Read-only",
};

const ORIGIN_KIND_LABEL: Record<string, string> = {
  upload: "Uploaded file",
  url: "Web page",
  github: "GitHub repository",
  gitea: "Gitea repository",
};

// originKindLabel names where a source came from, in words.
export function originKindLabel(origin?: SourceOrigin): string {
  if (!origin?.kind) return "Unknown";
  return ORIGIN_KIND_LABEL[origin.kind] ?? origin.kind;
}

// isRepoOrigin reports whether the origin is a file in a repository, whose
// location is "<repository>:<path>" and which carries a blob hash and group.
export function isRepoOrigin(origin?: SourceOrigin): boolean {
  return origin?.kind === "github" || origin?.kind === "gitea";
}

// splitRepoLocation splits a repository file location "<repository>:<path>"
// into its parts. The repository is owner/repo, or host[:port]/owner/repo: a
// port's ":" comes before the first "/", so the first ":" after it separates
// the repository from the path (which may itself contain ":").
export function splitRepoLocation(location: string): { repository: string; path: string } {
  const i = location.indexOf(":", Math.max(location.indexOf("/"), 0));
  if (i < 0) return { repository: location, path: "" };
  return { repository: location.slice(0, i), path: location.slice(i + 1) };
}

// reviewIntervalText describes a source's review interval.
export function reviewIntervalText(days?: number | null): string {
  if (days === undefined || days === null) return "Default";
  return `Every ${days} day${days === 1 ? "" : "s"}`;
}

// verifiedText describes when and by whom a source was last verified, given a
// formatter for the time.
export function verifiedText(src: Pick<SourceMetadata, "last_verified_at" | "verified_by">, fmt: (t: string) => string): string {
  if (!src.last_verified_at) return "Never";
  const when = fmt(src.last_verified_at);
  return src.verified_by ? `${when} by ${src.verified_by}` : when;
}

