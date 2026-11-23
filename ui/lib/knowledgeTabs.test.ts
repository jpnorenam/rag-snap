import { test } from "node:test";
import assert from "node:assert/strict";
import { knowledgeTabHref, knowledgeTabQuery, parseKnowledgeTab, tabForKey } from "./knowledgeTabs";

test("Local is the default tab", () => {
  assert.equal(parseKnowledgeTab(null), "local");
  assert.equal(parseKnowledgeTab(""), "local");
  assert.equal(parseKnowledgeTab("kapa"), "local");
});

test("the Drive tab round-trips through the URL", () => {
  const query = new URLSearchParams(knowledgeTabQuery("drive"));
  assert.equal(query.toString(), "tab=drive");
  assert.equal(parseKnowledgeTab(query.get("tab")), "drive");
  assert.equal(knowledgeTabHref("drive"), "/knowledge/?tab=drive");
});

test("the Local tab keeps the plain URL", () => {
  assert.deepEqual(knowledgeTabQuery("local"), {});
  assert.equal(knowledgeTabHref("local"), "/knowledge/");
});

test("arrow keys wrap, Home and End go to the ends", () => {
  assert.equal(tabForKey("local", "ArrowRight"), "drive");
  assert.equal(tabForKey("drive", "ArrowRight"), "local");
  assert.equal(tabForKey("local", "ArrowLeft"), "drive");
  assert.equal(tabForKey("drive", "Home"), "local");
  assert.equal(tabForKey("local", "End"), "drive");
  assert.equal(tabForKey("local", "Enter"), null);
});
