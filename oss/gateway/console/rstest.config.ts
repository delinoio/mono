// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  testEnvironment: "happy-dom",
  include: ["src/**/*.test.{js,tsx}"],
  tools: {
    swc: { jsc: { transform: { react: { runtime: "automatic" } } } },
  },
});
