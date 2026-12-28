// SPDX-License-Identifier: FSL-1.1-ALv2

// The process lifecycle of the development launchers of accounts-api and
// ownsand-api (`servers/<name>/scripts/dev.mjs`). Each launcher owns its
// environment defaults and calls `runDevLauncher`. The launcher tests of the
// two packages cover this module.
//
// A launcher replaces `go run ./cmd/<name>`. The go command catches SIGINT and
// SIGQUIT but does not forward them to the compiled server: a terminal Ctrl-C
// or Ctrl-\ reaches both processes because they share the foreground process
// group, and one of these signals sent to `go run` alone does not reach the
// server. `go run` also does not tie the server's lifetime to its own, so a
// SIGTERM sent to the launcher process (`kill`, `timeout`, a supervisor, pnpm
// or Turbo) ended `go run` and left the server listening without a graceful
// shutdown. The launcher builds the server into a temporary directory, runs
// the binary (through a supervisor on POSIX), handles SIGINT, SIGTERM and
// SIGQUIT, waits for the active phase to stop and removes the build output
// afterwards. A signal before the server starts stops the launcher without
// starting the server. Each POSIX phase runs in its own process group so a
// process-group signal (a terminal Ctrl-C or Ctrl-\) reaches it exactly once,
// through the launcher's forward. SIGQUIT makes the Go server print its
// goroutine dump and exit; the launcher then exits with status 131.
//
// SIGHUP is not handled: it ends the launcher, and so does SIGKILL. On POSIX
// the build and the server run under a supervisor that stops them when the
// launcher dies (see "Forced-stop protection" below), so a forced stop of the
// task's process group, such as Turborepo's, leaves no server behind and its
// port becomes free again. The temporary build directory is not removed on
// that path.
//
// When DATABASE_URL is unset, empty or only ASCII white space, the launcher
// prints a `<prefix>_dev_skipped` record and exits with status 0 instead of
// failing, so the root `pnpm dev` keeps running the other development servers
// on machines without a database. A value that consists only of Unicode white
// space, such as U+00A0, is not unset: the launcher passes it on and the server
// rejects it.
//
// Child processes use explicit argument arrays and `shell: false` according to
// the repository environment contract. Other configuration, standard streams
// and the working directory reach the server unchanged.
import { spawn } from "node:child_process";
import { closeSync, openSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import net from "node:net";
import { constants, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { isUnset } from "./env.mjs";
import { StopGraceMs, waitForGroupGone } from "./group.mjs";

// Signals that stop the launcher.
const ForwardedSignal = Object.freeze({
  Interrupt: "SIGINT",
  Terminate: "SIGTERM",
  // Without a handler, Node would end the launcher on SIGQUIT, and the
  // supervisor would then stop the server with SIGTERM instead of letting it
  // print its goroutine dump.
  Quit: "SIGQUIT",
});
const signalExitCode = (signal) => 128 + constants.signals[signal];

// Children run in their own process group (and session) on POSIX, under the
// supervisor described below. A terminal
// Ctrl-C signals the whole foreground group; with the child in that group it
// would receive SIGINT directly and then again from the launcher's forward. The
// server releases its signal registration on the first signal (a second signal
// terminates it immediately), so the duplicate would abort the graceful drain.
// Detached, only the launcher receives the group signal and forwards it once.
// Windows is excluded: there `detached` opens a separate console window for the
// child instead of creating a process group, and the launcher's Windows
// behavior is unchanged. Remove the platform condition only together with a
// Windows-specific signal design.
const ownProcessGroup = process.platform !== "win32";

let received = null;
let forwardSignal = null;
function installSignalHandlers({ eventPrefix }) {
  return Object.values(ForwardedSignal).map((signal) => {
    const handler = () => {
      received ??= signal;
      console.error(
        JSON.stringify({ event: `${eventPrefix}_dev_signal`, signal }),
      );
      // Between phases there is no child; the phase boundary checks `received`.
      forwardSignal?.(signal);
    };
    process.on(signal, handler);
    return [signal, handler];
  });
}

// Forced-stop protection (POSIX). A child that runs in its own process group
// is outside the group that a task runner kills, and SIGKILL of the launcher
// cannot be forwarded, so a build or server would survive it and keep its
// port. The launcher therefore starts each phase through a supervisor: the
// launcher script started again with `--supervise` in a process group of its
// own, with a private channel (file descriptor 3) to the launcher. The
// supervisor runs the build or server as its child in the same group. The build
// supervisor reads stop requests from the channel and signals its whole group.
// The server supervisor relays OS signals to the server once per delivery. When
// the launcher dies, the kernel closes the channel. The supervisor then sends
// SIGTERM to its group so a server can drain. A group stop ends with SIGKILL
// when the child exits or the grace period expires. This ends surviving
// descendants. The launcher's end of the channel stays in the launcher. The
// supervisor's child gets /dev/null as descriptor 3, so the pipe does not
// reach the build, the server or their descendants.
// Windows starts the child directly (`ownProcessGroup` is false there).
const SuperviseFlag = "--supervise";
const Phase = Object.freeze({ Build: "build", Server: "server" });
const BuildMessage = Object.freeze({ Exited: "exited", Finish: "finish" });

function supervise({ packageDir, eventPrefix }, phase, command, args) {
  const isBuild = phase === Phase.Build;
  let stoppingGroup = false;
  let child = null;
  let childStatus = null;
  // The supervisor leads its group (the launcher starts it detached), so the
  // group id is its own pid and the child and its descendants are members.
  const stopGroup = (signal) => {
    try {
      process.kill(-process.pid, signal);
    } catch {
      child?.kill(signal);
    }
  };
  for (const signal of Object.values(ForwardedSignal)) {
    process.on(signal, () => {
      // A group signal reaches the supervisor too. Only the server supervisor
      // relays OS signals, and only before a group stop.
      if (!isBuild && !stoppingGroup) child?.kill(signal);
    });
  }
  // The build supervisor always ends its group: descendants that outlive the
  // direct build child must not survive the build phase. SIGKILL also ends the
  // supervisor, so the launcher gets the build status in the `Exited` message.
  const finish = () => {
    if (stoppingGroup || isBuild) stopGroup("SIGKILL");
    process.exit(childStatus);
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
      } else {
        requestGroupStop(message);
      }
    });
  } else {
    const pipe = new net.Socket({ fd: 3, readable: true, writable: false });
    pipe.on("error", onLauncherGone);
    pipe.on("close", onLauncherGone);
    pipe.resume();
  }

  // Descriptor 3 is the pipe here. Spawning with an "ignore" entry would leave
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
    console.error(
      JSON.stringify({
        event: `${eventPrefix}_dev_failed`,
        error: String(error),
      }),
    );
    process.exit(1);
  });
  child.once("close", (code, signal) => {
    childStatus = code ?? (signal ? signalExitCode(signal) : 1);
    if (isBuild && !stoppingGroup) {
      // Wait for the launcher to acknowledge the exit. A stop it has already
      // forwarded arrives before that acknowledgment on the same channel.
      process.send(
        { type: BuildMessage.Exited, status: childStatus },
        (error) => {
          if (error) onLauncherGone();
        },
      );
    } else {
      finish();
    }
  });
}

