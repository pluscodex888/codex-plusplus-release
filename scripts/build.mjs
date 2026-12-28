import { build } from "esbuild";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
await build({
  absWorkingDir: root,
  entryPoints: ["packages/runtime/src/preload/index.ts"],
  outfile: resolve(process.env.FRONTEND_OUTDIR || resolve(root, "dist"), "preload.js"),
  bundle: true,
  platform: "browser",
  target: "es2022",
  format: "cjs",
  external: ["electron"],
  preserveSymlinks: true,
  logLevel: "info"
});
