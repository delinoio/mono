// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { once } from "node:events";
import { lstatSync, realpathSync } from "node:fs";
import { createRequire } from "node:module";
import { constants, homedir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";
import { startPortlessProxy } from "./start-portless-proxy.mjs";
import { exportEnvironment, projectConfigFile } from "./with-infisical.mjs";

const require = createRequire(import.meta.url);
// Turbo requires one more slot than the number of runnable persistent tasks.
const defaultConcurrency = 20;

async function runCommand(command, args, options, signal) {
  const child = spawn(command, args, { ...options, shell: false });
  const cancel = () => child.kill("SIGTERM");
  signal.addEventListener("abort", cancel, { once: true });
  try {
    const [code, stoppedBy] = await once(child, "close");
    return code ?? 128 + constants.signals[stoppedBy];
  } finally {
    signal.removeEventListener("abort", cancel);
  }
}

// Even with stdin closed, concurrent exports can each open a browser login.
// Keep this check until the CLI coordinates login across parallel exports.
async function ensureInfisicalLogin(signal) {
  const cwd = resolve(import.meta.dirname, "../..");
  if (!projectConfigFile(cwd)) return 0;

  // Match the user session that the package tasks' exports use. A shell token
  // or profile could otherwise mask a missing login.
  const env = exportEnvironment(process.env);

  const run = (args, stdio) =>
    runCommand("infisical", args, { cwd, env, stdio }, signal);
  const status = () =>
    run(["login", "status", "--silent"], ["ignore", "ignore", "inherit"]);
  let code = await status();
  if (code === 1 && !signal.aborted) {
    code = await run(["login"], "inherit");
    // Exiting the login menu can return success without a usable session.
    if (code === 0 && !signal.aborted) code = await status();
  }
  if (code !== 0 && !signal.aborted) {
    console.error(
      JSON.stringify({ event: "root_dev_infisical_login_failed", code }),
    );
  }
  return code;
}

async function ensureLocalPostgres(signal) {
  const link = join(homedir(), ".config", "delino", "dev-postgres");
  if (!lstatSync(link, { throwIfNoEntry: false })) return 0;

  const data = realpathSync(link);
  // The server outlives Turbo. Keep shell credentials out of its environment
  // and pg_ctl status output (which includes server arguments) out of the logs.
  const options = {
    // Without an explicit locale, macOS can start threads during locale
    // discovery and PostgreSQL aborts. Keep LC_ALL until that lookup is safe.
    env: { HOME: homedir(), PATH: process.env.PATH, LC_ALL: "C" },
    stdio: "ignore",
  };
  const pgCtl = (...args) =>
    runCommand("pg_ctl", ["-D", data, ...args], options, signal);
  let code = await pgCtl("status");
  // pg_ctl reserves status 3 for a stopped cluster. Other errors need attention.
  const needsStart = code === 3;
  if (needsStart && !signal.aborted) {
    console.error(JSON.stringify({ event: "root_dev_postgres_start" }));
    code = await pgCtl("start", "-w", "-l", join(data, "dev-postgres.log"));
  }
  if (code !== 0 && !signal.aborted) {
    console.error(
      JSON.stringify({
        event: "root_dev_postgres_failed",
        code,
        hint: needsStart
          ? "Check dev-postgres.log in the cluster data directory."
          : "Check the dev-postgres link and pg_ctl version.",
      }),
    );
  }
  return code;
}

async function runPreflight() {
  const cancellation = new AbortController();
  const signals = process.platform === "win32" ? [] : ["SIGINT", "SIGTERM"];
  const onSignal = (signal) => {
    console.error(JSON.stringify({ event: "root_dev_signal", signal }));
    cancellation.abort(signal);
  };
  for (const signal of signals) process.on(signal, onSignal);
  try {
    const { signal } = cancellation;
    let status = await ensureInfisicalLogin(signal);
    if (status === 0 && !signal.aborted) {
      status = await startPortlessProxy({ signal });
    }
    if (status === 0 && !signal.aborted) {
      status = await ensureLocalPostgres(signal);
    }
    return signal.aborted ? 128 + constants.signals[signal.reason] : status;
  } finally {
    for (const signal of signals) process.off(signal, onSignal);
  }
}

// Turbo prints help and dry-run plans without starting any task, so these
// flags need no preflights. Only arguments before "--" are Turbo options.
function isInspectionRun(turboArgs) {
  return turboArgs.some(
    (arg) =>
      arg === "-h" ||
      arg === "--help" ||
      arg === "--dry" ||
      arg.startsWith("--dry=") ||
      arg === "--dry-run" ||
      arg.startsWith("--dry-run=") ||
      // `--graph` and `--graph=<file>` make Turbo print or write the task graph
      // and exit before it starts any task. A graph file given as a separate
      // argument is not a flag, so `--graph` alone is enough to match.
      arg === "--graph" ||
      arg.startsWith("--graph="),
  );
}

async function main() {
  const args = process.argv.slice(2);
  const separator = args.indexOf("--");
  const turboArgs = separator === -1 ? args : args.slice(0, separator);

  // Turbo receives terminal Ctrl-C directly in the shared process group.
  // Relay a PID-directed SIGTERM or SIGHUP once, as the same signal. Node
  // removes its default termination when a listener exists, so without the
  // relay a SIGHUP to the launcher alone leaves Turbo running. In a group
  // SIGTERM or SIGHUP, the CLI forwards at most once and native Turbo counts
  // a direct and a relayed signal of the same kind as one. A relayed SIGTERM
  // for a SIGHUP would count as a second request.
  const signals = ["SIGINT", "SIGTERM", "SIGQUIT", "SIGHUP"];
  const relayed = new Set(["SIGTERM", "SIGHUP"]);
  let child;
  const onSignal = (signal) => {
    // Until Turbo exists, only the preflight handles a signal.
    if (child === undefined) return;
    console.error(JSON.stringify({ event: "root_dev_signal", signal }));
    if (process.platform !== "win32" && relayed.has(signal) && !child.killed) {
      child.kill(signal);
    }
  };

  // Node runs a signal listener on a later event loop turn than the signal.
  // Thus a relay listener that exists before the synchronous spawn runs after
  // `child` is assigned. Without one, a SIGTERM to the launcher PID during the
  // spawn terminates the launcher and leaves Turbo running. Register SIGTERM
  // before the preflight ends: Node drops a signal that it received but did not
  // deliver when the last listener of that signal is removed.
  process.on("SIGTERM", onSignal);
  try {
    if (!isInspectionRun(turboArgs)) {
      const status = await runPreflight();
      if (status !== 0) return status;
    }

    // Run the installed CLI with Node because shell-free spawn cannot run a
    // node_modules/.bin .cmd shim on Windows.
    const manifest = require.resolve("turbo/package.json");
    const cli = resolve(dirname(manifest), require(manifest).bin.turbo);
    const hasConcurrency = turboArgs.some(
      (arg) => arg === "--concurrency" || arg.startsWith("--concurrency="),
    );
    const defaultArgs = hasConcurrency
      ? []
      : [`--concurrency=${defaultConcurrency}`];
    process.on("SIGHUP", onSignal);
    // Cover the same startup interval inside the Turbo wrapper.
    const holdArgs =
      process.platform === "win32"
        ? []
        : ["--require", resolve(import.meta.dirname, "turbo-signal-hold.cjs")];
    child = spawn(
      process.execPath,
      [...holdArgs, cli, "run", "dev", ...defaultArgs, ...args],
      { stdio: "inherit", shell: false },
    );
    // The launcher does not relay these signals. Before the spawn they keep
    // their default action, so a terminal signal there still stops the launch.
    process.on("SIGINT", onSignal);
    process.on("SIGQUIT", onSignal);

    return await new Promise((resolveStatus, reject) => {
      child.once("error", reject);
      child.once("close", (code, signal) => {
        resolveStatus(code ?? 128 + constants.signals[signal]);
      });
    });
  } finally {
    for (const signal of signals) process.off(signal, onSignal);
  }
}

if (isWorkspaceCli(import.meta)) {
  try {
    process.exitCode = await main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "root_dev_failed", reason: error.message }),
    );
    process.exitCode = 1;
  }
}
