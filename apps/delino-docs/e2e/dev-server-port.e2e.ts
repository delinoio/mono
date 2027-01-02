// SPDX-License-Identifier: Apache-2.0
import { fileURLToPath } from "node:url";
import { describe, test } from "@e2e-dev/web";
import { defineDevServerPortSuite } from "../../../scripts/dev/rspress-e2e/dev-server-port.ts";

defineDevServerPortSuite({
  describe,
  test,
  // The fixed development port that `rspress.config.ts` declares.
  fixedPort: 13500,
  appDirectory: fileURLToPath(new URL("..", import.meta.url)),
});
