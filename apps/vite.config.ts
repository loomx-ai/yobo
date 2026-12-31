import { defineConfig, searchForWorkspaceRoot } from "vite";
import react from "@vitejs/plugin-react";
import { basename, dirname, resolve } from "node:path";
export default defineConfig({
  root: resolve(import.meta.dirname, "desktop"),
  plugins: [react()],
  resolve: { alias: { "yobo-apps/errors": resolve(import.meta.dirname, "shared/errors.cjs") } },
  // This module is also consumed by Electron's CommonJS main process. Prebundle
  // it for native browser ESM in dev, just as the production build converts it.
  optimizeDeps: { include: ["yobo-apps/errors"] },
  server: {
    host: "127.0.0.1",
    fs: { allow: [
      searchForWorkspaceRoot(import.meta.dirname),
      resolve(import.meta.dirname, "../server/assets/connector_copy.json.gz"),
      resolve(import.meta.dirname, "../server/internal/engine/agents"),
    ] },
    port: 5173,
    strictPort: true,
    proxy: {
      "/v1": { target: "http://127.0.0.1:45731", changeOrigin: true },
      "/health": { target: "http://127.0.0.1:45731", changeOrigin: true },
    },
  },
  build: {
    outDir: resolve(import.meta.dirname, "dist"),
    emptyOutDir: true,
    // Keep even small logos out of startup JavaScript as the catalog grows.
    assetsInlineLimit(file) {
      if (basename(dirname(file)) === "agent-logos") return false;
    },
    rollupOptions: {
      input: {
        desktop: resolve(import.meta.dirname, "desktop/index.html"),
      },
      output: {
        manualChunks(id) {
          if (id.endsWith("/shared/error-messages.json"))
            return "error-translations";
          if (/\/shared\/locales\/zh-(CN|TW)\.json$/.test(id))
            return "ui-translations";
          // Keep React's shared CommonJS helpers with its runtime so Markdown
          // can depend on React without introducing a reverse chunk dependency.
          if (id.includes("commonjsHelpers") || /\/node_modules\/(react|react-dom|scheduler)\//.test(id))
            return "vendor-react";
          if (/\/node_modules\/(react-markdown|unified|remark-parse|linkify-it|micromark(?:-[^/]+)?)\//.test(id))
            return "vendor-markdown";
          if (id.includes("/node_modules/pinyin-pro/"))
            return "vendor-pinyin";
          if (id.includes("/node_modules/lucide-react/"))
            return "vendor-icons";
        },
      },
    },
  },
});
