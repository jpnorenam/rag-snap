"use client";

import { useCallback, useState } from "react";
import { useSearchParams } from "next/navigation";
import Header from "@/components/Header";
import { NoticeBanner, type Notice } from "@/components/KnowledgeScreen";
import Spinner from "@/components/common/Spinner";
import TeamList from "@/components/teams/TeamList";
import TeamDetail from "@/components/teams/TeamDetail";
import InstanceRoles from "@/components/teams/InstanceRoles";
import UnassignedKbs from "@/components/teams/UnassignedKbs";
import { useAccess } from "@/lib/useAccess";

// TeamsScreen is the /teams/ section: the team list, or a team's detail when
// ?team=<name> is present. Administrators also get the instance roles and the
// unassigned knowledge bases here. The section exists only with OpenFGA
// authorization (the "teams" API extension).
export default function TeamsScreen() {
  const params = useSearchParams();
  const team = params.get("team");
  const access = useAccess();
  const [notice, setNotice] = useState<Notice | null>(null);
  const notify = useCallback((n: Notice) => setNotice(n), []);
  const admin = access.capabilities.admin;

  return (
    <>
      <Header title="Teams" />
      <main className="app-main kb">
        {notice && <NoticeBanner notice={notice} onClose={() => setNotice(null)} />}

        {!access.loaded && <Spinner label="Loading…" />}

        {access.loaded && !access.teams && (
          <div className="p-notification--information">
            <div className="p-notification__content">
              <h3 className="p-notification__title">Teams are not enabled</h3>
              <p className="p-notification__message">
                Authorization is not configured on this instance, so knowledge bases have no teams
                and only administrators can sign in remotely. Relate the charm to OpenFGA to enable
                teams.
              </p>
            </div>
          </div>
        )}

        {access.loaded && access.teams && team && <TeamDetail key={team} name={team} notify={notify} />}

        {access.loaded && access.teams && !team && (
          <>
            <TeamList
              admin={admin}
              canCreate={access.capabilities.team_creator}
              localAdmin={admin && access.identity?.kind === "local"}
              notify={notify}
            />
            {admin && (
              <>
                <InstanceRoles notify={notify} />
                <UnassignedKbs notify={notify} />
              </>
            )}
          </>
        )}
      </main>
    </>
  );
}
