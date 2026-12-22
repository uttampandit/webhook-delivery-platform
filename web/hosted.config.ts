import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
export default defineConfig(({ mode }) => ({
  define: { "process.env.NODE_ENV": JSON.stringify("production") },
  plugins: [react()],
  build: {
    outDir: mode === "operator" ? "dist/operator" : "dist/hosted",
    lib: {
      entry: mode === "operator" ? "src/hosted/owner.tsx" : "src/hosted/main.tsx",
      formats: ["es"],
      fileName: () => "app.js",
      cssFileName: "app",
    },
  },
}));
