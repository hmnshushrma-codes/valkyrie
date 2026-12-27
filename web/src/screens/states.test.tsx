// Every screen's loading, empty, error and disconnected states.
// Test names are "<Screen> › <state>"; the coverage table cites them.
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "../App";
import { connection, session } from "../api/client";
import { FolderPicker } from "../components/FolderPicker";
import { useFlow, type Flow } from "../flow";
import { health, job, mockApi, offlineApi, pendingApi, plan, sse } from "../test/mockApi";
import { Apply } from "./Apply";
import { Done } from "./Done";
import { Folders } from "./Folders";
import { Muninn } from "./Muninn";
import { Review } from "./Review";
import { Rules } from "./Rules";
import { Splash } from "./Splash";

type FlowScreen = (p: { flow: ReturnType<typeof useFlow> }) => React.ReactNode;
function withFlow(Screen: FlowScreen, f: Flow) {
  sessionStorage.setItem("valkyrie.flow", JSON.stringify(f));
  function Host() {
    return <Screen flow={useFlow()} />;
  }
  return render(<Host />);
}
const ApplyScreen: FlowScreen = ({ flow }) => <Apply flow={flow} say={() => undefined} />;
const PID = "0123456789abcdef";
const err500 = () => ({ status: 500, body: { code: "internal", message: "disk error while reading", details: {} } });

const expectLoading = async () => expect(await screen.findByRole("status")).toHaveTextContent(/Loading|Running|Connecting/);
const expectError = async (text: RegExp | string) => {
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Something went wrong");
  expect(alert).toHaveTextContent(text);
};
const expectOffline = async () => expect(await screen.findByText("Valkyrie is not answering")).toBeInTheDocument();

beforeEach(() => {
  session.set("tok");
  vi.stubGlobal("matchMedia", () => ({ matches: true }));
  vi.stubGlobal("speechSynthesis", { getVoices: () => [], speak: vi.fn(), cancel: vi.fn() });
});
afterEach(() => {
  vi.unstubAllGlobals();
  connection.set("connecting");
});

describe("Splash", () => {
  it("loading", async () => {
    pendingApi();
    render(<Splash onReady={vi.fn()} />);
    expect(await screen.findByText("Running startup checks…")).toBeInTheDocument();
  });
  it("error", async () => {
    mockApi({ "GET /health": err500 });
    render(<Splash onReady={vi.fn()} />);
    await expectError("disk error while reading");
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });
  it("disconnected", async () => {
    offlineApi();
    render(<Splash onReady={vi.fn()} />);
    await expectOffline();
  });
});

describe("Folders", () => {
  it("empty", () => {
    withFlow(Folders, { step: "folders" });
    expect(screen.getByTestId("folders-empty")).toHaveTextContent("Choose both folders");
    expect(screen.getByRole("button", { name: "Next: rules" })).toBeDisabled();
  });
  it("error", async () => {
    withFlow(Folders, { step: "folders" });
    await userEvent.type(screen.getByLabelText("Copy from"), "/same");
    await userEvent.type(screen.getByLabelText("Sort into"), "/same");
    expect(screen.getByRole("alert")).toHaveTextContent("must be different");
    expect(screen.getByRole("button", { name: "Next: rules" })).toBeDisabled();
  });
});

describe("Folder picker", () => {
  const open = () => render(<FolderPicker open title="Copy from" onPick={vi.fn()} onClose={vi.fn()} />);
  it("loading", async () => {
    pendingApi();
    open();
    await expectLoading();
  });
  it("empty: no drives", async () => {
    mockApi({ "GET /drives": [] });
    open();
    expect(await screen.findByText("No drives found")).toBeInTheDocument();
  });
  it("empty: no sub-folders", async () => {
    mockApi({ "GET /drives": [{ name: "USB", path: "/usb" }], "GET /folders": { path: "/usb", parent: "/", entries: [] } });
    open();
    await userEvent.click(await screen.findByRole("button", { name: /USB/ }));
    expect(await screen.findByText("No folders here")).toBeInTheDocument();
  });
  it("error", async () => {
    mockApi({
      "GET /drives": [{ name: "USB", path: "/usb" }],
      "GET /folders": () => ({ status: 404, body: { code: "not_found", message: "that folder does not exist", details: {} } }),
    });
    open();
    await userEvent.click(await screen.findByRole("button", { name: /USB/ }));
    await expectError("that folder does not exist");
  });
  it("disconnected", async () => {
    offlineApi();
    open();
    await expectOffline();
  });
});

