import { test } from "node:test";
import assert from "node:assert/strict";
import { defaultTokenText, tokenOptionText, tokensForForge } from "./repoTokens";
import type { RepoToken } from "./api/knowledge";

const tok = (label: string, forge: "github" | "gitea", host: string, owner?: string): RepoToken => ({
  label,
  forge,
  host,
  owner,
  last4: "abcd",
  added_at: "2026-12-03 10:00:00",
});

test("only tokens for the selected forge are offered, by label", () => {
  const all = [tok("work", "gitea", "git.example.com"), tok("mine", "github", "github.com"), tok("canonical", "github", "github.com", "canonical")];
  assert.deepEqual(
    tokensForForge(all, "github").map((t) => t.label),
    ["canonical", "mine"]
  );
  assert.deepEqual(tokensForForge(all, "gitea").map((t) => t.label), ["work"]);
  assert.deepEqual(tokensForForge([], "github"), []);
});

test("a token's choice names where it may be sent", () => {
  assert.equal(tokenOptionText(tok("canonical", "github", "github.com", "canonical")), "canonical — github.com (owner canonical)");
  assert.equal(tokenOptionText(tok("work", "gitea", "git.example.com:3000")), "work — git.example.com:3000");
  assert.match(defaultTokenText("gitea"), /GITEA_TOKEN/);
  assert.match(defaultTokenText("github"), /GITHUB_TOKEN/);
});
