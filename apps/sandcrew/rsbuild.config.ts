// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import registry from "./i18n/locales.json";
import { pluginConsoleConfig } from "./src/config-plugin.ts";
import { type PushCatalog, pushKeys } from "./src/push-copy.ts";

function pushCatalogs(): Record<string, PushCatalog> {
  return Object.fromEntries(
    registry.locales.map(({ lang }) => {
      const file = new URL(`./i18n/messages/${lang}.json`, import.meta.url);
      const messages = JSON.parse(readFileSync(file, "utf8"));
      const selected = Object.fromEntries(
        pushKeys.map((key) => {
          const text = messages[key];
          if (typeof text !== "string") {
            throw new Error(
              `Missing push notification message ${lang}: ${key}`,
            );
          }
          return [key, text];
        }),
      ) as PushCatalog;
      return [lang, selected];
    }),
  );
}

export default defineConfig({
  plugins: [
    // Rsbuild adds Fast Refresh only in development mode with HMR. Remove
    // this override when the Rspack plugin also honors that resolved mode
    // with an inherited production NODE_ENV.
    pluginReact({ reactRefreshOptions: { forceEnable: true } }),
    pluginConsoleConfig(process.env),
  ],
  environments: {
    web: {},
    push: {
      source: {
        entry: { sw: "./src/push-worker.ts" },
        define: { PUSH_CATALOGS: JSON.stringify(pushCatalogs()) },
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
    template: "./index.html",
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
});
