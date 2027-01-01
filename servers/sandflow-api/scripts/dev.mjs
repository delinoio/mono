// SPDX-License-Identifier: FSL-1.1-ALv2
import { buildAndServe } from "../../../oss-servers/gateway/dev/dev.mjs";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";
import { applyAbsoluteTemporaryDirs } from "../../internal/devlauncher/env.mjs";

import { buildWorker } from "./worker.mjs";

export async function start(env, serve, build = buildWorker) {
  if (!env.DATABASE_URL?.trim()) {
    console.error(JSON.stringify({ event: "sandflow_api_dev_skipped" }));
    return 0;
  }
  if (!env.CORS_ORIGINS?.trim()) {
    env.CORS_ORIGINS = [
      "https://console.delino.io",
      "http://127.0.0.1:14100",
      "https://console.delino.localhost",
      "http://console.delino.localhost",
    ].join(",");
  }
  // The build and the server run with the repository root as their working
  // directory, so resolve a relative temporary directory against the invoking
  // directory.
  applyAbsoluteTemporaryDirs(env, process.platform);
  // Go 1.26 ignores linked-worktree .git files when stamping builds. Keep this
  // dev flag until the repository toolchain recognizes those files.
  return serve(
    "./servers/sandflow-api/cmd/sandflow-api",
    ["-worker", build()],
    ["-buildvcs=false"],
  );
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
