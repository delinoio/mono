// SPDX-License-Identifier: FSL-1.1-ALv2

// Development launcher for sandrun-api (`pnpm --filter @servers/sandrun-api dev`).
//
// It builds the server into a temporary directory and runs the binary. On
// POSIX, a detached coordinator runs both supervised phases and owns the
// directory. On Windows, the launcher starts both phases directly and owns
// the directory. The launcher waits for shutdown and cleanup before exiting.
// It forwards SIGINT, SIGTERM and SIGQUIT toward the active phase, except for
// SIGINT that the Windows console delivers. On POSIX, the server receives
// SIGTERM for a SIGQUIT request. A stop before the server starts prevents
// server startup.
//
// The server needs Postgres and SANDRUN_SECRET_KEYS. A value that is empty or
// consists only of ASCII white space counts as unset for DATABASE_URL,
// CORS_ORIGINS, ALLOW_DIRECT_CLIENT_ADDRESS and METRICS_ADDR, as it does for
// the server.
// When DATABASE_URL is unset, the launcher prints a `sandrun_api_dev_skipped`
// record and exits with status 0 instead of failing, so the root `pnpm dev`
// keeps running the other development servers on machines without a
// database. The server listens on its development default
// 127.0.0.1:18400. When METRICS_ADDR is unset, the launcher sets the
// development metrics port 127.0.0.1:19400. When CORS_ORIGINS is unset, it
// allows the console's development origins in addition to the production
// origin: http://127.0.0.1:13400 (the fixed console port) and
// https://sandrun.delino.localhost and http://sandrun.delino.localhost (the
// portless URLs that the console will use, like ownsand-console). When
// ALLOW_DIRECT_CLIENT_ADDRESS is unset, it sets it to true: the development
// server is reached directly, so the TCP peer is the client address for rate
// limits. TRUST_PROXY_CLIENT_ADDRESS=true still takes precedence.
//
// A relative TMPDIR, TMP or TEMP is resolved against the invoking directory:
// the build and the server receive the absolute path (see
// `applyAbsoluteTemporaryDirs`).
//
// Child processes use explicit argument arrays and `shell: false` according
// to the repository environment contract.
import { spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import { closeSync, openSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import { Socket } from "node:net";
import { constants, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { isWorkspaceCli } from "../../../scripts/ci/workspace-node.mjs";

const ForwardedSignal = Object.freeze({
  Interrupt: "SIGINT",
  Terminate: "SIGTERM",
  Quit: "SIGQUIT",
});
const signalExitCode = (signal) => 128 + constants.signals[signal];
const useSupervisor = process.platform !== "win32";
const CoordinateFlag = "--coordinate";
const SuperviseFlag = "--supervise";
const StopGraceMs = 5000;
// Bound for the wait until a phase's process group has no live member after
// the group was ended with SIGKILL. A member that SIGKILL cannot end promptly
// (for example one in uninterruptible sleep) must not keep the launcher open.
const GroupExitTimeoutMs = StopGraceMs;
const GroupPollMs = 100;
const GroupProbeTimeoutMs = 500;
const Phase = Object.freeze({ Build: "build", Server: "server" });
const BuildMessage = Object.freeze({
  Exited: "exited",
  Finish: "finish",
  ForceStop: "force-stop",
});
const StartPhase = "start-phase";
const DevelopmentConsoleOrigins = Object.freeze([
  "http://127.0.0.1:13400",
  "https://sandrun.delino.localhost",
  "http://sandrun.delino.localhost",
]);
const ProductionConsoleOrigin = "https://sandrun.delino.io";
const DevelopmentMetricsAddr = "127.0.0.1:19400";

// Match the server's ASCII white space rule when deciding whether a value is unset.
const AsciiWhiteSpaceOnly = /^[\t\n\v\f\r ]*$/;
const isUnset = (value) =>
  value === undefined || AsciiWhiteSpaceOnly.test(value);

function applyEnvDefault(env, name, value, platform) {
  // Windows treats case variants as one variable. Use Node's spawn sort order
  // to choose between explicit values, and keep only the chosen spelling.
  const aliases =
    platform === "win32"
      ? Object.keys(env)
          .filter((key) => key.toUpperCase() === name)
          .sort()
      : [];
  const key =
    aliases.find((alias) => !isUnset(env[alias])) ?? aliases[0] ?? name;
  for (const alias of aliases) {
    if (alias !== key) delete env[alias];
  }
  if (isUnset(env[key])) env[key] = value;
}

// The build and the server run with the package directory as their working
// directory (Go creates its work directory below TMPDIR, TMP or TEMP), so a
// relative temporary directory would name a different place for them than for
// the launcher. Resolve it against the invoking directory. Mutates `env`.
function applyAbsoluteTemporaryDirs(env, platform) {
  // Windows treats case variants of a name as one variable.
  for (const key of Object.keys(env)) {
    const name = platform === "win32" ? key.toUpperCase() : key;
    if (["TMPDIR", "TMP", "TEMP"].includes(name) && env[key]) {
      env[key] = resolve(env[key]);
    }
  }
}

export function resolveChildEnv(baseEnv, platform = process.platform) {
  const env = { ...baseEnv };
  applyEnvDefault(env, "ALLOW_DIRECT_CLIENT_ADDRESS", "true", platform);
  applyEnvDefault(env, "METRICS_ADDR", DevelopmentMetricsAddr, platform);
  applyEnvDefault(
    env,
    "CORS_ORIGINS",
    [ProductionConsoleOrigin, ...DevelopmentConsoleOrigins].join(","),
    platform,
  );
  applyAbsoluteTemporaryDirs(env, platform);
  return env;
}

const launcherPath = fileURLToPath(import.meta.url);
const packageDir = resolve(dirname(launcherPath), "..");
const binaryName =
  process.platform === "win32" ? "sandrun-api.exe" : "sandrun-api";

let received = null;
let forwardSignal = null;
function requestStop(signal) {
  received ??= signal;
  forwardSignal?.(signal);
}

function installSignalHandlers() {
  return Object.values(ForwardedSignal).map((signal) => {
    const handler = () => {
      console.error(
        JSON.stringify({ event: "sandrun_api_dev_signal", signal }),
      );
      requestStop(signal);
    };
    process.on(signal, handler);
    return [signal, handler];
  });
}

function logFailure(error) {
  console.error(
    JSON.stringify({ event: "sandrun_api_dev_failed", error: String(error) }),
  );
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

function hasLiveGroupDescendants(groupId) {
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
function processInspectionProblem() {
  try {
    listProcesses();
    return null;
  } catch (error) {
    return error?.code === "ENOENT"
      ? "`ps` was not found on PATH"
      : `\`ps\` failed: ${error}`;
  }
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

// The failure record of each wait result that does not confirm the exit.
const GroupNotStoppedReport = Object.freeze({
  [GroupExit.StillLive]: {
    event: "sandrun_api_dev_group_still_live",
    reason: (phase, groupId) =>
      `The ${phase} process group ${groupId} still has a live member after SIGKILL`,
    action:
      "A process that SIGKILL cannot end yet (for example one in uninterruptible sleep) is still a member of the process group. The launcher left the build directory in place and started no further phase. Once the process has exited, remove the build directory.",
  },
  [GroupExit.Unconfirmed]: {
    event: "sandrun_api_dev_group_exit_unconfirmed",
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
// `timeoutMs`. If successful listings still report a live member at the
// deadline, the group is confirmed live and the wait returns
// `GroupExit.StillLive`. If the listing becomes unavailable while waiting (the
// preflight passed earlier), the emptiness is unknown. The group is then ended
// with SIGKILL and the wait continues with a group signal, which needs no
// `ps`, until the group no longer exists. That wait is bounded by the same
// grace period as the other group stops, so owned descendants are gone before
// the caller removes the build output.
async function waitForGroupExit(groupId, timeoutMs = GroupExitTimeoutMs) {
  const deadline = performance.now() + timeoutMs;
  try {
    while (hasLiveGroupDescendants(groupId)) {
      if (performance.now() >= deadline) return GroupExit.StillLive;
      await delay(GroupPollMs);
    }
    return GroupExit.Exited;
  } catch (error) {
    logFailure(error);
    return killGroupAndWait(groupId);
  }
}

async function killGroupAndWait(groupId) {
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

// Forced-stop protection (POSIX). A child that runs in its own process group
// is outside the group that a task runner kills, and SIGKILL of the launcher
// cannot be forwarded, so a build or server would survive it and keep its
// port. The coordinator therefore starts each phase through a supervisor: this
// file started again with `--supervise` in a process group of its own, with a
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
// Windows starts the child directly (`useSupervisor` is false there).
function supervise(phase, command, args) {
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
    console.error(JSON.stringify({ event: "sandrun_api_dev_launcher_gone" }));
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

function run(phase, command, args, env, launcherLifetime) {
  return new Promise((resolvePromise, reject) => {
    // On POSIX the child runs under a supervisor in its own process group (see
    // the forced-stop protection above); the supervisor exits with the child's
    // status, or the shell convention for a fatal signal.
    const superviseBuild = useSupervisor && phase === Phase.Build;
    const child = useSupervisor
      ? spawn(
          process.execPath,
          [launcherPath, SuperviseFlag, phase, command, ...args],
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
        const groupExit = await waitForGroupExit(child.pid);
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

async function coordinate() {
  const lifetime = new AbortController();
  let confirmPhase;
  const onLauncherGone = () => {
    lifetime.abort();
    confirmPhase?.(false);
  };
  process.once("disconnect", onLauncherGone);
  process.on("message", (message) => {
    if (message === StartPhase) confirmPhase?.(true);
    else requestStop(message);
  });

  // Require a fresh reply before each phase. The disconnect event may still
  // be pending when the previous phase closes.
  const launcherAllowsPhase = async () => {
    if (!process.connected) return false;
    const { promise, resolve } = Promise.withResolvers();
    confirmPhase = resolve;
    process.send(StartPhase, (error) => {
      if (error) onLauncherGone();
    });
    try {
      return await promise;
    } finally {
      confirmPhase = undefined;
    }
  };

  try {
    return await runPhases(process.env, launcherAllowsPhase, lifetime.signal);
  } finally {
    if (process.connected) process.disconnect();
  }
}

async function runCoordinator(env) {
  const child = spawn(process.execPath, [launcherPath, CoordinateFlag], {
    cwd: packageDir,
    stdio: ["inherit", "inherit", "inherit", "ipc"],
    shell: false,
    detached: true,
    env,
  });
  const send = (message) => child.send(message, () => {});
  // Signal requests and phase replies share one ordered channel.
  forwardSignal = send;
  child.on("message", (message) => {
    if (message === StartPhase) send(StartPhase);
  });
  try {
    const [code, signal] = await once(child, "close");
    return code ?? (signal ? signalExitCode(signal) : 1);
  } finally {
    forwardSignal = null;
  }
}

async function main() {
  if (isUnset(process.env.DATABASE_URL)) {
    console.error(
      JSON.stringify({
        event: "sandrun_api_dev_skipped",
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
          event: "sandrun_api_dev_prerequisite_missing",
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
  return useSupervisor ? runCoordinator(env) : runPhases(env);
}

async function runPhases(env, launcherAllowsPhase, launcherLifetime) {
  const buildDir = await mkdtemp(join(resolve(tmpdir()), "sandrun-api-dev-"));
  // Set when a phase's process group is not confirmed stopped: removing the
  // build output then could pull it from under a running process.
  let keepBuildDir = false;
  try {
    if (launcherAllowsPhase && !(await launcherAllowsPhase())) return 1;
    if (received) return stoppedStatus();
    const binary = join(buildDir, binaryName);
    // -buildvcs=false matches the `build` script (VCS discovery can fail in
    // a linked Git worktree).
    const buildStatus = await run(
      Phase.Build,
      "go",
      ["build", "-buildvcs=false", "-o", binary, "./cmd/sandrun-api"],
      env,
      launcherLifetime,
    );
    if (received) return stoppedStatus();
    if (buildStatus !== 0) return buildStatus;
    if (launcherAllowsPhase && !(await launcherAllowsPhase())) return 1;
    if (received) return stoppedStatus();
    const serverStatus = await run(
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
        event: error.report.event,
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

const isMain = isWorkspaceCli(import.meta);
if (isMain && process.argv[2] === SuperviseFlag) {
  supervise(process.argv[3], process.argv[4], process.argv.slice(5));
} else if (isMain) {
  const handlers = installSignalHandlers();
  try {
    process.exitCode = await (process.argv[2] === CoordinateFlag
      ? coordinate()
      : main());
  } catch (error) {
    logFailure(error);
    process.exitCode = 1;
  } finally {
    for (const [signal, handler] of handlers) process.off(signal, handler);
  }
}
