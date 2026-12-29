import { type ChildProcessWithoutNullStreams, spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import AxeBuilder from "@axe-core/playwright";
import { expect, type BrowserContext, type Page, type TestInfo } from "@playwright/test";

/** Temporary folders for one test: VALKYRIE_HOME, drives root, source, destination. */
export class Sandbox {
  readonly root: string;
  readonly home: string;
  readonly drives: string;
  readonly src: string;
  readonly dst: string;
  constructor(opts: { root?: string; src?: string[]; dst?: string[] } = {}) {
    this.root = opts.root ?? mkdtempSync(join(tmpdir(), "valkyrie-e2e-"));
    this.home = join(this.root, "home");
    this.drives = join(this.root, "drives");
    this.src = join(this.drives, ...(opts.src ?? ["Camera", "DCIM"]));
    this.dst = join(this.drives, ...(opts.dst ?? ["Backup", "Sorted"]));
    mkdirSync(this.src, { recursive: true });
    mkdirSync(this.dst, { recursive: true });
    mkdirSync(this.home, { recursive: true });
  }
  file(rel: string, content: string | Buffer) {
    const p = join(this.src, rel);
    mkdirSync(dirname(p), { recursive: true });
    writeFileSync(p, content);
  }
  cleanup() {
    rmSync(this.root, { recursive: true, force: true });
  }
}

/** The real binary, started like a user would, with test-only drives and pacing. */
export class Server {
  proc!: ChildProcessWithoutNullStreams;
  url = "";
  link = "";
  tokenFile = "";
  private out = "";

  constructor(
    readonly box: Sandbox,
    readonly fileDelay = "0s",
  ) {}

  async start(): Promise<this> {
    this.out = "";
    this.tokenFile = join(this.box.root, "e2e.valkyrie-token");
    this.proc = spawn(process.env.VALKYRIE_E2E_BIN!, ["serve", "--port", "0", "--no-open", "--token-file", this.tokenFile], {
      env: {
        ...Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("VALKYRIE_"))),
        VALKYRIE_HOME: this.box.home,
        VALKYRIE_E2E_DRIVES: this.box.drives,
        VALKYRIE_E2E_FILE_DELAY: this.fileDelay,
      },
    });
    this.proc.stdout.on("data", (d: Buffer) => (this.out += d.toString()));
    this.proc.stderr.on("data", (d: Buffer) => (this.out += d.toString()));
    // The address and the one-time link can arrive in separate chunks
    // (Windows pipes split them), so wait for the link, which comes last.
    await this.waitFor(/http:\/\/127\.0\.0\.1:\d+\/#code=[\w-]+/);
    this.url = /running at (http:\/\/127\.0\.0\.1:\d+)/.exec(this.out)![1]!;
    this.link = /(http:\/\/127\.0\.0\.1:\d+\/#code=[\w-]+)/.exec(this.out)![1]!;
    return this;
  }

  private async waitFor(re: RegExp, timeout = 15_000) {
    const end = Date.now() + timeout;
    while (!re.test(this.out)) {
      if (Date.now() > end) throw new Error(`server output did not match ${re}:\n${this.out}`);
      if (this.proc.exitCode !== null) throw new Error(`server exited:\n${this.out}`);
      await new Promise((r) => setTimeout(r, 50));
    }
  }

  /** Presses Enter in the terminal and returns the fresh link it prints. */
  async newLink(): Promise<string> {
    const before = this.out.length;
    this.proc.stdin.write("\n");
    const end = Date.now() + 5000;
    let m: RegExpExecArray | null = null;
    while (!(m = /New link[^\n]*\n\s*(http:\/\/\S+)/.exec(this.out.slice(before)))) {
      if (Date.now() > end) throw new Error("no new link");
      await new Promise((r) => setTimeout(r, 50));
    }
    return m[1]!;
  }

  token(): string {
    return readFileSync(this.tokenFile, "utf8").trim();
  }

  async api<T>(method: string, path: string, body?: unknown): Promise<T> {
    const r = await fetch(this.url + "/api/v1" + path, {
      method,
      headers: { Authorization: `Bearer ${this.token()}`, ...(body ? { "Content-Type": "application/json" } : {}) },
      body: body ? JSON.stringify(body) : undefined,
    });
    return (await r.json()) as T;
  }

  /**
   * Stops cleanly: Ctrl-C (SIGINT) on macOS and Linux. Windows cannot send
   * Ctrl-C to a child process, so there the e2e-only build stops when its
   * stdin closes; release builds do not have that switch.
   */
  async stop() {
    if (this.proc.exitCode !== null) return;
    const done = new Promise((r) => this.proc.once("exit", r));
    if (process.platform === "win32") this.proc.stdin.end();
    else this.proc.kill("SIGINT");
    await done;
  }

  /** Kills without any chance to clean up, like a crash (TerminateProcess on Windows). */
  async kill() {
    const done = new Promise((r) => this.proc.once("exit", r));
    this.proc.kill("SIGKILL");
    await done;
  }
}

/**
 * Fails the test on any request that leaves this computer, any CSP
 * violation and any console error.
 */
export async function guard(context: BrowserContext, page: Page) {
  const external: string[] = [];
  const problems: string[] = [];
  await context.route("**/*", (route) => {
    const u = new URL(route.request().url());
    if (u.protocol === "data:" || u.protocol === "blob:" || u.hostname === "127.0.0.1" || u.hostname === "localhost") return route.continue();
    external.push(u.href);
    return route.abort();
  });
  page.on("console", (m) => {
    if (m.type() === "error" && !/Failed to load resource|ERR_CONNECTION_REFUSED|net::ERR|status of 4\d\d/.test(m.text())) problems.push(m.text());
  });
  page.on("pageerror", (e) => problems.push(String(e)));
  await page.addInitScript(() => {
    document.addEventListener("securitypolicyviolation", (e) => console.error(`CSP violation: ${e.violatedDirective} ${e.blockedURI}`));
  });
  return {
    check() {
      expect(external, "requests that left this computer").toEqual([]);
      expect(problems, "console errors and CSP violations").toEqual([]);
    },
  };
}

/** Runs axe on the page (every browser) and saves a screenshot (Chromium only). */
export async function screen(page: Page, info: TestInfo, name: string) {
  await page.waitForTimeout(50);
  const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "best-practice"]).analyze();
  const summary = results.violations.map((v) => `${v.id} (${v.impact}): ${v.help} — ${v.nodes.map((n) => n.target.join(" ")).slice(0, 3).join(" | ")}`);
  expect(summary, `accessibility violations on ${name}`).toEqual([]);
  if (info.project.name !== "chromium") return;
  const path = join(import.meta.dirname, "..", "screenshots", `${name}.png`);
  await page.screenshot({ path, fullPage: true });
  await info.attach(name, { path, contentType: "image/png" });
}

/** Small but real media files. */
export const content = {
  video: (n: number) => Buffer.alloc(64 * 1024, n),
  srt: (n: number) => `1\n00:00:00,000 --> 00:00:01,000\nclip ${n}\n`,
};
