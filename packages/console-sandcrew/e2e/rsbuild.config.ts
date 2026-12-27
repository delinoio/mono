// SPDX-License-Identifier: Apache-2.0
import { defineConfig, mergeRsbuildConfig } from "@rsbuild/core";
import consoleConfig from "../e2e-base.config.ts";

// The console config is a function of the Rsbuild command, so resolve it with
// the same parameters before merging the end-to-end entries.
export default defineConfig(async (params) =>
  mergeRsbuildConfig(await consoleConfig(params), {
    environments: {
      web: {
        source: {
          entry: {
            index: "./src/test-entry.tsx",
            "auth-storage": "./e2e/auth-storage-fixture.tsx",
          },
        },
      },
    },
  }),
);
