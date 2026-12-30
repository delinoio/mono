// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import { pluginConsoleConfig } from "./src/config-plugin.ts";
import { pushCatalogsDefine } from "./src/push-catalogs.ts";

export default defineConfig(({ command }) => ({
  plugins: [
    // Rsbuild adds Fast Refresh only in development mode with HMR. Remove
    // this override when the Rspack plugin also honors that resolved mode
    // with an inherited production NODE_ENV.
    pluginReact({ reactRefreshOptions: { forceEnable: true } }),
    pluginConsoleConfig(process.env),
  ],
  environments: {
    web: { source: { entry: { index: "./src/test-entry.tsx" } } },
    push: {
      source: {
        entry: { sw: "./src/push-worker.ts" },
        define: pushCatalogsDefine(
          command,
          new URL("./i18n/locales.json", import.meta.url),
          new URL("./i18n/messages/", import.meta.url),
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
  dev: {
    watchFiles: {
      paths: ["i18n/messages/*.json", "i18n/locales.json"],
      type: "restart",
    },
  },
  html: {
    template: "./e2e/index.html",
    title: "SandCrew",
    favicon: "./public/icon.svg",
  },
  server: {
    // Fixed loopback port; fail instead of picking another port on conflict.
    host: "127.0.0.1",
    port: 13700,
    strictPort: true,
    // Single-page application: every route serves index.html.
    historyApiFallback: true,
  },
}));
