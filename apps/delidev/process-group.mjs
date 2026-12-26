// SPDX-License-Identifier: Apache-2.0
import { execFile, execFileSync } from "node:child_process";
import { readFileSync, readdirSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";

// The group gets this long to handle the first signal before SIGKILL.
const ESCALATION_DELAY_MS = 1000;
// After SIGKILL, the wrapper waits this long for a verified group exit. A
// group that stays unverified after this phase is reported, not assumed gone.
const VERIFICATION_DELAY_MS = 5000;
// A hung "ps" must not stall the escalation or the bounded phase. This is the
// longest one call may take; stopProcessGroup also ends it at its next deadline.
const PS_TIMEOUT_MS = 2000;
const POLL_INTERVAL_MS = 25;

// Process-table access, injectable so tests can produce failures that a real
// host cannot create on demand.
const systemOperations = {
  platform: () => process.platform,
  execFile: (...args) => execFile(...args),
  listProcesses: () => readdirSync("/proc"),
  readMountInfo: () => readFileSync("/proc/self/mountinfo", "utf8"),
  readStat: (pid) => readFileSync(`/proc/${pid}/stat`, "utf8"),
  psTable: (timeout) =>
    execFileSync("ps", ["-A", "-o", "pgid=,stat="], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      timeout,
      // execFileSync blocks until the child exits, so a "ps" that ignores the
      // default SIGTERM would outlast its timeout.
      killSignal: "SIGKILL",
    }),
  kill: (pid, signal) => process.kill(pid, signal),
  now: () => performance.now(),
  delay: (milliseconds) => delay(milliseconds),
};

// Deliver a signal to the group. Returns whether a member received it, and
// false when the group is already gone.
function signalProcessGroup(group, signal, operations) {
  try {
    operations.kill(-group, signal);
    return true;
  } catch (error) {
    if (error.code !== "ESRCH") throw error;
    return false;
  }
}

// Presence-only probe. kill(-group, 0) also sees zombies, so it can report a
// group that has no running member as present, never the reverse. It answers
// undefined when the answer is unknown (for example EPERM).
function probeGroupPresence(group, operations) {
  try {
    operations.kill(-group, 0);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    return undefined;
  }
}

// Returns undefined when "ps" cannot answer (missing, failed or timed out).
// The call is synchronous and blocks every timer, so it must not run past the
// caller's deadline.
function probeFromPs(group, operations, deadline) {
  // The timeout option accepts only whole milliseconds, and 0 disables it.
  const timeout = Math.max(
    1,
    Math.ceil(Math.min(PS_TIMEOUT_MS, deadline - operations.now())),
  );
  let table;
  try {
    table = operations.psTable(timeout);
  } catch {
    return undefined;
  }
  for (const line of String(table).split("\n")) {
    const [processGroup, state = ""] = line.trim().split(/\s+/);
    if (Number(processGroup) === group && !/^[ZX]/.test(state)) return true;
  }
  return false;
}

// The kernel documents hidepid as a /proc mount option that denies other
// users the per-process entries (1, noaccess), hides them (2, invisible) or
// limits them to ptraceable processes (4, ptraced). Under any of them, a
// listing can omit a live group member, so it cannot prove an absence.
const RESTRICTED_HIDEPID =
  /(?:^|,)hidepid=(?:[124]|noaccess|invisible|ptraced)(?:,|$)/;

// Whether /proc is mounted with a restrictive hidepid option. Returns false
// when the mount table cannot be read: the presence probe and EACCES entries
// still flag an incomplete listing then.
function procfsIsRestricted(operations) {
  let table;
  try {
    table = operations.readMountInfo();
  } catch {
    return false;
  }
  for (const line of String(table).split("\n")) {
    // "id parent major:minor root mountpoint options [optional] - type source
    // super-options". The super options carry hidepid.
    const [fields, tail] = line.split(" - ");
    if (tail === undefined || fields.split(" ")[4] !== "/proc") continue;
    const [type, , superOptions = ""] = tail.split(" ");
    if (type === "proc" && RESTRICTED_HIDEPID.test(superOptions)) return true;
  }
  return false;
}

