"use client";

import { useEffect, useId, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { listTeams, type Team } from "@/lib/api/teams";

interface Props {
  value: string;
  onChange: (team: string) => void;
  // admin allows "no team" (a base only administrators can see) and offers
  // every team; everyone else picks one of the teams they maintain.
  admin: boolean;
  // error is a validation message from the enclosing form.
  error?: string | null;
  // onAvailable reports whether the caller has any team to choose, so the
  // form can disable its submit.
  onAvailable?: (available: boolean) => void;
}

// TeamSelect picks the team that will own a new or imported knowledge base.
// Render it only when teams are enabled (useAccess().teams).
export default function TeamSelect({ value, onChange, admin, error, onAvailable }: Props) {
  const id = useId();
  const [teams, setTeams] = useState<Team[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    listTeams()
      .then((all) => {
        if (cancelled) return;
        const usable = admin ? all : all.filter((t) => t.access.maintain);
        setTeams(usable);
        onAvailable?.(admin || usable.length > 0);
        // Preselect the only choice a non-admin has.
        if (!admin && usable.length === 1 && !value) onChange(usable[0].name);
      })
      .catch((e) => {
        if (cancelled) return;
        setLoadError(errorMessage(e));
        onAvailable?.(admin);
      });
    return () => {
      cancelled = true;
    };
    // Loaded once per dialog.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const message = error ?? loadError;
  const groupClasses = ["p-form__group", message ? "p-form-validation is-error" : ""].filter(Boolean).join(" ");

  if (!teams && !loadError) {
    return (
      <div className="p-form__group">
        <p className="u-text--muted p-text--small">
          <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Loading teams…
        </p>
      </div>
    );
  }

  if (teams && teams.length === 0 && !admin) {
    return (
      <div className="p-notification--information">
        <div className="p-notification__content">
          <p className="p-notification__message">
            Knowledge bases belong to a team, and you are not a maintainer of any. Ask a team
            maintainer for the maintainer role, or an administrator to create a team.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className={groupClasses}>
      <label htmlFor={id}>Team</label>
      <select
        id={id}
        className={message ? "p-form-validation__input" : ""}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        {admin ? (
          <option value="">No team (visible to administrators only)</option>
        ) : (
          !value && <option value="">Choose a team</option>
        )}
        {(teams ?? []).map((t) => (
          <option key={t.name} value={t.name}>
            {t.name}
          </option>
        ))}
      </select>
      {message ? (
        <p className="p-form-validation__message">{message}</p>
      ) : (
        <p className="p-form-help-text">
          The team&rsquo;s maintainers manage the base, its curators edit it and its members can
          search and chat with it.
        </p>
      )}
    </div>
  );
}
