// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  // Pages need a DOM for routing, dialogs and focus.
  testEnvironment: "happy-dom",
  include: ["src/**/*.test.{ts,tsx}"],
  // The console tests render large trees and take under a second of CPU, but
  // the nightly workflow runs every workspace test run at once on a small
  // runner, which slows them by 20 times or more. A test that finishes in
  // time and a hung test are told apart by this bound, so keep it far above
  // the slowest starved run (the 201-member roster took up to 21 s).
  testTimeout: 60_000,
  // Works around test runtime memory leaks; the file says when to remove it.
  setupFiles: ["./src/test-setup.ts"],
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
