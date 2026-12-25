// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "e2e";
import { web } from "@e2e-dev/web";
import { requiredEnv } from "./e2e-api/env.ts";
import { rsbuildBin } from "./e2e/rsbuild-bin.ts";

// This suite runs the console against a real control plane. `e2e.config.ts`
// runs the larger suite against the in-browser fake API. The Go test
// TestConsole (servers/ownsand-api/e2e/console_test.go) starts the control
// plane, its database and a device agent, and then runs this config.
//
// The control plane accepts browser requests only from this origin
// (CORS_ORIGINS), so the harness selects the port, not the runner.
const consoleUrl = requiredEnv("OWNSAND_E2E_CONSOLE_URL");

export default defineConfig({
  projectId: "@apps/ownsand",
  tests: "e2e-api/**/*.e2e.ts",
  // Separate from the output of the fake API suite.
  output: ".e2e/api",
  targets: [
    {
      engine: web({ locale: "en-US" }),
      app: {
        url: consoleUrl,
        command: {
          executable: process.execPath,
          // The Rsbuild config of the console, without the fixtures of `e2e/`.
          // `e2e-api/` has no `.env` files, so local files of the app root do
          // not change the suite. `--no-env` does the same, but it also stops
          // Rsbuild from inlining the `PUBLIC_*` values of `env` below.
          args: [
            rsbuildBin,
            "dev",
            "--env-dir",
            "e2e-api",
            "--host",
            "127.0.0.1",
            "--port",
            "{port}",
          ],
          env: {
            PUBLIC_API_ORIGIN: requiredEnv("OWNSAND_E2E_API_URL"),
            PUBLIC_LOGTO_ENDPOINT: requiredEnv("OWNSAND_E2E_LOGTO_ENDPOINT"),
            PUBLIC_LOGTO_APP_ID: requiredEnv("OWNSAND_E2E_LOGTO_APP_ID"),
          },
          log: ".e2e/api/logs/app.log",
        },
      },
    },
  ],
});
