// SPDX-License-Identifier: FSL-1.1-ALv2

// The phase supervisor and the process group inspection of the development
// launchers of sandcrew-api and sandrun-api (`servers/<name>/scripts/dev.mjs`).
// Each launcher keeps its coordinator, its wait for the end of a process group
// and its environment defaults, and starts its own script with `--supervise`
// to call `supervise`. The launcher tests of the two packages cover this
// module. The launchers of accounts-api and ownsand-api have a different
// supervisor in launcher.mjs.
import { spawn, spawnSync } from "node:child_process";
import { closeSync, openSync } from "node:fs";
import { Socket } from "node:net";
import { constants } from "node:os";
import { StopGraceMs } from "./group.mjs";

export const ForwardedSignal = Object.freeze({
  Interrupt: "SIGINT",
  Terminate: "SIGTERM",
  Quit: "SIGQUIT",
});
export const signalExitCode = (signal) => 128 + constants.signals[signal];
export const GroupPollMs = 100;
const GroupProbeTimeoutMs = 500;
export const Phase = Object.freeze({ Build: "build", Server: "server" });
// The messages of the private channel between the coordinator and the build
// supervisor.
export const BuildMessage = Object.freeze({
  Exited: "exited",
  Finish: "finish",
  ForceStop: "force-stop",
});

// Returns the function that records a failure of the launcher `eventPrefix`.
export function failureLogger(eventPrefix) {
  return (error) => {
    console.error(
      JSON.stringify({
        event: `${eventPrefix}_dev_failed`,
        error: String(error),
      }),
    );
  };
}

// Lists every process as "pid pgid stat" rows. It throws when `ps` is missing
// from PATH, not executable, stalled or fails, so a caller never mistakes an
// unavailable probe for an empty process group.
function listProcesses() {
  const probe = spawnSync(
    "ps",
    ["-A", "-o", "pid=", "-o", "pgid=", "-o", "stat="],
    {
      // Keep the probe itself outside the process group it checks.
      detached: true,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      timeout: GroupProbeTimeoutMs,
      killSignal: "SIGKILL",
    },
  );
  if (probe.error) throw probe.error;
  if (probe.status !== 0)
    throw new Error("Could not inspect the server process group");
  return probe.stdout;
}

export function hasLiveGroupDescendants(groupId) {
  // The supervisor keeps the group ID reserved and excludes itself. An
  // orphaned zombie cannot run or hold a port, even if its reaper is slow.
  const supervisor = String(groupId);
  return listProcesses()
    .trim()
    .split("\n")
    .some((row) => {
      const [pid, group, state] = row.trim().split(/\s+/);
      return (
        group === supervisor && pid !== supervisor && !state?.startsWith("Z")
      );
    });
}

// POSIX prerequisite check. The launcher confirms that no descendant of a
// phase outlives it by listing processes with `ps`, so it must know before it
// starts a build or server that the listing works. Returns the reason the
// listing is unavailable, or null.
export function processInspectionProblem() {
  try {
    listProcesses();
    return null;
  } catch (error) {
    return error?.code === "ENOENT"
      ? "`ps` was not found on PATH"
      : `\`ps\` failed: ${error}`;
  }
}

