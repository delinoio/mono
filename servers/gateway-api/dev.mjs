// SPDX-License-Identifier: FSL-1.1-ALv2
import { buildAndServe } from "../../oss-servers/gateway/dev/dev.mjs";
import { isWorkspaceCli } from "../../scripts/ci/workspace-node.mjs";

async function main() {
  const missing = ["DATABASE_URL", "MASTER_KEY", "LOGTO_ISSUER"].filter(
    (name) => !process.env[name]?.trim(),
  );
  if (missing.length) {
    console.error(
      JSON.stringify({ event: "gateway_api_dev_skipped", missing }),
    );
    return 0;
  }

  return buildAndServe("./servers/gateway-api/cmd/gateway-api", ["-dev"]);
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "gateway_api_dev_failed", code: error.code }),
    );
    process.exitCode = 1;
  }
}
