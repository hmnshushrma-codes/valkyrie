import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useFlow, type Flow } from "../flow";
import { mockApi, offlineApi, pendingApi } from "../test/mockApi";
import { Help } from "./Help";
import { Rules } from "./Rules";

afterEach(() => vi.unstubAllGlobals());

const types = [
  { category: "Images", extensions: ["gif", "jpg", "png"] },
  { category: "Archives", extensions: ["7z", "zip"] },
  { category: "Others", extensions: [] },
];

describe("Help", () => {
  it("explains every step, and lists file types from the server", async () => {
    mockApi({ "GET /file-types": types });
    render(<Help />);
    expect(screen.getByRole("heading", { name: "Help", level: 2 })).toBeInTheDocument();
    for (const h of ["What Valkyrie does", "The five steps", "What goes where", "How dates are chosen", "What Valkyrie promises", "Privacy"])
      expect(screen.getByRole("heading", { name: h })).toBeInTheDocument();
    const archives = (await screen.findByText("Archives")).closest("div")!;
    expect(within(archives).getByText(".7z .zip")).toBeInTheDocument();
    expect(screen.getByText(/can't recognise, by name or by content/)).toBeInTheDocument();
    expect(screen.queryByText(/DJI/)).toBeNull();
  });

  it("the contents buttons move focus to their section", async () => {
    mockApi({ "GET /file-types": types });
    Element.prototype.scrollIntoView = vi.fn();
    render(<Help />);
    await userEvent.click(within(screen.getByRole("navigation", { name: "On this page" })).getByRole("button", { name: "Privacy" }));
    expect(screen.getByRole("heading", { name: "Privacy" })).toHaveFocus();
  });

  it("loading: the rest of the page is readable while file types load", async () => {
    pendingApi();
    render(<Help />);
    expect(await screen.findByRole("status")).toHaveTextContent("Loading");
    expect(screen.getByRole("heading", { name: "What Valkyrie promises" })).toBeInTheDocument();
  });

  it("error: shows the problem with a retry, and the rest of the page stays", async () => {
    let fail = true;
    mockApi({ "GET /file-types": () => (fail ? { status: 500, body: { code: "internal", message: "boom", details: {} } } : { body: types }) });
    render(<Help />);
    expect(await screen.findByRole("alert")).toHaveTextContent("boom");
    expect(screen.getByRole("heading", { name: "Privacy" })).toBeInTheDocument();
    fail = false;
    await userEvent.click(screen.getByRole("button", { name: /Try again/ }));
    expect(await screen.findByText(".7z .zip")).toBeInTheDocument();
  });

  it("offline: the file list says so", async () => {
    offlineApi();
    render(<Help />);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });
});

describe("Rules templates", () => {
  const config = { pattern: "{category}/{year}/{month}", lrf: "with_video", duplicates: "skip", bundles: "skip", video_time: "utc", rules: [] };
  function show() {
    sessionStorage.setItem("valkyrie.flow", JSON.stringify({ step: "rules", source: "/a", dest: "/b" } satisfies Flow));
    function Host() {
      return <Rules flow={useFlow()} />;
    }
    return render(<Host />);
  }

  it("offers four layouts with examples, and keeps camera settings tucked away", async () => {
    mockApi({ "GET /rules": { config, source: "default", path: "/h/rules.yaml" }, "POST /rules/validate": { ok: true, errors: [] } });
    show();
    const layouts = await screen.findByRole("group", { name: "Folder layout" });
    for (const name of ["By type", "By type, then year", "By type, then year and month", "By date, then type"])
      expect(within(layouts).getByRole("radio", { name })).toBeInTheDocument();
    expect(within(layouts).getByRole("radio", { name: "By type" })).toHaveAccessibleDescription("Good for Downloads and mixed folders. Documents/invoice.pdf");
    expect(within(layouts).getByText("Documents/2024/invoice.pdf")).toBeInTheDocument();
    expect(within(layouts).getByRole("radio", { name: "By type, then year and month" })).toBeChecked();
    // Camera options exist but start collapsed, and never mention a brand.
    const camera = screen.getByText("Camera and drone files").closest("details")!;
    expect(camera).not.toHaveAttribute("open");
    expect(within(camera).getByLabelText("Low-resolution preview files (.LRF)")).not.toBeVisible();
    expect(screen.queryByText(/DJI/)).toBeNull();
  });

  it("choosing a template saves that layout", async () => {
    const { calls } = mockApi({
      "GET /rules": { config, source: "default", path: "/h/rules.yaml" },
      "POST /rules/validate": { ok: true, errors: [] },
    });
    show();
    await userEvent.click(await screen.findByRole("radio", { name: "By type, then year" }));
    await vi.waitFor(() => expect(calls.some((c) => c.path === "/rules/validate" && (c.body as { pattern?: string } | undefined)?.pattern === "{category}/{year}")).toBe(true));
  });
});
