// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";

// `infisical-env.sh` exits with status 2 below Bash 4.4, and its fixtures need
// `sh` to locate `jq`. The probe checks spawn results instead of trimming a
// possibly null stdout, so a missing `sh` is a skip reason and never an import
// error.
const bashProbe = 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"';

// Returns `{ jq, skip }`: the absolute `jq` path (empty when unknown) and
// either false or the reason the fixtures must skip.
export function infisicalHostPrerequisites() {
  const lookup = spawnSync("sh", ["-c", "command -v jq"], {
    encoding: "utf8",
  });
  if (lookup.error || lookup.status === null) {
    return { jq: "", skip: "sh is not available" };
  }
  const jq = lookup.status === 0 ? (lookup.stdout ?? "").trim() : "";
  if (!jq) return { jq: "", skip: "jq is not installed" };

  const bash = spawnSync("bash", ["-c", bashProbe], { encoding: "utf8" });
  if (bash.error || bash.status !== 0) {
    return { jq, skip: "bash is not available" };
  }
  const version = (bash.stdout ?? "").trim().split(" ").map(Number);
  const [major, minor] = version;
  if (!(major > 4 || (major === 4 && minor >= 4))) {
    return {
      jq,
      skip: `the helper needs Bash 4.4 or newer, found ${version.join(".")}`,
    };
  }
  return { jq, skip: false };
}
