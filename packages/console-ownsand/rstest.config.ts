// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  // Pages need a DOM for routing, dialogs and focus.
  testEnvironment: "happy-dom",
  // Leaves room for several waits on a CPU-starved CI runner. See
  // `asyncUtilTimeout` in `src/testing/setup.ts`.
  testTimeout: 60_000,
  include: ["src/**/*.test.{ts,tsx}"],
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
