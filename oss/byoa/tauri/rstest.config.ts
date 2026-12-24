// SPDX-License-Identifier: Apache-2.0
import { defineConfig } from "@rstest/core";

// The mocks of the Tauri API need a window.
export default defineConfig({ testEnvironment: "happy-dom" });
