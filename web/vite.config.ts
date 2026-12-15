import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv, type Plugin } from "vite";

// dist/ is embedded by Go (//go:embed all:dist) and must exist even before the
// first frontend build, so keep the tracked placeholder after emptyOutDir.
function keepDistPlaceholder(): Plugin {
  return {
    name: "keep-dist-placeholder",
    apply: "build",
    generateBundle() {
      this.emitFile({ type: "asset", fileName: ".gitkeep", source: "" });
    },
  };
}

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "PORTRAIT_");
  // The full dev stack proxies through the desktop bridge, so /_desktop,
  // /api and /ws all share the shell's stable loopback origin. A plain
  // `task dev:web` keeps talking to the node's WebUI directly.
  const proxyTarget =
    env.PORTRAIT_DEV_BRIDGE || env.PORTRAIT_DEV_PROXY || "http://127.0.0.1:17070";
  const websocketTarget = proxyTarget.replace(/^http/, "ws");

  return {
    plugins: [react(), tailwindcss(), keepDistPlaceholder()],
    build: {
      outDir: "dist",
      emptyOutDir: true,
    },
    server: {
      host: "127.0.0.1",
      port: 5173,
      strictPort: true,
      proxy: {
        "/api": {
          target: proxyTarget,
          changeOrigin: true,
        },
        "/ws": {
          target: websocketTarget,
          changeOrigin: true,
          ws: true,
        },
        "/_desktop": {
          target: proxyTarget,
          changeOrigin: true,
        },
      },
    },
  };
});