describe("Rules", () => {
  const config = { pattern: "{category}/{year}/{month}", lrf: "with_video", duplicates: "skip", bundles: "skip", video_time: "utc", rules: [] };
  it("loading", async () => {
    pendingApi();
    withFlow(Rules, { step: "rules", source: "/a", dest: "/b" });
    await expectLoading();
  });
  it("empty", async () => {
    mockApi({ "GET /rules": { config, source: "default", path: "/home/rules.yaml" }, "POST /rules/validate": { ok: true, errors: [] } });
    withFlow(Rules, { step: "rules", source: "/a", dest: "/b" });
    expect(await screen.findByText("No rules yet. Files are sorted by type.")).toBeInTheDocument();
  });
  it("error", async () => {
    mockApi({ "GET /rules": () => ({ status: 409, body: { code: "invalid_rules", message: "rules.yaml line 1: unknown pattern", details: {} } }) });
    withFlow(Rules, { step: "rules", source: "/a", dest: "/b" });
    await expectError("unknown pattern");
  });
  it("disconnected", async () => {
    offlineApi();
    withFlow(Rules, { step: "rules", source: "/a", dest: "/b" });
    await expectOffline();
  });
  it("disconnected while following a scan", async () => {
    offlineApi();
    withFlow(Rules, { step: "rules", source: "/a", dest: "/b", scanJobId: "dddddddddddddddd" });
    await expectOffline();
  });
});

describe("Review", () => {
  it("loading", async () => {
    pendingApi();
    withFlow(Review, { step: "review", planId: PID });
    await expectLoading();
  });
  it("empty", async () => {
    mockApi({
      [`GET /plans/${PID}`]: plan({ total_rows: 0, counts: { copy: 0, skip: 0, excluded: 0, failed: 0 }, copy_bytes: 0 }),
      [`GET /plans/${PID}/rows`]: { rows: [], total: 0, offset: 0, limit: 100 },
    });
    withFlow(Review, { step: "review", planId: PID });
    expect(await screen.findByText("The source folder is empty")).toBeInTheDocument();
  });
  it("empty: no match for a search", async () => {
    mockApi({ [`GET /plans/${PID}`]: plan(), [`GET /plans/${PID}/rows`]: { rows: [], total: 0, offset: 0, limit: 100 } });
    withFlow(Review, { step: "review", planId: PID });
    expect(await screen.findByText("No files match")).toBeInTheDocument();
  });
  it("error", async () => {
    mockApi({ [`GET /plans/${PID}`]: plan(), [`GET /plans/${PID}/rows`]: err500 });
    withFlow(Review, { step: "review", planId: PID });
    await expectError("disk error while reading");
  });
  it("disconnected", async () => {
    offlineApi();
    withFlow(Review, { step: "review", planId: PID });
    await expectOffline();
  });
});

describe("Apply", () => {
  it("loading", async () => {
    pendingApi();
    withFlow(ApplyScreen, { step: "apply", planId: PID });
    await expectLoading();
  });
  it("empty", async () => {
    mockApi({ [`GET /plans/${PID}`]: plan({ counts: { copy: 0, skip: 2, excluded: 2, failed: 0 }, copy_bytes: 0 }) });
    withFlow(ApplyScreen, { step: "apply", planId: PID });
    expect(await screen.findByText("No files are planned for copying")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Copy/ })).toBeNull();
  });
  it("error", async () => {
    mockApi({ [`GET /plans/${PID}`]: () => ({ status: 404, body: { code: "not_found", message: "no such plan", details: {} } }) });
    withFlow(ApplyScreen, { step: "apply", planId: PID });
    await expectError("no such plan");
  });
  it("disconnected", async () => {
    offlineApi();
    withFlow(ApplyScreen, { step: "apply", planId: PID });
    await expectOffline();
  });
  it("disconnected while following a copy", async () => {
    offlineApi();
    withFlow(ApplyScreen, { step: "apply", planId: PID, applyJobId: "cccccccccccccccc" });
    await expectOffline();
  });
  it("error: the copy failed, with Resume", async () => {
    const failed = job({ status: "failed", result: undefined, error: { code: "drive_lost", message: "the destination drive was disconnected", details: {} } });
    mockApi({ "GET /jobs/cccccccccccccccc/events": () => ({ raw: sse(failed) }) });
    withFlow(ApplyScreen, { step: "apply", planId: PID, applyJobId: "cccccccccccccccc" });
    expect(await screen.findByText("the destination drive was disconnected")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Resume" })).toBeEnabled();
  });
});

