import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// In dev, /api is proxied to the query service (docker compose exposes it on :8083). Point it elsewhere with
// API_TARGET, e.g. API_TARGET=https://app.example.com/api to develop the UI against a deployed server.
const target = process.env.API_TARGET ?? "http://localhost:8083";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: { "/api": { target, changeOrigin: true, rewrite: (p) => p.replace(/^\/api/, "") } },
  },
});
