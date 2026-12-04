import type { RepoToken } from "@/lib/api/knowledge";

// tokensForForge keeps the tokens that can read a repository on forge,
// sorted by label.
export function tokensForForge(tokens: RepoToken[], forge: string): RepoToken[] {
  return tokens.filter((t) => t.forge === forge).sort((a, b) => a.label.localeCompare(b.label));
}

// tokenOptionText describes a token as a choice: "canonical — github.com
// (owner canonical)".
export function tokenOptionText(t: RepoToken): string {
  return t.owner ? `${t.label} — ${t.host} (owner ${t.owner})` : `${t.label} — ${t.host}`;
}

// NO_TOKEN_TEXT is the choice of reading a repository without a token: the
// default, and all a public repository needs.
export const NO_TOKEN_TEXT = "No token (public repository)";
