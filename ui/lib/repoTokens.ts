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

// defaultTokenText names the token a repository on forge uses without a
// label.
export function defaultTokenText(forge: string): string {
  return forge === "gitea" ? "Default (GITEA_TOKEN, for repo.gitea.host)" : "Default (GITHUB_TOKEN)";
}
