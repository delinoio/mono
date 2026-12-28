// SPDX-License-Identifier: FSL-1.1-ALv2

// The POSIX coordinator of the development launchers of sandcrew-api and
// sandrun-api (`servers/<name>/scripts/dev.mjs`). The launcher starts its own
// script again with `--coordinate` as a detached process that runs the build
// and server phases. Each launcher keeps its phases, its wait for the end of a
// process group and its environment defaults. The launcher tests of the two
// packages cover this module.
import { spawn } from "node:child_process";
import { once } from "node:events";
import { signalExitCode } from "./phase-supervisor.mjs";

// The argument that starts a launcher script as its coordinator.
export const CoordinateFlag = "--coordinate";
// The coordinator sends it before each phase, and the launcher sends it back.
const StartPhase = "start-phase";

// Runs in the coordinator process and resolves with the launcher status.
//
// - `requestStop`: takes a signal that the launcher forwarded.
// - `runPhases`: runs the phases for an environment. It gets a function that
//   resolves to whether the launcher still allows the next phase, and a signal
//   that aborts when the launcher is gone.
export async function coordinate({ requestStop, runPhases }) {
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

// Runs in the launcher process: starts the coordinator and resolves with its
// status.
//
// - `scriptPath`: the launcher script, which is started again.
// - `packageDir`: the working directory of the coordinator.
// - `env`: the environment of the coordinator, the build and the server.
// - `setForwardSignal`: receives the function that sends a signal to the
//   coordinator, and `null` once the coordinator has closed.
export async function runCoordinator({
  scriptPath,
  packageDir,
  env,
  setForwardSignal,
}) {
  const child = spawn(process.execPath, [scriptPath, CoordinateFlag], {
    cwd: packageDir,
    stdio: ["inherit", "inherit", "inherit", "ipc"],
    shell: false,
    detached: true,
    env,
  });
  const send = (message) => child.send(message, () => {});
  // Signal requests and phase replies share one ordered channel.
  setForwardSignal(send);
  child.on("message", (message) => {
    if (message === StartPhase) send(StartPhase);
  });
  try {
    const [code, signal] = await once(child, "close");
    return code ?? (signal ? signalExitCode(signal) : 1);
  } finally {
    setForwardSignal(null);
  }
}
