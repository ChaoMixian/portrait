import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, loadEnv } from "vite";

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, ".", "PORTRAIT_");
  const proxyTarget = env.PORTRAIT_DEV_PROXY || "http://127.0.0.1:17070";
  const websocketTarget = proxyTarget.replace(/^http/, "ws");

  return {
    plugins: [react(), tailwindcss()],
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
      },
    },
  };
});
