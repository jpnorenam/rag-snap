import { test } from "node:test";
import assert from "node:assert/strict";
import { formatSize, publishedText, rememberedFolder, rememberFolder, uploadProgressText } from "./publish";

const report = (removed: number, size = 12_400_000) => ({
  base: "docs",
  file: { id: "f", name: "docs-export.tar.gz", size, web_link: "https://drive/f" },
  folder_id: "folder",
  removed,
});

test("sizes read in decimal units", () => {
  assert.equal(formatSize(940), "940 B");
  assert.equal(formatSize(4_788), "4.8 kB");
  assert.equal(formatSize(12_400_000), "12.4 MB");
});

test("the end of a publish reads as one sentence", () => {
  assert.equal(publishedText(report(0)), "Published docs-export.tar.gz (12.4 MB) to Drive.");
  assert.equal(publishedText(report(1)), "Published docs-export.tar.gz (12.4 MB) to Drive; 1 older upload moved to the trash.");
  assert.equal(publishedText(report(3, 940)), "Published docs-export.tar.gz (940 B) to Drive; 3 older uploads moved to the trash.");
});

test("upload progress shows once the size is known", () => {
  assert.equal(uploadProgressText(0, 0), null);
  assert.equal(uploadProgressText(3_100_000, 12_400_000), "Uploading 3.1 MB of 12.4 MB");
});

test("without browser storage the folder is simply not remembered", () => {
  // node has no localStorage: the helpers must not throw.
  rememberFolder("docs", "https://drive.google.com/drive/folders/x");
  assert.equal(rememberedFolder("docs"), "");
});
