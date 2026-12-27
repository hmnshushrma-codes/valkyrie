import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { connection, session } from "../api/client";
import { Guide } from "../components/Guide";
import { ErrorView } from "../components/States";
import { Disconnected } from "../api/client";
import { useFlow, type Flow } from "../flow";
import { health, mockApi, plan, row } from "../test/mockApi";
import { Apply } from "./Apply";
import { Review } from "./Review";
import { Splash } from "./Splash";
import { Muninn } from "./Muninn";

function withFlow(Screen: (p: { flow: ReturnType<typeof useFlow> }) => React.ReactNode, f: Flow) {
  sessionStorage.setItem("valkyrie.flow", JSON.stringify(f));
  let api: ReturnType<typeof useFlow> | undefined;
  function Host() {
    api = useFlow();
    return <Screen flow={api} />;
  }
  render(<Host />);
  return () => api!;
}

beforeEach(() => {
  session.set("tok");
  vi.stubGlobal("matchMedia", () => ({ matches: true })); // reduced motion: no animation delays
  vi.stubGlobal("speechSynthesis", { getVoices: () => [], speak: vi.fn(), cancel: vi.fn() });
});
afterEach(() => {
  vi.unstubAllGlobals();
  connection.set("connecting");
});

describe("Splash", () => {
  it("shows each real check and enables Start when they pass", async () => {
    mockApi({ "GET /health": health(true) });
    const ready = vi.fn();
    render(<Splash onReady={ready} />);
    const list = await screen.findByRole("list", { name: "Startup checks" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(5);
    expect(await screen.findByRole("img", { name: /5 of 5 checks passed/ })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(ready).toHaveBeenCalled();
  });

  it("does not let you start when a check fails", async () => {
    mockApi({ "GET /health": health(false) });
    render(<Splash onReady={vi.fn()} />);
    expect(await screen.findByText("database is damaged")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Start" })).toBeNull();
    expect(screen.getByRole("button", { name: "Check again" })).toBeInTheDocument();
  });

  it("shows the disconnected state", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    render(<Splash onReady={vi.fn()} />);
    expect(await screen.findByText("Valkyrie is not answering")).toBeInTheDocument();
  });
});

describe("Guide", () => {
  it("always shows the text and has a mute toggle that is remembered", async () => {
    render(<Guide line="review" />);
    expect(screen.getByRole("status")).toHaveTextContent("Nothing moves until you approve.");
    expect(screen.getByRole("status").textContent).not.toMatch(/</);
    const b = screen.getByRole("button", { name: /Voice/ });
    expect(b).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(b);
    expect(b).toHaveAttribute("aria-pressed", "false");
    expect(localStorage.getItem("valkyrie.muted")).toBe("1");
  });
});

describe("Review", () => {
  const rows = [row(0), row(1, { group: 0, source: "/src/f0.srt", reason: "paired with f0.mp4" }), row(2), row(3, { action: "skip", status: "skipped", toggleable: false, destination: "", reason: "duplicate of f0.jpg" })];

  it("filters, searches, and toggles by row id only", async () => {
    const api = mockApi({
      "GET /plans/0123456789abcdef": plan(),
      "GET /plans/0123456789abcdef/rows": (c) => {
        const q = new URLSearchParams(c.path.split("?")[1]);
        let rs = rows;
        if (q.get("action") === "skip") rs = rows.filter((r) => r.action === "skip");
        if (q.get("q")) rs = rs.filter((r) => r.reason.includes(q.get("q")!));
        return { body: { rows: rs, total: rs.length, offset: 0, limit: 100 } };
      },
      "PATCH /plans/0123456789abcdef/rows": {
        plan: plan({ counts: { copy: 1, skip: 1, excluded: 2, failed: 0 } }),
        changed: [0, 1],
        warnings: ["2 other copies of f0.mp4 were skipped because this one was planned. If you exclude it, none of them will be copied."],
      },
    });
    withFlow(Review, { step: "review", planId: "0123456789abcdef" });
    expect(await screen.findByText("f0.srt")).toBeInTheDocument();
    expect(screen.getByTestId("plan-summary")).toHaveTextContent("3 files to copy (3.5 MB)");
    // Skipped rows have no checkbox.
    expect(screen.getAllByRole("checkbox")).toHaveLength(3);
    await userEvent.click(screen.getByRole("button", { name: "Skipped" }));
    await waitFor(() => expect(screen.queryByText("f0.srt")).toBeNull());
    expect(screen.getByText("duplicate of f0.jpg")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "All" }));
    await userEvent.type(screen.getByRole("searchbox"), "paired");
    await waitFor(() => expect(api.calls.some((c) => c.path.includes("q=paired"))).toBe(true));
    await userEvent.clear(screen.getByRole("searchbox"));
    const box = await screen.findByRole("checkbox", { name: /Copy f0.srt \(moves with its video\)/ });
    await userEvent.click(box);
    const patch = api.calls.find((c) => c.method === "PATCH")!;
    expect(patch.body).toEqual({ skip: [1] });
    expect(JSON.stringify(patch.body)).not.toContain("/src");
    expect(await screen.findByRole("alert")).toHaveTextContent("none of them will be copied");
  });

  it("offers Rescan when the plan is outdated", async () => {
    const api = mockApi({
      "GET /plans/0123456789abcdef": plan({ outdated: true }),
      "GET /plans/0123456789abcdef/rows": { rows: [row(0)], total: 1, offset: 0, limit: 100 },
      "POST /plans/0123456789abcdef/rescan": { id: "aaaaaaaaaaaaaaaa", kind: "scan", status: "running", progress: { done: 0, total: 1, bytes_done: 0, bytes_total: 1, current: "" } },
    });
    withFlow(Review, { step: "review", planId: "0123456789abcdef" });
    expect(await screen.findByText(/This plan is out of date/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Rescan" }));
    expect(api.calls.some((c) => c.method === "POST" && c.path.endsWith("/rescan"))).toBe(true);
  });

  it("shows an empty state", async () => {
    mockApi({
      "GET /plans/0123456789abcdef": plan({ total_rows: 0, counts: { copy: 0, skip: 0, excluded: 0, failed: 0 }, copy_bytes: 0 }),
      "GET /plans/0123456789abcdef/rows": { rows: [], total: 0, offset: 0, limit: 100 },
    });
    withFlow(Review, { step: "review", planId: "0123456789abcdef" });
    expect(await screen.findByText("The source folder is empty")).toBeInTheDocument();
  });

  it("turns a category change into a suggestion, saved only on confirm", async () => {
    const api = mockApi({
      "GET /plans/0123456789abcdef": plan(),
      "GET /plans/0123456789abcdef/rows": { rows: [row(0, { source: "/src/a.cr3", category: "Others" })], total: 1, offset: 0, limit: 100 },
      "POST /memory/suggestions": { id: "s1", kind: "ext", pattern: "cr3", category: "Raw", description: "Files ending in .cr3 go to Raw" },
      "POST /memory/rules": { rule: { id: 1, kind: "ext", pattern: "cr3", category: "Raw", confirmed_at: "", note: "" }, outdated_plans: ["0123456789abcdef"] },
    });
    withFlow(Review, { step: "review", planId: "0123456789abcdef" });
    await userEvent.click(await screen.findByRole("button", { name: "Change category of a.cr3" }));
    await userEvent.type(screen.getByLabelText("New category"), "Raw");
    await userEvent.click(screen.getByRole("button", { name: "Suggest a rule" }));
    expect(await screen.findByText(/Files ending in .cr3 go to Raw/)).toBeInTheDocument();
    expect(api.calls.some((c) => c.path === "/memory/rules")).toBe(false);
    await userEvent.click(screen.getByRole("button", { name: "Save this rule" }));
    await waitFor(() => expect(api.calls.some((c) => c.path === "/memory/rules")).toBe(true));
    expect(api.calls.find((c) => c.path === "/memory/rules")!.body).toEqual({ suggestion_id: "s1" });
  });
});

describe("Apply", () => {
  it("asks for confirmation with counts and size, and sends only them", async () => {
    const api = mockApi({
      "GET /plans/0123456789abcdef": plan(),
      "POST /plans/0123456789abcdef/apply": { id: "bbbbbbbbbbbbbbbb", kind: "apply", status: "running", plan_id: "0123456789abcdef", progress: { done: 0, total: 3, bytes_done: 0, bytes_total: 3500000, current: "" } },
    });
    withFlow((p) => <Apply flow={p.flow} say={vi.fn()} />, { step: "apply", planId: "0123456789abcdef" });
    await userEvent.click(await screen.findByRole("button", { name: "Copy 3 files" }));
    const dialog = screen.getByRole("dialog", { name: "Copy these files?" });
    expect(dialog).toHaveTextContent("3 files (3.5 MB)");
    expect(api.calls.some((c) => c.method === "POST")).toBe(false);
    await userEvent.click(within(dialog).getByRole("button", { name: "Yes, copy 3 files" }));
    const post = api.calls.find((c) => c.method === "POST")!;
    expect(post.body).toEqual({ confirm: { files: 3, bytes: 3500000 } });
  });

  it("refreshes the numbers when the plan changed", async () => {
    let n = 0;
    mockApi({
      "GET /plans/0123456789abcdef": () => ({ body: plan(n++ ? { counts: { copy: 2, skip: 1, excluded: 1, failed: 0 } } : {}) }),
      "POST /plans/0123456789abcdef/apply": () => ({ status: 409, body: { code: "stale_confirmation", message: "the plan changed since you confirmed it; check the numbers again", details: {} } }),
    });
    withFlow((p) => <Apply flow={p.flow} say={vi.fn()} />, { step: "apply", planId: "0123456789abcdef" });
    await userEvent.click(await screen.findByRole("button", { name: "Copy 3 files" }));
    await userEvent.click(screen.getByRole("button", { name: "Yes, copy 3 files" }));
    expect(await screen.findByText(/plan changed/)).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Copy 2 files" })).toBeInTheDocument();
  });
});

describe("Memory", () => {
  it("lists learned rules and forgets one after confirming", async () => {
    let rules = [{ id: 7, kind: "ext", pattern: "cr3", category: "Raw", confirmed_at: "2026-01-01T00:00:00Z", note: "" }];
    const api = mockApi({
      "GET /memory": () => ({ body: { file_types: [{ ext: "jpg", category: "Photos", origin: "builtin", last_seen: "" }], rules, runs: [] } }),
      "DELETE /memory/rules/7": () => {
        rules = [];
        return { status: 204 };
      },
    });
    withFlow(Muninn, { step: "memory" });
    await userEvent.click(await screen.findByRole("button", { name: "Forget rule for cr3" }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Forget" }));
    expect(await screen.findByText("No learned rules yet")).toBeInTheDocument();
    expect(api.calls.some((c) => c.method === "DELETE")).toBe(true);
    expect(screen.getByText("Nothing copied yet")).toBeInTheDocument();
  });
});

it("ErrorView shows the disconnected state for a lost server", () => {
  render(<ErrorView error={new Disconnected()} />);
  expect(screen.getByText("Valkyrie is not answering")).toBeInTheDocument();
});

// keep act imported for React warnings in some environments
void act;
