// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createRequire } from "node:module";
import { constants } from "node:os";
import { dirname, resolve } from "node:path";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";
import { startPortlessProxy } from "./start-portless-proxy.mjs";
import { exportEnvironment, projectConfigFile } from "./with-infisical.mjs";

const require = createRequire(import.meta.url);
// Turbo requires one more slot than the number of runnable persistent tasks.
const defaultConcurrency = 16;

// Even with stdin closed, concurrent exports can each open a browser login.
// Keep this check until the CLI coordinates login across parallel exports.
async function ensureInfisicalLogin(signal) {
  const cwd = resolve(import.meta.dirname, "../..");
  if (!projectConfigFile(cwd)) return 0;

  // Match the user session that the package tasks see under Turbo strict mode.
  // A shell token or profile could otherwise mask a missing login.
  const env = exportEnvironment(process.env);
  for (const name of Object.keys(env)) {
    if (/^(INFISICAL_|TOKEN$)/i.test(name)) delete env[name];
  }

  async function run(args, stdio) {
    const child = spawn("infisical", args, { cwd, env, stdio, shell: false });
    const cancel = () => child.kill("SIGTERM");
    signal.addEventListener("abort", cancel, { once: true });
    try {
      const [code, stoppedBy] = await once(child, "close");
      return code ?? 128 + constants.signals[stoppedBy];
    } finally {
      signal.removeEventListener("abort", cancel);
    }
  }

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
    return signal.aborted ? 128 + constants.signals[signal.reason] : status;
  } finally {
    for (const signal of signals) process.off(signal, onSignal);
  }
}

// Turbo prints help and dry-run plans without starting any task, so these
// flags need no login or proxy. Only arguments before "--" are Turbo options.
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
  const child = spawn(
    process.execPath,
    [cli, "run", "dev", ...defaultArgs, ...args],
    { stdio: "inherit", shell: false },
  );

  // Turbo receives terminal Ctrl-C directly in the shared process group.
  // Relay a PID-directed SIGTERM once. In a group SIGTERM, the CLI forwards
  // at most once and native Turbo counts its direct and relayed signals as one.
  const signals = ["SIGINT", "SIGTERM", "SIGQUIT", "SIGHUP"];
  const onSignal = (signal) => {
    console.error(JSON.stringify({ event: "root_dev_signal", signal }));
    if (process.platform !== "win32" && signal === "SIGTERM" && !child.killed) {
      child.kill(signal);
    }
  };
  for (const signal of signals) process.on(signal, onSignal);
  try {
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
