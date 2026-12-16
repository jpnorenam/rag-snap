import { getSync } from "./envelope";

// ServerInfo is the metadata returned by GET /1.0 (and the subset of GET /
// the UI cares about): the API version, advertised extensions, and the
// caller's auth state. version (the snap version, "dev" outside a snap) and
// commit (the source commit ragd was built from, omitted when unknown) are
// GET /1.0 only.
export interface ServerInfo {
  version?: string;
  commit?: string;
  api_version: string;
  api_extensions: string[];
  auth: string;
  // identity describes the caller (GET /1.0 only).
  identity?: Identity;
  backends?: Record<string, unknown>;
  config?: Record<string, unknown>;
}

// Identity is who the caller is: a local caller (unix socket or loopback
// token) or an OIDC principal signed in on the remote listener.
export interface Identity {
  method: "peercred" | "token" | "oidc";
  kind: "local" | "oidc";
  admin: boolean;
  name?: string;
  subject?: string;
  groups?: string[];
}

let identityPromise: Promise<Identity | null> | null = null;

// getIdentity returns the caller's identity, fetched once per page load (it
// cannot change without a new sign-in, which reloads the page). null when the
// daemon does not report one.
export function getIdentity(): Promise<Identity | null> {
  if (!identityPromise) {
    identityPromise = getServerInfo()
      .then((info) => info.identity ?? null)
      .catch((e) => {
        identityPromise = null;
        throw e;
      });
  }
  return identityPromise;
}

// getApiRoot fetches GET / (discovery; reachable untrusted). Used to confirm
// the daemon is reachable and whether the caller is authenticated.
export function getApiRoot(): Promise<ServerInfo> {
  return getSync<ServerInfo>("/");
}

// getServerInfo fetches GET /1.0 (authenticated server info).
export function getServerInfo(): Promise<ServerInfo> {
  return getSync<ServerInfo>("/1.0");
}

// knowledgeInitialized reports whether the knowledge engine has been initialized,
// read from the server info config summary (config.knowledge.initialized).
export async function knowledgeInitialized(): Promise<boolean> {
  const info = await getServerInfo();
  const cfg = info.config as { knowledge?: { initialized?: boolean } } | undefined;
  return cfg?.knowledge?.initialized === true;
}
