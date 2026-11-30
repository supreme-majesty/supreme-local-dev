import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "path";

import packageJson from "./package.json";

// https://vite.dev/config/
export default defineConfig({
  define: {
    __APP_VERSION__: JSON.stringify(packageJson.version),
  },
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return;
          if (id.includes("react-router") || id.includes("react-dom") || id.includes("/react/")) {
            return "vendor-react";
          }
          if (id.includes("@tanstack")) {
            return "vendor-query";
          }
          if (id.includes("lucide-react")) {
            return "vendor-icons";
          }
          if (id.includes("@xyflow")) {
            return "vendor-flow";
          }
          if (id.includes("recharts") || id.includes("d3-") || id.includes("victory-vendor")) {
            return "vendor-charts";
          }
          if (id.includes("@monaco-editor")) {
            return "vendor-monaco";
          }
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      // SLD only accepts writes and WebSocket handshakes from its own origin,
      // so the dev proxy presents requests as coming from it.
      "/api": {
        target: "http://localhost:2025",
        changeOrigin: true,
        ws: true,
        headers: { Origin: "http://localhost:2025" },
      },
    },
  },
});
