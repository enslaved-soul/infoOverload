import { defineConfig } from "tsup";

export default defineConfig({
  entry: ["src/index.ts"],
  format: ["esm", "cjs", "iife"],
  globalName: "InfoOverload",
  // @infooverload/core is private: bundle it (code and types) so the published package is self-contained.
  noExternal: ["@infooverload/core"],
  dts: { resolve: true },
  minify: true,
  sourcemap: true,
  clean: true,
  target: "es2019",
});
