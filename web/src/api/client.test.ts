import { afterEach, describe, expect, it, vi } from "vitest";
import { call, client, connection, Disconnected, formatBytes, session, startSession } from "./client";
import { mockApi } from "../test/mockApi";

afterEach(() => {
  vi.unstubAllGlobals();
  connection.set("connecting");
});

describe("session", () => {
  it("exchanges the link code once and removes it from the address", async () => {
    history.replaceState(null, "", "/#code=abc123");
    const api = mockApi({ "POST /session": { token: "tok" } });
    expect(await startSession()).toBe(true);
    expect(session.token()).toBe("tok");
    expect(location.hash).toBe("");
    expect(api.calls[0]!.body).toEqual({ code: "abc123" });
    // Later calls send the token as a header.
    mockApi({ "GET /health": { ok: true, checks: [] } });
    const f = vi.mocked(globalThis.fetch);
    await call(client.GET("/health"));
    expect((f.mock.calls[0]![0] as Request).headers.get("Authorization")).toBe("Bearer tok");
  });

  it("is signed out when the code was already used", async () => {
    history.replaceState(null, "", "/#code=used");
    mockApi({ "POST /session": () => ({ status: 401, body: { code: "code_used", message: "this link was already used", details: {} } }) });
    await expect(startSession()).rejects.toThrow("already used");
    expect(connection.get()).toBe("signed-out");
  });

  it("keeps the session on reload (token in sessionStorage)", async () => {
    session.set("kept");
    history.replaceState(null, "", "/");
    expect(await startSession()).toBe(true);
  });

  it("drops the token on 401", async () => {
    session.set("old");
    mockApi({ "GET /health": () => ({ status: 401, body: { code: "unauthorized", message: "no", details: {} } }) });
    await expect(call(client.GET("/health"))).rejects.toThrow();
    expect(session.token()).toBeNull();
    expect(connection.get()).toBe("signed-out");
  });

  it("reports a lost server as disconnected", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    await expect(call(client.GET("/health"))).rejects.toBeInstanceOf(Disconnected);
    expect(connection.get()).toBe("offline");
  });
});

it("formats sizes", () => {
  expect(formatBytes(1)).toBe("1 byte");
  expect(formatBytes(999)).toBe("999 bytes");
  expect(formatBytes(3_500_000)).toBe("3.5 MB");
});
