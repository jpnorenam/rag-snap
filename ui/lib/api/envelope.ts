import { ROOT_PATH } from "./rootPath";
import { authHeaders, captureTokenFromUrl } from "./token";

// The daemon's uniform response envelope (LXD-style): every JSON response is a
// "sync", "async", or "error" object. This is the browser analogue of lxd-ui's
// handleResponse / the Go apiclient envelope.
export interface ApiEnvelope<T = unknown> {
  type: "sync" | "async" | "error";
  status?: string;
  status_code?: number;
  warnings?: string[] | null;
  error_code?: number;
  error?: string;
  // error_reason is a machine-readable cause, e.g. "login_required" on a 401
  // from the remote (OIDC) listener.
  error_reason?: string;
  operation?: string;
  metadata?: T;
}

// ApiError is the typed error raised on an `error` envelope (or a transport/
// HTTP failure), carrying the status code and message for display.
export class ApiError extends Error {
  code: number;
  reason?: string;
  constructor(message: string, code: number, reason?: string) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.reason = reason;
  }
}

// LOGIN_REQUIRED is the error_reason of a 401 from the remote listener: the
// browser has no (valid) session and must sign in through the IdP.
export const LOGIN_REQUIRED = "login_required";

// redirectToLogin sends the browser to the OIDC login, asking to come back to
// the current page. next is always a relative path (the daemon refuses others).
export function redirectToLogin(): void {
  const next = `${window.location.pathname}${window.location.search}`;
  window.location.assign(`${ROOT_PATH}/oidc/login?next=${encodeURIComponent(next)}`);
}

// raiseEnvelopeError throws the ApiError for an error envelope, first starting
// the sign-in when the daemon says a login is required.
function raiseEnvelopeError(env: ApiEnvelope<unknown>, status: number): never {
  if (status === 401 && env.error_reason === LOGIN_REQUIRED) {
    redirectToLogin();
  }
  throw new ApiError(env.error ?? `request failed`, env.error_code ?? status, env.error_reason);
}

// DAEMON_UNREACHABLE is the standard copy for a dead daemon (foundation §7).
// `ApiError.code === 0` means the request never reached ragd, so the raw
// transport message ("network error contacting the API: TypeError…") tells the
// user nothing actionable — this says what happened and what to do next.
export const DAEMON_UNREACHABLE =
  "Cannot reach the RAG daemon. Check that the service is running (`snap services rag-cli`).";

// errorMessage turns any thrown value into the sentence to show the user: the
// standard connection error when the daemon is unreachable, the daemon's own
// message otherwise. Every screen should render errors through this.
export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    return e.code === 0 ? DAEMON_UNREACHABLE : e.message;
  }
  return e instanceof Error ? e.message : String(e);
}

// apiUrl builds an absolute-from-origin API path: `${ROOT_PATH}/1.0/...`.
export function apiUrl(path: string): string {
  const suffix = path.startsWith("/") ? path : `/${path}`;
  return `${ROOT_PATH}${suffix}`;
}

