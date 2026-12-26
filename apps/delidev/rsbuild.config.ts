// SPDX-License-Identifier: Apache-2.0
import { defineConfig, type RsbuildPlugin } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";
import { npmLicenses, npmLicensesAsset } from "./third-party-licenses.mjs";

// `tauri android dev` and `tauri ios dev` on a physical device set
// `TAURI_DEV_HOST` to a LAN address that the device can reach. Desktop
// development and emulators keep the loopback host.
const devHost = process.env.TAURI_DEV_HOST || "127.0.0.1";

// The bundler records every file that it reads, so the license file also covers
// imported style sheets and a new dependency needs no entry anywhere.
const thirdPartyLicenses: RsbuildPlugin = {
  name: "delidev-third-party-licenses",
  apply: "build",
  setup(api) {
    api.processAssets({ stage: "additional" }, ({ compilation, sources }) => {
      compilation.emitAsset(
        npmLicensesAsset,
        new sources.RawSource(npmLicenses(compilation.fileDependencies)),
      );
    });
  },
};

export default defineConfig({
  plugins: [pluginReact(), thirdPartyLicenses],
  html: {
    // Rsbuild can only set attributes on `<html>` through a custom template.
    // The template must not carry a title; Rsbuild injects title and favicon.
    template: "./index.html",
    title: "DeliDev",
    favicon: "./public/icon.svg",
    meta: {
      // `cover` gives the app the safe area insets of a phone.
      viewport: "width=device-width, initial-scale=1, viewport-fit=cover",
    },
  },
  server: {
    // Fixed port that `build.devUrl` in `src-tauri/tauri.conf.json` names;
    // fail instead of picking another port on conflict.
    host: devHost,
    port: 13200,
    strictPort: true,
  },
});
