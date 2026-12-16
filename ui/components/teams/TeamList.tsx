"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import type { Notice } from "@/components/KnowledgeScreen";
import CreateTeamModal from "@/components/teams/CreateTeamModal";
import EmptyState from "@/components/common/EmptyState";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { listTeams, type Team } from "@/lib/api/teams";

interface Props {
  admin: boolean;
  // canCreate is the team_creator capability (always true for administrators).
  canCreate: boolean;
  // localAdmin must name maintainers when creating a team.
  localAdmin: boolean;
  notify: (n: Notice) => void;
}

// roleOf names the caller's strongest role on a team.
function roleOf(team: Team, admin: boolean): string {
  if (admin) return "Administrator";
  if (team.access.maintain) return "Maintainer";
  if (team.access.curate) return "Curator";
  return "Member";
}

// TeamList lists the caller's teams (every team for administrators) with their
// role, and creates teams for team creators.
export default function TeamList({ admin, canCreate, localAdmin, notify }: Props) {
  const [teams, setTeams] = useState<Team[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [showCreate, setShowCreate] = useState(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setTeams(await listTeams());
    } catch (e) {
      setTeams(null);
      setLoadError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const createButton = canCreate && (
    <button type="button" className="p-button--positive u-no-margin--bottom" onClick={() => setShowCreate(true)}>
      Create team
    </button>
  );

  return (
    <section aria-labelledby="teams-heading">
      <div className="kb__header">
        <div>
          <h2 id="teams-heading" className="p-heading--4 u-no-margin--bottom">
            {admin ? "All teams" : "Your teams"}
          </h2>
          <p className="kb__intro u-text--muted u-no-margin--bottom">
            Teams own knowledge bases. Maintainers manage a team&rsquo;s bases and grants, curators
            edit its bases, and members search and chat with them.
          </p>
        </div>
        <div className="kb__actions">{createButton}</div>
      </div>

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

      {!teams && !loadError && <Spinner label="Loading teams…" />}

      {teams && teams.length === 0 && (
        <EmptyState
          headline={admin ? "No teams yet." : "You are not in a team yet."}
          guidance={
            canCreate
              ? "Create a team, then grant its roles to groups from your identity provider."
              : "Ask a team maintainer to add you, or an administrator for the team creator role."
          }
          action={createButton || undefined}
        />
      )}

      {teams && teams.length > 0 && (
        <div className="kb__table-wrap">
          <table aria-label="Teams">
            <thead>
              <tr>
                <th>Name</th>
                <th>Your role</th>
                <th className="u-align--right kb__actions-col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {teams.map((t) => (
                <tr key={t.name}>
                  <td>
                    <Link href={{ pathname: "/teams/", query: { team: t.name } }}>{t.name}</Link>
                  </td>
                  <td>{roleOf(t, admin)}</td>
                  <td className="u-align--right kb__actions-col">
                    <div className="kb-actions-cell">
                      <Link
                        className="p-button--base kb-action u-no-margin--bottom"
                        href={{ pathname: "/teams/", query: { team: t.name } }}
                      >
                        Open
                      </Link>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {showCreate && (
        <CreateTeamModal
          requireMaintainers={localAdmin}
          onCreated={(name) => {
            setShowCreate(false);
            notify({ kind: "positive", message: `Team “${name}” created.` });
            void load();
          }}
          onClose={() => setShowCreate(false)}
        />
      )}
    </section>
  );
}
