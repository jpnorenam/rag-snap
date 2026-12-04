"use client";

import { useEffect, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { listRepoTokens, type RepoToken } from "@/lib/api/knowledge";
import { NO_TOKEN, NO_TOKEN_TEXT, defaultOptionText, tokenOptionText, tokensForForge } from "@/lib/repoTokens";

interface Props {
  id: string;
  // forge is the repository's forge: "github" or "gitea".
  forge: string;
  // value is the chosen token label: "" for the forge's default, NO_TOKEN
  // for none, or a stored label.
  value: string;
  onChange: (label: string) => void;
  disabled?: boolean;
  // onTokens receives the daemon's tokens once listed.
  onTokens?: (tokens: RepoToken[]) => void;
}

// RepoTokenSelect chooses which stored repository token reads a repository:
// the forge's default (the starting choice), no token, or a label the daemon
// holds for that forge. It never takes a token value; tokens are added from
// the CLI only.
export default function RepoTokenSelect({ id, forge, value, onChange, disabled, onTokens }: Props) {
  const [tokens, setTokens] = useState<RepoToken[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let live = true;
    listRepoTokens()
      .then((t) => {
        if (!live) return;
        setTokens(t);
        onTokens?.(t);
      })
      .catch((e) => {
        if (!live) return;
        setTokens([]);
        setError(errorMessage(e));
      });
    return () => {
      live = false;
    };
    // Listed once per mount; onTokens is not a dependency.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const options = tokensForForge(tokens ?? [], forge);
  // A label no longer stored (or for another forge) stays shown, so the
  // current setting is never silently replaced.
  const missing = value !== "" && value !== NO_TOKEN && !options.some((t) => t.label === value);

  return (
    <>
      <select id={id} value={value} disabled={disabled || tokens === null} onChange={(e) => onChange(e.target.value)}>
        <option value="">{defaultOptionText(tokens ?? [], forge)}</option>
        <option value={NO_TOKEN}>{NO_TOKEN_TEXT}</option>
        {options.map((t) => (
          <option key={t.label} value={t.label}>
            {tokenOptionText(t)}
          </option>
        ))}
        {missing && <option value={value}>{value} — not stored in the daemon</option>}
      </select>
      {tokens === null ? (
        <p className="p-form-help-text">
          <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Loading tokens…
        </p>
      ) : error ? (
        <p className="p-form-help-text">Could not list the daemon’s tokens: {error}</p>
      ) : options.length === 0 ? (
        <p className="p-form-help-text">
          No {forge === "gitea" ? "Gitea" : "GitHub"} tokens stored. Add one from the CLI:{" "}
          <code>rag-cli.rag k token add &lt;label&gt; {forge === "gitea" ? "--gitea <host>" : "--github"}</code>
        </p>
      ) : (
        <p className="p-form-help-text">
          A token is only sent to the host (and owner) it was added for; the default is not sent
          to a repository outside it. Add more with <code>rag-cli.rag k token add</code>.
        </p>
      )}
    </>
  );
}
