// SPDX-License-Identifier: Apache-2.0
//
// POSIX fixture commands run in a group owned by a dedicated Node process.
import { execFileSync, fork, spawn, spawnSync } from "node:child_process";
import { closeSync, openSync, readdirSync, readFileSync } from "node:fs";
import { finished } from "node:stream/promises";
import { StringDecoder } from "node:string_decoder";
import { fileURLToPath } from "node:url";

// One process from /proc. `started` tells it apart from a later process that
// got the same PID.
function readProcProcess(pid) {
  let stat;
  try {
    stat = readFileSync(`/proc/${pid}/stat`, "utf8");
  } catch {
    return undefined;
  }
  // The command name can hold spaces and parentheses, so split after its end.
  const fields = stat.slice(stat.lastIndexOf(")") + 2).split(" ");
  return {
    ppid: Number(fields[1]),
    pgid: Number(fields[2]),
    started: fields[19],
  };
}

function listProcProcesses() {
  let names;
  try {
    names = readdirSync("/proc");
  } catch {
    return undefined;
  }
  const processes = new Map();
  for (const name of names) {
    const pid = Number(name);
    if (!Number.isInteger(pid)) continue;
    const entry = readProcProcess(pid);
    if (entry) processes.set(pid, entry);
  }
  return processes;
}

function listPsProcesses() {
  const probe = spawnSync("ps", ["-A", "-o", "pid=,ppid=,pgid=,lstart="], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "ignore"],
    timeout: 2_000,
  });
  if (probe.status !== 0) return undefined;
  const processes = new Map();
  for (const line of probe.stdout.split("\n")) {
    const [pid, ppid, pgid, ...started] = line.trim().split(/\s+/);
    if (started.length === 0) continue;
    processes.set(Number(pid), {
      ppid: Number(ppid),
      pgid: Number(pgid),
      started: started.join(" "),
    });
  }
  // The listing process itself has exited.
  processes.delete(probe.pid);
  return processes;
}

// Linux reads /proc directly, so a check just before a signal is cheap and the
// start time has clock-tick resolution. Other POSIX systems have no /proc and
// use `ps`, whose start time has a resolution of one second.
const processTable =
  process.platform === "linux"
    ? { list: listProcProcesses, read: readProcProcess }
    : { list: listPsProcesses, read: (pid) => listPsProcesses()?.get(pid) };

// A descendant can leave the owner's group. GNU timeout does so with setpgid,
// and its group keeps the captured pipes open after the group kill. Kill those
// descendants and their groups first; the owner's own group is killed after.
// Tests replace the parameters to simulate processes.
export function killForeignDescendants({
  root = process.pid,
  table = processTable,
  kill = (target, signal) => process.kill(target, signal),
} = {}) {
  const listed = table.list();
  // Without a process table the owner group kill is the only teardown.
  if (!listed) return;

  const children = new Map();
  for (const [pid, { ppid }] of listed)
    children.set(ppid, [...(children.get(ppid) ?? []), pid]);

  const ownGroup = listed.get(root)?.pgid;
  const descendants = [];
  for (const queue = [root]; queue.length > 0;) {
    for (const child of children.get(queue.shift()) ?? []) {
      descendants.push(child);
      queue.push(child);
    }
  }

  // The listing shows ownership only for the time it was read. A target can
  // exit and its number can then go to an unrelated process or group, so read
  // it again immediately before the signal. POSIX has no atomic check and
  // signal by number, so a change between these two calls is not detected.
  const readListed = (pid) => {
    const current = table.read(pid);
    return current?.started === listed.get(pid).started ? current : undefined;
  };
  const sigkill = (target) => {
    try {
      kill(target, "SIGKILL");
    } catch {
      // The target exited after the check.
    }
  };

  const groups = Map.groupBy(descendants, (pid) => listed.get(pid).pgid);
  for (const [pgid, members] of groups) {
    if (pgid <= 1 || pgid === ownGroup) continue;
    // A group ID is not reused while a listed descendant is still a member.
    if (members.some((pid) => readListed(pid)?.pgid === pgid)) sigkill(-pgid);
  }
  // A descendant whose parent exited keeps its start time and stays owned.
  for (const pid of descendants) if (readListed(pid)) sigkill(pid);
}

