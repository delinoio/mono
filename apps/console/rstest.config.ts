// SPDX-License-Identifier: Apache-2.0
import { defineConfig, defineInlineProject } from "@rstest/core";

// Keep the DOM setup local to each suite. SandRun, for example, tracks timers
// and message ports to release them after each test.
function suite(name: string, setup?: string, testTimeout?: number) {
  const src = name === "shell" ? "src" : `products/${name}/src`;
  return defineInlineProject({
    name,
    testEnvironment: "happy-dom",
    include: [`${src}/**/*.test.{ts,tsx}`],
    setupFiles: setup ? [`./${src}/${setup}`] : [],
    testTimeout,
    tools: { swc: { jsc: { transform: { react: { runtime: "automatic" } } } } },
  });
}

export default defineConfig({
  // The nightly workflow runs all workspace tests together. Keep the limits
  // above the DOM wait times and allow multiple waits in the larger suites
  // until CI no longer starves the workers.
  projects: [
    suite("shell", "testing/setup.ts", 30_000),
    suite("gateway-cloud", "test-setup.ts", 30_000),
    suite("ownsand", "testing/setup.ts", 60_000),
    suite("sandcrew", "testing/setup.ts", 60_000),
    suite("sandflow", "test-setup.ts", 60_000),
    suite("sandrun", "test-setup.ts", 60_000),
  ],
});
