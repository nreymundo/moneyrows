import { lstatSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// Vite's emptyOutDir follows symlinks: a symlinked web/dist would redirect
// recursive deletion into the symlink target (for example the persistent
// /data volume). Refuse to build when the output directory is a symlink,
// including a dangling one. This runs at config load, before Vite empties
// the output directory. Symlinked ancestor directories (web itself) are
// refused by the Makefile and dev-services.sh entrypoints before Vite runs.
function assertNoSymlink(path: string): void {
  // throwIfNoEntry: false returns undefined only when the path does not
  // exist; other errors (for example EACCES) still propagate.
  if (lstatSync(path, { throwIfNoEntry: false })?.isSymbolicLink()) {
    throw new Error(
      `Refusing to build: ${path} is a symlink; remove it and rerun`,
    );
  }
}

const backendTarget =
  process.env["VITE_PROXY_TARGET"] ?? "http://127.0.0.1:8080";
const appHost = process.env["VITE_APP_HOST"] ?? "localhost";
const tlsCert = process.env["VITE_TLS_CERT"];
const tlsKey = process.env["VITE_TLS_KEY"];
const hmrHost = process.env["VITE_HMR_HOST"];
const hmrProtocol = process.env["VITE_HMR_PROTOCOL"];
const https =
  tlsCert && tlsKey
    ? { cert: readFileSync(tlsCert), key: readFileSync(tlsKey) }
    : undefined;

export default defineConfig(({ command }) => {
  if (command === "build") {
    assertNoSymlink(resolve("dist"));
  }
  return {
    plugins: [react()],
    server: {
      host: "0.0.0.0",
      port: 5173,
      strictPort: true,
      allowedHosts: [appHost],
      ...(https ? { https } : {}),
      hmr: {
        ...(hmrHost ? { host: hmrHost } : {}),
        ...(hmrProtocol === "wss" ? { protocol: "wss" as const } : {}),
      },
      proxy: {
        "/api": {
          target: backendTarget,
          changeOrigin: true,
        },
        "/auth": {
          target: backendTarget,
          changeOrigin: true,
        },
      },
    },
    build: {
      outDir: "dist",
      emptyOutDir: true,
    },
  };
});
