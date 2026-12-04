import { test } from "node:test";
import assert from "node:assert/strict";
import { NO_TOKEN, NO_TOKEN_TEXT, defaultOptionText, tokenInUseText, tokenOptionText, tokensForForge } from "./repoTokens";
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
  assert.doesNotMatch(NO_TOKEN_TEXT, /_TOKEN/);
});

test("the default choice names the forge's default token, if any", () => {
  const all = [tok("mine", "github", "github.com"), { ...tok("canonical", "github", "github.com"), default: true }];
  assert.equal(defaultOptionText(all, "github"), "Default GitHub token (canonical)");
  assert.equal(defaultOptionText(all, "gitea"), "Default Gitea token (none set)");
});

test("the token in use reads naturally", () => {
  const origin = { kind: "github", location: "github.com/canonical/maas" };
  assert.equal(tokenInUseText({ origin, token_in_use: "canonical", token_default: true }), "Token: canonical (GitHub default)");
  assert.equal(tokenInUseText({ origin, token_label: "mine", token_in_use: "mine" }), "Token: mine");
  assert.equal(tokenInUseText({ origin, token_label: NO_TOKEN }), "No token: set to be read without one");
  assert.equal(tokenInUseText({ origin }), "No token: no GitHub default applies to this repository");
});
