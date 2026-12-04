import type { RepoIngest, RepoToken } from "@/lib/api/knowledge";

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

// NO_TOKEN is the token label of a repository always read without a token;
// "" is the forge's default token.
export const NO_TOKEN = "none";

// NO_TOKEN_TEXT is the choice of reading a repository without a token: all a
// public repository needs.
export const NO_TOKEN_TEXT = "No token (public repository)";

// forgeText names a forge: "GitHub" or "Gitea".
export function forgeText(forge: string): string {
  return forge === "gitea" ? "Gitea" : "GitHub";
}

// defaultOptionText describes the choice of the forge's default token:
// "Default GitHub token (canonical)", or "(none set)".
export function defaultOptionText(tokens: RepoToken[], forge: string): string {
  const def = tokens.find((t) => t.forge === forge && t.default);
  return `Default ${forgeText(forge)} token (${def ? def.label : "none set"})`;
}

// tokenInUseText says which token reads a repository, for the tooltip of its
// Token button: "Token: canonical (GitHub default)", "Token: ops", or why
// none is sent.
export function tokenInUseText(g: Pick<RepoIngest, "origin" | "token_label" | "token_in_use" | "token_default">): string {
  const forge = forgeText(g.origin.kind);
  if (g.token_in_use) {
    return g.token_default ? `Token: ${g.token_in_use} (${forge} default)` : `Token: ${g.token_in_use}`;
  }
  if (g.token_label === NO_TOKEN) return "No token: set to be read without one";
  return `No token: no ${forge} default applies to this repository`;
}
