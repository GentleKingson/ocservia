import tailwindcss from "@tailwindcss/vite";
import vue from "@vitejs/plugin-vue";
import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";

const apiTarget = process.env.VITE_API_TARGET ?? "http://127.0.0.1:8080";

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  build: {
    // Supported browsers: docs/architecture.md#web-client.
    target: ["chrome111", "edge111", "firefox128", "safari16.4"],
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          if (
            id.includes("/vue/") ||
            id.includes("/@vue/") ||
            id.includes("/vue-router/") ||
            id.includes("/pinia/") ||
            id.includes("/vue-i18n/") ||
            id.includes("/@intlify/") ||
            id.includes("/@vueuse/")
          ) {
            return "vue-core";
          }
          if (id.includes("/reka-ui/")) {
            return "reka-ui";
          }
          if (id.includes("/@lucide/")) {
            return "lucide";
          }
          return undefined;
        },
      },
    },
  },
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  server: {
    allowedHosts: ["web"],
    // Loopback by default; the container (web/Dockerfile) passes --host 0.0.0.0
    // and Compose publishes it on host loopback only.
    host: "127.0.0.1",
    port: 4173,
    proxy: {
      "/api": {
        target: apiTarget,
      },
    },
  },
});
