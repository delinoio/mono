// SPDX-License-Identifier: FSL-1.1-ALv2
import { buildAndServe } from "../../../oss-servers/gateway/dev/dev.mjs";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";

export async function start(env, serve) {
  if (!env.DATABASE_URL?.trim()) {
    console.error(
      JSON.stringify({
        event: "lino_api_dev_skipped",
        missing: ["DATABASE_URL"],
      }),
    );
    return 0;
  }
  // Go 1.26 ignores linked-worktree .git files when stamping builds. Keep this
  // dev flag until the repository toolchain recognizes those files.
  return serve(
    "./servers/lino-api/cmd/lino-api",
    ["-dev"],
    ["-buildvcs=false"],
  );
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await start(process.env, buildAndServe);
  } catch (error) {
    console.error(
      JSON.stringify({ event: "lino_api_dev_failed", code: error.code }),
    );
    process.exitCode = 1;
  }
}
