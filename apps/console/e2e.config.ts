// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, resolve } from "node:path";
import { web } from "@e2e-dev/web";
import { gateway } from "ai";
import type { E2EConfig } from "e2e";

const manifest = createRequire(import.meta.url).resolve(
  "@rsbuild/core/package.json",
);
const { bin } = JSON.parse(readFileSync(manifest, "utf8"));

export default {
  projectId: "@apps/console",
  tests: "e2e/**/*.e2e.ts",
  targets: [
    {
      engine: web({ locale: "en-US", timezoneId: "America/Los_Angeles" }),
      app: {
        url: "http://127.0.0.1:0",
        command: {
          executable: process.execPath,
          args: [
            resolve(dirname(manifest), bin.rsbuild),
            "dev",
            "--no-env",
            "--config",
            "e2e/rsbuild.config.ts",
            "--host",
            "127.0.0.1",
            "--port",
            "{port}",
          ],
          log: ".e2e/logs/app.log",
        },
      },
    },
  ],
  agents: { default: { model: gateway("openai/gpt-6-luna-fast") } },
} satisfies E2EConfig;
