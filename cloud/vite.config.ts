import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { defineConfig, transformWithEsbuild, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

function inlineThemeBootPlugin(): Plugin {
  return {
    name: "inline-theme-boot",
    apply: "build",
    async transformIndexHtml(html) {
      const bootPath = resolve(import.meta.dirname, "public/theme-boot.js");
      const raw = readFileSync(bootPath, "utf8");
      const { code } = await transformWithEsbuild(raw, bootPath, {
        minify: true,
        loader: "js",
        target: "es2020",
      });
      const inline = code.trim().replace(/<\/script/gi, "<\\/script");
      return html.replace(/<script\s+src="\/theme-boot\.js"><\/script>/i, `<script>${inline}</script>`);
    },
  };
}

export default defineConfig({
  plugins: [react(), inlineThemeBootPlugin()],
  server: {
    host: "127.0.0.1",
    port: Number(process.env.VITE_PORT ?? 5173),
    proxy: {
      "/api": {
        target: `http://127.0.0.1:${process.env.PORT ?? 8788}`,
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "web",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (
            id.includes("/node_modules/react/") ||
            id.includes("/node_modules/react-dom/") ||
            id.includes("/node_modules/scheduler/")
          ) {
            return "vendor-react";
          }
          return undefined;
        },
      },
    },
  },
});
