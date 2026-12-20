// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rsbuild/core";

export default defineConfig({
  source: { entry: { index: ["./src/console.css", "./src/console.js"] } },
  // Go-only installs serve the same template and URLs directly from src.
  html: { template: "./src/index.html", inject: false },
  output: {
    distPath: { js: "console", css: "console" },
    filename: { js: "console.js", css: "console.css" },
    sourceMap: false,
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
