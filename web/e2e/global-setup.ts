import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

/** Builds the UI and an e2e binary (test-only settings) into a temp folder. */
export default function globalSetup() {
  const web = resolve(import.meta.dirname, "..");
  execFileSync("npx", ["vite", "build"], { cwd: web, stdio: "inherit", shell: process.platform === "win32" });
  const dir = mkdtempSync(join(tmpdir(), "valkyrie-e2e-bin-"));
  const bin = join(dir, process.platform === "win32" ? "valkyrie.exe" : "valkyrie");
  execFileSync("go", ["build", "-tags", "e2e", "-o", bin, "./cmd/valkyrie"], {
    cwd: resolve(web, ".."),
    stdio: "inherit",
    env: { ...process.env, CGO_ENABLED: "0" },
  });
  process.env.VALKYRIE_E2E_BIN = bin;
  return () => rmSync(dir, { recursive: true, force: true });
}