// Whether the group of a lost owner still has a running member. A zombie holds
// no fixture resources, and the owner itself can still be exiting.
function hasLiveGroupMember(ownerPid) {
  let table;
  try {
    table = execFileSync("ps", ["-A", "-o", "pid=,pgid=,stat="], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      timeout: 2_000,
    });
  } catch {
    // Without a process table the group cannot be told apart from an empty
    // one whose ID is free for reuse, so leave it alone.
    return false;
  }

  return table.split("\n").some((line) => {
    const [pid, pgid, state] = line.trim().split(/\s+/);
    return (
      Number(pgid) === ownerPid &&
      Number(pid) !== ownerPid &&
      !state.startsWith("Z")
    );
  });
}

function ownProcessGroup() {
  let command;
  const report = (message) => {
    if (process.connected) process.send(message, () => {});
  };
  const stop = () => {
    killForeignDescendants();
    process.kill(0, "SIGKILL");
  };

  // A terminal-style signal must reach the command and its descendants while
  // the owner stays in the group to handle teardown.
  for (const signal of ["SIGHUP", "SIGINT", "SIGQUIT", "SIGTERM"])
    process.on(signal, () => {});

  process.once("disconnect", stop);
  process.on("message", (message) => {
    switch (message.type) {
      case "start": {
        const reportError = (error) =>
          report({
            type: "commandError",
            message: error.message,
            details: { ...error },
          });
        try {
          command = spawn(message.command, message.args, {
            ...message.options,
            stdio: "inherit",
          });
          command.once("spawn", () =>
            report({ type: "started", pid: command.pid }),
          );
          command.once("error", reportError);
          command.once("exit", (status, signal) =>
            report({ type: "commandExit", status, signal }),
          );
        } catch (error) {
          reportError(error);
        } finally {
          // Only the command and its descendants should hold the fixture
          // pipes open. They inherited the descriptors before we close ours.
          for (const fd of [0, 1, 2]) closeSync(fd);
          // Node aborts when it spawns a process while descriptors 0-2 are
          // closed, which the teardown process listing does. Reoccupy them
          // with a null device that holds no fixture pipe.
          for (let fd = 0; fd < 3; fd += 1) openSync("/dev/null", "r+");
        }
        break;
      }
      case "signalCommand": {
        let delivered = false;
        try {
          delivered = command?.kill(message.signal) ?? false;
        } catch {
          // A failed dispatch must leave the owner available for teardown.
        }
        report({ type: "signalResult", id: message.id, delivered });
        break;
      }
      case "signalGroup":
        process.kill(0, message.signal);
        break;
      case "stop":
        // Report the stop before SIGKILL removes the owner too.
        process.send({ type: "stopping" }, stop);
        break;
    }
  });
}

async function capture(stream) {
  const decoder = new StringDecoder("utf8");
  let output = "";
  stream.on("data", (chunk) => (output += decoder.write(chunk)));
  await finished(stream, { cleanup: true });
  return output + decoder.end();
}

// Match the native spawn environment conversion: skip undefined values and
// stringify every other value, so the owner receives only JSON-safe strings.
// `Object.fromEntries` defines own properties. An assignment to `__proto__`
// calls the inherited accessor instead, which drops the variable.
function normalizeEnv(env) {
  if (env === undefined || env === null) return env;
  return Object.fromEntries(
    Object.keys(env)
      .filter((key) => env[key] !== undefined)
      .map((key) => [key, `${env[key]}`]),
  );
}

