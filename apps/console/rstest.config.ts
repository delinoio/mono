// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";
export default defineConfig({
  testEnvironment: "happy-dom",
  include: ["src/**/*.test.{ts,tsx}"],
  setupFiles: ["./src/testing/setup.ts"],
  // Workaround: raise the default per-test timeout from 5 s to 30 s, so that
  // it stays above the wait limit in src/testing/setup.ts. Under the same
  // load, a whole test can also pass 5 s. Scope: every test of the Console.
  // Remove it together with that wait limit.
  testTimeout: 30_000,
  tools: { swc: { jsc: { transform: { react: { runtime: "automatic" } } } } },
});