describe("Done", () => {
  const flow: Flow = { step: "done", applyJobId: "cccccccccccccccc", runId: "20260101-120000-0000aaaa" };
  it("loading", async () => {
    pendingApi();
    withFlow(Done, flow);
    await expectLoading();
  });
  it("empty", async () => {
    mockApi({ "GET /jobs/cccccccccccccccc/events": () => ({ raw: sse(job({ result: { copied: 0, skipped: 4, failed: 0 } })) }) });
    withFlow(Done, flow);
    expect(await screen.findByText("No files were copied")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Undo this copy" })).toBeDisabled();
  });
  it("error", async () => {
    mockApi({
      "GET /jobs/cccccccccccccccc/events": () => ({ raw: sse(job()) }),
      "POST /runs/20260101-120000-0000aaaa/undo": () => ({ status: 409, body: { code: "conflict_job_running", message: "another apply or undo is already running", details: {} } }),
    });
    withFlow(Done, flow);
    await userEvent.click(await screen.findByRole("button", { name: "Undo this copy" }));
    await userEvent.click(screen.getByRole("button", { name: "Remove 3 copies" }));
    await expectError("already running");
  });
  it("disconnected", async () => {
    offlineApi();
    withFlow(Done, flow);
    await expectOffline();
  });
  it("after a restart the job is gone: points to Memory", async () => {
    mockApi({});
    withFlow(Done, flow);
    expect(await screen.findByRole("button", { name: "Open Memory" })).toBeInTheDocument();
  });
});

describe("Memory", () => {
  it("loading", async () => {
    pendingApi();
    withFlow(Muninn, { step: "memory" });
    await expectLoading();
  });
  it("empty", async () => {
    mockApi({ "GET /memory": { file_types: [], rules: [], runs: [] } });
    withFlow(Muninn, { step: "memory" });
    expect(await screen.findByText("No learned rules yet")).toBeInTheDocument();
    expect(screen.getByText("Nothing copied yet")).toBeInTheDocument();
    expect(screen.getByText("No file types yet")).toBeInTheDocument();
  });
  it("error", async () => {
    mockApi({ "GET /memory": () => ({ status: 503, body: { code: "memory_damaged", message: "muninn.db is damaged", details: {} } }) });
    withFlow(Muninn, { step: "memory" });
    await expectError("muninn.db is damaged");
  });
  it("disconnected", async () => {
    offlineApi();
    withFlow(Muninn, { step: "memory" });
    await expectOffline();
  });
  it("shows an undone run as Undone, not Copied 0", async () => {
    const run = (status: string, copied: number) => ({ id: `20260101-12000${copied}-0000aaaa`, started_at: "2026-01-01T12:00:00Z", source: "/s", dest: "/d", status, copied, failed: 0, skipped: 0, resumable: status === "interrupted" });
    mockApi({ "GET /memory": { file_types: [], rules: [], runs: [run("undone", 0), run("finished", 5), run("interrupted", 2)] } });
    withFlow(Muninn, { step: "memory" });
    const rows = await screen.findAllByRole("row");
    const text = rows.slice(1).map((r) => r.textContent ?? "");
    expect(text[0]).toContain("Undone");
    expect(text[0]).not.toMatch(/\b0\b/);
    expect(screen.queryByRole("columnheader", { name: "Copied" })).toBeNull();
    expect(text[1]).toContain("5 files copied");
    expect(text[2]).toContain("Interrupted after 2 files");
    // An undone run offers neither Undo nor Resume.
    expect(rows[1]!.querySelectorAll("button")).toHaveLength(0);
  });
});

describe("App", () => {
  const started = (f: Flow) => {
    sessionStorage.setItem("valkyrie.started", "1");
    sessionStorage.setItem("valkyrie.flow", JSON.stringify(f));
  };
  it("loading: connecting", async () => {
    pendingApi();
    render(<App />);
    await expectLoading();
  });
  it("disconnected at start", async () => {
    offlineApi();
    render(<App />);
    await expectOffline();
  });
  it("disconnected banner on a screen that makes no requests (Folders)", async () => {
    started({ step: "folders" });
    mockApi({ "GET /jobs/current": () => ({ body: null }) });
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Choose your folders" })).toBeInTheDocument();
    act(() => connection.set("offline"));
    expect(screen.getByRole("alert")).toHaveTextContent("Valkyrie is not answering. Retrying");
  });
  it("signed out without a session", async () => {
    session.clear();
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Open Valkyrie from its link" })).toBeInTheDocument();
  });
  it("reattaches to a running copy after a reload", async () => {
    started({ step: "folders" });
    const running = job({ status: "running", result: undefined, progress: { done: 1, total: 3, bytes_done: 1, bytes_total: 3, current: "/s/a" } });
    mockApi({
      "GET /jobs/current": running,
      "GET /jobs/cccccccccccccccc/events": () => ({ raw: sse(running) }),
      "GET /jobs/cccccccccccccccc": running,
    });
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Copying" })).toBeInTheDocument();
    await waitFor(() => expect(JSON.parse(sessionStorage.getItem("valkyrie.flow")!).applyJobId).toBe("cccccccccccccccc"));
  });
});

void health;
