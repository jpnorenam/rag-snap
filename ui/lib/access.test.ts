import { test } from "node:test";
import assert from "node:assert/strict";
import { canEdit, canManage, capabilitiesOf, describeSubject, TEAM_NAME, validateSubject } from "./access";

test("absent access flags mean unrestricted", () => {
  assert.equal(canEdit(undefined), true);
  assert.equal(canManage(undefined), true);
  assert.equal(capabilitiesOf(null).rfp_answerer, true);
});

test("reported access flags are followed", () => {
  assert.equal(canEdit({ view: true, edit: false, manage: false }), false);
  assert.equal(canManage({ view: true, edit: true, manage: false }), false);
  const caps = { admin: false, team_creator: false, rfp_answerer: true, prompt_editor: false };
  assert.deepEqual(capabilitiesOf({ method: "oidc", kind: "oidc", admin: false, capabilities: caps }), caps);
});

test("validateSubject accepts the forms a relation allows", () => {
  assert.equal(validateSubject("viewer", "*"), null);
  assert.equal(validateSubject("editor", "team:support"), null);
  assert.equal(validateSubject("curator", "group:rag-docs"), null);
  assert.equal(validateSubject("maintainer", "user:abc-123"), null);
});

test("validateSubject rejects forms the daemon would refuse", () => {
  assert.match(validateSubject("editor", "*") ?? "", /everyone/);
  assert.match(validateSubject("curator", "team:support") ?? "", /accepts/);
  assert.match(validateSubject("viewer", "rag-docs") ?? "", /Use/);
  assert.match(validateSubject("viewer", "group:") ?? "", /Use/);
  assert.match(validateSubject("viewer", " ") ?? "", /Enter/);
});

test("describeSubject names each form", () => {
  assert.equal(describeSubject("*"), "Everyone");
  assert.equal(describeSubject("group:rag-docs"), "Group rag-docs");
  assert.equal(describeSubject("team:docs"), "Team docs");
  assert.equal(describeSubject("user:a:b"), "User a:b");
});

test("TEAM_NAME mirrors the daemon rule", () => {
  assert.equal(TEAM_NAME.test("docs"), true);
  assert.equal(TEAM_NAME.test("d"), false);
  assert.equal(TEAM_NAME.test("-docs"), false);
  assert.equal(TEAM_NAME.test("Docs"), false);
});
