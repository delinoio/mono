// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  testEnvironment: "happy-dom",
  include: ["src/**/*.test.{ts,tsx}"],
  setupFiles: ["./src/test-setup.ts"],
  // Keep this above the wait limit in src/test-setup.ts, so that a failed wait
  // reports its own error.
  testTimeout: 30_000,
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
