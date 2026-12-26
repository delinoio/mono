// SPDX-License-Identifier: FSL-1.1-ALv2
import { buildAndServe } from "../../oss-servers/gateway/dev/dev.mjs";
import { isWorkspaceCli } from "../../scripts/ci/workspace-node.mjs";

async function main() {
  if (!process.env.DATABASE_URL?.trim()) {
    console.error(
      JSON.stringify({
        event: "delidev_api_dev_skipped",
        missing: ["DATABASE_URL"],
      }),
    );
    return 0;
  }
  // A native app needs a fixed address, so the server does not run behind
  // Portless.
  process.env.ADDR ||= "127.0.0.1:18900";
  return buildAndServe("./servers/delidev-api/cmd/delidev-api", []);
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "delidev_api_dev_failed", code: error.code }),
    );
    process.exitCode = 1;
  }
}
