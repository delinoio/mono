// SPDX-License-Identifier: Apache-2.0
import { execFile, execFileSync } from "node:child_process";
import { readFileSync, readdirSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";

function signalProcessGroup(group, signal) {
  try {
    process.kill(-group, signal);
    return true;
  } catch (error) {
    if (error.code !== "ESRCH") throw error;
    return false;
  }
}

function hasLiveProcessGroupMembersFromPs(group) {
  // macOS has no /proc. "ps -A -o pgid=,stat=" is portable across procps and
  // BSD ps, so select the group here instead of relying on a ps group filter.
  let table;
  try {
    table = execFileSync("ps", ["-A", "-o", "pgid=,stat="], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    });
  } catch {
    // Without ps, wait for the group to disappear. Zombies that nobody reaps
    // can delay cleanup until the one-second SIGKILL, but never skip it.
    return signalProcessGroup(group, 0);
  }
  for (const line of table.split("\n")) {
    const [processGroup, state = ""] = line.trim().split(/\s+/);
    if (Number(processGroup) === group && !/^[ZX]/.test(state)) return true;
  }
  return false;
}

function hasLiveProcessGroupMembers(group) {
  if (process.platform !== "linux")
    return hasLiveProcessGroupMembersFromPs(group);
  // kill(-group, 0) also sees zombies. The wrapper cannot reap orphaned
  // grandchildren, and zombies can no longer use the staging files.
  for (const pid of readdirSync("/proc")) {
    if (!/^\d+$/.test(pid)) continue;
    let stat;
    try {
      stat = readFileSync(`/proc/${pid}/stat`, "utf8");
    } catch (error) {
      // A process may exit during the scan, or hidepid may hide other users.
      if (!["ENOENT", "ESRCH", "EACCES"].includes(error.code)) throw error;
      continue;
    }
    const [state, , processGroup] = stat
      .slice(stat.lastIndexOf(")") + 2)
      .split(" ", 4);
    if (Number(processGroup) === group && state !== "Z" && state !== "X") {
      return true;
    }
  }
  return false;
}

// Windows has no process groups or POSIX signals. "taskkill /T" ends the child
// and every descendant, including hook shells and their children, at once. It
// reports an error when the process already exited, which needs no handling.
function stopWindowsProcessTree(pid) {
  return new Promise((resolve) => {
    execFile(
      "taskkill",
      ["/PID", String(pid), "/T", "/F"],
      { windowsHide: true },
      () => resolve(),
    );
  });
}

export async function stopProcessGroup(group, signal) {
  if (process.platform === "win32") {
    await stopWindowsProcessTree(group);
    return;
  }
  if (!signalProcessGroup(group, signal)) return;
  const forceAt = performance.now() + 1000;
  while (hasLiveProcessGroupMembers(group)) {
    if (performance.now() >= forceAt && signal !== "SIGKILL") {
      signal = "SIGKILL";
      signalProcessGroup(group, signal);
    }
    await delay(25);
  }
}
