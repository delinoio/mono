// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { mergeRsbuildConfig } from "@rsbuild/core";
import consoleConfig from "../e2e-base.config.ts";

export default mergeRsbuildConfig(consoleConfig, {
  resolve: {
    alias: {
      "./mock/mock-api.ts$": fileURLToPath(
        new URL("./profile-integration-mock.ts", import.meta.url),
      ),
    },
  },
  source: {
    entry: {
      index: "./src/test-entry.tsx",
      "auth-storage": "./e2e/auth-storage-fixture.tsx",
      "github-setup-visit-fixture": "./e2e/github-setup-visit-fixture.tsx",
      "invitation-visit-fixture": "./e2e/invitation-visit-fixture.tsx",
      "work-source-refresh-fixture": "./e2e/work-source-refresh-fixture.tsx",
      "direct-action-fixture": "./e2e/direct-action-fixture.tsx",
      "ownsand-replacement-fixture": "./e2e/ownsand-replacement-fixture.tsx",
      "leave-organization-fixture": "./e2e/leave-organization-fixture.tsx",
      "roster-recheck-fixture": "./e2e/roster-recheck-fixture.tsx",
      "runner-group-fixture": "./e2e/runner-group-fixture.tsx",
      "cached-list-actions-fixture": "./e2e/cached-list-actions-fixture.tsx",
      "toast-viewport-fixture": "./e2e/toast-viewport-fixture.tsx",
    },
  },
});
