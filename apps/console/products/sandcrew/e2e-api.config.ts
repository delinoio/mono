// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "e2e";
import { web } from "@e2e-dev/web";
import { consoleApp } from "../../../../scripts/dev/e2e-api/config.ts";

export default defineConfig({
  projectId: "@apps/console-sandcrew",
  tests: "e2e-api/**/*.e2e.ts",
  output: ".e2e/api",
  targets: [
    {
      engine: web({ locale: "en-US" }),
      app: consoleApp(import.meta.url, "e2e-base.config.ts"),
    },
  ],
});
