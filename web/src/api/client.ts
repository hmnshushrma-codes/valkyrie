import createClient, { type Middleware } from "openapi-fetch";
import type { components, paths } from "./schema";

export type S = components["schemas"];
export type Job = S["Job"];
export type Plan = S["Plan"];
export type Row = S["Row"];
export type Run = S["Run"];
export type ApiErrorBody = S["Error"];

/** An error the server returned, in its one error shape. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: ApiErrorBody["code"],
    message: string,
    readonly details: Record<string, unknown>,
  ) {
    super(message);
  }
}

/** The server could not be reached at all. */
export class Disconnected extends Error {
  constructor() {
    super("Valkyrie is not answering. Is it still running?");
  }
}

// ---- connection and session state, shared by every screen

export type Conn = "connecting" | "online" | "offline" | "signed-out";
type Listener = () => void;
const listeners = new Set<Listener>();
let conn: Conn = "connecting";
const TOKEN_KEY = "valkyrie.token";

export const connection = {
  get: () => conn,
  set(next: Conn) {
    if (next !== conn) {
      conn = next;
      listeners.forEach((l) => l());
    }
  },
  subscribe(l: Listener) {
    listeners.add(l);
    return () => listeners.delete(l);
  },
};

export const session = {
  token: () => sessionStorage.getItem(TOKEN_KEY),
  set: (t: string) => sessionStorage.setItem(TOKEN_KEY, t),
  clear: () => sessionStorage.removeItem(TOKEN_KEY),
};

const auth: Middleware = {
  onRequest({ request }) {
    const t = session.token();
    if (t) request.headers.set("Authorization", `Bearer ${t}`);
    return request;
  },
};

// Look fetch up on each call, so tests can replace it.
export const client = createClient<paths>({ baseUrl: new URL("/api/v1", location.href).href, fetch: (r: Request) => globalThis.fetch(r) });
client.use(auth);

type Result<T> = { data?: T; error?: unknown; response: Response };

/**
 * Unwraps an openapi-fetch call: returns the data, or throws ApiError or
 * Disconnected. Keeps the shared connection state up to date.
 */
export async function call<T>(p: Promise<Result<T>>): Promise<T> {
  let r: Result<T>;
  try {
    r = await p;
  } catch {
    connection.set("offline");
    throw new Disconnected();
  }
  if (r.response.status === 401) {
    session.clear();
    connection.set("signed-out");
  } else if (connection.get() !== "signed-out") {
    connection.set("online");
  }
  if (r.error !== undefined || !r.response.ok) {
    const e = (r.error ?? {}) as Partial<ApiErrorBody>;
    throw new ApiError(r.response.status, e.code ?? "internal", e.message ?? r.response.statusText, (e.details as Record<string, unknown>) ?? {});
  }
  return r.data as T;
}

let starting: Promise<boolean> | null = null;

/** Exchanges the #code=… in the address for a session token, once. */
export function startSession(): Promise<boolean> {
  starting ??= doStartSession().finally(() => {
    starting = null;
  });
  return starting;
}

async function doStartSession(): Promise<boolean> {
  const m = /[#&]code=([A-Za-z0-9_-]+)/.exec(location.hash);
  if (m?.[1]) {
    history.replaceState(null, "", location.pathname + location.search);
    try {
      const s = await call(client.POST("/session", { body: { code: m[1] } }));
      session.set(s.token);
      connection.set("online");
    } catch (e) {
      if (e instanceof ApiError && session.token()) {
        // An old link in a tab that already has a session: keep the session.
      } else if (e instanceof ApiError) {
        connection.set("signed-out");
        throw e;
      } else throw e;
    }
  }
  if (!session.token()) {
    connection.set("signed-out");
    return false;
  }
  return true;
}

export function errorText(e: unknown): string {
  if (e instanceof ApiError || e instanceof Disconnected) return e.message;
  return String(e);
}

const units = ["bytes", "KB", "MB", "GB", "TB"];
export function formatBytes(n: number): string {
  let i = 0;
  let v = n;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return i === 0 ? `${n} ${n === 1 ? "byte" : "bytes"}` : `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`;
}

export function plural(n: number, one: string, many = one + "s"): string {
  return `${n.toLocaleString()} ${n === 1 ? one : many}`;
}
