// SPDX-License-Identifier: FSL-1.1-ALv2

// The process lifecycle of the development launchers of sandcrew-api and
// sandrun-api (`servers/<name>/scripts/dev.mjs`). Each launcher owns its
// environment defaults and calls `runSupervisedLauncher`. The launcher tests of
// the two packages cover this module. The launchers of accounts-api and
// ownsand-api have a different lifecycle in launcher.mjs.
//
// A launcher builds the server into a temporary directory and runs the binary.
// On POSIX, a detached coordinator (coordinator.mjs) runs both supervised
// phases (phase-supervisor.mjs) and owns the directory. On Windows, the
// launcher starts both phases directly and owns the directory. The launcher
// waits for shutdown and cleanup before exiting. It forwards SIGINT, SIGTERM
// and SIGQUIT toward the active phase, except for SIGINT that the Windows
// console delivers. On POSIX, the server receives SIGTERM for a SIGQUIT
// request. A stop before the server starts prevents server startup.
//
// When DATABASE_URL is unset, empty or only ASCII white space, the launcher
// prints a `<prefix>_dev_skipped` record and exits with status 0 instead of
// failing, so the root `pnpm dev` keeps running the other development servers
// on machines without a database.
//
// Child processes use explicit argument arrays and `shell: false` according
// to the repository environment contract.
import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { CoordinateFlag, coordinate, runCoordinator } from "./coordinator.mjs";
import { isUnset } from "./env.mjs";
import { StopGraceMs } from "./group.mjs";
import {
  BuildMessage,
  failureLogger,
  ForwardedSignal,
  GroupPollMs,
  hasLiveGroupDescendants,
  Phase,
  processInspectionProblem,
  signalExitCode,
  supervise,
} from "./phase-supervisor.mjs";

const useSupervisor = process.platform !== "win32";
const SuperviseFlag = "--supervise";
// Bound for the wait until a phase's process group has no live member after
// the group was ended with SIGKILL. A member that SIGKILL cannot end promptly
// (for example one in uninterruptible sleep) must not keep the launcher open.
const GroupExitTimeoutMs = StopGraceMs;

let received = null;
let forwardSignal = null;
function requestStop(signal) {
  received ??= signal;
  forwardSignal?.(signal);
}

function installSignalHandlers({ eventPrefix }) {
  return Object.values(ForwardedSignal).map((signal) => {
    const handler = () => {
      console.error(
        JSON.stringify({ event: `${eventPrefix}_dev_signal`, signal }),
      );
      requestStop(signal);
    };
    process.on(signal, handler);
    return [signal, handler];
  });
}

// How a wait for a process group ended.
// - Exited: the group has no live member besides its supervisor, or no longer
//   exists.
// - StillLive: successful listings kept reporting a live member until the
//   deadline, so the group is confirmed live.
// - Unconfirmed: the listing failed and the fallback group signal could not
//   confirm that the group is gone, because it failed or the group still
//   existed at the deadline (the failure is logged).
// Only Exited lets the launcher go on. After another result a member of the
// group may still run.
const GroupExit = Object.freeze({
  Exited: "exited",
  StillLive: "still-live",
  Unconfirmed: "unconfirmed",
});

// The failure record of each wait result that does not confirm the exit. The
// event name follows the event prefix of the launcher.
const GroupNotStoppedReport = Object.freeze({
  [GroupExit.StillLive]: {
    event: "dev_group_still_live",
    reason: (phase, groupId) =>
      `The ${phase} process group ${groupId} still has a live member after SIGKILL`,
    action:
      "A process that SIGKILL cannot end yet (for example one in uninterruptible sleep) is still a member of the process group. The launcher left the build directory in place and started no further phase. Once the process has exited, remove the build directory.",
  },
  [GroupExit.Unconfirmed]: {
    event: "dev_group_exit_unconfirmed",
    reason: (phase, groupId) =>
      `The exit of the ${phase} process group ${groupId} is not confirmed`,
    action:
      "`ps` failed and the SIGKILL of the process group did not confirm that the group is gone. The launcher left the build directory in place and started no further phase. Check that `ps` works and that the process group has no member, then remove the build directory.",
  },
});

// Thrown by `run` when the group of a phase is not confirmed stopped after the
// wait. The phase is not over, so the caller must neither remove the build
// output nor start another phase.
class GroupNotStoppedError extends Error {
  constructor(phase, groupId, groupExit) {
    const report = GroupNotStoppedReport[groupExit];
    super(report.reason(phase, groupId));
    this.phase = phase;
    this.groupId = groupId;
    this.report = report;
  }
}

