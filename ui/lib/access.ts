import type { KbAccess } from "@/lib/api/knowledge";
import type { Capabilities, Identity } from "@/lib/api/server";

// Client-side view of what the caller may do. Everything here only decides
// which controls to show: the daemon enforces every rule on its own.

// FULL is what a caller may do when the daemon reports no restriction (no
// OpenFGA, or an administrator).
const FULL: Capabilities = { admin: true, team_creator: true, rfp_answerer: true, prompt_editor: true };

// capabilitiesOf returns the caller's instance capabilities. A daemon that
// reports none admits administrators only, who may do everything.
export function capabilitiesOf(identity: Identity | null | undefined): Capabilities {
  return identity?.capabilities ?? FULL;
}

// canEdit and canManage read a base's access flags; absent flags (no OpenFGA)
// mean the caller is unrestricted.
export function canEdit(access: KbAccess | undefined): boolean {
  return access ? access.edit : true;
}

export function canManage(access: KbAccess | undefined): boolean {
  return access ? access.manage : true;
}

// SubjectKind is one form of the grant subject syntax.
export type SubjectKind = "group" | "user" | "team" | "*";

// RELATION_SUBJECTS mirrors the daemon's grantable table (model.fga's directly
// related types), to guide input before the daemon validates it.
export const RELATION_SUBJECTS: Record<string, SubjectKind[]> = {
  maintainer: ["group", "user"],
  curator: ["group", "user"],
  member: ["group", "user"],
  editor: ["group", "user", "team"],
  viewer: ["group", "user", "team", "*"],
  team_creator: ["group", "user"],
  rfp_answerer: ["group", "user", "team"],
  prompt_editor: ["group", "user"],
};

const KIND_HINT: Record<SubjectKind, string> = {
  group: "group:<name>",
  user: "user:<subject>",
  team: "team:<team>",
  "*": "* (everyone)",
};

// subjectHint lists the forms a relation accepts, for help text.
export function subjectHint(relation: string): string {
  return (RELATION_SUBJECTS[relation] ?? []).map((k) => KIND_HINT[k]).join(", ");
}

// validateSubject returns an error message for a subject the relation does not
// accept, or null when it looks valid.
export function validateSubject(relation: string, subject: string): string | null {
  const s = subject.trim();
  const allowed = RELATION_SUBJECTS[relation] ?? [];
  if (!s) return "Enter a subject.";
  if (s === "*") {
    return allowed.includes("*") ? null : `“${relation}” cannot be granted to everyone.`;
  }
  const colon = s.indexOf(":");
  const kind = s.slice(0, colon) as SubjectKind;
  if (colon <= 0 || colon === s.length - 1 || !["group", "user", "team"].includes(kind)) {
    return `Use ${subjectHint(relation)}.`;
  }
  if (!allowed.includes(kind)) {
    return `“${relation}” accepts ${subjectHint(relation)}.`;
  }
  return null;
}

// describeSubject renders a subject for people: "Group rag-docs",
// "User 1234", "Team docs", "Everyone".
export function describeSubject(subject: string): string {
  if (subject === "*") return "Everyone";
  const colon = subject.indexOf(":");
  if (colon <= 0) return subject;
  const value = subject.slice(colon + 1);
  switch (subject.slice(0, colon)) {
    case "group":
      return `Group ${value}`;
    case "user":
      return `User ${value}`;
    case "team":
      return `Team ${value}`;
  }
  return subject;
}

// TEAM_NAME mirrors the daemon's team name rule.
export const TEAM_NAME = /^[a-z0-9][a-z0-9-]{1,62}$/;

// RELATION_LABEL names each relation for people, with what it allows.
export const RELATION_LABEL: Record<string, { name: string; allows: string }> = {
  maintainer: { name: "Maintainer", allows: "manages the team, its grants and its knowledge bases" },
  curator: { name: "Curator", allows: "edits the team's knowledge bases" },
  member: { name: "Member", allows: "searches and chats with the team's knowledge bases" },
  manager: { name: "Manager", allows: "manages the base: grants, export, delete" },
  editor: { name: "Editor", allows: "ingests into and edits the base" },
  viewer: { name: "Viewer", allows: "searches and chats with the base" },
  team_creator: { name: "Team creator", allows: "creates teams" },
  rfp_answerer: { name: "RFP answerer", allows: "runs answer batches and analyses" },
  prompt_editor: { name: "Prompt editor", allows: "edits the instance's prompts" },
};

// relationName returns a relation's display name, or the relation itself.
export function relationName(relation: string): string {
  return RELATION_LABEL[relation]?.name ?? relation;
}
