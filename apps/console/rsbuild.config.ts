// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import { pushCatalogsDefine } from "./products/sandcrew/src/push-catalogs.ts";
import { readConfig } from "./src/config.ts";

export default defineConfig(({ command }) => {
  if (command !== "preview") readConfig(process.env);
  return {
    plugins: [pluginReact()],
    environments: {
      web: {},
      push: {
        source: {
          entry: { sw: "./products/sandcrew/src/push-worker.ts" },
          define: pushCatalogsDefine(
            command,
            new URL("./products/sandcrew/i18n/locales.json", import.meta.url),
            new URL("./products/sandcrew/i18n/messages/", import.meta.url),
          ),
        },
        output: {
          target: "web-worker",
          distPath: { js: "" },
          filename: { js: "[name].js" },
          sourceMap: { js: false },
        },
        tools: { rspack: { optimization: { splitChunks: false } } },
        dev: { hmr: false },
      },
    },
    html: {
      template: "./index.html",
      title: "Delino Console",
      favicon: "./public/icon.svg",
    },
    server: {
      host: "127.0.0.1",
      port: 14100,
      strictPort: true,
      historyApiFallback: true,
    },
  };
});