// Returns true when a visible member of the group runs, false when procfs
// shows that the group ended, and undefined when procfs cannot be enumerated
// or a process entry cannot be read for an unexpected reason, so the caller
// falls back to another probe. It returns "unverified" when the listing shows
// no running member but may be incomplete, so no other probe can be trusted
// either: "ps" reads the same hidden entries.
function probeFromProcfs(group, operations) {
  let pids;
  try {
    pids = operations.listProcesses();
  } catch {
    return undefined;
  }
  // kill(-group, 0) also sees zombies. The wrapper cannot reap orphaned
  // grandchildren, and zombies can no longer use the staging files.
  let denied = false;
  let sawZombie = false;
  for (const pid of pids) {
    if (!/^\d+$/.test(pid)) continue;
    let stat;
    try {
      stat = operations.readStat(pid);
    } catch (error) {
      // A process may exit during the scan. EACCES (hidepid=1) means the
      // entry exists but cannot be read, so it may be a live member.
      if (error.code === "EACCES") {
        denied = true;
        continue;
      }
      if (["ENOENT", "ESRCH"].includes(error.code)) continue;
      return undefined;
    }
    const [state, , processGroup] = stat
      .slice(stat.lastIndexOf(")") + 2)
      .split(" ", 4);
    if (Number(processGroup) !== group) continue;
    if (state !== "Z" && state !== "X") return true;
    sawZombie = true;
  }
  // No visible member runs. The group is gone when kill(-group, 0) agrees.
  if (probeGroupPresence(group, operations) === false) return false;
  // Something may still exist. Hidden or unreadable entries (hidepid=2 omits
  // them, hidepid=1 denies them) make the empty answer unreliable. Visible
  // zombies alone are the usual reason kill(-group, 0) still succeeds, and a
  // listing without any incompleteness signal is trusted.
  if (denied || procfsIsRestricted(operations) || !sawZombie) {
    return "unverified";
  }
  return false;
}

// Whether the group still has a running member: true, false, or undefined
// when no probe could tell. Probes are ordered from most to least precise:
// procfs (Linux), "ps" with a deadline, then the presence-only group probe.
function hasLiveProcessGroupMembers(group, operations, deadline) {
  if (operations.platform() === "linux") {
    const fromProcfs = probeFromProcfs(group, operations);
    // An incomplete listing keeps the loop polling: only the presence probe
    // can still prove that the group is gone, and the loop runs it again.
    if (fromProcfs === "unverified") return undefined;
    if (fromProcfs !== undefined) return fromProcfs;
  }
  return (
    probeFromPs(group, operations, deadline) ??
    // Without procfs and ps, wait for the group to disappear. Zombies that
    // nobody reaps can delay cleanup until the one-second SIGKILL, but never
    // skip it.
    probeGroupPresence(group, operations)
  );
}

// Windows has no process groups or POSIX signals. "taskkill /T" ends the child
// and every descendant, including hook shells and their children, at once. Only
// its success verifies that. It fails when it cannot end a member, and also when
// the child already exited, because it can then no longer find the descendants.
function stopWindowsProcessTree(pid, operations) {
  return new Promise((resolve) => {
    operations.execFile(
      "taskkill",
      ["/PID", String(pid), "/T", "/F"],
      { windowsHide: true },
      (error) => resolve(!error),
    );
  });
}

// Signal the group and wait until no member runs. Resolves true when the
// termination is verified. Resolves false when the group is still running or
// could not be probed after SIGKILL and the bounded verification phase, so the
// caller must keep every file the group may still use. A signal that cannot be
// delivered does not reject. On Windows, `group` is the root of a process tree,
// and the result is true only when taskkill succeeds.
export async function stopProcessGroup(group, signal, overrides = {}) {
  const operations = { ...systemOperations, ...overrides };
  if (operations.platform() === "win32") {
    return stopWindowsProcessTree(group, operations);
  }
  try {
    if (!signalProcessGroup(group, signal, operations)) return true;
  } catch {
    // Only ESRCH shows that the group is gone. After another error (for example
    // EPERM) it may still run, so escalate and verify as usual.
  }
  const forceAt = operations.now() + ESCALATION_DELAY_MS;
  const giveUpAt = forceAt + VERIFICATION_DELAY_MS;
  let killed = signal === "SIGKILL";
  for (;;) {
    // A probe failure must not skip the escalation: the timer below does not
    // depend on the probe answering. A stalled probe must not delay it either,
    // so the probe ends at the next deadline.
    const deadline = killed ? giveUpAt : forceAt;
    if (hasLiveProcessGroupMembers(group, operations, deadline) === false) {
      return true;
    }
    const now = operations.now();
    if (now >= giveUpAt) return false;
    if (now >= forceAt && !killed) {
      killed = true;
      try {
        signalProcessGroup(group, "SIGKILL", operations);
      } catch {
        // The group stays unverified when SIGKILL cannot be delivered.
      }
    }
    await operations.delay(POLL_INTERVAL_MS);
  }
}
