"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import type { Notice } from "@/components/KnowledgeScreen";
import GrantModal from "@/components/common/GrantModal";
import GrantsTable from "@/components/common/GrantsTable";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import {
  addKnowledgeGrant,
  getKnowledgeGrants,
  removeKnowledgeGrant,
  type KnowledgeGrants,
} from "@/lib/api/teams";
import { describeSubject, relationName } from "@/lib/access";

interface Props {
  name: string;
  // canManage shows the grant and revoke actions (manager on the base).
  canManage: boolean;
  notify: (n: Notice) => void;
}

// AccessPanel is the knowledge base's Access section: the owning team, the
// access inherited from the team's roles, and the direct grants. Render it only
// when teams are enabled.
export default function AccessPanel({ name, canManage, notify }: Props) {
  const [grants, setGrants] = useState<KnowledgeGrants | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [showGrant, setShowGrant] = useState(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setGrants(await getKnowledgeGrants(name));
    } catch (e) {
      setGrants(null);
      setLoadError(errorMessage(e));
    }
  }, [name]);

  useEffect(() => {
    void load();
  }, [load]);

  const team = grants?.team ?? null;

  return (
    <section className="access" aria-labelledby="kb-access-heading">
      <div className="access__header">
        <h3 id="kb-access-heading" className="p-heading--4 u-no-margin--bottom">
          Access
        </h3>
        {canManage && grants && (
          <button type="button" className="p-button u-no-margin--bottom" onClick={() => setShowGrant(true)}>
            Grant access
          </button>
        )}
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

      {!grants && !loadError && <Spinner label="Loading access…" />}

      {grants && (
        <>
          <p className="u-text--muted p-text--small">
            {team ? (
              <>
                Owned by team{" "}
                <Link href={{ pathname: "/teams/", query: { team } }}>{team}</Link>. Its maintainers,
                curators and members get access automatically.
              </>
            ) : (
              <>
                Not assigned to a team: only administrators and the direct grants below can reach it.
                An administrator can assign it from the Teams page.
              </>
            )}
          </p>

          {grants.inherited.length > 0 && (
            <div className="kb__table-wrap">
              <table aria-label={`Access to ${name} inherited from its team`}>
                <thead>
                  <tr>
                    <th>Role</th>
                    <th>Inherited by</th>
                  </tr>
                </thead>
                <tbody>
                  {grants.inherited.map((g) => (
                    <tr key={`${g.relation}|${g.via}`}>
                      <td>{relationName(g.relation)}</td>
                      <td>
                        {relationName(g.via)}s of {describeSubject(g.subject).toLowerCase()}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <h4 className="access__subheading">Direct grants</h4>
          {grants.direct.length === 0 ? (
            <p className="u-text--muted p-text--small">
              No direct grants.{" "}
              {canManage
                ? "Grant viewer or editor to a group, a user, another team or everyone."
                : "A manager of this base can add them."}
            </p>
          ) : (
            <GrantsTable
              label={`Direct grants on ${name}`}
              object={name}
              grants={grants.direct}
              canRevoke={canManage}
              onRevoke={(g) => removeKnowledgeGrant(name, g)}
              onRevoked={(g) => {
                notify({
                  kind: "positive",
                  message: `Revoked ${relationName(g.relation).toLowerCase()} from ${describeSubject(g.subject)}.`,
                });
                void load();
              }}
              notifyError={(message) => notify({ kind: "negative", message })}
            />
          )}
        </>
      )}

      {showGrant && (
        <GrantModal
          title={`Grant access to ${name}`}
          relations={["viewer", "editor"]}
          onSubmit={(g) => addKnowledgeGrant(name, g)}
          onGranted={(g) => {
            setShowGrant(false);
            notify({
              kind: "positive",
              message: `Granted ${relationName(g.relation).toLowerCase()} to ${describeSubject(g.subject)}.`,
            });
            void load();
          }}
          onClose={() => setShowGrant(false)}
        />
      )}
    </section>
  );
}
