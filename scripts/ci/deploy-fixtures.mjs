// SPDX-License-Identifier: Apache-2.0
//
// Fixtures shared by the deploy script tests (`deploy-scripts.test.mjs`,
// `deploy-provider.test.mjs` and `vps-host-scripts.test.mjs`). This module is
// not a test file, so `node --test scripts/ci/*.test.mjs` does not collect it.
import { spawnSync } from "node:child_process";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";

export const root = fileURLToPath(new URL("../..", import.meta.url));
export const baseEnv = isolateGitEnvironment({ ...process.env });
// A host-exported retry limit would change the default outcomes of the
// provider retry and release branch-movement fixtures; drop it so the scripts
// run with their documented defaults. Per-test `env` overrides are spread after
// baseEnv and still reach the child process.
delete baseEnv.DEPLOY_POLL_ERRORS;
delete baseEnv.DEPLOY_RELEASE_MAX_ATTEMPTS;
// The scripts need Bash 4.4 or newer (`mapfile`, empty arrays under `set -u`);
// macOS ships Bash 3.2.
const bashVersion = spawnSync(
  "bash",
  ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'],
  {
    encoding: "utf8",
  },
)
  .stdout?.trim()
  .split(" ")
  .map(Number) ?? [0, 0];
// The scripts and the stubs call jq, which the Ubuntu runners provide.
const hasJq = spawnSync("sh", ["-c", "command -v jq"]).status === 0;
function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  if (!hasJq) return "jq is not installed";
  if (bashVersion[0] < 4 || (bashVersion[0] === 4 && bashVersion[1] < 4)) {
    return `the deploy scripts need Bash 4.4 or newer, found ${bashVersion.join(".")}`;
  }
  return false;
}
export const skip = skipReason();

export function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), "deploy-scripts-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

// Writes an executable shell stub that appends its name and arguments to
// `calls.log` and then runs `body`.
export function shellStub(bin, name, body = "") {
  const file = join(bin, name);
  writeFileSync(
    file,
    `#!/usr/bin/env bash\necho "${name} $*" >> "$STUB_DIR/calls.log"\n${body}\n`,
  );
  chmodSync(file, 0o755);
  return file;
}
