// SPDX-License-Identifier: FSL-1.1-ALv2

// The wait for the end of a build process group that the development launchers
// of accounts-api and ownsand-api share. The dev-group-wait.test.mjs of
// ownsand-api covers it. phase-supervisor.mjs and supervised-launcher.mjs use
// only StopGraceMs.

import { spawnSync } from "node:child_process";

// How long a process group stop may take before the launcher gives up on it.
export const StopGraceMs = 5000;
const GroupPollMs = 50;
// Bounds one process-table inspection of the build group wait.
const GroupProbeTimeoutMs = 500;

// Lists every process as "pid pgid stat" rows. It throws when `ps` is missing
// from PATH, not executable, stalled for `timeoutMs` or fails, so a caller never mistakes an
// unavailable inspection for an empty process group.
function listProcesses(timeoutMs = GroupProbeTimeoutMs) {
  const probe = spawnSync(
    "ps",
    ["-A", "-o", "pid=", "-o", "pgid=", "-o", "stat="],
    {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      timeout: timeoutMs,
      killSignal: "SIGKILL",
    },
  );
  if (probe.error) throw probe.error;
  if (probe.status !== 0)
    throw new Error("Could not inspect the build process group");
  // `ps` lists at least itself, so an empty table means the output is unusable.
  if (probe.stdout.trim() === "")
    throw new Error("The process table of the build group is empty");
  return probe.stdout;
}

// Reports whether a member of the group `groupId` can still run. A zombie (the
// state `Z`) has exited: a subreaper that has not called `waitpid` yet keeps it
// in the group, but it cannot run or hold a port. The supervisor that led the
// group has already exited and been reaped when the wait starts.
function hasLiveGroupMember(groupId, rows) {
  const group = String(groupId);
  return rows
    .trim()
    .split("\n")
    .some((row) => {
      const [, pgid, state] = row.trim().split(/\s+/);
      return pgid === group && state !== undefined && !state.startsWith("Z");
    });
}

// Resolves once no live process of the group `groupId` is left, or after
// `StopGraceMs`. `kill(-groupId, 0)` fails with ESRCH when the group is
// empty. On Linux, a group that still exists is inspected with `ps`, because a
// zombie that an unreaping subreaper keeps in the group would otherwise make
// the wait last the whole grace period although nothing in the group can run:
// the wait ends when every remaining member is a zombie. When `ps` is
// unavailable, stalls or fails, the group check above decides alone, so the
// wait stays bounded by `StopGraceMs`. Other platforms use the group check
// only. The grace period is measured with the monotonic clock
// (`performance.now`), so a step of the wall clock (an NTP correction, a manual
// change or a resume from suspend) can neither cut the wait short nor stretch
// it. `now`, `sleep`, `kill`, `listProcesses` and `platform` default to the
// real clock, timer, signal call, process table and platform; tests replace
// them to simulate time and processes.
export async function waitForGroupGone(
  groupId,
  {
    now = () => performance.now(),
    sleep = (ms) => new Promise((done) => setTimeout(done, ms)),
    kill = (pid, signal) => process.kill(pid, signal),
    listProcesses: inspect = listProcesses,
    platform = process.platform,
  } = {},
) {
  const deadline = now() + StopGraceMs;
  while (now() < deadline) {
    let groupExists = false;
    try {
      kill(-groupId, 0);
      groupExists = true;
    } catch (error) {
      if (error.code === "ESRCH") return;
    }
    if (groupExists && platform === "linux") {
      try {
        // Never let one inspection run past the end of the grace period.
        const budgetMs = Math.max(
          1,
          Math.min(GroupProbeTimeoutMs, deadline - now()),
        );
        if (!hasLiveGroupMember(groupId, inspect(budgetMs))) return;
      } catch {
        // The inspection is unavailable: keep the conservative group check.
      }
    }
    // The inspection can consume the rest of the grace period, so no delay may
    // run past the deadline.
    const remainingMs = deadline - now();
    if (remainingMs <= 0) return;
    await sleep(Math.min(GroupPollMs, remainingMs));
  }
}
