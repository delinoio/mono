// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import { readConfig } from "./src/config.ts";

export default defineConfig(({ command }) => {
  if (command !== "preview") readConfig(process.env);
  return {
    plugins: [pluginReact()],
    html: {
      template: "./index.html",
      title: "SandFlow",
      favicon: "./public/icon.svg",
    },
    server: {
      host: "127.0.0.1",
      port: 14000,
      strictPort: true,
      historyApiFallback: true,
    },
  };
});
