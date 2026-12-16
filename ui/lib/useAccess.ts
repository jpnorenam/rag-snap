"use client";

import { useEffect, useState } from "react";
import { capabilitiesOf } from "@/lib/access";
import { getServerInfoCached, teamsEnabled, type Capabilities, type Identity } from "@/lib/api/server";

export interface Access {
  // loaded is false until GET /1.0 has answered (or failed).
  loaded: boolean;
  // teams is true when the daemon has OpenFGA authorization.
  teams: boolean;
  identity: Identity | null;
  capabilities: Capabilities;
}

// useAccess returns the caller's identity, capabilities and whether teams are
// enabled, from the cached GET /1.0. Until it loads, and if it fails, nothing
// is hidden: the daemon remains the authority.
export function useAccess(): Access {
  const [access, setAccess] = useState<Access>({
    loaded: false,
    teams: false,
    identity: null,
    capabilities: capabilitiesOf(null),
  });
  useEffect(() => {
    let cancelled = false;
    getServerInfoCached()
      .then((info) => {
        if (cancelled) return;
        setAccess({
          loaded: true,
          teams: teamsEnabled(info),
          identity: info.identity ?? null,
          capabilities: capabilitiesOf(info.identity),
        });
      })
      .catch(() => {
        if (!cancelled) setAccess((a) => ({ ...a, loaded: true }));
      });
    return () => {
      cancelled = true;
    };
  }, []);
  return access;
}
