import {defineConfig} from "vite";
import react from "@vitejs/plugin-react";
export default defineConfig({
  define:{"process.env.NODE_ENV":JSON.stringify("production")},
  plugins:[react()],
  build:{outDir:"dist/hosted",lib:{entry:"src/hosted/main.tsx",formats:["es"],fileName:()=>"app.js",cssFileName:"app"}}
});
