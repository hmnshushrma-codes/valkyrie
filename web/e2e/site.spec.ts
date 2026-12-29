// The project page (site/) passes the same accessibility checks as the app,
// and works at phone and desktop widths.
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";

const page_ = pathToFileURL(join(import.meta.dirname, "..", "..", "site", "index.html")).href;

for (const [name, viewport] of [
  ["desktop", { width: 1280, height: 900 }],
  ["phone", { width: 390, height: 844 }],
] as const) {
  test(`project page: accessible on ${name}`, async ({ page, browserName }) => {
    await page.setViewportSize(viewport);
    const blocked: string[] = [];
    page.on("request", (r) => {
      if (!r.url().startsWith("file:")) blocked.push(r.url());
    });
    await page.goto(page_);
    await expect(page.getByRole("heading", { level: 1 })).toContainText("Declutter");
    await expect(page.getByRole("heading", { name: "Why I built it" })).toBeVisible();
    const results = await new AxeBuilder({ page }).analyze();
    expect(results.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(", ")}`)).toEqual([]);
    // Nothing loads from anywhere else.
    expect(blocked).toEqual([]);
    // Every image loads (scroll so lazy images are fetched).
    for (const img of await page.locator("img").all()) await img.scrollIntoViewIfNeeded();
    await expect.poll(() => page.evaluate(() => [...document.images].filter((i) => !i.complete || i.naturalWidth === 0).map((i) => i.src))).toEqual([]);
    await page.evaluate(() => window.scrollTo(0, 0));
    // No sideways scrolling on a phone.
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    if (browserName === "chromium") await page.screenshot({ path: join(import.meta.dirname, "..", "screenshots", `site-${name}.png`), fullPage: true });
  });
}
