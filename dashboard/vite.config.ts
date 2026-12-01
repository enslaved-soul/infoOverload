import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// In dev, /api is proxied to the query service (docker compose exposes it on :8083).
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: { "/api": { target: "http://localhost:8083", rewrite: (p) => p.replace(/^\/api/, "") } },
  },
});
