import createClient, { type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema.gen";

// Every type here comes from the generated schema; nothing is hand-written.
export type Schemas = components["schemas"];
export type Event = Schemas["Event"];
export type Session = Schemas["Session"];
export type Room = Schemas["Room"];
export type Invitation = Schemas["Invitation"];
export type InvitationPage = Schemas["InvitationPage"];
export type Problem = Schemas["Problem"];
export type ScheduleConflictDetails = Schemas["ScheduleConflictDetails"];
export type VersionMismatchDetails = Schemas["VersionMismatchDetails"];
export type AgentRun = Schemas["AgentRun"];
export type AgentEvent = Schemas["AgentEvent"];
export type AgentProposal = Schemas["AgentProposal"];

const TOKEN_KEY = "session-token";
export const auth = {
  get token() {
    return sessionStorage.getItem(TOKEN_KEY);
  },
  set(token: string | null) {
    if (token) sessionStorage.setItem(TOKEN_KEY, token);
    else sessionStorage.removeItem(TOKEN_KEY);
  },
};

const withToken: Middleware = {
  onRequest({ request }) {
    const t = auth.token;
    if (t) request.headers.set("X-Session-Token", t);
    return request;
  },
  onResponse({ response }) {
    if (response.status === 401) {
      auth.set(null);
      if (location.pathname !== "/login") location.assign("/login?redirect=" + encodeURIComponent(location.pathname + location.search));
    }
    return response;
  },
};

export const api = createClient<paths>({ baseUrl: "/api" });
api.use(withToken);

/** ApiError carries the RFC 9457 problem so callers can branch on `code`. */
export class ApiError extends Error {
  constructor(
    public status: number,
    public problem: Problem,
  ) {
    super(problem.detail ?? problem.title);
  }
}

/** unwrap turns an openapi-fetch result into data or a thrown ApiError. */
export function unwrap<T>(r: { data?: T; error?: unknown; response: Response }): T {
  if (r.error !== undefined || !r.response.ok) {
    const p = (r.error ?? {}) as Partial<Problem>;
    throw new ApiError(r.response.status, {
      type: p.type ?? "about:blank",
      title: p.title ?? r.response.statusText,
      status: r.response.status,
      code: p.code ?? "unknown",
      detail: p.detail,
      details: p.details,
    });
  }
  return r.data as T;
}

/** The ETag for a version, as the API emits it. */
export const etagOf = (version: number) => `"${version}"`;
