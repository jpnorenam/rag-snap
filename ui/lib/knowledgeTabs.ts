// The Knowledge page's tabs and how they round-trip through the URL. Pure so
// it can be tested without rendering.

export type KnowledgeTab = "local" | "drive";

export const KNOWLEDGE_TABS: readonly KnowledgeTab[] = ["local", "drive"];

export const KNOWLEDGE_TAB_LABEL: Record<KnowledgeTab, string> = {
  local: "Custom sources",
  drive: "Google Drive",
};

// parseKnowledgeTab reads ?tab=; anything but a known tab is Local.
export function parseKnowledgeTab(value: string | null | undefined): KnowledgeTab {
  return KNOWLEDGE_TABS.includes(value as KnowledgeTab) ? (value as KnowledgeTab) : "local";
}

// knowledgeTabQuery is the query for a tab: Local, the default, has none, so
// /knowledge/ stays the canonical URL of the list.
export function knowledgeTabQuery(tab: KnowledgeTab): Record<string, string> {
  return tab === "local" ? {} : { tab };
}

// knowledgeTabHref is the link to a tab.
export function knowledgeTabHref(tab: KnowledgeTab): string {
  return tab === "local" ? "/knowledge/" : `/knowledge/?tab=${tab}`;
}

// tabForKey is the tab a key moves to from current (WAI-ARIA tabs: the arrow
// keys wrap, Home and End go to the ends), or null for any other key.
export function tabForKey(current: KnowledgeTab, key: string): KnowledgeTab | null {
  const i = KNOWLEDGE_TABS.indexOf(current);
  const n = KNOWLEDGE_TABS.length;
  switch (key) {
    case "ArrowRight":
      return KNOWLEDGE_TABS[(i + 1) % n];
    case "ArrowLeft":
      return KNOWLEDGE_TABS[(i - 1 + n) % n];
    case "Home":
      return KNOWLEDGE_TABS[0];
    case "End":
      return KNOWLEDGE_TABS[n - 1];
    default:
      return null;
  }
}
