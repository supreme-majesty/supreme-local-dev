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
        // Use exact package entries (never substring matches like "/react/"
        // which also match "@xyflow/react" / "@monaco-editor/react" and create
        // circular chunk imports). Heavy page-only libraries (@xterm, recharts,
        // @xyflow, @monaco-editor) stay inside their lazy route graphs.
        manualChunks: {
          "vendor-react": ["react", "react-dom", "react-router-dom"],
          "vendor-query": ["@tanstack/react-query"],
          "vendor-icons": ["lucide-react"],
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
