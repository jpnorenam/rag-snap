"use client";

import { useEffect, useState } from "react";
import { ROOT_PATH } from "@/lib/api/rootPath";
import { getIdentity, type Identity } from "@/lib/api/server";

// UserMenu shows who is signed in and a Sign out action. It renders only for
// OIDC principals (the remote listener); a local caller (rag ui over the
// loopback listener) has no session to end, so nothing is shown.
//
// Sign out is a native form POST, not a fetch: the daemon answers with a
// redirect that may leave the origin (the IdP's end-session endpoint), which
// only a navigation can follow.
export default function UserMenu() {
  const [identity, setIdentity] = useState<Identity | null>(null);

  useEffect(() => {
    let cancelled = false;
    getIdentity()
      .then((id) => {
        if (!cancelled) setIdentity(id);
      })
      .catch(() => {
        // Identity is decorative here; the screen itself reports API errors.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  if (identity?.kind !== "oidc") return null;

  return (
    <div className="app-user">
      <span className="app-user__name" title={identity.subject}>
        <span className="u-off-screen">Signed in as </span>
        {identity.name}
      </span>
      <form className="app-user__signout" method="post" action={`${ROOT_PATH}/oidc/logout`}>
        <button type="submit" className="p-button--base u-no-margin--bottom">
          Sign out
        </button>
      </form>
    </div>
  );
}
