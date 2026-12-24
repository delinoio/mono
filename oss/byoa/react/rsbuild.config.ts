// SPDX-License-Identifier: Apache-2.0
//
// The playground shows the components with a `byoa` in memory.
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";

export default defineConfig({
  plugins: [pluginReact()],
  source: { entry: { index: "./playground/index.tsx" } },
  html: { title: "BYOA playground" },
  server: { host: "127.0.0.1" },
});
