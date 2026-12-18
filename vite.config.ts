import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import type { Plugin as PostCSSPlugin } from "postcss";
import { defineConfig, transformWithOxc, type Plugin } from "vite";

const consoleApiOrigin = process.env.OPL_CONSOLE_API_ORIGIN || "http://127.0.0.1:8787";
const appsSdkKatexStyles = "/@openai/apps-sdk-ui/dist/es/styles/katex.min.css";

// This Console does not render Apps SDK Markdown/math, so its global CDN font CSS is not part of the production bundle.
function omitUnusedAppsSdkKatex(): PostCSSPlugin {
  return {
    postcssPlugin: "omit-unused-apps-sdk-katex",
    Once(root) {
      root.walk((node) => {
        const source = node.source?.input?.file?.replaceAll("\\", "/");
        if (source?.endsWith(appsSdkKatexStyles)) node.remove();
      });
    }
  };
}

function inlineThemeBootPlugin(): Plugin {
  return {
    name: "inline-theme-boot",
    apply: "build",
    async transformIndexHtml(html) {
      const bootPath = resolve(import.meta.dirname, "public/theme-boot.js");
      const raw = readFileSync(bootPath, "utf8");
      const { code } = await transformWithOxc(raw, bootPath, {
        lang: "js"
      });
      const inline = code.replace(/^\s*\/\/.*$/gm, "").replace(/^\s+/gm, "").trim().replace(/<\/script/gi, "<\\/script");
      return html.replace(/<script\s+src="\/theme-boot\.js"><\/script>/i, `<script>${inline}</script>`);
    }
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), inlineThemeBootPlugin()],
  css: {
    postcss: {
      plugins: [omitUnusedAppsSdkKatex()]
    }
  },
  build: {
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes("node_modules") && !/\.(?:css|less|sass|scss|styl|stylus|pcss|postcss)(?:$|\?)/.test(id)) {
            return "vendor";
          }
          return undefined;
        }
      }
    }
  },
  server: {
    port: 5173,
    proxy: {
      "/api": consoleApiOrigin
    }
  }
});
