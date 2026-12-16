"use client";

import { useState } from "react";
import ConfirmModal from "@/components/common/ConfirmModal";
import { errorMessage } from "@/lib/api/envelope";
import type { Grant } from "@/lib/api/teams";
import { describeSubject, relationName } from "@/lib/access";

interface Props {
  // label is the table's accessible name ("Grants on team docs").
  label: string;
  // object names what the grants are on, for the revoke confirmation.
  object: string;
  grants: Grant[];
  // canRevoke shows the Revoke action; the daemon still enforces it.
  canRevoke: boolean;
  onRevoke: (grant: Grant) => Promise<void>;
  onRevoked: (grant: Grant) => void;
  notifyError: (message: string) => void;
}

// GrantsTable lists direct grants (role, subject) with a Revoke action behind
// a plain confirm modal naming the grant.
export default function GrantsTable({ label, object, grants, canRevoke, onRevoke, onRevoked, notifyError }: Props) {
  const [target, setTarget] = useState<Grant | null>(null);
  const [busy, setBusy] = useState(false);

  const revoke = async () => {
    if (!target) return;
    setBusy(true);
    try {
      await onRevoke(target);
      onRevoked(target);
      setTarget(null);
    } catch (e) {
      notifyError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="kb__table-wrap">
        <table aria-label={label}>
          <thead>
            <tr>
              <th>Role</th>
              <th>Subject</th>
              {canRevoke && <th className="u-align--right kb__actions-col">Actions</th>}
            </tr>
          </thead>
          <tbody>
            {grants.map((g) => (
              <tr key={`${g.relation}|${g.subject}`}>
                <td>{relationName(g.relation)}</td>
                <td>
                  {describeSubject(g.subject)}
                  {g.subject !== "*" && (
                    <span className="u-text--muted p-text--small access__subject"> {g.subject}</span>
                  )}
                </td>
                {canRevoke && (
                  <td className="u-align--right kb__actions-col">
                    <div className="kb-actions-cell">
                      <button
                        type="button"
                        className="p-button--base kb-action kb-action--danger u-no-margin--bottom"
                        aria-label={`Revoke ${relationName(g.relation)} from ${describeSubject(g.subject)}`}
                        onClick={() => setTarget(g)}
                      >
                        Revoke
                      </button>
                    </div>
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {target && (
        <ConfirmModal
          title="Revoke role"
          confirmLabel="Revoke role"
          destructive
          busy={busy}
          onConfirm={() => void revoke()}
          onClose={() => setTarget(null)}
        >
          <p>
            Removes the <strong>{relationName(target.relation)}</strong> role on <strong>{object}</strong> from{" "}
            <strong>{describeSubject(target.subject)}</strong>. Access ends on their next request.
          </p>
        </ConfirmModal>
      )}
    </>
  );
}
