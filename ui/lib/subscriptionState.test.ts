import { test } from "node:test";
import assert from "node:assert/strict";
import {
  archiveStem,
  baseWarnings,
  checkResultText,
  chipSuffixText,
  groupByFolder,
  isDriveFolderUrl,
  newestByName,
  subscriptionOpName,
  subscriptionStateText,
  warnState,
  withRunningSyncs,
} from "./subscriptionState";

test("states and check results read in words", () => {
  assert.equal(subscriptionStateText("synced"), "Synced");
  assert.equal(subscriptionStateText("syncing"), "Syncing");
  assert.equal(subscriptionStateText("failed"), "Sync failed");
  assert.equal(checkResultText("update_available"), "Update available");
  assert.equal(checkResultText("archive_missing"), "Archive missing");
  assert.equal(checkResultText(undefined), "Not checked");
});

test("only syncing and failed subscriptions warn", () => {
  assert.equal(warnState(undefined), null);
  assert.equal(warnState({ state: "synced" }), null);
  assert.equal(warnState({ state: "syncing" }), "syncing");
  assert.equal(warnState({ state: "failed" }), "failed");
  assert.equal(chipSuffixText("syncing"), "syncing");
  assert.equal(chipSuffixText("failed"), "sync failed");
});

test("warnings cover the selected bases only, in selection order", () => {
  const bases = [
    { name: "lxd", subscription: { state: "failed" as const, synced_at: "2026-11-19 10:00:00" } },
    { name: "maas", subscription: { state: "syncing" as const } },
    { name: "docs" },
    { name: "juju", subscription: { state: "synced" as const } },
  ];
  assert.deepEqual(baseWarnings(["maas", "docs", "juju", "lxd"], bases), [
    { name: "maas", state: "syncing", syncedAt: undefined },
    { name: "lxd", state: "failed", syncedAt: "2026-11-19 10:00:00" },
  ]);
  assert.deepEqual(baseWarnings(["gone"], bases), []);
});

test("archive names subscribe under their stem", () => {
  assert.equal(archiveStem("lxd-export.tar.gz"), "lxd");
  assert.equal(archiveStem("notes.tgz"), "notes");
  assert.equal(archiveStem("plain.tar.gz"), "plain");
});

test("a folder offers each archive name once, its newest upload", () => {
  const older = { id: "a", name: "x-export.tar.gz", size: 1, created: "2026-11-19T18:30:58Z", modified: "2026-11-19T18:27:18Z" };
  const newer = { id: "b", name: "x-export.tar.gz", size: 1, created: "2026-11-20T16:34:10Z", modified: "2026-11-20T16:34:18Z" };
  // Re-uploaded later with an old modified time: created wins.
  const reup = { id: "c", name: "y-export.tar.gz", size: 1, created: "2026-11-20T17:16:33Z", modified: "2026-11-20T16:29:24Z" };
  const first = { id: "d", name: "y-export.tar.gz", size: 1, created: "2026-11-20T16:33:00Z", modified: "2026-11-20T16:33:00Z" };
  assert.deepEqual(newestByName([newer, reup, older, first]).map((a) => a.id), ["b", "c"]);
});

test("only folder links are accepted", () => {
  assert.ok(isDriveFolderUrl("https://drive.google.com/drive/folders/1HQng08XZV5taqTGscE_z4CNnQ22Nbao8"));
  assert.ok(isDriveFolderUrl("https://drive.google.com/drive/u/0/folders/abc_D-1"));
  assert.ok(!isDriveFolderUrl("https://drive.google.com/file/d/abc/view"));
  assert.ok(!isDriveFolderUrl("https://example.com/folders/abc"));
});

test("a running sync operation names its subscription", () => {
  assert.equal(subscriptionOpName({ "knowledge-subscriptions": ["/1.0/knowledge-subscriptions/maas%20sub"] }), "maas sub");
  assert.equal(subscriptionOpName({ knowledge: ["/1.0/knowledge/maas"] }), null);
  assert.equal(subscriptionOpName(undefined), null);
});

test("a base with a running sync shows as syncing before its record says so", () => {
  const bases = [
    { name: "maas", subscription: { state: "synced" as const, synced_at: "2026-11-19 10:00:00" } },
    { name: "docs" },
  ];
  const shown = withRunningSyncs(bases, ["maas", "docs"]);
  assert.equal(shown[0].subscription?.state, "syncing");
  assert.equal(shown[0].subscription?.synced_at, "2026-11-19 10:00:00");
  assert.equal(shown[1].subscription, undefined, "an unsubscribed base is left alone");
  assert.equal(withRunningSyncs(bases, []), bases);
  assert.equal(bases[0].subscription?.state, "synced", "the input is not changed");
});

test("subscriptions group by folder, named folders first", () => {
  const sub = (name: string, folder_id: string, folder_name?: string) => ({
    name, folder_id, folder_name, folder_url: `https://drive.google.com/drive/folders/${folder_id}`,
  });
  const groups = groupByFolder([
    sub("maas", "general1234567", "General"),
    sub("partner", "abcdefghijkl"),
    sub("lxd", "general1234567", "General"),
    sub("juju", "specific", "Canonical specific"),
  ]);
  assert.deepEqual(
    groups.map((g) => [g.label, g.subs.map((s) => s.name)]),
    [
      ["Canonical specific", ["juju"]],
      ["General", ["lxd", "maas"]],
      ["Drive folder abcdefgh…", ["partner"]],
    ]
  );
  assert.equal(groups[1].folderUrl, "https://drive.google.com/drive/folders/general1234567");
});
