// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

export default defineConfig({
  testEnvironment: "happy-dom",
  // Match `"jsx": "react-jsx"` in tsconfig.json.
  tools: {
    swc: { jsc: { transform: { react: { runtime: "automatic" } } } },
  },
});
