// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";

// `vps-deploy.sh` runs Python code that calls `str.removesuffix`, which exists
// from Python 3.9. The probe executes that method instead of comparing version
// strings, so it also rejects an interpreter that lacks it for another reason.
export const requiredPythonVersion = "3.9";

const probe =
  'import sys; print("%d.%d" % sys.version_info[:2]); "".removesuffix("")';

// A stalled interpreter must not block module initialization of the test files
// that call `pythonSkipReason` before any test deadline applies.
export const pythonProbeTimeoutMs = 5000;

// Returns false when `python` (a command name or path) can run the deploy
// script's Python code; otherwise returns the reason a test must skip.
// `probeTimeoutMs` exists so tests can use a short deadline.
export function pythonSkipReason(
  python = "python3",
  { probeTimeoutMs = pythonProbeTimeoutMs } = {},
) {
  const result = spawnSync(python, ["-c", probe], {
    encoding: "utf8",
    timeout: probeTimeoutMs,
    killSignal: "SIGKILL",
  });
  if (result.error) {
    if (result.error.code === "ETIMEDOUT") {
      return `${python} did not answer within ${probeTimeoutMs / 1000}s`;
    }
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
