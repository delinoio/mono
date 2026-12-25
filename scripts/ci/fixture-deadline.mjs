// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";

// A stalled `timeout --version` must not block module initialization of the
// test files that call `deadlineSkipReason` before any test deadline applies.
const prerequisiteProbeTimeoutMs = 5000;

export function deadlineSkipReason({ needsTimeout = true } = {}) {
  if (process.platform !== "linux") {
    return "deadline fixtures need Linux /proc/uptime";
  }
  try {
    readFileSync("/proc/uptime", "utf8");
  } catch {
    return "/proc/uptime is not readable";
  }
  if (!needsTimeout) return false;

  const version = spawnSync("timeout", ["--version"], {
    encoding: "utf8",
    env: { ...process.env, LC_ALL: "C" },
    timeout: prerequisiteProbeTimeoutMs,
    killSignal: "SIGKILL",
  });
  if (version.error?.code === "ETIMEDOUT") {
    return `timeout --version did not answer within ${prerequisiteProbeTimeoutMs / 1000}s`;
  }
  return version.status === 0 && version.stdout?.includes("GNU coreutils")
    ? false
    : "GNU coreutils timeout is not available";
}
