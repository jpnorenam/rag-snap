// How publishing to Drive reads in the UI: the end-of-publish message, the
// folder remembered per base, and upload progress. Pure (apart from guarded
// browser storage) so it can be tested without rendering.

import type { PublishReport } from "@/lib/api/knowledge";

// formatSize is a byte count in decimal units: "940 B", "12.4 MB".
export function formatSize(n: number): string {
  if (n < 1000) return `${n} B`;
  const units = ["kB", "MB", "GB", "TB"];
  let v = n / 1000;
  let i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v.toFixed(1)} ${units[i]}`;
}

// publishedText is the notification for a finished publish:
// "Published docs-export.tar.gz (12.4 MB) to Drive; 1 older upload moved to the trash."
export function publishedText(r: PublishReport): string {
  const removed =
    r.removed === 0 ? "" : `; ${r.removed} older upload${r.removed === 1 ? "" : "s"} moved to the trash`;
  return `Published ${r.file.name} (${formatSize(r.file.size)}) to Drive${removed}.`;
}

// uploadProgressText is the in-flight label: "Uploading 3.1 MB of 12.4 MB".
export function uploadProgressText(done: number, total: number): string | null {
  if (!total) return null;
  return `Uploading ${formatSize(done)} of ${formatSize(total)}`;
}

const FOLDER_KEY = "publishFolders";

// rememberedFolder is the folder link last used to publish base in this
// browser, or "". Storage can be unavailable; that only loses the default.
export function rememberedFolder(base: string): string {
  try {
    const all = JSON.parse(localStorage.getItem(FOLDER_KEY) ?? "{}") as Record<string, string>;
    return typeof all[base] === "string" ? all[base] : "";
  } catch {
    return "";
  }
}

// rememberFolder records the folder link used to publish base.
export function rememberFolder(base: string, url: string): void {
  try {
    const all = JSON.parse(localStorage.getItem(FOLDER_KEY) ?? "{}") as Record<string, string>;
    all[base] = url;
    localStorage.setItem(FOLDER_KEY, JSON.stringify(all));
  } catch {
    // A convenience only.
  }
}