// Forced-stop protection (POSIX). A child that runs in its own process group
// is outside the group that a task runner kills, and SIGKILL of the launcher
// cannot be forwarded, so a build or server would survive it and keep its
// port. The coordinator therefore starts each phase through a supervisor: the
// launcher script started again with `--supervise` in a process group of its own, with a
// private channel (file descriptor 3) to the coordinator. The supervisor runs the
// build or server as its child in the same group. The build supervisor reads
// stop requests from the channel and signals its whole group. The server
// supervisor relays OS signals to the server once per delivery. If the
// server exits on its own, the supervisor gives descendants time to stop
// before killing the group. When the launcher dies, the
// coordinator requests a forced stop through the channel. The supervisor sends
// SIGTERM to its group so a server can drain. A group stop ends with SIGKILL
// when the child exits or the grace period expires. This ends surviving
// descendants. The coordinator keeps its end of the channel. The supervisor
// gives its child /dev/null as descriptor 3 to keep the channel private.
// Windows starts the child directly (the launchers do not use a supervisor
// there).
export function supervise(phase, command, args, { packageDir, eventPrefix }) {
  const logFailure = failureLogger(eventPrefix);
  const isBuild = phase === Phase.Build;
  let stoppingGroup = false;
  let serverStopRequested = false;
  let child = null;
  let childStatus = null;
  let serverPipe;
  // The supervisor leads its group (the coordinator starts it detached), so the
  // group id is its own pid and the child and its descendants are members.
  const stopGroup = (signal) => {
    process.kill(-process.pid, signal);
  };
  for (const signal of Object.values(ForwardedSignal)) {
    process.on(signal, () => {
      // A group signal reaches the supervisor too. Only the server supervisor
      // relays OS signals, and only before a group stop.
      if (!isBuild && !stoppingGroup) {
        serverStopRequested = true;
        // Go treats SIGQUIT as a diagnostic exit. Use the server's graceful
        // SIGTERM path while the launcher retains the original stop status.
        child?.kill(
          signal === ForwardedSignal.Quit ? ForwardedSignal.Terminate : signal,
        );
      }
    });
  }
  const finish = () => {
    // The build supervisor always ends its group so descendants cannot outlive
    // the build phase; SIGKILL also ends it, so the build status travels in
    // the `Exited` message.
    if (stoppingGroup || serverStopRequested || isBuild) stopGroup("SIGKILL");
    process.exit(childStatus);
  };
  const drainServerDescendants = () => {
    stoppingGroup = true;
    setTimeout(() => {
      // SIGKILL also kills the supervisor. Send the direct child's status
      // over the private channel before signaling the group.
      serverPipe.write(Buffer.from([childStatus]), () => stopGroup("SIGKILL"));
    }, StopGraceMs);
    stopGroup(ForwardedSignal.Terminate);
    const checkGroup = () => {
      try {
        if (!hasLiveGroupDescendants(process.pid)) process.exit(childStatus);
      } catch (error) {
        // If the probe fails, the scheduled group kill still stops descendants.
        clearInterval(poll);
        logFailure(error);
      }
    };
    const poll = setInterval(checkGroup, GroupPollMs);
    checkGroup();
  };
  const requestGroupStop = (signal) => {
    if (!stoppingGroup) {
      stoppingGroup = true;
      setTimeout(() => stopGroup("SIGKILL"), StopGraceMs);
    }
    stopGroup(signal);
    if (childStatus !== null) finish();
  };
  const onLauncherGone = () => {
    if (stoppingGroup) return;
    console.error(
      JSON.stringify({ event: `${eventPrefix}_dev_launcher_gone` }),
    );
    requestGroupStop("SIGTERM");
  };
  if (isBuild) {
    process.on("disconnect", onLauncherGone);
    process.on("message", (message) => {
      if (message === BuildMessage.Finish) {
        finish();
      } else if (message === BuildMessage.ForceStop) {
        onLauncherGone();
      } else {
        requestGroupStop(message);
      }
    });
  } else {
    serverPipe = new Socket({ fd: 3, readable: true, writable: true });
    serverPipe.once("end", onLauncherGone);
    serverPipe.once("error", onLauncherGone);
    serverPipe.resume();
  }

  // Descriptor 3 is the channel here. Spawning with an "ignore" entry would leave
  // it open in the child (libuv skips ignored descriptors above 2), so the
  // child gets /dev/null there instead, which replaces it.
  const devNull = openSync("/dev/null", "r");
  try {
    child = spawn(command, args, {
      cwd: packageDir,
      stdio: ["inherit", "inherit", "inherit", devNull],
      shell: false,
    });
  } finally {
    closeSync(devNull);
  }
  child.once("error", (error) => {
    logFailure(error);
    process.exit(1);
  });
  child.once("close", (code, signal) => {
    childStatus = code ?? (signal ? signalExitCode(signal) : 1);
    if (isBuild && !stoppingGroup) {
      // Wait for the coordinator to acknowledge the exit. A stop it has already
      // forwarded arrives before that acknowledgment on the same channel.
      process.send(
        { type: BuildMessage.Exited, status: childStatus },
        (error) => {
          if (error) onLauncherGone();
        },
      );
    } else if (!isBuild && !stoppingGroup && !serverStopRequested) {
      drainServerDescendants();
    } else {
      finish();
    }
  });
}
