// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import { readConsoleConfig } from "./src/config.ts";

export default defineConfig(({ command, envMode }) => {
  // Reject invalid settings before the bundle inlines them. Preview serves an
  // existing build with the settings compiled into it.
  if (command !== "preview") {
    readConsoleConfig(process.env, { production: envMode === "production" });
  }
  return {
    plugins: [pluginReact()],
    html: {
      template: "./index.html",
      title: "Delino Gateway Cloud",
      favicon: "./public/icon.svg",
    },
    server: {
      // Fixed loopback port; fail instead of picking another port on conflict.
      host: "127.0.0.1",
      port: 13900,
      strictPort: true,
      // Single-page application: every route serves index.html.
      historyApiFallback: true,
    },
  };
});