// Runs one child with inherited stdio and resolves with its exit status once
// it has exited: its exit code, or the shell convention for a fatal signal.
function run({ scriptPath, packageDir }, phase, command, args, env) {
  return new Promise((resolvePromise, reject) => {
    // On POSIX the child runs under a supervisor in its own process group (see
    // the forced-stop protection above); the supervisor exits with the child's
    // status, or the shell convention for a fatal signal.
    const superviseBuild = ownProcessGroup && phase === Phase.Build;
    const child = ownProcessGroup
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
    // The server supervisor uses this pipe only to detect launcher death.
    const lifetimePipe = child.stdio[3];
    lifetimePipe?.on("error", () => {});
    // Status of the direct build child, once the build supervisor reported it
    // and was told to finish (which kills the supervisor and its group).
    let finishedBuildStatus;
    if (superviseBuild) {
      // A signal can arrive as the build supervisor closes. In that case the
      // launcher has already recorded the signal and will skip the server.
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
        // The Windows console sends Ctrl-C directly to the attached server.
        // Node's kill(SIGINT) would terminate it before its drain completes.
        if (
          !ownProcessGroup &&
          phase === Phase.Server &&
          signal === ForwardedSignal.Interrupt
        ) {
          return;
        }
        child.kill(signal);
      };
    }
    child.once("error", (error) => {
      forwardSignal = null;
      reject(error);
    });
    child.once("close", async (code, signal) => {
      forwardSignal = null;
      lifetimePipe?.destroy();
      if (superviseBuild && signal === "SIGKILL") {
        // The build supervisor killed its own group, which ended it too. It
        // does so after it reported the build status and was told to finish,
        // and also when a stop request ended the build (the deadline or the
        // exit of the direct child), when no status was reported. Either way,
        // wait (bounded) until every other member is gone before the build
        // directory is removed.
        await waitForGroupGone(child.pid);
        resolvePromise(finishedBuildStatus ?? signalExitCode(signal));
      } else {
        resolvePromise(code ?? (signal ? signalExitCode(signal) : 1));
      }
    });
  });
}