// request performs a fetch against the API and parses the envelope. The token
// is injected at runtime (Authorization header when present; the loopback
// cookie travels automatically via credentials: "include").
async function request<T>(
  method: string,
  path: string,
  body?: unknown
): Promise<ApiEnvelope<T>> {
  // Idempotent, and a no-op on the usual cookie path. It guarantees a fragment
  // token is picked up even when a caller fires before AppShell's mount-time
  // capture: child effects (OperationsProvider's seed) run before the parent's.
  captureTokenFromUrl();
  const headers: Record<string, string> = { ...authHeaders() };
  if (body !== undefined) headers["Content-Type"] = "application/json";

  let resp: Response;
  try {
    resp = await fetch(apiUrl(path), {
      method,
      headers,
      credentials: "include",
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  } catch (e) {
    throw new ApiError(`network error contacting the API: ${String(e)}`, 0);
  }

  let env: ApiEnvelope<T>;
  try {
    env = (await resp.json()) as ApiEnvelope<T>;
  } catch {
    throw new ApiError(`unexpected non-JSON response (HTTP ${resp.status})`, resp.status);
  }

  if (env.type === "error") {
    raiseEnvelopeError(env, resp.status);
  }
  return env;
}

// getSync issues a request expecting a sync response and returns its metadata.
export async function getSync<T>(path: string): Promise<T> {
  const env = await request<T>("GET", path);
  return env.metadata as T;
}

// postSyncWithWarnings is postSync that also returns the response's top-level
// warnings: problems that degraded the result without failing it.
export async function postSyncWithWarnings<T>(
  path: string,
  body?: unknown
): Promise<{ metadata: T; warnings: string[] }> {
  const env = await request<T>("POST", path, body);
  return { metadata: env.metadata as T, warnings: env.warnings ?? [] };
}

// postSync issues a request expecting a sync response and returns its metadata.
export async function postSync<T>(path: string, body?: unknown): Promise<T> {
  const env = await request<T>("POST", path, body);
  return env.metadata as T;
}

// putSync issues a PUT expecting a sync response and returns its metadata.
export async function putSync<T>(path: string, body?: unknown): Promise<T> {
  const env = await request<T>("PUT", path, body);
  return env.metadata as T;
}

// patchSync issues a PATCH expecting a sync response and returns its metadata.
export async function patchSync<T>(path: string, body?: unknown): Promise<T> {
  const env = await request<T>("PATCH", path, body);
  return env.metadata as T;
}

// deleteSync issues a DELETE expecting a sync response and returns its metadata.
// body is sent as JSON when given (grant revocations name the grant in it).
export async function deleteSync<T>(path: string, body?: unknown): Promise<T> {
  const env = await request<T>("DELETE", path, body);
  return env.metadata as T;
}

// postAsync issues a request expecting an async response and returns the
// operation object from metadata along with its canonical operation URL.
export async function postAsync<T>(
  path: string,
  body?: unknown
): Promise<{ operation: string; metadata: T }> {
  const env = await request<T>("POST", path, body);
  if (!env.operation) {
    throw new ApiError(`expected an async operation but got a "${env.type}" response`, 0);
  }
  return { operation: env.operation, metadata: env.metadata as T };
}

// patchAsync issues a PATCH expecting an async response and returns the
// operation object from metadata along with its canonical operation URL.
export async function patchAsync<T>(
  path: string,
  body?: unknown
): Promise<{ operation: string; metadata: T }> {
  const env = await request<T>("PATCH", path, body);
  if (!env.operation) {
    throw new ApiError(`expected an async operation but got a "${env.type}" response`, 0);
  }
  return { operation: env.operation, metadata: env.metadata as T };
}

// requestForm performs a multipart/form-data POST. The browser sets the
// Content-Type (with boundary) from the FormData, so we must not set it here.
async function requestForm<T>(path: string, form: FormData): Promise<ApiEnvelope<T>> {
  captureTokenFromUrl();
  let resp: Response;
  try {
    resp = await fetch(apiUrl(path), {
      method: "POST",
      headers: { ...authHeaders() },
      credentials: "include",
      body: form,
    });
  } catch (e) {
    throw new ApiError(`network error contacting the API: ${String(e)}`, 0);
  }
  let env: ApiEnvelope<T>;
  try {
    env = (await resp.json()) as ApiEnvelope<T>;
  } catch {
    throw new ApiError(`unexpected non-JSON response (HTTP ${resp.status})`, resp.status);
  }
  if (env.type === "error") {
    raiseEnvelopeError(env, resp.status);
  }
  return env;
}

// postSyncForm uploads a multipart form and expects a sync response, returning its
// metadata.
export async function postSyncForm<T>(path: string, form: FormData): Promise<T> {
  const env = await requestForm<T>(path, form);
  return env.metadata as T;
}

// postAsyncForm uploads a multipart form and expects an async operation (used by
// file-upload ingest and archive import).
export async function postAsyncForm<T>(
  path: string,
  form: FormData
): Promise<{ operation: string; metadata: T }> {
  const env = await requestForm<T>(path, form);
  if (!env.operation) {
    throw new ApiError(`expected an async operation but got a "${env.type}" response`, 0);
  }
  return { operation: env.operation, metadata: env.metadata as T };
}

// downloadFile fetches a binary response with auth and saves it via the browser,
// so a protected download works whether auth is the loopback cookie or a Bearer
// header. Errors surface as an ApiError like the JSON verbs.
export async function downloadFile(path: string, filename: string): Promise<void> {
  captureTokenFromUrl();
  let resp: Response;
  try {
    resp = await fetch(apiUrl(path), {
      method: "GET",
      headers: { ...authHeaders() },
      credentials: "include",
    });
  } catch (e) {
    throw new ApiError(`network error contacting the API: ${String(e)}`, 0);
  }
  if (!resp.ok) {
    // A failed download is returned as the JSON error envelope.
    let message = `download failed (HTTP ${resp.status})`;
    try {
      const env = (await resp.json()) as ApiEnvelope;
      if (env.error) message = env.error;
    } catch {
      /* keep the generic message */
    }
    throw new ApiError(message, resp.status);
  }
  const blob = await resp.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
