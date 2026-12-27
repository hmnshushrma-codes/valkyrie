/// <reference types="vitest/config" />
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import { writeFileSync } from "node:fs";
import { resolve } from "node:path";

const here = import.meta.dirname;
const outDir = resolve(here, "../internal/webui/dist");
const api = process.env.VALKYRIE_API ?? "http://127.0.0.1:8787";

// go:embed needs the folder to exist even before a build, so put the
// placeholder back after Vite empties it.
const keepPlaceholder: Plugin = {
  name: "keep-placeholder",
  closeBundle() {
    writeFileSync(resolve(outDir, ".keep"), "");
  },
};

export default defineConfig({
  plugins: [react(), keepPlaceholder],
  build: {
    outDir,
    emptyOutDir: true,
    assetsInlineLimit: 0,
    sourcemap: false,
  },
  server: {
    host: "127.0.0.1",
    port: 5173,
    strictPort: true,
    fs: { allow: [here, resolve(here, "../tools/voice")] },
    // The Go server's Host and Origin checks stay on. The proxy rewrites
    // Host (changeOrigin), and rewrites Origin only for requests from this
    // dev page itself; any other origin is passed through and refused.
    proxy: {
      "/api": {
        target: api,
        changeOrigin: true,
        configure(proxy) {
          proxy.on("proxyReq", (req) => {
            const origin = req.getHeader("origin");
            if (origin === "http://127.0.0.1:5173" || origin === "http://localhost:5173") req.setHeader("origin", api);
          });
        },
      },
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
