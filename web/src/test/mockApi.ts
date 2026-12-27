import { vi } from "vitest";

export interface Call {
  method: string;
  path: string;
  body: unknown;
  headers: Headers;
}

type Handler = (call: Call) => { status?: number; body?: unknown; raw?: string } | undefined;

/** A tiny fake server for fetch: routes by "METHOD /path" (query ignored). */
export function mockApi(routes: Record<string, Handler | object>) {
  const calls: Call[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = input instanceof Request ? input : new Request(new URL(String(input), "http://127.0.0.1:1"), init);
    const url = new URL(req.url, "http://127.0.0.1:1");
    const text = req.method === "GET" ? "" : await req.text();
    const call: Call = { method: req.method, path: url.pathname.replace(/^\/api\/v1/, "") + url.search, body: text ? JSON.parse(text) : undefined, headers: req.headers };
    calls.push(call);
    const key = `${req.method} ${url.pathname.replace(/^\/api\/v1/, "")}`;
    const route = routes[key];
    if (route === undefined) return new Response(JSON.stringify({ code: "not_found", message: `no mock for ${key}`, details: {} }), { status: 404, headers: { "Content-Type": "application/json" } });
    const out = typeof route === "function" ? (route as Handler)(call) ?? {} : { body: route };
    const status = out.status ?? 200;
    if (out.raw !== undefined) return new Response(out.raw, { status, headers: { "Content-Type": "text/event-stream" } });
    return new Response(out.body === undefined ? null : JSON.stringify(out.body), { status, headers: { "Content-Type": "application/json" } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return { calls, fetchMock };
}

export const health = (ok = true) => ({
  ok,
  checks: [
    { id: "config_writable", label: "Settings folder is writable", ok: true, detail: "/tmp/home" },
    { id: "rules_valid", label: "Rules are valid", ok: true, detail: "using built-in rules" },
    { id: "database_opens", label: "Memory opens", ok, detail: ok ? "Muninn is ready" : "database is damaged" },
    { id: "server_local", label: "Only this computer can connect", ok: true, detail: "listening on 127.0.0.1:1" },
    { id: "drives_listed", label: "Drives are listed", ok: true, detail: "2 found" },
  ],
});

export const plan = (over: object = {}) => ({
  id: "0123456789abcdef",
  source: "/src",
  dest: "/dst",
  created_at: "2026-01-01T00:00:00Z",
  outdated: false,
  counts: { copy: 3, skip: 1, excluded: 0, failed: 0 },
  copy_bytes: 3_500_000,
  total_rows: 4,
  ...over,
});

export const row = (id: number, over: object = {}) => ({
  id,
  source: `/src/f${id}.jpg`,
  destination: `/dst/Photos/f${id}.jpg`,
  size: 1000,
  hash: "ab".repeat(32),
  action: "copy",
  status: "planned",
  reason: "Photos by file type; date from file modified time",
  category: "Photos",
  date_source: "modified",
  excluded: false,
  toggleable: true,
  group: null,
  kept_duplicates: 0,
  ...over,
});

/** fetch never answers: the screen stays in its loading state. */
export function pendingApi() {
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => undefined)));
}

/** fetch fails as it does when the server has stopped. */
export function offlineApi() {
  vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
}

/** A finished job as a Server-Sent Events stream. */
export function sse(job: object): string {
  return `id: 1\nevent: job\ndata: ${JSON.stringify(job)}\n\n`;
}

export const job = (over: object = {}) => ({
  id: "cccccccccccccccc",
  kind: "apply",
  status: "succeeded",
  plan_id: "0123456789abcdef",
  run_id: "20260101-120000-0000aaaa",
  progress: { done: 3, total: 3, bytes_done: 3, bytes_total: 3, current: "" },
  result: { copied: 3, skipped: 1, failed: 0 },
  ...over,
});
