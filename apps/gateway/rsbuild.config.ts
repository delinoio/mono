// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { defineConfig, type RsbuildPluginAPI } from "@rsbuild/core";
import { pluginReact } from "@rsbuild/plugin-react";

export default defineConfig({
  plugins: [
    pluginReact(),
    {
      name: "gateway-console-notices",
      setup(api: RsbuildPluginAPI) {
        api.processAssets(
          { stage: "additional" },
          ({ compilation, sources }) => {
            const local = createRequire(import.meta.url);
            const reactDom = createRequire(local.resolve("react-dom"));
            const notices = ["react", "react-dom", "scheduler"].map((name) => {
              // Resolve React DOM's private dependency through its own pnpm links.
              const resolver = name === "scheduler" ? reactDom : local;
              const path = resolver.resolve(name + "/package.json");
              const { version } = JSON.parse(readFileSync(path, "utf8"));
              return (
                "--- " +
                name +
                "@" +
                version +
                " / LICENSE ---\n" +
                readFileSync(join(dirname(path), "LICENSE"), "utf8")
              );
            });
            compilation.emitAsset(
              "console/notices.txt",
              new sources.RawSource(notices.join("\n")),
            );
            compilation.emitAsset(
              "console/icon.svg",
              new sources.RawSource(
                readFileSync(
                  new URL("./public/icon.svg", import.meta.url),
                  "utf8",
                ),
              ),
            );
          },
        );
      },
    },
  ],
  source: { entry: { index: ["./src/console.css", "./src/main.tsx"] } },
  // The Go handler serves these fixed asset URLs and the catalogs beside them.
  html: { template: "./src/index.html", inject: false },
  output: {
    distPath: { js: "console", css: "console" },
    filename: { js: "console.js", css: "console.css" },
    sourceMap: false,
    legalComments: "inline",
  },
  // Each target catalog is one file that loads only when it is selected.
  tools: {
    rspack: { output: { chunkFilename: "console/messages/[name].js" } },
  },
  performance: { chunkSplit: { strategy: "all-in-one" } },
  server: {
    host: "127.0.0.1",
    port: 13801,
    strictPort: true,
    htmlFallback: false,
    cors: false,
    headers: {
      "Cache-Control": "no-store",
      "Content-Security-Policy":
        "frame-ancestors 'none'; form-action 'none'; base-uri 'none'",
      "Referrer-Policy": "no-referrer",
      "X-Content-Type-Options": "nosniff",
    },
    proxy: {
      "/delino.gateway.v1.ManagementService/Execute": "http://127.0.0.1:13800",
    },
  },
});
