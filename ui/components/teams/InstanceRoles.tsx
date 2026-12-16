"use client";

import { useCallback, useEffect, useState } from "react";
import type { Notice } from "@/components/KnowledgeScreen";
import GrantModal from "@/components/common/GrantModal";
import GrantsTable from "@/components/common/GrantsTable";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { addInstanceGrant, listInstanceGrants, removeInstanceGrant, type Grant } from "@/lib/api/teams";
import { describeSubject, relationName } from "@/lib/access";

interface Props {
  notify: (n: Notice) => void;
}

// InstanceRoles lists and edits the instance-wide roles (team creator, RFP
// answerer, prompt editor). Administrators only.
export default function InstanceRoles({ notify }: Props) {
  const [grants, setGrants] = useState<Grant[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [showGrant, setShowGrant] = useState(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setGrants(await listInstanceGrants());
    } catch (e) {
      setGrants(null);
      setLoadError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <section className="access" aria-labelledby="instance-roles-heading">
      <div className="access__header">
        <h2 id="instance-roles-heading" className="p-heading--4 u-no-margin--bottom">
          Instance roles
        </h2>
        <button type="button" className="p-button u-no-margin--bottom" onClick={() => setShowGrant(true)}>
          Grant role
        </button>
      </div>
      <p className="u-text--muted p-text--small">
        Roles across the whole instance. Administrators, named by the charm&rsquo;s admin groups, hold
        all of them.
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

      {!grants && !loadError && <Spinner label="Loading instance roles…" />}

      {grants && grants.length === 0 && (
        <p className="u-text--muted p-text--small">No instance roles granted: only administrators can create teams, run answer batches or edit prompts.</p>
      )}

      {grants && grants.length > 0 && (
        <GrantsTable
          label="Instance roles"
          object="this instance"
          grants={grants}
          canRevoke
          onRevoke={removeInstanceGrant}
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

      {showGrant && (
        <GrantModal
          title="Grant an instance role"
          relations={["team_creator", "rfp_answerer", "prompt_editor"]}
          onSubmit={addInstanceGrant}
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
