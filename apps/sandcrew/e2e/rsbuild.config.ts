// SPDX-License-Identifier: Apache-2.0
import { mergeRsbuildConfig } from "@rsbuild/core";
import consoleConfig from "../rsbuild.config.ts";

export default mergeRsbuildConfig(consoleConfig, {
  environments: {
    web: {
      source: {
        entry: {
          index: "./src/index.tsx",
          "auth-storage": "./e2e/auth-storage-fixture.tsx",
        },
      },
    },
  },
});
