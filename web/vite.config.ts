import { readFileSync } from "node:fs";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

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

export default defineConfig({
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
});
