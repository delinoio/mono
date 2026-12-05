// SPDX-License-Identifier: FSL-1.1-ALv2
import childProcess from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import fsPromises from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { fileURLToPath } from "node:url";

const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const [, entry, mode, phase] = process.argv;
const releaseFile = process.env.FIXTURE_RELEASE_GRACE;
const releasePhaseFile = process.env.FIXTURE_RELEASE_PHASE;
const traceCleanup = process.env.FIXTURE_TRACE_CLEANUP;
const leakGroup = process.env.FIXTURE_LEAK_BUILD_GROUP;

if (
  entry === launcher &&
  mode === "--supervise" &&
  phase === "build" &&
  leakGroup
) {
  // Make the build supervisor close with its signal exit status instead of
  // SIGKILL, and leave the other members of its group running. This is the
  // state of a supervisor that exits before its group stop has finished.
  const kill = process.kill;
  process.kill = function (pid, signal) {
    if (pid === -process.pid && signal === "SIGKILL") process.exit(143);
    return kill.call(this, pid, signal);
  };
}

if (
  entry === launcher &&
  mode === "--supervise" &&
  phase === "server" &&
  releaseFile
) {
  const setTimeout = globalThis.setTimeout;
  // The supervisor's first timeout schedules escalation. Capture any delay
  // it requests and hold the callback until the test has checked the group.
  globalThis.setTimeout = (callback, delay, ...args) => {
    globalThis.setTimeout = setTimeout;
    const timer = setInterval(() => {
      if (!existsSync(releaseFile)) return;
      clearInterval(timer);
      callback(...args);
    }, 25);
    writeFileSync(
      1,
      JSON.stringify({ event: "grace_timer", delay, pid: process.pid }) + "\n",
    );
    return timer;
  };
}

if (entry === launcher && mode === "--coordinate" && releasePhaseFile) {
  const send = process.send;
  let phaseRequests = 0;
  process.send = function (message, ...args) {
    if (message !== "start-phase" || ++phaseRequests !== 2) {
      return send.call(this, message, ...args);
    }
    // The build supervisor has closed. Hold the coordinator's request to
    // start the server so the test can kill the launcher at this boundary.
    const timer = setInterval(() => {
      if (!existsSync(releasePhaseFile)) return;
      clearInterval(timer);
      if (process.connected) send.call(this, message, ...args);
    }, 25);
    timer.unref();
    writeFileSync(1, JSON.stringify({ event: "phase_boundary" }) + "\n");
    return true;
  };
}

if (entry === launcher && mode === "--coordinate" && traceCleanup) {
  // Record the order of the coordinator's process group probes (the `ps`
  // runs of its group-exit wait) and its removal of the build directory, so a
  // test can check the order without timing assumptions. The launcher binds
  // these functions by name, and syncBuiltinESMExports() updates those
  // bindings.
  const { spawnSync } = childProcess;
  childProcess.spawnSync = function (command, ...args) {
    if (command === "ps") {
      writeFileSync(1, JSON.stringify({ event: "group_probe" }) + "\n");
    }
    return spawnSync.call(this, command, ...args);
  };
  const { rm } = fsPromises;
  fsPromises.rm = function (path, ...args) {
    writeFileSync(
      1,
      JSON.stringify({ event: "build_dir_remove", path }) + "\n",
    );
    return rm.call(this, path, ...args);
  };
  syncBuiltinESMExports();
}
