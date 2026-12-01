import { test } from "node:test";
import assert from "node:assert/strict";
import {
  baseActions,
  baseState,
  originKindLabel,
  reviewIntervalText,
  splitRepoLocation,
  verifiedText,
} from "./kbState";

test("baseState: legacy wins over read-only", () => {
  assert.equal(baseState({}), "writable");
  assert.equal(baseState({ read_only: true }), "read-only");
  assert.equal(baseState({ legacy: true, read_only: true }), "legacy");
});

test("baseActions: legacy can only be deleted", () => {
  assert.deepEqual(baseActions("legacy"), {
    open: false, export: false, delete: true, ingest: false, forget: false, editLabel: false,
  });
});

test("baseActions: read-only can be opened and exported, not changed or deleted", () => {
  const a = baseActions("read-only");
  assert.equal(a.open && a.export, true);
  assert.equal(a.delete || a.ingest || a.forget || a.editLabel, false);
});

test("baseActions: writable allows everything", () => {
  assert.ok(Object.values(baseActions("writable")).every(Boolean));
});

test("originKindLabel names each kind in words", () => {
  assert.equal(originKindLabel({ kind: "upload", location: "a.md" }), "Uploaded file");
  assert.equal(originKindLabel({ kind: "url", location: "https://x" }), "Web page");
  assert.equal(originKindLabel({ kind: "github", location: "o/r:a" }), "GitHub repository");
  assert.equal(originKindLabel({ kind: "gitea", location: "h/o/r:a" }), "Gitea repository");
  assert.equal(originKindLabel(undefined), "Unknown");
});

test("splitRepoLocation splits at the first colon after the host", () => {
  assert.deepEqual(splitRepoLocation("opendev.org/openstack/nova:doc/source/index.rst"), {
    repository: "opendev.org/openstack/nova",
    path: "doc/source/index.rst",
  });
  assert.deepEqual(splitRepoLocation("octocat/Spoon-Knife:a:b.md"), { repository: "octocat/Spoon-Knife", path: "a:b.md" });
  assert.deepEqual(splitRepoLocation("no-path"), { repository: "no-path", path: "" });
  // A Gitea server on a non-default port.
  assert.deepEqual(splitRepoLocation("gitea.local:3000/org/repo:docs/a.md"), {
    repository: "gitea.local:3000/org/repo",
    path: "docs/a.md",
  });
});

test("reviewIntervalText", () => {
  assert.equal(reviewIntervalText(null), "Default");
  assert.equal(reviewIntervalText(undefined), "Default");
  assert.equal(reviewIntervalText(1), "Every 1 day");
  assert.equal(reviewIntervalText(30), "Every 30 days");
});

test("verifiedText", () => {
  const fmt = (t: string) => `<${t}>`;
  assert.equal(verifiedText({ last_verified_at: null, verified_by: "" }, fmt), "Never");
  assert.equal(verifiedText({ last_verified_at: "T", verified_by: "" }, fmt), "<T>");
  assert.equal(verifiedText({ last_verified_at: "T", verified_by: "jessi" }, fmt), "<T> by jessi");
});
