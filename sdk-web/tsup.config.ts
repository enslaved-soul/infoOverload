import { defineConfig } from "tsup";

export default defineConfig({
  entry: ["src/index.ts"],
  format: ["esm", "cjs", "iife"],
  globalName: "InfoOverload",
  dts: true,
  minify: true,
  sourcemap: true,
  clean: true,
  target: "es2019",
});
