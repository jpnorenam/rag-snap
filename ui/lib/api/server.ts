import { captureTokenFromUrl } from "./token";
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
  // capabilities are the caller's instance roles, all true for administrators.
  capabilities?: Capabilities;
}

// Capabilities mirrors identity.capabilities in GET /1.0.
export interface Capabilities {
  admin: boolean;
  team_creator: boolean;
  rfp_answerer: boolean;
  prompt_editor: boolean;
}

let infoPromise: Promise<ServerInfo> | null = null;

// getServerInfoCached returns GET /1.0, fetched once per page load: the
// caller's identity and capabilities cannot change without a new sign-in,
// which reloads the page.
export function getServerInfoCached(): Promise<ServerInfo> {
  if (!infoPromise) {
    // Child components can ask before AppShell's mount effect runs: capture a
    // launch-flow fragment token first (idempotent).
    captureTokenFromUrl();
    infoPromise = getServerInfo().catch((e) => {
      infoPromise = null;
      throw e;
    });
  }
  return infoPromise;
}

// getIdentity returns the caller's identity (cached; see getServerInfoCached).
// null when the daemon does not report one.
export async function getIdentity(): Promise<Identity | null> {
  const info = await getServerInfoCached();
  return info.identity ?? null;
}

// teamsEnabled reports whether the daemon has OpenFGA authorization, and so
// teams, grants and per-base access (the "teams" API extension).
export function teamsEnabled(info: ServerInfo): boolean {
  return info.api_extensions.includes("teams");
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
