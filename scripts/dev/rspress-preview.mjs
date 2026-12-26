// SPDX-License-Identifier: Apache-2.0

// Rspress preview launcher. The `preview` script of an Rspress app runs
//
//   node ../../scripts/dev/rspress-preview.mjs [args...]
//
// and the launcher starts `rspress preview [args...]` from the package's
// working directory with the `PORT` and `HOST` variables removed.
//
// Workaround: `rspress preview` takes its port and host from `process.env.PORT`
// and `process.env.HOST` before the `--port` and `--host` flags and before
// `builderConfig.server` in `rspress.config.ts` (verified in `@rspress/core`
// 2.1.3, `dist/node/serve.js`). A `PORT` or `HOST` that the developer's shell
// exports therefore moves the preview server away from the fixed loopback port
// that the app's configuration selects, and no configuration can prevent it.
// Removing the two variables for the preview process only restores the
// configuration's fixed `127.0.0.1` address and `strictPort`. Remove this
// launcher and return the scripts to `rspress preview` when Rspress prefers
// its flags and configuration over `PORT` and `HOST`, or ignores them in
// `preview`. The `dev:app` script needs no launcher: `rspress dev` does not
// read these variables, and portless passes its own `--port` and `--host`
// flags.
//
// The launcher finds the Rspress CLI in the package's own `node_modules`
// directory (`@rspress/core` `package.json` `bin.rspress`) and starts it with the
// running Node.js executable, `shell: false` and the inherited standard
// streams. A `node_modules/.bin` shim is a `.cmd` file on Windows that
// `shell: false` cannot start, and `env -u PORT` does not exist there either.
//
// Signals: the launcher does not forward signals to a running Rspress. The
// Rspress process is in the same process group and receives terminal and
// process-group signals itself. The launcher records SIGINT, SIGTERM, SIGQUIT
// and SIGHUP instead of exiting, waits for the process and exits with its status
// (its exit code, or `128 + <signal number>` when a signal ended it). A signal
// sent only to the launcher's process ID does not reach a running Rspress;
// signal the process group.
//
// A signal that arrives during startup finds no Rspress process. The launcher
// then exits with `128 + <signal number>` and does not start Rspress. A signal
// that arrives while the process is created can miss it, so the launcher sends
// that signal to the new process.
//
// The launcher logs structured records on standard error: `rspress_preview_env`
// when it removes a variable (names only), `rspress_preview_signal` when it
// records a signal, `rspress_preview_cancelled` or
// `rspress_preview_signal_forwarded` when a signal arrives during startup and
// `rspress_preview_failed` when it cannot find or start the CLI.
import { spawn } from "node:child_process";
import { closeSync, openSync, readFileSync, statSync } from "node:fs";
import { constants } from "node:os";
import { dirname, resolve } from "node:path";
import { setImmediate } from "node:timers/promises";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";

// The package whose CLI the launcher starts and the bin entry it reads.
export const RspressPackage = "@rspress/core";
export const RspressBinName = "rspress";

// Variables that `rspress preview` reads before its flags and configuration.
export const PreviewOverrideVariables = Object.freeze(["PORT", "HOST"]);

// Reasons for which the launcher stops before Rspress runs.
export const FailureReason = Object.freeze({
  CliNotFound: "rspress_cli_not_found",
  SpawnFailed: "rspress_spawn_failed",
});

const StopSignal = Object.freeze({
  Interrupt: "SIGINT",
  Terminate: "SIGTERM",
  Quit: "SIGQUIT",
  HangUp: "SIGHUP",
});
const signalExitCode = (signal) => 128 + constants.signals[signal];

const log = (record) => console.error(JSON.stringify(record));

class LaunchFailure extends Error {
  constructor(reason, message) {
    super(message);
    this.reason = reason;
  }
}

// Returns a copy of `env` without the variables that override the preview
// address, and the names that it removed. Windows variable names are case
// insensitive, and the copy of `process.env` keeps the original case, so
// `Port` is removed there too.
export function previewEnvironment(env, platform = process.platform) {
  const result = { ...env };
  const removed = [];
  for (const key of Object.keys(result)) {
    const name = platform === "win32" ? key.toUpperCase() : key;
    if (PreviewOverrideVariables.includes(name)) {
      delete result[key];
      removed.push(name);
    }
  }
  return { env: result, removed };
}

