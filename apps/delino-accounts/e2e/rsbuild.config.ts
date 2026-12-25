// SPDX-License-Identifier: Apache-2.0
import { mergeRsbuildConfig } from "@rsbuild/core";
import appConfig from "../rsbuild.config.ts";

export default mergeRsbuildConfig(appConfig, {
  source: {
    entry: {
      index: "./src/index.tsx",
      "auto-top-up": "./e2e/auto-top-up-fixture.tsx",
      "billing-credit-grants": "./e2e/billing-credit-grants.fixture.tsx",
      "billing-confirmations": "./e2e/billing-confirmations.fixture.tsx",
      "billing-pagination": "./e2e/billing-pagination.fixture.tsx",
      "billing-settings": "./e2e/billing-settings.fixture.tsx",
      "billing-usage": "./e2e/billing-usage.fixture.tsx",
      "billing-top-up-credit-poll":
        "./e2e/billing-top-up-credit-poll.fixture.tsx",
    },
  },
});
