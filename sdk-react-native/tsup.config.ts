import { defineConfig } from "tsup";

export default defineConfig({
  entry: ["src/index.ts"],
  format: ["esm", "cjs"],
  // The private core is bundled in; react-native and AsyncStorage come from the host app.
  noExternal: ["@infooverload/core"],
  external: ["react-native", "@react-native-async-storage/async-storage", "@react-native-community/netinfo"],
  dts: { resolve: true },
  sourcemap: true,
  clean: true,
  target: "es2019",
});
