import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import { fileURLToPath } from "node:url";

// The images and the film are imported from ../../www, so the dev server is
// allowed to read the repository root.
const root = fileURLToPath(new URL("../..", import.meta.url));

export default defineConfig({
  plugins: [react()],
  server: { port: 3005, fs: { allow: [root] } },
  preview: { port: 3005 },
});