// A stopped launcher reports the shell convention for the received signal.
const stoppedStatus = () => signalExitCode(received);

async function main(options) {
  const { service, eventPrefix, resolveChildEnv } = options;
  // An empty or ASCII-white-space-only value counts as unset, as it does for
  // the server. Unicode white space does not, so the server reports it.
  if (isUnset(process.env.DATABASE_URL)) {
    console.error(
      JSON.stringify({
        event: `${eventPrefix}_dev_skipped`,
        reason: "DATABASE_URL is not set",
      }),
    );
    return 0;
  }
  const env = resolveChildEnv(process.env);
  const buildDir = await mkdtemp(join(resolve(tmpdir()), `${service}-dev-`));
  try {
    // A signal during the `mkdtemp` await above found no child to forward to
    // and was only recorded; the build must not start after it.
    if (received) return stoppedStatus();
    const binary = join(
      buildDir,
      process.platform === "win32" ? `${service}.exe` : service,
    );
    // -buildvcs=false matches the `build` script of each package: in a linked
    // Git worktree Go's VCS discovery can fail with "error obtaining VCS
    // status". Remove it together with the `build` script flags as documented
    // in docs/servers-accounts-api-foundation.md.
    const buildStatus = await run(
      options,
      Phase.Build,
      "go",
      ["build", "-buildvcs=false", "-o", binary, `./cmd/${service}`],
      env,
    );
    // A signal during the build stops the launcher even when the build still
    // finished: the server must never start after a termination request.
    if (received) return stoppedStatus();
    if (buildStatus !== 0) return buildStatus;

    const serverStatus = await run(options, Phase.Server, binary, [], env);
    return received ? stoppedStatus() : serverStatus;
  } finally {
    // Reached only after the last child has exited, so nothing uses the binary.
    await rm(buildDir, { recursive: true, force: true });
  }
}

// Runs the launcher, or its supervisor when `process.argv[2]` is
// `--supervise`. A launcher script calls it only when it is the entry point.
//
// - `scriptPath`: the launcher script, which the supervisor starts again.
// - `packageDir`: the working directory of the build and the server.
// - `service`: the command below `./cmd/`, also the name of the binary and of
//   the temporary build directory.
// - `eventPrefix`: the start of the names of the log events.
// - `resolveChildEnv`: returns the environment of the build and the server for
//   a given base environment.
export async function runDevLauncher(options) {
  if (process.argv[2] === SuperviseFlag) {
    supervise(options, process.argv[3], process.argv[4], process.argv.slice(5));
    return;
  }
  const handlers = installSignalHandlers(options);
  try {
    process.exitCode = await main(options);
  } catch (error) {
    console.error(
      JSON.stringify({
        event: `${options.eventPrefix}_dev_failed`,
        error: String(error),
      }),
    );
    process.exitCode = 1;
  } finally {
    for (const [signal, handler] of handlers) process.off(signal, handler);
  }
}
