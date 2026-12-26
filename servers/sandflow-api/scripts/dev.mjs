// SPDX-License-Identifier: FSL-1.1-ALv2
import { buildAndServe } from "../../../oss-servers/gateway/dev/dev.mjs";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";

export async function start(env, serve) {
  if (!env.DATABASE_URL?.trim()) {
    console.error(JSON.stringify({ event: "sandflow_api_dev_skipped" }));
    return 0;
  }
  if (!env.CORS_ORIGINS?.trim()) {
    env.CORS_ORIGINS = [
      "https://sandflow.delino.io",
      "http://127.0.0.1:14000",
      "https://sandflow.delino.localhost",
      "http://sandflow.delino.localhost",
    ].join(",");
  }
  return serve("./servers/sandflow-api/cmd/sandflow-api", []);
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await start(process.env, buildAndServe);
  } catch (error) {
    console.error(
      JSON.stringify({ event: "sandflow_api_dev_failed", code: error.code }),
    );
    process.exitCode = 1;
  }
}
