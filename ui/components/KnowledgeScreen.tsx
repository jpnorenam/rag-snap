"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Header from "@/components/Header";
import KbList from "@/components/knowledge/KbList";
import KbDetail from "@/components/knowledge/KbDetail";
import EngineGate from "@/components/knowledge/EngineGate";
import DriveTab from "@/components/knowledge/DriveTab";
import { errorMessage } from "@/lib/api/envelope";
import { knowledgeInitialized } from "@/lib/api/server";
import ActionIcon from "@/components/common/ActionIcon";
import {
  KNOWLEDGE_TABS,
  KNOWLEDGE_TAB_LABEL,
  knowledgeTabHref,
  parseKnowledgeTab,
  tabForKey,
  type KnowledgeTab,
} from "@/lib/knowledgeTabs";

// Notice is a transient banner shown after a mutation or operation completes.
export interface Notice {
  kind: "positive" | "negative" | "caution";
  message: string;
  // Optional copyable snippet (used to surface engine-init model IDs).
  snippet?: string;
  // Optional list under the message, e.g. each failed source of a refresh.
  details?: string[];
  // Optional link after the message, opened in a new tab (e.g. a published file).
  link?: { href: string; text: string };
}

// NoticeBanner renders a Notice with the sanctioned notification markup.
export function NoticeBanner({ notice, onClose }: { notice: Notice; onClose: () => void }) {
  return (
    <div
      className={`p-notification--${notice.kind}`}
      role={notice.kind === "negative" ? "alert" : "status"}
    >
      <div className="p-notification__content">
        <p className="p-notification__message">{notice.message}</p>
        {notice.link && (
          <p className="p-notification__message">
            <a href={notice.link.href} target="_blank" rel="noopener noreferrer">
              {notice.link.text}
            </a>
          </p>
        )}
        {notice.details && notice.details.length > 0 && (
          <ul className="p-notification__message notice__details">
            {notice.details.map((d) => (
              <li key={d}>{d}</li>
            ))}
          </ul>
        )}
        {notice.snippet && (
          <div className="p-code-snippet u-no-margin--bottom">
            <pre className="p-code-snippet__block">
              <code>{notice.snippet}</code>
            </pre>
          </div>
        )}
      </div>
      <button
        type="button"
        className="p-notification__close"
        aria-label="Close notification"
        onClick={onClose}
      >
        Close
      </button>
    </div>
  );
}

// KnowledgeTabs is the Custom sources / Google Drive tab strip (WAI-ARIA tabs: the arrow
// keys, Home and End move focus and selection; only the selected tab is in
// the Tab order). The selected tab lives in the URL (?tab=).
function KnowledgeTabs({ tab, onSelect }: { tab: KnowledgeTab; onSelect: (t: KnowledgeTab) => void }) {
  const refs = useRef<Partial<Record<KnowledgeTab, HTMLButtonElement | null>>>({});
  return (
    <div className="p-tabs kb-tabs">
      <div className="p-tabs__list" role="tablist" aria-label="Knowledge base sources">
        {KNOWLEDGE_TABS.map((t) => (
          <div className="p-tabs__item" key={t}>
            <button
              type="button"
              role="tab"
              className="p-tabs__link kb-tabs__link"
              id={`kb-tab-${t}`}
              aria-controls={`kb-panel-${t}`}
              aria-selected={tab === t}
              tabIndex={tab === t ? 0 : -1}
              ref={(el) => {
                refs.current[t] = el;
              }}
              onClick={() => onSelect(t)}
              onKeyDown={(e) => {
                const next = tabForKey(t, e.key);
                if (!next) return;
                e.preventDefault();
                onSelect(next);
                refs.current[next]?.focus();
              }}
            >
              <ActionIcon name={t === "drive" ? "drive" : "files"} />
              {KNOWLEDGE_TAB_LABEL[t]}
            </button>
          </div>
        ))}
      </div>
    </div>
  );
}

// KnowledgeScreen is the /knowledge/ section: Custom sources and Google Drive tabs (?tab=), or
// a KB's detail when ?kb=<name> is present (query-param routing for the static
// export), outside the tabs so links into a base keep working. It also owns
// the engine-init gate and the shared notice banner.
export default function KnowledgeScreen() {
  const params = useSearchParams();
  const router = useRouter();
  const kb = params.get("kb");
  const tab = parseKnowledgeTab(params.get("tab"));
  const selectTab = useCallback(
    (t: KnowledgeTab) => router.replace(knowledgeTabHref(t), { scroll: false }),
    [router]
  );

  const [initialized, setInitialized] = useState<boolean | null>(null);
  const [notice, setNotice] = useState<Notice | null>(null);

  const notify = useCallback((n: Notice) => setNotice(n), []);

  const refreshEngine = useCallback(async () => {
    try {
      setInitialized(await knowledgeInitialized());
    } catch {
      // Treat an unknown engine state as initialized so the gate never blocks a
      // reachable-but-quirky daemon; real API errors surface on the list itself.
      setInitialized(true);
    }
  }, []);

  useEffect(() => {
    void refreshEngine();
  }, [refreshEngine]);

  return (
    <>
      <Header title="Knowledge bases" />
      <main className="app-main kb">
        {notice && <NoticeBanner notice={notice} onClose={() => setNotice(null)} />}

        {initialized === false && (
          <EngineGate
            notify={notify}
            onInitialized={() => void refreshEngine()}
          />
        )}

        {kb ? (
          <KbDetail name={kb} notify={notify} />
        ) : (
          <>
            <KnowledgeTabs tab={tab} onSelect={selectTab} />
            <div role="tabpanel" id={`kb-panel-${tab}`} aria-labelledby={`kb-tab-${tab}`} tabIndex={0} className="kb-tabs__panel">
              {tab === "drive" ? (
                <DriveTab notify={notify} />
              ) : (
                <KbList notify={notify} onError={(e) => notify({ kind: "negative", message: errorMessage(e) })} />
              )}
            </div>
          </>
        )}
      </main>
    </>
  );
}