// Waits until the group has no live member besides its supervisor, for at most
// `GroupExitTimeoutMs`. If successful listings still report a live member at the
// deadline, the group is confirmed live and the wait returns
// `GroupExit.StillLive`. If the listing becomes unavailable while waiting (the
// preflight passed earlier), the emptiness is unknown. The group is then ended
// with SIGKILL and the wait continues with a group signal, which needs no
// `ps`, until the group no longer exists. That wait is bounded by the same
// grace period as the other group stops, so owned descendants are gone before
// the caller removes the build output.
async function waitForGroupExit(groupId, logFailure) {
  const deadline = performance.now() + GroupExitTimeoutMs;
  try {
    while (hasLiveGroupDescendants(groupId)) {
      if (performance.now() >= deadline) return GroupExit.StillLive;
      await delay(GroupPollMs);
    }
    return GroupExit.Exited;
  } catch (error) {
    logFailure(error);
    return killGroupAndWait(groupId, logFailure);
  }
}

async function killGroupAndWait(groupId, logFailure) {
  const deadline = performance.now() + StopGraceMs;
  // Any member keeps the group ID alive, so ESRCH means that every member has
  // exited. Repeating the signal also ends a member forked after the first one.
  for (;;) {
    try {
      process.kill(-groupId, "SIGKILL");
    } catch (error) {
      if (error?.code === "ESRCH") return GroupExit.Exited;
      logFailure(error);
      return GroupExit.Unconfirmed;
    }
    if (performance.now() >= deadline) {
      logFailure(new Error("The server process group did not stop"));
      return GroupExit.Unconfirmed;
    }
    await delay(GroupPollMs);
  }
}

function run(
  { scriptPath, packageDir, logFailure },
  phase,
  command,
  args,
  env,
  launcherLifetime,
) {
  return new Promise((resolvePromise, reject) => {
    // On POSIX the child runs under a supervisor in its own process group (see
    // the forced-stop protection in phase-supervisor.mjs); the supervisor exits
    // with the child's status, or the shell convention for a fatal signal.
    const superviseBuild = useSupervisor && phase === Phase.Build;
    const child = useSupervisor
      ? spawn(
          process.execPath,
          [scriptPath, SuperviseFlag, phase, command, ...args],
          {
            cwd: packageDir,
            stdio: [
              "inherit",
              "inherit",
              "inherit",
              superviseBuild ? "ipc" : "pipe",
            ],
            shell: false,
            detached: true,
            env,
          },
        )
      : spawn(command, args, {
          cwd: packageDir,
          stdio: "inherit",
          shell: false,
          env,
        });
    // The server's private channel detects a forced stop and carries its
    // exit status if the supervisor must kill its group after an unsolicited exit.
    const lifetimePipe = child.stdio[3];
    let serverStatus;
    // Status of the direct build child, set when the build supervisor reported
    // it and was told to finish (which kills the supervisor and its group).
    let finishedBuildStatus;
    lifetimePipe?.on("error", () => {});
    lifetimePipe?.once("data", (status) => {
      serverStatus = status[0];
    });
    const forceStop = () => {
      // Keep the build IPC open until the supervisor exits so Node emits close.
      if (superviseBuild) child.send(BuildMessage.ForceStop, () => {});
      else lifetimePipe?.destroy();
    };
    launcherLifetime?.addEventListener("abort", forceStop, { once: true });
    if (superviseBuild) {
      // A signal can arrive as the build supervisor closes. In that case the
      // coordinator has already recorded the signal and will skip the server.
      const send = (message) => child.send(message, () => {});
      child.once("message", (message) => {
        if (message?.type === BuildMessage.Exited) {
          finishedBuildStatus = message.status;
          send(BuildMessage.Finish);
        }
      });
      forwardSignal = send;
    } else {
      forwardSignal = (signal) => {
        // The Windows console delivers Ctrl-C to the direct child. Node's
        // kill(SIGINT) would terminate it before its handler could finish.
        if (!useSupervisor && signal === ForwardedSignal.Interrupt) return;
        child.kill(signal);
      };
    }
    child.once("error", (error) => {
      forwardSignal = null;
      reject(error);
    });
    child.once("close", async (code, signal) => {
      forwardSignal = null;
      launcherLifetime?.removeEventListener("abort", forceStop);
      lifetimePipe?.destroy();
      // A build supervisor that closes without reporting its child's status
      // was interrupted (a signal, a forced stop or the grace timer). It can
      // close without SIGKILL, for example with the signal exit status, while
      // a descendant of the build is still exiting, so it takes the same group
      // wait as a SIGKILL close.
      const interruptedBuild =
        superviseBuild && finishedBuildStatus === undefined;
      if (useSupervisor && (signal === "SIGKILL" || interruptedBuild)) {
        // The supervisor ends with SIGKILL when it kills its own group, and it
        // can close before that kill finishes stopping the other members. Wait
        // before the build directory is removed, even if no phase status
        // arrived (an interrupted build or a signal-driven or forced server
        // stop). A status that did arrive still gives the phase result.
        if (finishedBuildStatus === undefined && serverStatus === undefined) {
          // Without a status the supervisor may have been killed from outside,
          // which leaves its group running and the wait below unbounded. End
          // the group, as the supervisor's own stop paths do. ESRCH means the
          // group is already gone.
          try {
            process.kill(-child.pid, "SIGKILL");
          } catch (error) {
            if (error?.code !== "ESRCH") logFailure(error);
          }
        }
        const groupExit = await waitForGroupExit(child.pid, logFailure);
        if (groupExit !== GroupExit.Exited) {
          reject(new GroupNotStoppedError(phase, child.pid, groupExit));
          return;
        }
        resolvePromise(
          finishedBuildStatus ?? serverStatus ?? code ?? signalExitCode(signal),
        );
      } else {
        resolvePromise(code ?? (signal ? signalExitCode(signal) : 1));
      }
    });
  });
}