// Returns the absolute path of the Rspress CLI file of the package in `cwd`.
//
// The lookup reads only `<cwd>/node_modules/@rspress/core`, the dependency that
// the package itself installed (a pnpm install makes it a symlink or junction,
// which the file system follows). It deliberately does not use Node.js module
// resolution: that search also reads every ancestor `node_modules` directory,
// the `NODE_PATH` variable and the global folders, so an unrelated
// `@rspress/core` of another version could start in place of the app's missing
// dependency.
export function resolveRspressBin(cwd) {
  const manifestPath = resolve(
    cwd,
    "node_modules",
    ...RspressPackage.split("/"),
    "package.json",
  );
  try {
    closeSync(openSync(manifestPath, "r"));
  } catch {
    throw new LaunchFailure(
      FailureReason.CliNotFound,
      `${RspressPackage} is not installed for ${cwd}; run \`pnpm install\``,
    );
  }
  const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
  const bin =
    typeof manifest.bin === "string"
      ? manifest.bin
      : manifest.bin?.[RspressBinName];
  if (typeof bin !== "string" || bin === "") {
    throw new LaunchFailure(
      FailureReason.CliNotFound,
      `${RspressPackage} declares no \`${RspressBinName}\` bin file`,
    );
  }
  const binPath = resolve(dirname(manifestPath), bin);
  try {
    if (statSync(binPath).isFile()) {
      closeSync(openSync(binPath, "r"));
      return binPath;
    }
  } catch {
    // Use the same diagnostic for a missing or unreadable CLI file.
  }
  throw new LaunchFailure(
    FailureReason.CliNotFound,
    `${RspressPackage} CLI is not a readable file at ${binPath}`,
  );
}

// Resolves with the exit status of a child: its exit code, or the shell
// convention for a fatal signal.
function exitStatus(code, signal) {
  return code ?? (signal ? signalExitCode(signal) : 1);
}

// Records stop signals without exiting, so that the launcher waits for Rspress,
// which receives the same terminal or process-group signal.
function installSignalRecording() {
  let first = null;
  const handlers = Object.values(StopSignal).map((signal) => {
    const handler = () => {
      first ??= signal;
      log({ event: "rspress_preview_signal", signal });
    };
    process.on(signal, handler);
    return [signal, handler];
  });
  return {
    // Returns the first recorded signal, or null. Node.js runs a signal handler
    // on a later event loop turn, also for a signal that arrived while
    // synchronous code ran. Two `setImmediate` turns always include a complete
    // poll phase, in which the pending signals are read.
    async received() {
      await setImmediate();
      await setImmediate();
      return first;
    },
    remove() {
      for (const [signal, handler] of handlers) process.off(signal, handler);
    },
  };
}

function runPreview(bin, args, env, signals) {
  return new Promise((resolvePromise, reject) => {
    const child = spawn(process.execPath, [bin, "preview", ...args], {
      env,
      stdio: "inherit",
      shell: false,
    });
    child.once("error", (error) => {
      reject(
        new LaunchFailure(
          FailureReason.SpawnFailed,
          `cannot start ${bin}: ${error.message}`,
        ),
      );
    });
    child.once("close", (code, signal) => {
      resolvePromise(exitStatus(code, signal));
    });
    // The caller saw no signal before `spawn`, so a signal here arrived at about
    // the time the process was created and can have missed it. A process that
    // also received it from the group gets it twice, which is harmless while it
    // starts.
    signals.received().then((signal) => {
      if (signal === null) return;
      log({ event: "rspress_preview_signal_forwarded", signal });
      child.kill(signal);
    });
  });
}

async function main(signals) {
  const bin = resolveRspressBin(process.cwd());
  const { env, removed } = previewEnvironment(process.env);
  if (removed.length > 0) {
    log({
      event: "rspress_preview_env",
      removed,
      reason: "rspress_preview_reads_port_and_host_before_config",
    });
  }
  const cancelled = await signals.received();
  if (cancelled !== null) {
    log({ event: "rspress_preview_cancelled", signal: cancelled });
    return signalExitCode(cancelled);
  }
  return runPreview(bin, process.argv.slice(2), env, signals);
}

// The module also exports its pure helpers for tests; run only as a script.
if (isWorkspaceCli(import.meta)) {
  const signals = installSignalRecording();
  try {
    process.exitCode = await main(signals);
  } catch (error) {
    log({
      event: "rspress_preview_failed",
      reason: error instanceof LaunchFailure ? error.reason : undefined,
      error: error instanceof Error ? error.message : String(error),
    });
    process.exitCode = 1;
  } finally {
    signals.remove();
  }
}
