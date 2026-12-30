/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";

// Same-origin in dev and in the container: /api -> the Go API, /kratos -> Ory
// Kratos public API. The browser never talks to either directly, so there is no
// CORS to configure and the session token stays in a header the API expects.
const api = process.env.API_URL ?? "http://localhost:8080";
const kratos = process.env.KRATOS_URL ?? "http://localhost:4433";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  server: {
    port: 5173,
    proxy: {
      "/api": { target: api, changeOrigin: true, rewrite: (p) => p.replace(/^\/api/, "") },
      "/kratos": {
        target: kratos,
        changeOrigin: true,
        rewrite: (p) => p.replace(/^\/kratos/, ""),
        // Kratos refuses API (native) flows that look like browser requests.
        configure: (proxy) =>
          proxy.on("proxyReq", (req) => {
            req.removeHeader("cookie");
            req.removeHeader("origin");
          }),
      },
    },
  },
  test: { environment: "jsdom" },
});