const stoppedStatus = () => signalExitCode(received);

async function main(options) {
  const { scriptPath, packageDir, eventPrefix, resolveChildEnv } = options;
  if (isUnset(process.env.DATABASE_URL)) {
    console.error(
      JSON.stringify({
        event: `${eventPrefix}_dev_skipped`,
        reason: "DATABASE_URL is not set",
      }),
    );
    return 0;
  }
  if (useSupervisor) {
    // Fail before any build output or phase exists, with one diagnostic.
    const problem = processInspectionProblem();
    if (problem) {
      console.error(
        JSON.stringify({
          event: `${eventPrefix}_dev_prerequisite_missing`,
          prerequisite: "ps",
          reason: problem,
          action:
            "Install a POSIX `ps` that supports `-A -o pid= -o pgid= -o stat=` (for example the procps package) and make it available on PATH, then start the launcher again. The launcher needs it to confirm that no build or server descendant outlives its phase.",
        }),
      );
      return 1;
    }
  }
  const env = resolveChildEnv(process.env);
  return useSupervisor
    ? runCoordinator({
        scriptPath,
        packageDir,
        env,
        setForwardSignal: (send) => {
          forwardSignal = send;
        },
      })
    : runPhases(options, env);
}

async function runPhases(options, env, launcherAllowsPhase, launcherLifetime) {
  const { service, eventPrefix } = options;
  const buildDir = await mkdtemp(join(resolve(tmpdir()), `${service}-dev-`));
  // Set when a phase's process group is not confirmed stopped: removing the
  // build output then could pull it from under a running process.
  let keepBuildDir = false;
  try {
    if (launcherAllowsPhase && !(await launcherAllowsPhase())) return 1;
    if (received) return stoppedStatus();
    const binary = join(
      buildDir,
      process.platform === "win32" ? `${service}.exe` : service,
    );
    // -buildvcs=false matches the `build` script (VCS discovery can fail in
    // a linked Git worktree).
    const buildStatus = await run(
      options,
      Phase.Build,
      "go",
      ["build", "-buildvcs=false", "-o", binary, `./cmd/${service}`],
      env,
      launcherLifetime,
    );
    if (received) return stoppedStatus();
    if (buildStatus !== 0) return buildStatus;
    if (launcherAllowsPhase && !(await launcherAllowsPhase())) return 1;
    if (received) return stoppedStatus();
    const serverStatus = await run(
      options,
      Phase.Server,
      binary,
      [],
      env,
      launcherLifetime,
    );
    return received ? stoppedStatus() : serverStatus;
  } catch (error) {
    if (!(error instanceof GroupNotStoppedError)) throw error;
    // Report a failure instead of the stop status: the phase did not stop.
    keepBuildDir = true;
    console.error(
      JSON.stringify({
        event: `${eventPrefix}_${error.report.event}`,
        phase: error.phase,
        processGroupId: error.groupId,
        buildDir,
        reason: String(error),
        action: error.report.action,
      }),
    );
    return 1;
  } finally {
    if (!keepBuildDir) await rm(buildDir, { recursive: true, force: true });
  }
}

// Runs the launcher, its coordinator when `process.argv[2]` is `--coordinate`,
// or its supervisor when it is `--supervise`. A launcher script calls it only
// when it is the entry point.
//
// - `scriptPath`: the launcher script, which the coordinator and the supervisor
//   start again.
// - `packageDir`: the working directory of the build and the server.
// - `service`: the command below `./cmd/`, also the name of the binary and of
//   the temporary build directory.
// - `eventPrefix`: the start of the names of the log events.
// - `resolveChildEnv`: returns the environment of the build and the server for
//   a given base environment.
export async function runSupervisedLauncher(options) {
  const { packageDir, eventPrefix } = options;
  if (process.argv[2] === SuperviseFlag) {
    supervise(process.argv[3], process.argv[4], process.argv.slice(5), {
      packageDir,
      eventPrefix,
    });
    return;
  }
  const logFailure = failureLogger(eventPrefix);
  const launcher = { ...options, logFailure };
  const handlers = installSignalHandlers(launcher);
  try {
    process.exitCode = await (process.argv[2] === CoordinateFlag
      ? coordinate({
          requestStop,
          runPhases: (...phaseArgs) => runPhases(launcher, ...phaseArgs),
        })
      : main(launcher));
  } catch (error) {
    logFailure(error);
    process.exitCode = 1;
  } finally {
    for (const [signal, handler] of handlers) process.off(signal, handler);
  }
}
