// SPDX-License-Identifier: Apache-2.0
//
// Host requirements of the tests that run `scripts/ci/release-binaries.sh`.
import { spawnSync } from "node:child_process";

const [bashMajor, bashMinor] = (
  spawnSync("bash", ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'], {
    encoding: "utf8",
  }).stdout ?? ""
)
  .trim()
  .split(" ")
  .map(Number);

/** The path of the host `jq`, or an empty value when it is not installed. */
export const realJq = spawnSync("sh", ["-c", "command -v jq"], {
  encoding: "utf8",
}).stdout?.trim();

function skipReason() {
  if (process.platform === "win32") return "the release scripts run on Linux";
  if (!realJq) return "jq is not installed";
  if (!(bashMajor > 4 || (bashMajor === 4 && bashMinor >= 4))) {
    return `the release scripts need Bash 4.4 or newer, found ${bashMajor}.${bashMinor}`;
  }
  return false;
}

/** The `skip` option of a test that runs the release scripts. */
export const skip = skipReason();
