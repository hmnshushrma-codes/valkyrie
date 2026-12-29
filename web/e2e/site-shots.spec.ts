// Screenshots for the project page (site/img), taken from the real app with a
// mixed Downloads folder. Runs only when asked:
//   SITE_SHOTS=1 npx playwright test site-shots --project=chromium
import { mkdirSync, rmSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { Sandbox, Server } from "./harness";

test.skip(!process.env.SITE_SHOTS, "only when making site screenshots");
test.use({ viewport: { width: 1280, height: 800 }, deviceScaleFactor: 2 });

const out = join(import.meta.dirname, "..", "..", "site", "img");

// Fixed, short, impersonal paths so the pictures read well.
const root = "/tmp/valkyrie-site";

const pdf = (y: number, m: number) =>
  `%PDF-1.4\n1 0 obj\n<< /CreationDate (D:${y}${String(m).padStart(2, "0")}10120000Z) >>\nendobj\n%%EOF\n`;
const blob = (n: number, size: number) => Buffer.alloc(size, n);
const png = Buffer.from("89504e470d0a1a0a0000000d49484452000000010000000108000000003a7e9b55", "hex");

async function shot(page: Page, name: string) {
  await page.mouse.move(0, 0);
  await page.screenshot({ path: join(out, `${name}.png`) });
}

test("site screenshots", async ({ page }) => {
  test.setTimeout(120_000);
  rmSync(root, { recursive: true, force: true });
  mkdirSync(root, { recursive: true });
  mkdirSync(out, { recursive: true });
  const box = new Sandbox({ root, src: ["Downloads"], dst: ["Sorted"] });
  const files: [string, string | Buffer][] = [
    ["Invoice-March-2025.pdf", pdf(2025, 3)],
    ["Invoice-March-2025 (1).pdf", pdf(2025, 3)], // the same file downloaded twice
    ["bank-statement.pdf", pdf(2024, 11)],
    ["CV-2026.docx", blob(1, 40_000)],
    ["budget.xlsx", blob(2, 30_000)],
    ["pitch-deck.pptx", blob(3, 900_000)],
    ["brand-assets.zip", blob(4, 3_000_000)],
    ["thumbnail.psd", blob(5, 2_500_000)],
    ["b-roll-sunset.mp4", blob(6, 6_000_000)],
    ["interview-raw.mov", blob(7, 8_000_000)],
    ["podcast-ep12.mp3", blob(8, 2_000_000)],
    ["IMG_2041.HEIC", blob(9, 1_500_000)],
    ["screenshot 2026-11-02.png", png],
    ["scan0001", Buffer.concat([png, Buffer.from("scan")])],
    ["Inter.ttf", blob(10, 300_000)],
    ["export.py", "print('hello')\n"],
    ["handbook.epub", blob(11, 400_000)],
    ["installer.dmg", blob(12, 4_000_000)],
    ["mystery.xyz", "?"],
  ];
  for (const [n, c] of files) box.file(n, c);
  const server = await new Server(box, "300ms").start();
  try {
    await page.goto(server.link);
    await page.getByRole("button", { name: "Start" }).click();
    await page.getByLabel("Copy from").fill(box.src);
    await page.getByLabel("Sort into").fill(box.dst);
    await shot(page, "folders");
    await page.getByRole("button", { name: "Next: rules" }).click();
    await page.getByRole("radio", { name: "By type, then year", exact: true }).check();
    await shot(page, "rules");
    await page.getByRole("button", { name: "Save rules and scan" }).click();
    await expect(page.getByRole("button", { name: "Next: copy" })).toBeVisible({ timeout: 30_000 });
    await shot(page, "review");
    await page.getByRole("button", { name: "Next: copy" }).click();
    await page.getByRole("button", { name: /^Copy \d+ files$/ }).click();
    await page.getByRole("button", { name: /^Yes, copy/ }).click();
    await expect(page.getByTestId("rate")).toBeVisible({ timeout: 30_000 });
    await shot(page, "copying");
    await expect(page.getByRole("heading", { name: "Done" })).toBeVisible({ timeout: 60_000 });
    await shot(page, "done");
    await page.getByRole("button", { name: "Help" }).click();
    await expect(page.locator(".type-list")).toContainText("Archives");
    await shot(page, "help");
  } finally {
    await server.stop();
    rmSync(root, { recursive: true, force: true });
  }
});
