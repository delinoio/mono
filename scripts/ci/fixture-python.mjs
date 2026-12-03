// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";

// `vps-deploy.sh` runs Python code that calls `str.removesuffix`, which exists
// from Python 3.9. The probe executes that method instead of comparing version
// strings, so it also rejects an interpreter that lacks it for another reason.
export const requiredPythonVersion = "3.9";

const probe =
  'import sys; print("%d.%d" % sys.version_info[:2]); "".removesuffix("")';

// Returns false when `python` (a command name or path) can run the deploy
// script's Python code; otherwise returns the reason a test must skip.
export function pythonSkipReason(python = "python3") {
  const result = spawnSync(python, ["-c", probe], { encoding: "utf8" });
  if (result.error) {
    return result.error.code === "ENOENT"
      ? `${python} is not installed`
      : `${python} cannot run: ${result.error.message}`;
  }
  if (result.status === 0) return false;
  const found = result.stdout?.trim();
  return `the deploy scripts need Python ${requiredPythonVersion} or newer (str.removesuffix)${
    found ? `, found ${found}` : ""
  }`;
}
