// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  // Pages need a DOM for routing, dialogs and focus.
  testEnvironment: "happy-dom",
  include: ["src/**/*.test.{ts,tsx}"],
  // The console tests render large trees, and most finish in well under a
  // second of CPU. The nightly workflow runs every workspace test run at once
  // on a small runner, which starves the workers: there, tests of this suite
  // took 1 to 5.3 s and one passed the 5 s default by 0.3 s ("clears an
  // untouched draft after the send succeeds" in src/composer-draft.test.tsx).
  // This bound separates a slow run from a hung test, so keep it far above
  // the slowest starved run. Scope: every test of this project; a test that
  // hangs still fails after this bound. Remove it when the nightly workflow
  // no longer starves the test workers.
  testTimeout: 60_000,
  setupFiles: ["./src/testing/setup.ts"],
  tools: {
    swc: {
      jsc: {
        transform: {
          react: { runtime: "automatic" },
        },
      },
    },
  },
});
