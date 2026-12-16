"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import type { Notice } from "@/components/KnowledgeScreen";
import ConfirmModal from "@/components/common/ConfirmModal";
import GrantModal from "@/components/common/GrantModal";
import GrantsTable from "@/components/common/GrantsTable";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { addTeamGrant, deleteTeam, getTeam, removeTeamGrant, type TeamDetail as Detail } from "@/lib/api/teams";
import { describeSubject, relationName } from "@/lib/access";

interface Props {
  name: string;
  notify: (n: Notice) => void;
}

// TeamDetail shows one team: its role grants and the knowledge bases it owns.
// Maintainers grant and revoke roles and delete the team once it owns no bases.
export default function TeamDetail({ name, notify }: Props) {
  const router = useRouter();
  const [team, setTeam] = useState<Detail | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [showGrant, setShowGrant] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setTeam(await getTeam(name));
    } catch (e) {
      setTeam(null);
      setLoadError(errorMessage(e));
    }
  }, [name]);

  useEffect(() => {
    void load();
  }, [load]);

  const onDelete = async () => {
    setDeleting(true);
    try {
      await deleteTeam(name);
      notify({ kind: "positive", message: `Team “${name}” deleted.` });
      router.push("/teams/");
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
      setDeleting(false);
      setConfirmDelete(false);
    }
  };

  const maintain = team?.access.maintain ?? false;
  const owned = team?.knowledge_bases ?? [];

  return (
    <>
      <div className="kb-detail__breadcrumb">
        <Link className="p-button--base u-no-margin--bottom" href="/teams/">
          ← Teams
        </Link>
      </div>

      <div className="kb__header">
        <div className="kb-detail__heading">
          <h2 className="u-no-margin--bottom">{name}</h2>
          {team && (
            <p className="u-text--muted p-text--small u-no-margin--bottom">
              {owned.length} knowledge base{owned.length === 1 ? "" : "s"} · {team.grants.length} grant
              {team.grants.length === 1 ? "" : "s"}
            </p>
          )}
        </div>
        {maintain && (
          <div className="kb__actions">
            <button type="button" className="p-button u-no-margin--bottom" onClick={() => setShowGrant(true)}>
              Grant role
            </button>
            <button
              type="button"
              className="p-button--base kb-action--danger u-no-margin--bottom"
              disabled={owned.length > 0}
              aria-describedby={owned.length > 0 ? "team-delete-reason" : undefined}
              onClick={() => setConfirmDelete(true)}
            >
              Delete team
            </button>
          </div>
        )}
      </div>

      {maintain && owned.length > 0 && (
        <p id="team-delete-reason" className="u-text--muted p-text--small">
          A team that owns knowledge bases cannot be deleted. Delete its bases, or ask an
          administrator to move them, first.
        </p>
      )}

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

      {!team && !loadError && <Spinner label="Loading team…" />}

      {team && (
        <>
          <section className="access" aria-labelledby="team-grants-heading">
            <h3 id="team-grants-heading" className="p-heading--4">
              Roles
            </h3>
            {team.grants.length === 0 ? (
              <p className="u-text--muted p-text--small">No roles granted.</p>
            ) : (
              <GrantsTable
                label={`Roles on team ${name}`}
                object={`team ${name}`}
                grants={team.grants}
                canRevoke={maintain}
                onRevoke={(g) => removeTeamGrant(name, g)}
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
          </section>

          <section className="access" aria-labelledby="team-kbs-heading">
            <h3 id="team-kbs-heading" className="p-heading--4">
              Knowledge bases
            </h3>
            {owned.length === 0 ? (
              <p className="u-text--muted p-text--small">
                This team owns no knowledge bases. Its maintainers can create one from the Knowledge
                bases page, or with <code>rag-cli.rag k create &lt;name&gt; --team {name}</code>.
              </p>
            ) : (
              <ul className="team-detail__bases">
                {owned.map((kb) => (
                  <li key={kb}>
                    <Link href={{ pathname: "/knowledge/", query: { kb } }}>{kb}</Link>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </>
      )}

      {showGrant && (
        <GrantModal
          title={`Grant a role on ${name}`}
          relations={["member", "curator", "maintainer"]}
          onSubmit={(g) => addTeamGrant(name, g)}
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

      {confirmDelete && (
        <ConfirmModal
          title="Delete team"
          confirmLabel="Delete team"
          destructive
          busy={deleting}
          onConfirm={() => void onDelete()}
          onClose={() => setConfirmDelete(false)}
        >
          <p>
            Deletes team <strong>{name}</strong> and every role granted on it. Grants that name the
            team elsewhere are removed too.
          </p>
        </ConfirmModal>
      )}
    </>
  );
}
