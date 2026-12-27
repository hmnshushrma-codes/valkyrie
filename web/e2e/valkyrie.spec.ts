import { existsSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { content, guard, Sandbox, screen, Server } from "./harness";

function walk(dir: string): string[] {
  if (!existsSync(dir)) return [];
  return readdirSync(dir).flatMap((n) => {
    const p = join(dir, n);
    return statSync(p).isDirectory() ? walk(p) : [p];
  });
}

async function startApp(page: Page, server: Server) {
  await page.goto(server.link);
  await expect(page.getByRole("button", { name: "Start" })).toBeVisible();
}

async function chooseFolders(page: Page, box: Sandbox) {
  await page.getByLabel("Copy from").fill(box.src);
  await page.getByLabel("Sort into").fill(box.dst);
  await page.getByRole("button", { name: "Next: rules" }).click();
}

test("scan, review, apply and undo through every screen", async ({ page, context }, info) => {
  const box = new Sandbox();
  box.file("DJI_0001.MP4", content.video(1));
  box.file("DJI_0001.SRT", content.srt(1));
  box.file("DJI_0001.LRF", content.video(11));
  box.file("old/DJI_0001.MP4", content.video(1)); // duplicate of the kept video
  box.file("notes.txt", "hello");
  box.file("IMG_0002.JPG", content.video(2));
  const server = await new Server(box).start();
  const g = await guard(context, page);
  try {
    await page.goto(server.link);
    await expect(page.getByRole("img", { name: /5 of 5 checks passed/ })).toBeVisible();
    await expect(page).toHaveURL(server.url + "/"); // the single-use code is gone from the address
    await screen(page, info, "01-splash");
    await page.getByRole("button", { name: "Start" }).click();

    // Folders, with the server-side picker (directories only).
    await expect(page.getByRole("heading", { name: "Choose your folders" })).toBeVisible();
    await screen(page, info, "02-folders");
    await page.getByRole("button", { name: "Browse…" }).first().click();
    const dialog = page.getByRole("dialog", { name: "Copy from" });
    await dialog.getByRole("button", { name: /Camera/ }).click();
    await expect(dialog.getByRole("button", { name: /DCIM/ })).toBeVisible();
    await screen(page, info, "03-folder-picker");
    await dialog.getByRole("button", { name: /DCIM/ }).click();
    await expect(dialog.getByRole("button", { name: /old/ })).toBeVisible();
    await expect(dialog.getByText("notes.txt")).toHaveCount(0); // never lists files
    await dialog.getByRole("button", { name: "Use this folder" }).click();
    await expect(page.getByLabel("Copy from")).toHaveValue(box.src);
    await page.getByLabel("Sort into").fill(box.dst);
    await page.getByRole("button", { name: "Next: rules" }).click();

    // Rules.
    await expect(page.getByRole("heading", { name: "How should files be sorted?" })).toBeVisible();
    await screen(page, info, "04-rules");
    await page.getByRole("button", { name: "Save rules and scan" }).click();

    // Review.
    await expect(page.getByRole("heading", { name: "Check the plan" })).toBeVisible();
    await expect(page.getByTestId("plan-summary")).toContainText("5 files to copy");
    await expect(page.getByText(/duplicate of/)).toBeVisible();
    await screen(page, info, "05-review");
    // Excluding the SRT takes its whole video group out, with the keeper warning.
    await page.getByRole("checkbox", { name: /Copy DJI_0001.SRT/ }).uncheck();
    await expect(page.getByRole("alert").filter({ hasText: "none of them will be copied" })).toBeVisible();
    await expect(page.getByTestId("plan-summary")).toContainText("2 files to copy");
    await page.getByRole("button", { name: "Excluded by you" }).click();
    await expect(page.locator("tbody tr")).toHaveCount(3);
    await screen(page, info, "06-review-excluded");
    // Put the group back, then search.
    await page.getByRole("checkbox", { name: /Copy DJI_0001.MP4/ }).check();
    await page.getByRole("button", { name: "All" }).click();
    await page.getByRole("searchbox").fill("paired");
    await expect(page.locator("tbody tr")).toHaveCount(2);
    await page.getByRole("searchbox").fill("");
    await page.getByRole("button", { name: "Next: copy" }).click();

    // Apply, with confirmation showing counts and size.
    await expect(page.getByRole("heading", { name: "Ready to copy" })).toBeVisible();
    await expect(page.getByTestId("apply-files")).toHaveText("5");
    await screen(page, info, "07-apply");
    await page.getByRole("button", { name: "Copy 5 files" }).click();
    const confirm = page.getByRole("dialog", { name: "Copy these files?" });
    await expect(confirm).toContainText("5 files");
    await screen(page, info, "08-apply-confirm");
    await confirm.getByRole("button", { name: "Yes, copy 5 files" }).click();

    // Done.
    await expect(page.getByRole("heading", { name: "Done" })).toBeVisible();
    await expect(page.getByTestId("done-facts")).toContainText("Copied and checked5");
    await screen(page, info, "09-done");
    const copied = walk(box.dst);
    expect(copied).toHaveLength(5);
    expect(walk(box.src)).toHaveLength(6); // originals untouched

    // Undo, with confirmation.
    await page.getByRole("button", { name: "Undo this copy" }).click();
    const undo = page.getByRole("dialog", { name: "Undo this copy?" });
    await expect(undo).toContainText("5 files");
    await screen(page, info, "10-undo-confirm");
    await undo.getByRole("button", { name: "Remove 5 copies" }).click();
    await expect(page.getByTestId("undo-result")).toContainText("Removed 5 copies");
    await screen(page, info, "11-undone");
    expect(walk(box.dst)).toHaveLength(0);
    expect(walk(box.src)).toHaveLength(6);

    // Memory.
    await page.getByRole("button", { name: "Memory" }).click();
    await expect(page.getByRole("heading", { name: "Memory", exact: true })).toBeVisible();
    await expect(page.locator("tr[data-run]")).toHaveCount(1);
    await expect(page.locator("tr[data-run]")).toContainText("Undone");
    await expect(page.locator("tr[data-run]")).not.toContainText("0 files");
    await screen(page, info, "12-memory");
    g.check();
  } finally {
    await server.stop();
    expect(existsSync(server.tokenFile), "token file removed on exit").toBe(false);
    box.cleanup();
  }
});

test("reloading during a copy reattaches without starting a second one", async ({ page, context }, info) => {
  const box = new Sandbox();
  for (let i = 0; i < 12; i++) box.file(`file${i}.txt`, `content ${i}`);
  const server = await new Server(box, "250ms").start();
  const g = await guard(context, page);
  try {
    await startApp(page, server);
    await page.getByRole("button", { name: "Start" }).click();
    await chooseFolders(page, box);
    await page.getByRole("button", { name: "Save rules and scan" }).click();
    await page.getByRole("button", { name: "Next: copy" }).click();
    await page.getByRole("button", { name: "Copy 12 files" }).click();
    await page.getByRole("button", { name: "Yes, copy 12 files" }).click();
    await expect(page.getByRole("heading", { name: "Copying" })).toBeVisible();
    await expect(page.getByRole("progressbar")).toBeVisible();
    await screen(page, info, "13-copying");
    const job = await server.api<{ id: string }>("GET", "/jobs/current");
    await page.reload();
    await expect(page.getByRole("heading", { name: "Copying" })).toBeVisible();
    const again = await server.api<{ id: string }>("GET", "/jobs/current");
    expect(again.id).toBe(job.id);
    await expect(page.getByRole("heading", { name: "Done" })).toBeVisible({ timeout: 30_000 });
    const runs = await server.api<unknown[]>("GET", "/runs");
    expect(runs).toHaveLength(1);
    expect(walk(box.dst)).toHaveLength(12);
    g.check();
  } finally {
    await server.stop();
    box.cleanup();
  }
});

test("a killed server: the run resumes from Memory, nothing copied twice", async ({ page, context }, info) => {
  const box = new Sandbox();
  for (let i = 0; i < 10; i++) box.file(`f${i}.txt`, `content ${i}`);
  let server = await new Server(box, "300ms").start();
  const g = await guard(context, page);
  try {
    await startApp(page, server);
    await page.getByRole("button", { name: "Start" }).click();
    await chooseFolders(page, box);
    await page.getByRole("button", { name: "Save rules and scan" }).click();
    await page.getByRole("button", { name: "Next: copy" }).click();
    await page.getByRole("button", { name: "Copy 10 files" }).click();
    await page.getByRole("button", { name: "Yes, copy 10 files" }).click();
    await expect(page.getByRole("heading", { name: "Copying" })).toBeVisible();
    await expect.poll(() => walk(box.dst).filter((p) => !p.includes(".valkyrie-tmp-")).length, { timeout: 10_000 }).toBeGreaterThanOrEqual(3);
    await server.kill();
    const before = walk(box.dst).length;
    expect(before).toBeLessThan(10);

    // The page notices the server is gone.
    await expect(page.getByText("Valkyrie is not answering").first()).toBeVisible({ timeout: 15_000 });
    await screen(page, info, "14-disconnected");

    // Start again (a new session, as after a crash) and resume from Memory.
    server = await new Server(box, "0s").start();
    await page.goto(server.link); // a new port is a new origin, so a new session
    await page.getByRole("button", { name: "Start" }).click();
    await page.getByRole("button", { name: "Memory" }).click();
    const run = page.locator("tr[data-run]");
    await expect(run).toContainText("Interrupted after");
    await screen(page, info, "15-memory-resumable");
    await run.getByRole("button", { name: "Resume" }).click();
    await expect(page.getByText(/Copy finished: 10 files copied/)).toBeVisible({ timeout: 30_000 });
    const files = walk(box.dst);
    expect(files).toHaveLength(10);
    expect(files.filter((f) => / \(\d+\)\./.test(f))).toEqual([]); // no "(2)" duplicates
    g.check();
  } finally {
    await server.stop();
    box.cleanup();
  }
});

test("learn a rule from a correction, rescan, then forget it", async ({ page, context }, info) => {
  const box = new Sandbox();
  box.file("shots/a.cr3", "raw a");
  box.file("shots/b.cr3", "raw b");
  box.file("notes.txt", "n");
  const server = await new Server(box).start();
  const g = await guard(context, page);
  try {
    await startApp(page, server);
    await page.getByRole("button", { name: "Start" }).click();
    await chooseFolders(page, box);
    await page.getByRole("button", { name: "Save rules and scan" }).click();
    await expect(page.getByRole("heading", { name: "Check the plan" })).toBeVisible();
    // Exclude b.cr3 so we can see the exclusion survive the rescan.
    await page.getByRole("checkbox", { name: /Copy shots\/b.cr3/ }).uncheck();
    await page.getByRole("button", { name: /Change category of shots\/a.cr3/ }).click();
    const d = page.getByRole("dialog");
    await d.getByLabel("New category").fill("Raw");
    await d.getByRole("button", { name: "Suggest a rule" }).click();
    await expect(d.getByText(/Suggested rule:/)).toBeVisible();
    await screen(page, info, "16-learn-suggestion");
    const before = await server.api<{ rules: unknown[] }>("GET", "/memory");
    expect(before.rules).toHaveLength(0); // nothing saved before confirming
    await d.getByRole("button", { name: "Save this rule" }).click();
    await expect(page.getByText(/This plan is out of date/)).toBeVisible();
    await screen(page, info, "17-review-outdated");
    await page.getByRole("button", { name: "Rescan" }).click();
    await expect(page.getByText(/1 exclusion kept/)).toBeVisible();
    await expect(page.locator("tr", { hasText: "shots/a.cr3" })).toContainText("Raw");
    await expect(page.getByRole("checkbox", { name: /Copy shots\/b.cr3/ })).not.toBeChecked();

    await page.getByRole("button", { name: "Memory" }).click();
    await expect(page.locator("tr[data-rule]")).toHaveCount(1);
    await page.getByRole("button", { name: "Forget rule for cr3" }).click();
    await screen(page, info, "18-forget-confirm");
    await page.getByRole("dialog").getByRole("button", { name: "Forget" }).click();
    await expect(page.getByText("No learned rules yet")).toBeVisible();
    const after = await server.api<{ rules: unknown[] }>("GET", "/memory");
    expect(after.rules).toHaveLength(0);
    g.check();
  } finally {
    await server.stop();
    box.cleanup();
  }
});

test("review stays responsive with 50,000 rows", async ({ page, context }, info) => {
  test.setTimeout(300_000);
  const box = new Sandbox();
  for (let d = 0; d < 50; d++) for (let i = 0; i < 1000; i++) box.file(`d${d}/f${i}.txt`, `${d}-${i}`);
  const server = await new Server(box).start();
  const g = await guard(context, page);
  try {
    await startApp(page, server);
    await page.getByRole("button", { name: "Start" }).click();
    await chooseFolders(page, box);
    await page.getByRole("button", { name: "Save rules and scan" }).click();
    await expect(page.getByRole("heading", { name: "Check the plan" })).toBeVisible({ timeout: 240_000 });
    await expect(page.getByTestId("plan-summary")).toContainText("50,000 files to copy");
    const time = async (what: string, act: () => Promise<void>, done: () => Promise<void>) => {
      const t = Date.now();
      await act();
      await done();
      const ms = Date.now() - t;
      info.annotations.push({ type: "timing", description: `${what}: ${ms} ms` });
      expect(ms, what).toBeLessThan(1500);
    };
    await expect(page.locator("tbody tr")).toHaveCount(100);
    await time("next page", () => page.getByRole("button", { name: "Next", exact: true }).click(), () => expect(page.getByText("101–200 of 50,000")).toBeVisible());
    await time(
      "search",
      () => page.getByRole("searchbox").fill("d42/f999.txt"),
      () => expect(page.locator("tbody tr")).toHaveCount(1),
    );
    await page.getByRole("searchbox").fill("");
    await time("filter", () => page.getByRole("button", { name: "Skipped" }).click(), () => expect(page.getByText("No files match")).toBeVisible());
    await page.getByRole("button", { name: "All" }).click();
    const first = page.locator("tbody tr").first();
    await expect(first).toContainText("d0/f0.txt"); // the empty search applies at once
    await time(
      "exclude a row",
      () => first.getByRole("checkbox").uncheck(),
      () => expect(page.getByTestId("plan-summary")).toContainText("49,999 files to copy"),
    );
    await expect(page.locator("tr.excluded")).toHaveCount(1);
    await expect(page.locator("tr.excluded")).toContainText("d0/f0.txt");
    await screen(page, info, "19-review-50k");
    g.check();
  } finally {
    await server.stop();
    box.cleanup();
  }
});

test("a tab without a session shows how to get a new link", async ({ page, context }, info) => {
  const box = new Sandbox();
  const server = await new Server(box).start();
  const g = await guard(context, page);
  try {
    await page.goto(server.url + "/");
    await expect(page.getByRole("heading", { name: "Open Valkyrie from its link" })).toBeVisible();
    await screen(page, info, "20-signed-out");
    // A used link does not work twice; a fresh one from Enter does.
    await page.goto(server.link);
    await expect(page.getByRole("button", { name: "Start" })).toBeVisible();
    const other = await context.browser()!.newContext();
    const p2 = await other.newPage();
    await p2.goto(server.link);
    await expect(p2.getByText(/already used/)).toBeVisible();
    await p2.goto(await server.newLink());
    await expect(p2.getByRole("button", { name: "Start" })).toBeVisible();
    await other.close();
    g.check();
  } finally {
    await server.stop();
    box.cleanup();
  }
});
