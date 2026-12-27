// SPDX-License-Identifier: Apache-2.0
import type { E2EConfig } from "e2e";
import { web } from "@e2e-dev/web";
import { gateway } from "ai";
import { rsbuildBin } from "./e2e/rsbuild-bin.ts";

export default {
  projectId: "@console/ownsand",
  tests: "e2e/**/*.e2e.ts",
  targets: [
    {
      // The console selects its language from the browser languages
      // (docs/repository-localization-contract.md). Pin English, so the
      // suite does not depend on the locale of the machine that runs it.
      // Pin a time zone west of UTC too. In a UTC browser, a billing month
      // that is formatted in local time looks the same as the UTC month, so
      // the billing month tests could not detect the missing UTC option.
      engine: web({ locale: "en-US", timezoneId: "America/Los_Angeles" }),
      app: {
        // Port 0 selects a free loopback port, so the suite does not conflict
        // with the fixed development port used by `pnpm dev`.
        url: "http://127.0.0.1:0",
        command: {
          executable: process.execPath,
          // `--no-env` stops Rsbuild from loading `.env` and `.env.local` from the
          // app root, so a developer's local values (for example an invalid
          // `PUBLIC_API_ORIGIN`) cannot break the suite.
          args: [
            rsbuildBin,
            "dev",
            "--no-env",
            "--config",
            "e2e/rsbuild.config.ts",
            "--host",
            "127.0.0.1",
            "--port",
            "{port}",
          ],
          // The runner passes only PATH, HOME and temporary-directory
          // variables to the app command. The suite runs against the
          // in-browser fake API with a fake signed-in user, because it has no
          // control plane and no Logto tenant.
          //
          // The value is deliberately padded with spaces. The build must
          // trim it so the mock sign-in and the mock transport agree; if the
          // trimming in rsbuild.config.ts is reverted, sign-in succeeds but
          // the console calls the real API and the seeded data never loads.
          env: {
            PUBLIC_OWNSAND_MOCK_API: " true ",
            // The app must start with nonbreaking spaces around the origin.
            PUBLIC_API_ORIGIN: "\u00a0https://api.example.test/\u00a0",
          },
          log: ".e2e/logs/app.log",
        },
      },
    },
  ],
  // Model for `agent.*` steps. `gateway()` reads AI_GATEWAY_API_KEY or a
  // Vercel OIDC token. Tests without agent steps do not call the model.
  agents: {
    default: {
      model: gateway("openai/gpt-6-luna-fast"),
    },
  },
} satisfies E2EConfig;