// The command PID and direct signal target belong to the command. Group
// signals go through the owner, including after the command has exited.
export function startProcessGroup(command, args, { cwd, env } = {}) {
  const cwdPath = cwd instanceof URL ? fileURLToPath(cwd) : cwd;
  const owner = fork(fileURLToPath(import.meta.url), [], {
    detached: true,
    execArgv: [],
    stdio: ["pipe", "pipe", "pipe", "ipc"],
  });
  const send = (message) => {
    if (owner.connected) owner.send(message, () => {});
  };
  const pendingSignals = new Map();
  let nextSignalId = 0;
  let commandExited = false;

  function finishSignal(id, delivered) {
    const resolve = pendingSignals.get(id);
    pendingSignals.delete(id);
    resolve?.(delivered);
  }

  function finishPendingSignals() {
    for (const id of pendingSignals.keys()) finishSignal(id, false);
  }

  const child = {
    pid: undefined,
    exitCode: null,
    signalCode: null,
    stdin: owner.stdin,
    stdout: owner.stdout,
    stderr: owner.stderr,
    // Resolve after owner-side dispatch. A caller can require true before
    // releasing a stub that keeps the command at the intended signal point.
    kill: async (signal = "SIGTERM") => {
      if (commandExited || stopping || ownerError || !owner.connected)
        return false;
      const id = nextSignalId++;
      const { promise, resolve } = Promise.withResolvers();
      pendingSignals.set(id, resolve);
      owner.send({ type: "signalCommand", id, signal }, (error) => {
        if (error) finishSignal(id, false);
      });
      return promise;
    },
  };
  const commandExit = Promise.withResolvers();
  const ownerClose = Promise.withResolvers();
  const ownerFailure = Promise.withResolvers();
  let stopping = false;
  let ownerError;

  function recordExit(status, signal) {
    commandExited = true;
    finishPendingSignals();
    child.exitCode = status;
    child.signalCode = signal;
    commandExit.resolve(status);
  }

  // When the owner dies on its own (for example SIGKILL or a crash), its
  // teardown handlers never run and the command or its descendants would keep
  // running in the owner's group. Kill that group once, with no wait, so
  // cleanup is bounded. A process group ID cannot be reused while any member of
  // the group is alive. A command that reported its start is such a member
  // until it reports an exit. Before the start report the owner can have
  // spawned the command or not, and after the exit report the group may be
  // empty. An empty group's ID may belong to an unrelated group, so in both
  // cases signal it only if the process table still lists a live member.
  // Decide once: never signal from a later event or repeated reap() calls.
  let ownerGroupChecked = false;
  function killOrphanedGroup() {
    if (ownerGroupChecked) return;
    if (!Number.isInteger(owner.pid) || owner.pid <= 1) return;
    ownerGroupChecked = true;
    const commandPinsGroup = child.pid !== undefined && !commandExited;
    if (!commandPinsGroup && !hasLiveGroupMember(owner.pid)) return;
    try {
      // The owner is detached, so its process group ID equals its PID.
      process.kill(-owner.pid, "SIGKILL");
    } catch {
      // The group already ended.
    }
  }

  function loseOwner(error) {
    if (ownerError) return;
    ownerError = error;
    finishPendingSignals();
    ownerFailure.reject(error);
    child.stdin.destroy();
    child.stdout.destroy();
    child.stderr.destroy();
  }

  const commandDone = Promise.all([
    commandExit.promise,
    capture(child.stdout),
    capture(child.stderr),
  ]).then(([status, stdout, stderr]) => ({ status, stdout, stderr }));
  const done = Promise.race([commandDone, ownerFailure.promise]);
  // A caller can fail before it reaches its await of done.
  done.catch(() => {});
  child.stdin.on("error", (error) => {
    if (error.code !== "EPIPE" && error.code !== "ECONNRESET")
      commandExit.reject(error);
  });

  owner.on("message", (message) => {
    switch (message.type) {
      case "started":
        child.pid = message.pid;
        break;
      case "commandError":
        commandExited = true;
        finishPendingSignals();
        commandExit.reject(
          Object.assign(new Error(message.message), message.details),
        );
        break;
      case "commandExit":
        recordExit(message.status, message.signal);
        break;
      case "signalResult":
        finishSignal(message.id, message.delivered);
        break;
      case "stopping":
        stopping = true;
        finishPendingSignals();
        break;
    }
  });
  owner.once("error", loseOwner);
  owner.once("disconnect", () => {
    // The owner can disappear while a descendant still holds a pipe.
    if (stopping) return;
    killOrphanedGroup();
    loseOwner(new Error("Fixture process owner disconnected"));
  });
  owner.once("close", (status, signal) => {
    if (stopping && signal === "SIGKILL") {
      if (!commandExited) recordExit(null, signal);
    } else if (!ownerError) {
      killOrphanedGroup();
      loseOwner(
        new Error(`Fixture process owner exited with ${signal ?? status}`),
      );
    }
    ownerClose.resolve();
  });

  try {
    // The IPC channel serializes JSON, so values that native spawn accepts
    // (for example BigInt) must be converted before they are sent.
    send({
      type: "start",
      command,
      args,
      options: { cwd: cwdPath, env: normalizeEnv(env) },
    });
  } catch (error) {
    // The caller never receives a handle for a start that failed to send. An
    // owner that stays alive with its IPC channel would keep the caller alive.
    owner.kill("SIGKILL");
    child.stdin.destroy();
    child.stdout.destroy();
    child.stderr.destroy();
    throw error;
  }

  let reaping;
  const reap = () =>
    (reaping ??= (async () => {
      send({ type: "stop" });
      await ownerClose.promise;
      if (ownerError) throw ownerError;
      return done;
    })());
  return {
    child,
    done,
    reap,
    signalGroup: (signal) => send({ type: "signalGroup", signal }),
  };
}

export function spawnProcessGroup(t, command, args, options) {
  const run = startProcessGroup(command, args, options);
  t.after(run.reap);
  return run;
}

if (import.meta.main && process.send) ownProcessGroup();
