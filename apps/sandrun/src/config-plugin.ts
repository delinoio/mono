// SPDX-License-Identifier: Apache-2.0
import type { RsbuildPlugin } from "@rsbuild/core";
import {
  type ConsoleBuildEnv,
  normalizeMockFlag,
  readConsoleConfig,
} from "./config.ts";

/**
 * The public settings that Rsbuild inlines from the process environment and
 * `.env` files, except for the mock flag, which the plugin always inlines.
 */
const EXPLICIT_PUBLIC_SETTINGS = [
  "PUBLIC_API_ORIGIN",
  "PUBLIC_LOGTO_ENDPOINT",
  "PUBLIC_LOGTO_APP_ID",
  "PUBLIC_LOGTO_SCOPES",
] as const satisfies readonly (keyof ConsoleBuildEnv)[];

export function pluginConsoleConfig(env: ConsoleBuildEnv): RsbuildPlugin {
  return {
    name: "sandrun:console-config",
    setup(api) {
      api.modifyEnvironmentConfig((config) => {
        // Preview serves files with their compiled values.
        if (api.context.action === "preview") {
          return;
        }

        // The resolved mode also sets import.meta.env.PROD in the bundle.
        readConsoleConfig(env, { production: config.mode === "production" });

        // `rsbuild dev --no-env` skips Rsbuild's automatic `import.meta.env`
        // definitions, so the bundle would ignore the settings that the check
        // above accepted and fall back to the defaults. Inline each explicit
        // setting that Rsbuild has not defined, so a dotenv run keeps its own
        // definitions and the process-over-file precedence.
        for (const name of EXPLICIT_PUBLIC_SETTINGS) {
          const key = `import.meta.env.${name}`;
          const value = env[name];
          if (value !== undefined && !(key in config.source.define)) {
            config.source.define[key] = JSON.stringify(value);
          }
        }

        // Inline the normalized flag even when unset so the minifier can
        // drop the mock transport and padded true enables it with mock sign-in.
        config.source.define["import.meta.env.PUBLIC_SANDRUN_MOCK_API"] =
          JSON.stringify(normalizeMockFlag(env.PUBLIC_SANDRUN_MOCK_API));
      });
    },
  };
}
