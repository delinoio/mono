// SPDX-License-Identifier: Apache-2.0
import { defineConfig, type RsbuildPlugin } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";

import {
  npmLicenses,
  npmLicensesAsset,
} from "../delidev/third-party-licenses.mjs";

const licenses: RsbuildPlugin = {
  name: "lino-third-party-licenses",
  apply: "build",
  setup(api) {
    api.processAssets({ stage: "additional" }, ({ compilation, sources }) => {
      compilation.emitAsset(
        npmLicensesAsset,
        new sources.RawSource(
          npmLicenses(compilation.fileDependencies, "Lino"),
        ),
      );
    });
  },
};

export default defineConfig({
  plugins: [pluginReact(), licenses],
  html: {
    template: "./index.html",
    title: "Lino",
    favicon: "./public/icon.svg",
    meta: {
      viewport: "width=device-width, initial-scale=1, viewport-fit=cover",
    },
  },
  // This must match the native shell's devUrl.
  server: {
    host: process.env.TAURI_DEV_HOST || "localhost",
    port: 1420,
    strictPort: true,
  },
});
