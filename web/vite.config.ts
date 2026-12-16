import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "node:path";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "./src") } },
  build: {
    rolldownOptions: {
      output: {
        // Keep shared dependencies stable across app edits. Avoid pulling
        // route-specific chart and terminal libraries into the first visit.
        codeSplitting: {
          includeDependenciesRecursively: true,
          groups: [
            { name: "react", test: /node_modules\/(react|react-dom|react-router|scheduler)\//, priority: 2 },
            { name: "controls", test: /node_modules\/(@radix-ui|radix-ui|@floating-ui)\//, priority: 1 },
            // Group the entry's remaining static imports into one request.
            { name: "app", test: /\/src\/main\.tsx$/ },
          ],
        },
      },
    },
  },
  server: {
    proxy: { "/api": { target: "http://127.0.0.1:7333", ws: true } },
  },
});
