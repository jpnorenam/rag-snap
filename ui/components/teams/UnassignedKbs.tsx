"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import type { Notice } from "@/components/KnowledgeScreen";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { listKnowledge, setKnowledgeTeam, type KnowledgeBase } from "@/lib/api/knowledge";
import { listTeams, type Team } from "@/lib/api/teams";

interface Props {
  notify: (n: Notice) => void;
}

// UnassignedKbs lists the knowledge bases with no owning team (created before
// authorization was enabled, or by an administrator without a team) and
// assigns each to a team. Administrators only.
export default function UnassignedKbs({ notify }: Props) {
  const [bases, setBases] = useState<KnowledgeBase[] | null>(null);
  const [teams, setTeams] = useState<Team[]>([]);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [choice, setChoice] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      const [all, t] = await Promise.all([listKnowledge(), listTeams()]);
      setBases(all.filter((b) => !b.team));
      setTeams(t);
    } catch (e) {
      setBases(null);
      setLoadError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const assign = async (name: string) => {
    const team = choice[name];
    if (!team) return;
    setBusy(name);
    try {
      await setKnowledgeTeam(name, team);
      notify({ kind: "positive", message: `Assigned “${name}” to team ${team}.` });
      setBases((list) => (list ? list.filter((b) => b.name !== name) : list));
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setBusy(null);
    }
  };

  return (
    <section className="access" aria-labelledby="unassigned-heading">
      <h2 id="unassigned-heading" className="p-heading--4">
        Unassigned knowledge bases
      </h2>
      <p className="u-text--muted p-text--small">
        Bases without a team are visible to administrators only. Assign each to the team that
        should own it; its maintainers then manage it.
      </p>

      {loadError && (
        <div className="p-notification--negative" role="alert">
          <div className="p-notification__content">
            <p className="p-notification__message">{loadError}</p>
            <button type="button" className="p-button u-no-margin--bottom" onClick={() => void load()}>
              Retry
            </button>
          </div>
        </div>
      )}

      {!bases && !loadError && <Spinner label="Loading knowledge bases…" />}

      {bases && bases.length === 0 && (
        <p className="u-text--muted p-text--small">Every knowledge base belongs to a team.</p>
      )}

      {bases && bases.length > 0 && teams.length === 0 && (
        <div className="p-notification--information">
          <div className="p-notification__content">
            <p className="p-notification__message">Create a team first, then assign these bases to it.</p>
          </div>
        </div>
      )}

      {bases && bases.length > 0 && (
        <div className="kb__table-wrap">
          <table aria-label="Unassigned knowledge bases">
            <thead>
              <tr>
                <th>Name</th>
                <th className="u-align--right">Sources</th>
                <th>Team</th>
                <th className="u-align--right kb__actions-col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {bases.map((b) => (
                <tr key={b.name}>
                  <td>
                    <Link href={{ pathname: "/knowledge/", query: { kb: b.name } }}>{b.name}</Link>
                  </td>
                  <td className="u-align--right">{b.source_count}</td>
                  <td>
                    <select
                      className="u-no-margin--bottom"
                      aria-label={`Team for ${b.name}`}
                      value={choice[b.name] ?? ""}
                      disabled={teams.length === 0 || busy !== null}
                      onChange={(e) => setChoice((c) => ({ ...c, [b.name]: e.target.value }))}
                    >
                      <option value="">Choose a team</option>
                      {teams.map((t) => (
                        <option key={t.name} value={t.name}>
                          {t.name}
                        </option>
                      ))}
                    </select>
                  </td>
                  <td className="u-align--right kb__actions-col">
                    <div className="kb-actions-cell">
                      <button
                        type="button"
                        className="p-button kb-action u-no-margin--bottom"
                        disabled={!choice[b.name] || busy !== null}
                        aria-label={`Assign ${b.name} to the chosen team`}
                        onClick={() => void assign(b.name)}
                      >
                        {busy === b.name ? "Assigning…" : "Assign"}
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
