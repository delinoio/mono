// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { EventEmitter } from "node:events";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";

// Process lifecycle of the accounts-api development launcher with a fake `go`
// and a fake server, so no Go toolchain, database or real build is involved.
// They cover the forced stop (SIGKILL of the task's process group) during the
// build and during the server phase, and the signal forwarding that the
// supervisor of each phase must keep: one delivery per signal. They use POSIX
// signals and process groups, so Windows is skipped.
const skip = process.platform === "win32";
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const SignalEvent = "accounts_api_dev_signal";
const MaxPid = 0x7fff_ffff;
const Timeout = 60_000;
// Default limit of one wait. Several waits of a test add up, so it is also
// capped by the budget of the test (see createBudget).
const WaitTimeout = 45_000;
// The part of Timeout that no wait may use, so that the diagnostic of the wait
// that runs out of time (its condition and the captured output) is printed
// before the runner reports a bare timeout.
const DiagnosticReserve = 5_000;

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The shared time budget of one test. Every wait limits itself to what is left
// of Timeout minus DiagnosticReserve, counted from the creation of the budget,
// so that a slow first wait cannot let the next wait run into the runner
// timeout and lose its diagnostic. A shorter limit passed to a wait still
// applies. `now` and `pause` can be replaced by a synthetic clock.
function createBudget({
  timeout = Timeout,
  reserve = DiagnosticReserve,
  now = () => performance.now(),
  pause: sleep = pause,
} = {}) {
  const deadline = now() + timeout - reserve;
  return {
    now,
    pause: sleep,
    limit: (requested) => Math.max(0, Math.min(requested, deadline - now())),
  };
}

// An address-in-use error confirms that a listener holds the port. Any other
// listen error (for example EMFILE, which can stop the probe socket from
// opening whatever the state of the port) says nothing about the port, so it
// rejects with the original error object instead of reading as "in use".
// `listenerFactory` replaces net.createServer for the unit tests of the probe.
function portInUse(port, listenerFactory = createServer) {
  return new Promise((resolve, reject) => {
    const probe = listenerFactory();
    probe.once("error", (error) => {
      if (error.code === "EADDRINUSE") resolve(true);
      else reject(error);
    });
    probe.listen(port, "127.0.0.1", () => probe.close(() => resolve(false)));
  });
}

// A killed process that has not been reaped yet is a zombie: it holds no port
// and is not running, so it counts as gone.
function isRunning(pid) {
  try {
    const state = execFileSync("ps", ["-o", "stat=", "-p", String(pid)], {
      encoding: "utf8",
    }).trim();
    return state !== "" && !state.startsWith("Z");
  } catch {
    return false;
  }
}

function parentOf(pid) {
  try {
    const out = execFileSync("ps", ["-o", "ppid=", "-p", String(pid)], {
      encoding: "utf8",
    }).trim();
    return out === "" ? null : Number(out);
  } catch {
    return null;
  }
}

function groupOf(pid) {
  try {
    const out = execFileSync("ps", ["-o", "pgid=", "-p", String(pid)], {
      encoding: "utf8",
    }).trim();
    return /^[1-9]\d*$/.test(out) ? Number(out) : null;
  } catch {
    return null;
  }
}

// The fake server. Every forwarded signal prints one event. The mode (set
// through FAKE_MODE) selects the reaction:
//   drain       SIGINT and SIGTERM start a drain that ends after a short time
//               with a completion event; a second SIGINT ends it at once.
//   hold        like drain, but the drain never ends by itself, so only a
//               second signal can end the server; no timing is involved.
//   ignore-term SIGTERM is ignored; SIGINT and SIGQUIT end the server.
//   child       like drain, and the server runs a descendant that also lives
//               until it is killed and reports its pid.
// SIGQUIT ends the server at once like the Go runtime does.
const fakeServer = `
// getBuiltinModule works whether the file is treated as CommonJS or as an ES
// module, which depends on the package.json above the temporary directory.
const net = process.getBuiltinModule("node:net");
const { spawn } = process.getBuiltinModule("node:child_process");
const mode = process.env.FAKE_MODE || "drain";
const counts = { SIGINT: 0, SIGTERM: 0, SIGQUIT: 0 };
const log = (event) => console.log(JSON.stringify(event));
for (const signal of Object.keys(counts)) {
  process.on(signal, () => {
    counts[signal] += 1;
    log({ event: "fake_signal", signal, n: counts[signal] });
    if (signal === "SIGQUIT") process.exit(2);
    if (mode === "ignore-term" && signal === "SIGTERM") return;
    if (mode === "ignore-term") process.exit(2);
    if (counts.SIGINT + counts.SIGTERM > 1) process.exit(2);
    if (mode === "hold") return;
    setTimeout(() => {
      log({ event: "fake_shutdown_completed" });
      process.exit(0);
    }, 200);
  });
}
let descendant = null;
if (mode === "child") {
  descendant = spawn("sleep", ["300"], { stdio: "ignore" });
  descendant.unref();
}
const listener = net.createServer().listen(0, "127.0.0.1", () => {
  const { address, port } = listener.address();
  log({ event: "fake_server", pid: process.pid, descendant: descendant && descendant.pid, addr: address + ":" + port });
});
`;

// The descendant ignores SIGTERM and has independent standard streams. When
// the build exits on SIGTERM, it leaves that descendant for the supervisor.
const cancelBuild = `
const { appendFileSync, renameSync, writeFileSync } = process.getBuiltinModule("node:fs");
const { join } = process.getBuiltinModule("node:path");
const { spawn } = process.getBuiltinModule("node:child_process");
const marker = (name) => join(process.env.MARKER_DIR, name);
const publishPid = (file) => {
  writeFileSync(file + ".tmp", String(process.pid));
  renameSync(file + ".tmp", file);
};
if (process.argv[2] === "descendant") {
  process.on("SIGTERM", () => appendFileSync(marker("descendant.signals"), "TERM\\n"));
  publishPid(marker("descendant.pid"));
} else {
  process.on("SIGTERM", () => {
    appendFileSync(marker("go.signals"), "TERM\\n");
    if (!process.env.FAKE_STUBBORN) process.exit(0);
  });
  spawn(process.execPath, [process.argv[1], "descendant"], { stdio: "ignore" }).unref();
  publishPid(marker("go.pid"));
}
setInterval(() => {}, 1000);
`;

// In the resistant forced-stop tests, the supervisor's first timeout arms
// escalation. Record its delay and hold the callback while the test checks
// SIGTERM receipt and liveness. Also release it when the marker directory no
// longer exists: the fixture teardown removes that directory, and a supervisor
// that stays held after a failed setup would leave its resistant build alive.
const holdGracePreload = `
import { existsSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

if (process.argv[1] === ${JSON.stringify(launcher)} && process.argv[2] === "--supervise") {
  const setTimeout = globalThis.setTimeout;
  globalThis.setTimeout = (callback, delay, ...args) => {
    globalThis.setTimeout = setTimeout;
    const timer = setInterval(() => {
      const releaseFile = process.env.FIXTURE_RELEASE_GRACE;
      if (existsSync(dirname(releaseFile)) && !existsSync(releaseFile)) return;
      clearInterval(timer);
      callback(...args);
    }, 25);
    writeFileSync(1, JSON.stringify({ event: "grace_timer", delay, pid: process.pid }) + "\\n");
    return timer;
  };
}
`;

// Records, in the launcher process only, every liveness probe of a process
// group (`kill(-group, 0)`) and every removal of a build directory, in the
// order in which the launcher makes them. The supervisors are not affected.
const cleanupTracePreload = `
import { writeFileSync } from "node:fs";
import fsPromises from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";

if (process.argv[1] === ${JSON.stringify(launcher)} && process.argv[2] !== "--supervise") {
  const report = (record) => writeFileSync(2, JSON.stringify(record) + "\\n");
  const kill = process.kill;
  process.kill = (pid, signal) => {
    if (pid < 0 && signal === 0) {
      report({ event: "fixture_group_probe", group: -pid });
    }
    return kill(pid, signal);
  };
  const rm = fsPromises.rm;
  fsPromises.rm = (path, ...rest) => {
    report({ event: "fixture_rm", path });
    return rm(path, ...rest);
  };
  // The launcher imports \`rm\` by name, so the named export must follow.
  syncBuiltinESMExports();
}
`;

// The fake go: records its pid, then either builds the fake server (mode
// "server") or stays in a build that runs a descendant (mode "build").
// The "cancel-build" fixture records SIGTERM. With FAKE_STUBBORN, both the
// build and its descendant stay alive after recording the signal.
function fakeGo(t) {
  const dir = mkdtempSync(join(tmpdir(), "accounts-api-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, "go");
  const node = `'${process.execPath.replaceAll("'", "'\\''")}'`;
  writeFileSync(join(dir, "cancel-build.cjs"), cancelBuild);
  writeFileSync(
    file,
    `#!/bin/sh
if [ "$FAKE_PHASE" = fd ]; then
  # Lists the open descriptors of the build; sh opens none of its own.
  for fd in /proc/$$/fd/*; do echo "$(basename "$fd") $(readlink "$fd")"; done > "$MARKER_DIR/fds" 2>/dev/null
  echo done >> "$MARKER_DIR/fds"
  exit 0
fi
if [ "$FAKE_PHASE" = build ]; then
  [ -n "$FAKE_STUBBORN" ] && trap '' TERM
  echo "$$" > "$MARKER_DIR/go.pid.tmp" &&
    mv "$MARKER_DIR/go.pid.tmp" "$MARKER_DIR/go.pid" || exit 1
  sleep 300 &
  echo "$!" > "$MARKER_DIR/descendant.pid.tmp" || exit 1
  if [ -n "$FAKE_HOLD_DESCENDANT_PID" ]; then
    # Let the test publish the PID after checking readiness.
    touch "$MARKER_DIR/descendant-pid-written" || exit 1
  else
    mv "$MARKER_DIR/descendant.pid.tmp" "$MARKER_DIR/descendant.pid" || exit 1
  fi
  wait
  exit 0
fi
while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done
cat > "$out.js" <<'PROGRAM' &&
${fakeServer}PROGRAM
cat > "$out" <<'LAUNCHER' &&
#!/bin/sh
# Keep the server PID when starting Node.js.
exec ${node} "$0.js" "$@"
LAUNCHER
chmod 755 "$out" || exit
if [ "$FAKE_PHASE" = cancel-build ]; then
  exec ${node} "$(dirname "$0")/cancel-build.cjs"
fi
`,
  );
  chmodSync(file, 0o755);
  return dir;
}

// Starts the launcher as the leader of a process group of its own, as a task
// runner does, so a test can signal the group.
// `traceCleanup` records the group probes and the build directory removals of
// the launcher on stderr.
// `io` is a seam for the unit tests of the setup and its cleanup: they inject
// failing file operations and a fake process, so that no real launcher starts.
const defaultIo = {
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  spawn,
  stopAll: (run) => stopAll(run),
  rmSync,
};

// The fixture selectors that the fake server and the fake Go toolchain read
// from their environment. A value that the developer's shell or the CI runner
// exports must not select a scenario for a case that did not ask for it.
const FixtureSelectors = [
  "FAKE_MODE",
  "FAKE_PHASE",
  "FAKE_STUBBORN",
  "FAKE_HOLD_DESCENDANT_PID",
];

// Builds the launcher environment from a copy of the parent environment, which
// stays untouched. The inherited fixture selectors are removed before the
// explicit case overrides apply, so that only a case that sets a selector
// controls the fake processes. Unrelated inherited variables are kept.
function inheritedFixtureEnv(parentEnv = process.env) {
  const inherited = { ...parentEnv };
  for (const name of FixtureSelectors) delete inherited[name];
  return inherited;
}

function startLauncher(
  t,
  { env = {}, holdGrace = false, traceCleanup = false } = {},
  io = defaultIo,
) {
  const tmp = io.mkdtempSync(join(tmpdir(), "accounts-api-forced-stop-"));
  // Registered before anything else can fail: a failure while the scratch
  // directory is set up must not leave it behind. `run` stays null until the
  // launcher exists, so nothing is stopped for a setup that never started one.
  let run = null;
  t.after(() => {
    try {
      if (run !== null) io.stopAll(run);
    } finally {
      io.rmSync(tmp, { recursive: true, force: true });
    }
  });
  const markerDir = join(tmp, "markers");
  const buildTmp = join(tmp, "tmp");
  io.mkdirSync(markerDir);
  io.mkdirSync(buildTmp);
  const childEnv = {
    ...inheritedFixtureEnv(),
    DATABASE_URL: "postgres://placeholder@127.0.0.1:1/placeholder",
    ADDR: "127.0.0.1:0",
    MARKER_DIR: markerDir,
    PATH: `${fakeGo(t)}${delimiter}${process.env.PATH}`,
    TMPDIR: buildTmp,
    ...env,
  };
  delete childEnv.LOG_LEVEL;
  const releaseGrace = join(markerDir, "release-grace");
  const preloads = [];
  if (holdGrace) {
    const preload = join(tmp, "hold-grace.mjs");
    io.writeFileSync(preload, holdGracePreload);
    childEnv.FIXTURE_RELEASE_GRACE = releaseGrace;
    preloads.push(`--import=${pathToFileURL(preload)}`);
  }
  if (traceCleanup) {
    const preload = join(tmp, "trace-cleanup.mjs");
    io.writeFileSync(preload, cleanupTracePreload);
    preloads.push(`--import=${pathToFileURL(preload)}`);
  }
  if (preloads.length > 0) {
    childEnv.NODE_OPTIONS = [childEnv.NODE_OPTIONS, ...preloads]
      .filter(Boolean)
      .join(" ");
  }
  const child = io.spawn(process.execPath, [launcher], {
    env: childEnv,
    stdio: ["ignore", "pipe", "pipe"],
    detached: true,
  });
  run = {
    budget: createBudget(),
    child,
    tmp,
    markerDir,
    buildTmp,
    releaseGrace,
    stdout: "",
    stderr: "",
    pids: new Set(),
    exit: null,
  };
  child.stdout.on("data", (chunk) => (run.stdout += chunk));
  child.stderr.on("data", (chunk) => (run.stderr += chunk));
  // Record process exit even if a descendant still holds the output pipes.
  run.exited = new Promise((resolve) =>
    child.once("exit", (code, signal) => {
      run.exit = { code, signal };
      resolve(run.exit);
    }),
  );
  run.closed = new Promise((resolve) =>
    child.once("close", () => {
      run.outputClosed = true;
      resolve();
    }),
  );
  return run;
}

// Kills everything that a test recorded (the supervisor leads the group of its
// child, so its group kill ends both), then the launcher's group. Cleanup after
// a failed test must leave no process or listening port behind. Only pids that
// the test recorded while their processes were alive are used, never a parent
// looked up now: the parent of an orphan is init.
function stopAll(run) {
  for (const pid of run.pids) {
    for (const target of [-pid, pid]) {
      if (!(pid > 1)) continue;
      try {
        process.kill(target, "SIGKILL");
      } catch {
        // Already gone.
      }
    }
  }
  try {
    process.kill(-run.child.pid, "SIGKILL");
  } catch {
    // The launcher's group is already gone.
  }
}

// A process ID that a fixture cleanup may signal. kill(2) gives special
// meanings to some values: 0 and -0 address the group of the caller, 1 is init
// and -1 addresses every process that the caller may signal. A value that
// parentOf or readPid could not read (null, NaN) must therefore never reach
// process.kill. The test runner and the leader of its group are not owned by a
// fixture either. `runnerGroup` is null when the group of the runner is
// unknown; then no pid is accepted, because a group kill of it could not be
// told from a kill of the runner's group.
function isSignalablePid(pid, { runnerPid, runnerGroup }) {
  return (
    Number.isInteger(pid) &&
    pid > 1 &&
    pid <= MaxPid &&
    pid !== runnerPid &&
    runnerGroup !== null &&
    pid !== runnerGroup
  );
}

// The independent cleanup of a test whose setup can fail before waitBuild or
// waitServer record any pid in run.pids (so stopAll knows none of them). It
// holds only process IDs that the test confirmed as its own, kills each by
// group and by pid like stopAll, and signals nothing derived from a value that
// isSignalablePid rejects. `kill`, `lookup` and `runner` can be replaced so
// that the unit tests send no signal and start no process.
function createOwnedCleanup({
  kill = process.kill,
  lookup = parentOf,
  runner = () => ({
    runnerPid: process.pid,
    runnerGroup: groupOf(process.pid),
  }),
} = {}) {
  const owned = new Set();
  return {
    owned,
    // Records a pid that the test read from its own fixture; false when the
    // pid is not a valid signal target.
    own(pid) {
      if (!isSignalablePid(pid, runner())) return false;
      owned.add(pid);
      return true;
    },
    // Records the supervisor of a build or server pid and returns it, only
    // when it is the launcher's child: assertSupervised relies on the same
    // relation. The parent of an orphan is init and a missing lookup is null;
    // neither is the fixture's supervisor, so they return null and nothing is
    // recorded.
    ownSupervisor(pid, launcherPid) {
      const supervisor = lookup(pid);
      if (supervisor === null || lookup(supervisor) !== launcherPid)
        return null;
      return this.own(supervisor) ? supervisor : null;
    },
    // The fixture confirmed that all recorded processes are gone, so a later
    // kill must not address a pid that the system may have reused.
    disarm() {
      owned.clear();
    },
    killAll() {
      const identity = runner();
      for (const pid of owned) {
        if (!isSignalablePid(pid, identity)) continue;
        for (const target of [-pid, pid]) {
          try {
            kill(target, "SIGKILL");
          } catch {
            // Already gone.
          }
        }
      }
    },
  };
}

async function waitFor(run, predicate, what, timeout = WaitTimeout) {
  const { budget } = run;
  const deadline = budget.now() + budget.limit(timeout);
  // The condition is checked at least once, also when no time is left.
  for (;;) {
    if (predicate()) return;
    if (budget.now() >= deadline) break;
    await budget.pause(25);
  }
  assert.fail(
    `timed out waiting for ${what}\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
  );
}

async function waitForClose(run) {
  let timer;
  try {
    await Promise.race([
      run.closed,
      new Promise((_, reject) => {
        timer = setTimeout(() => {
          reject(
            new Error(
              `timed out waiting for launcher output to close\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
            ),
          );
        }, run.budget.limit(WaitTimeout));
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

const events = (output, event) =>
  output
    .split("\n")
    // The fragment after the last newline can still be incomplete.
    .slice(0, -1)
    .filter((line) => line.includes(`"event":"${event}"`))
    .map((line) => JSON.parse(line));

test("events parses only newline-terminated records", () => {
  const event = "fake_signal";
  let output = '{"event":"fake_signal","n":1}\n{"event":"fake_signal","n":';
  assert.deepEqual(events(output, event), [{ event, n: 1 }]);

  output += "2}";
  assert.deepEqual(events(output, event), [{ event, n: 1 }]);

  output += "\n";
  assert.deepEqual(events(output, event), [
    { event, n: 1 },
    { event, n: 2 },
  ]);

  output += '{"event":"fake_signal",}';
  assert.equal(events(output, event).length, 2);
  assert.throws(() => events(output + "\n", event), SyntaxError);
});

// A test context that only collects its teardown hooks, and the file and
// process operations that startLauncher takes. They record every call in
// `calls`, create the real scratch directory and let a test fail one
// operation, so that the setup failure paths run without a real launcher.
function setupHarness({ failOn } = {}) {
  const hooks = [];
  const calls = [];
  let root = null;
  let mkdirCount = 0;
  const failure = new Error("injected setup failure");
  const io = {
    mkdtempSync: (prefix) => {
      root = mkdtempSync(prefix);
      calls.push("mkdtemp");
      return root;
    },
    mkdirSync: (path, ...rest) => {
      mkdirCount += 1;
      if (failOn === `mkdir${mkdirCount}`) throw failure;
      calls.push("mkdir");
      return mkdirSync(path, ...rest);
    },
    writeFileSync: (path, ...rest) => {
      if (failOn === "write") throw failure;
      calls.push("write");
      return writeFileSync(path, ...rest);
    },
    spawn: () => {
      calls.push("spawn");
      const child = new EventEmitter();
      child.pid = 1;
      child.stdout = new EventEmitter();
      child.stderr = new EventEmitter();
      return child;
    },
    stopAll: () => calls.push("stopAll"),
    rmSync: (path, options) => {
      calls.push("rm");
      return rmSync(path, options);
    },
  };
  const t = { after: (hook) => hooks.push(hook) };
  const teardown = () => {
    for (const hook of hooks) hook();
  };
  return { t, io, calls, failure, teardown, root: () => root };
}

for (const [failOn, options] of [
  ["mkdir1", {}],
  ["mkdir2", {}],
  ["write", { holdGrace: true }],
  ["write", { traceCleanup: true }],
]) {
  test(
    `a failing ${failOn} setup step keeps its error and removes the scratch root (${Object.keys(options).join("") || "plain"})`,
    { skip },
    () => {
      const h = setupHarness({ failOn });
      // The removal must not depend on the failing step: even a setup that
      // fails right after the root is created has its teardown registered.
      assert.throws(
        () => startLauncher(h.t, options, h.io),
        (error) => error === h.failure,
      );
      assert.ok(existsSync(h.root()), "the scratch root was not created");
      h.teardown();
      assert.equal(existsSync(h.root()), false, "the scratch root survived");
      assert.ok(!h.calls.includes("spawn"), "a launcher started");
      assert.ok(!h.calls.includes("stopAll"), "nothing was started to stop");
      assert.ok(h.calls.includes("rm"));
    },
  );
}

test(
  "inherited fixture selectors never reach the launcher, and explicit ones win",
  { skip },
  () => {
    const parent = {
      FAKE_MODE: "hold",
      FAKE_PHASE: "build",
      FAKE_STUBBORN: "1",
      FAKE_HOLD_DESCENDANT_PID: "1",
      UNRELATED_FIXTURE_VALUE: "kept",
    };
    const saved = Object.fromEntries(
      Object.keys(parent).map((name) => [name, process.env[name]]),
    );
    Object.assign(process.env, parent);
    try {
      const spawned = [];
      const launch = (options) => {
        const h = setupHarness();
        const spawn = h.io.spawn;
        h.io.spawn = (...args) => {
          spawned.push(args[2].env);
          return spawn(...args);
        };
        startLauncher(h.t, options, h.io);
        h.teardown();
        return spawned.at(-1);
      };

      const plain = launch({});
      for (const name of FixtureSelectors) {
        assert.equal(name in plain, false, `${name} leaked to the launcher`);
      }
      assert.equal(plain.UNRELATED_FIXTURE_VALUE, "kept");

      const explicit = launch({
        env: { FAKE_MODE: "child", FAKE_PHASE: "fd" },
      });
      assert.equal(explicit.FAKE_MODE, "child");
      assert.equal(explicit.FAKE_PHASE, "fd");
      assert.equal("FAKE_STUBBORN" in explicit, false);
      assert.equal("FAKE_HOLD_DESCENDANT_PID" in explicit, false);

      // The parent environment is never mutated.
      for (const [name, value] of Object.entries(parent)) {
        assert.equal(process.env[name], value, `${name} was changed`);
      }
    } finally {
      for (const [name, value] of Object.entries(saved)) {
        if (value === undefined) delete process.env[name];
        else process.env[name] = value;
      }
    }
  },
);

test(
  "the teardown of a started launcher stops it before it removes the scratch root",
  { skip },
  () => {
    const h = setupHarness();
    const run = startLauncher(h.t, {}, h.io);
    assert.ok(run.child, "no launcher was started");
    h.teardown();
    assert.deepEqual(h.calls.slice(-2), ["stopAll", "rm"]);
    assert.equal(h.calls.filter((call) => call === "spawn").length, 1);
    assert.equal(existsSync(h.root()), false, "the scratch root survived");
  },
);

test(
  "the scratch root is removed even when stopping the launcher throws",
  { skip },
  () => {
    const h = setupHarness();
    h.io.stopAll = () => {
      throw new Error("stop failed");
    };
    startLauncher(h.t, {}, h.io);
    assert.throws(() => h.teardown(), /stop failed/);
    assert.equal(existsSync(h.root()), false, "the scratch root survived");
  },
);

function fakeClock() {
  const clock = {
    time: 0,
    now: () => clock.time,
    pause: async (ms) => {
      clock.time += ms;
    },
  };
  return clock;
}

test("a wait is limited to what is left of the test budget", async () => {
  const clock = fakeClock();
  const run = {
    stdout: "captured out",
    stderr: "captured err",
    budget: createBudget({ ...clock }),
  };

  await waitFor(run, () => clock.time >= 16_000, "the first condition");
  assert.ok(clock.time >= 16_000 && clock.time < 16_100, `${clock.time}`);

  // The default wait of 45 s would end after Timeout, at 61 s.
  await assert.rejects(
    waitFor(run, () => false, "the stalled condition"),
    (error) => {
      assert.match(
        error.message,
        /timed out waiting for the stalled condition/,
      );
      assert.match(error.message, /stdout: captured out/);
      assert.match(error.message, /stderr: captured err/);
      return true;
    },
  );
  assert.ok(
    clock.time <= Timeout - DiagnosticReserve + 25,
    `the diagnostic came at ${clock.time} ms`,
  );
  assert.ok(clock.time < Timeout);
});

test("a shorter explicit limit of a wait still applies", async () => {
  const clock = fakeClock();
  const run = { stdout: "", stderr: "", budget: createBudget({ ...clock }) };
  await assert.rejects(
    waitFor(run, () => false, "the short condition", 1_000),
    /timed out waiting for the short condition/,
  );
  assert.ok(clock.time >= 1_000 && clock.time < 1_100, `${clock.time}`);
});

test("a wait without time left still checks its condition once", async () => {
  const clock = fakeClock();
  const run = { stdout: "", stderr: "", budget: createBudget({ ...clock }) };
  clock.time = Timeout;
  await waitFor(run, () => true, "a condition that already holds");
  assert.equal(clock.time, Timeout, "a satisfied wait must not wait");
  await assert.rejects(
    waitFor(run, () => false, "a condition that never holds"),
    /timed out waiting for a condition that never holds/,
  );
  assert.equal(clock.time, Timeout, "an exhausted budget must not wait");
});

test("waitForClose is limited by the budget and keeps its diagnostic", async () => {
  const clock = fakeClock();
  const run = {
    stdout: "closing out",
    stderr: "closing err",
    closed: new Promise(() => {}),
    budget: createBudget({ ...clock }),
  };
  // Leaves 20 ms of the budget; the 45 s default would not.
  clock.time = Timeout - DiagnosticReserve - 20;
  const started = performance.now();
  await assert.rejects(waitForClose(run), (error) => {
    assert.match(error.message, /timed out waiting for launcher output/);
    assert.match(error.message, /stdout: closing out/);
    assert.match(error.message, /stderr: closing err/);
    return true;
  });
  assert.ok(performance.now() - started < 5_000);
});

// Waits for the fake server and records its pid, its supervisor and the pid of
// its descendant, while the launcher is alive.
async function waitServer(run) {
  let server;
  await waitFor(
    run,
    () => {
      [server] = events(run.stdout, "fake_server");
      if (server) return true;
      if (run.outputClosed) {
        assert.fail(
          `launcher exited before the server started (${run.exit.signal ?? run.exit.code})\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
        );
      }
      return false;
    },
    "the server",
  );
  assert.match(server.addr, /^127\.0\.0\.1:[1-9]\d*$/);
  run.port = Number(server.addr.split(":")[1]);
  run.pids.add(server.pid);
  if (server.descendant) run.pids.add(server.descendant);
  run.supervisor = parentOf(server.pid);
  run.pids.add(run.supervisor);
  return server;
}

function readPid(file) {
  let value;
  try {
    value = readFileSync(file, "utf8").trim();
  } catch (error) {
    if (error.code === "ENOENT") return null;
    throw error;
  }
  if (!/^[1-9]\d*$/.test(value)) return null;
  const pid = Number(value);
  return pid <= MaxPid ? pid : null;
}

// Waits for the fake build and records its pid, its descendant and its
// supervisor.
async function waitBuild(run) {
  const goMarker = join(run.markerDir, "go.pid");
  const descendantMarker = join(run.markerDir, "descendant.pid");
  let pids;
  await waitFor(
    run,
    () => {
      const go = readPid(goMarker);
      const descendant = readPid(descendantMarker);
      if (go === null || descendant === null) return false;
      pids = { go, descendant };
      return true;
    },
    "the build",
  );
  for (const pid of Object.values(pids)) run.pids.add(pid);
  run.supervisor = parentOf(pids.go);
  run.pids.add(run.supervisor);
  return pids;
}

const waitGone = (run, pids, what, timeout) =>
  waitFor(run, () => pids.every((pid) => !isRunning(pid)), what, timeout);

for (const stubborn of [false, true]) {
  test(
    stubborn
      ? "SIGTERM ends a resistant build group after the grace period"
      : "SIGTERM ends surviving build descendants when the build exits",
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: { FAKE_PHASE: "cancel-build", FAKE_STUBBORN: stubborn ? "1" : "" },
      });
      const build = await waitBuild(run);
      const pids = [build.go, build.descendant, run.supervisor];
      assertSupervised(run, build.go);
      assert.ok(pids.every(isRunning), "a recorded process is not running");
      assert.equal(readdirSync(run.buildTmp).length, 1);

      const start = performance.now();
      process.kill(run.child.pid, "SIGTERM");
      await waitFor(run, () => run.exit !== null, "the launcher to exit");
      const elapsed = performance.now() - start;

      assert.deepEqual(run.exit, { code: 143, signal: null }, run.stderr);
      assert.ok(
        pids.every((pid) => !isRunning(pid)),
        "a build process survived",
      );
      assert.equal(
        readFileSync(join(run.markerDir, "go.signals"), "utf8"),
        "TERM\n",
      );
      if (stubborn) {
        assert.equal(
          readFileSync(join(run.markerDir, "descendant.signals"), "utf8"),
          "TERM\n",
        );
        assert.ok(
          elapsed >= 4_900 && elapsed < 10_000,
          `shutdown took ${elapsed} ms`,
        );
      } else {
        assert.ok(elapsed < 5_000, `shutdown took ${elapsed} ms`);
      }
      assert.equal(
        events(run.stdout, "fake_server").length,
        0,
        "server started",
      );
      assert.deepEqual(
        readdirSync(run.buildTmp),
        [],
        "build output was not removed",
      );
    },
  );
}

// The supervisor is the launcher's child and leads the group of the phase.
function assertSupervised(run, server) {
  assert.equal(parentOf(run.supervisor), run.child.pid, "supervisor parent");
  assert.notEqual(run.supervisor, server);
}

for (const [phase, label] of [
  ["server", "the server phase"],
  ["build", "the build phase"],
]) {
  test(
    `SIGKILL of the launcher's process group ends ${label} and its descendants`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: {
          FAKE_PHASE: phase,
          FAKE_MODE: "child",
          FAKE_HOLD_DESCENDANT_PID: phase === "build" ? "1" : "",
        },
      });
      let all;
      if (phase === "server") {
        const server = await waitServer(run);
        assert.equal(
          await portInUse(run.port),
          true,
          "the server is not listening",
        );
        assertSupervised(run, server.pid);
        all = [server.pid, server.descendant, run.supervisor];
      } else {
        const marker = join(run.markerDir, "descendant.pid");
        const stagedMarker = `${marker}.tmp`;
        await waitFor(
          run,
          () => existsSync(join(run.markerDir, "descendant-pid-written")),
          "the descendant to write its temporary PID marker",
        );
        const expected = {
          go: Number(readFileSync(join(run.markerDir, "go.pid"), "utf8")),
          descendant: Number(readFileSync(stagedMarker, "utf8")),
        };
        const readiness = waitBuild(run);
        for (const value of [
          null,
          "",
          "0",
          `0x${expected.descendant.toString(16)}`,
        ]) {
          if (value !== null) writeFileSync(marker, value);
          assert.equal(
            await Promise.race([readiness, pause(75)]),
            undefined,
            `build became ready with PID marker ${JSON.stringify(value)}`,
          );
          assert.equal(run.pids.size, 0);
        }
        renameSync(stagedMarker, marker);
        const build = await readiness;
        assert.deepEqual(build, expected);
        assert.equal(parentOf(run.supervisor), run.child.pid);
        all = [build.go, build.descendant, run.supervisor];
      }
      assert.ok(all.every(isRunning), "a recorded process is not running");

      // What a task runner's forced stop does: SIGKILL to the whole group of
      // the task. The launcher is in it; the supervised phase is not.
      process.kill(-run.child.pid, "SIGKILL");
      const { signal } = await run.exited;
      assert.equal(signal, "SIGKILL");

      await waitGone(run, all, "the phase and its descendants to end");
      if (phase === "server") {
        assert.equal(await portInUse(run.port), false, "a listener survived");
      }
      if (phase === "build") {
        assert.equal(
          events(run.stdout, "fake_server").length,
          0,
          "server started",
        );
      }
    },
  );
}

// The unit tests of the held-escalation cleanup use a recording kill, a fake
// process lookup and a fake identity of the runner: no process exists and no
// signal is sent.
const Runner = { runnerPid: 5_000, runnerGroup: 4_000 };
const LauncherPid = 7_000;

function cleanupHarness({ parents = {}, runner = Runner } = {}) {
  const signals = [];
  const cleanup = createOwnedCleanup({
    kill: (target, signal) => signals.push([target, signal]),
    lookup: (pid) => (pid in parents ? parents[pid] : null),
    runner: () => runner,
  });
  return { cleanup, signals };
}

test("isSignalablePid rejects values that kill(2) treats specially", () => {
  for (const pid of [
    null,
    undefined,
    NaN,
    "7001",
    1.5,
    -0,
    0,
    1,
    -1,
    -7_001,
    MaxPid + 1,
    Runner.runnerPid,
    Runner.runnerGroup,
  ]) {
    assert.equal(isSignalablePid(pid, Runner), false, String(pid));
  }
  assert.equal(isSignalablePid(2, Runner), true);
  assert.equal(isSignalablePid(MaxPid, Runner), true);
  assert.equal(
    isSignalablePid(7_001, { runnerPid: 5_000, runnerGroup: null }),
    false,
    "an unknown runner group fails closed",
  );
});

test("cleanup of a missing or invalid supervisor signals nothing", () => {
  // The early failure: the supervisor lookup returned no pid, so only the pids
  // that the test read from its fixture are owned.
  const missing = cleanupHarness({ parents: { 7_001: null } });
  missing.cleanup.own(7_001);
  missing.cleanup.own(7_002);
  assert.equal(missing.cleanup.ownSupervisor(7_001, LauncherPid), null);
  missing.cleanup.killAll();
  assert.deepEqual(missing.signals, [
    [-7_001, "SIGKILL"],
    [7_001, "SIGKILL"],
    [-7_002, "SIGKILL"],
    [7_002, "SIGKILL"],
  ]);

  for (const bad of [null, NaN, 0, 1, -1, MaxPid + 1, Runner.runnerPid]) {
    const { cleanup, signals } = cleanupHarness({
      parents: { 7_001: bad, [bad]: LauncherPid },
    });
    assert.equal(cleanup.own(bad), false, String(bad));
    assert.equal(cleanup.ownSupervisor(7_001, LauncherPid), null, String(bad));
    assert.equal(cleanup.owned.size, 0, String(bad));
    cleanup.killAll();
    assert.deepEqual(signals, [], String(bad));
  }
});

test("cleanup does not own a supervisor that the launcher did not start", () => {
  // An orphan whose parent is init, and a process of another parent.
  for (const parent of [1, 4_000, 9_999]) {
    const { cleanup, signals } = cleanupHarness({
      parents: { 7_001: 7_100, 7_100: parent },
    });
    assert.equal(
      cleanup.ownSupervisor(7_001, LauncherPid),
      null,
      String(parent),
    );
    assert.equal(cleanup.owned.size, 0);
    cleanup.killAll();
    assert.deepEqual(signals, []);
  }
});

test("cleanup of a verified supervisor kills only its own pid and group", () => {
  const { cleanup, signals } = cleanupHarness({
    parents: { 7_001: 7_100, 7_100: LauncherPid },
  });
  assert.equal(cleanup.own(7_001), true);
  assert.equal(cleanup.own(7_002), true);
  assert.equal(cleanup.ownSupervisor(7_001, LauncherPid), 7_100);
  cleanup.killAll();
  assert.deepEqual(signals, [
    [-7_001, "SIGKILL"],
    [7_001, "SIGKILL"],
    [-7_002, "SIGKILL"],
    [7_002, "SIGKILL"],
    [-7_100, "SIGKILL"],
    [7_100, "SIGKILL"],
  ]);
  for (const [target] of signals) {
    assert.notEqual(Math.abs(target), Runner.runnerGroup);
    assert.notEqual(Math.abs(target), Runner.runnerPid);
    assert.ok(Math.abs(target) > 1);
  }
});

test("cleanup rechecks a pid when it signals", () => {
  // The runner can be identified differently between the registration and the
  // signal; a pid that is not valid then is skipped.
  let identity = Runner;
  const signals = [];
  const cleanup = createOwnedCleanup({
    kill: (target) => signals.push(target),
    runner: () => identity,
  });
  assert.equal(cleanup.own(7_001), true);
  identity = { runnerPid: 7_001, runnerGroup: 4_000 };
  cleanup.killAll();
  assert.deepEqual(signals, []);
});

test("a disarmed cleanup signals nothing after the processes are confirmed gone", () => {
  const { cleanup, signals } = cleanupHarness({
    parents: { 7_001: 7_100, 7_100: LauncherPid },
  });
  cleanup.own(7_001);
  cleanup.ownSupervisor(7_001, LauncherPid);
  cleanup.disarm();
  cleanup.killAll();
  assert.deepEqual(signals, []);
});

test("cleanup ignores a process that is already gone", () => {
  const attempts = [];
  const cleanup = createOwnedCleanup({
    kill: (target) => {
      attempts.push(target);
      throw Object.assign(new Error("no such process"), { code: "ESRCH" });
    },
    runner: () => Runner,
  });
  cleanup.own(7_001);
  cleanup.killAll();
  assert.deepEqual(attempts, [-7_001, 7_001]);
});

test(
  "removing the fixture directory releases a held escalation",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      holdGrace: true,
      env: {
        FAKE_PHASE: "build",
        FAKE_STUBBORN: "1",
        FAKE_HOLD_DESCENDANT_PID: "1",
      },
    });
    // Independent of stopAll and of run.pids: the aim is a setup that fails
    // before waitBuild registers any pid, so only this test knows them. It
    // signals only pids that createOwnedCleanup accepts.
    const cleanup = createOwnedCleanup();
    t.after(() => cleanup.killAll());
    await waitFor(
      run,
      () => existsSync(join(run.markerDir, "descendant-pid-written")),
      "the descendant to write its temporary PID marker",
    );
    const go = readPid(join(run.markerDir, "go.pid"));
    const descendant = readPid(join(run.markerDir, "descendant.pid.tmp"));
    assert.ok(go !== null && descendant !== null, "build pids are missing");
    cleanup.own(go);
    cleanup.own(descendant);
    const supervisor = cleanup.ownSupervisor(go, run.child.pid);
    assert.ok(supervisor !== null, "the build supervisor is not verified");
    // One PID marker is still held back, so waitBuild cannot register.
    assert.equal(readPid(join(run.markerDir, "descendant.pid")), null);
    assert.equal(run.pids.size, 0);

    // A forced stop of the task: the supervisor arms its escalation timer
    // and the preload holds it.
    process.kill(-run.child.pid, "SIGKILL");
    await run.exited;
    await waitFor(
      run,
      () =>
        events(run.stdout, "grace_timer").some(({ pid }) => pid === supervisor),
      "the supervisor to arm the escalation timer",
    );
    assert.ok(
      [go, descendant, supervisor].every(isRunning),
      "a process stopped before the teardown",
    );

    // The fixture teardown removes the directory without a release file.
    rmSync(run.tmp, { recursive: true, force: true });
    await waitGone(
      run,
      [go, descendant, supervisor],
      "the build group to end after the fixture directory is removed",
      15_000,
    );
    // Everything confirmed gone, so the fallback must not signal a reused pid.
    cleanup.disarm();
  },
);

for (const [phase, label] of [
  ["server", "a server that ignores SIGTERM"],
  ["build", "a build that ignores SIGTERM"],
]) {
  test(
    `a forced stop ends ${label} with SIGKILL after the grace period`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        holdGrace: true,
        env:
          phase === "server"
            ? { FAKE_MODE: "ignore-term" }
            : { FAKE_PHASE: "cancel-build", FAKE_STUBBORN: "1" },
      });
      let phasePid;
      let receivedTerm;
      if (phase === "server") {
        const server = await waitServer(run);
        phasePid = server.pid;
        assert.equal(
          await portInUse(run.port),
          true,
          "the server is not listening",
        );
        receivedTerm = () =>
          events(run.stdout, "fake_signal").some(
            ({ signal }) => signal === "SIGTERM",
          );
      } else {
        const build = await waitBuild(run);
        phasePid = build.go;
        const markers = ["go.signals", "descendant.signals"].map((name) =>
          join(run.markerDir, name),
        );
        receivedTerm = () =>
          markers.every(
            (file) =>
              existsSync(file) && readFileSync(file, "utf8") === "TERM\n",
          );
      }
      assertSupervised(run, phasePid);
      const all = [...run.pids];
      assert.ok(all.every(isRunning), "a recorded process is not running");

      process.kill(-run.child.pid, "SIGKILL");
      assert.deepEqual(await run.exited, { code: null, signal: "SIGKILL" });

      const graceTimers = () =>
        events(run.stdout, "grace_timer").filter(
          ({ pid }) => pid === run.supervisor,
        );
      await waitFor(
        run,
        () => graceTimers().length > 0 || !isRunning(phasePid),
        `the ${phase} supervisor to arm the escalation timer`,
      );
      assert.deepEqual(
        graceTimers().map(({ delay }) => delay),
        [5_000],
        `the ${phase} supervisor must arm a five-second escalation timer`,
      );
      await waitFor(
        run,
        () => receivedTerm() || !isRunning(phasePid),
        `SIGTERM receipt in the resistant ${phase} phase`,
        10_000,
      );
      assert.ok(
        receivedTerm(),
        `the resistant ${phase} exited before SIGTERM was recorded`,
      );
      assert.ok(
        all.every(isRunning),
        `a ${phase} process exited before escalation`,
      );

      writeFileSync(run.releaseGrace, "");
      await waitGone(run, all, "the phase to be killed");
      if (phase === "server") {
        assert.equal(await portInUse(run.port), false, "a listener survived");
      }
    },
  );
}

test(
  "a build group that the supervisor killed without a build status is awaited before cleanup",
  { skip, timeout: Timeout },
  async (t) => {
    // The direct build ignores SIGTERM, so the supervisor ends its group (and
    // itself) with SIGKILL at the deadline, before it can report a build
    // status. The launcher must still check that the group is gone before it
    // removes the build directory.
    const run = startLauncher(t, {
      traceCleanup: true,
      env: { FAKE_PHASE: "cancel-build", FAKE_STUBBORN: "1" },
    });
    const build = await waitBuild(run);
    const pids = [build.go, build.descendant, run.supervisor];
    const group = run.supervisor;
    assert.equal(readdirSync(run.buildTmp).length, 1);

    process.kill(run.child.pid, "SIGTERM");
    await waitFor(run, () => run.exit !== null, "the launcher to exit");
    await waitForClose(run);

    assert.deepEqual(run.exit, { code: 143, signal: null }, run.stderr);
    const trace = run.stderr
      .split("\n")
      .filter((line) => /"event":"fixture_(group_probe|rm)"/.test(line))
      .map((line) => JSON.parse(line));
    const removal = trace.findIndex(({ event }) => event === "fixture_rm");
    assert.ok(removal > 0, `no probe before the removal: ${run.stderr}`);
    assert.ok(
      trace
        .slice(0, removal)
        .some(
          ({ event, group: probed }) =>
            event === "fixture_group_probe" && probed === group,
        ),
      `the launcher did not probe the build group before removing output: ${run.stderr}`,
    );
    assert.ok(
      pids.every((pid) => !isRunning(pid)),
      "a build process survived the launcher",
    );
    assert.equal(events(run.stdout, "fake_server").length, 0, "server started");
    assert.deepEqual(readdirSync(run.buildTmp), []);
  },
);

test(
  "SIGHUP to the launcher ends the server as well",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t);
    const server = await waitServer(run);

    // Closing the terminal ends the launcher, which does not handle SIGHUP.
    process.kill(run.child.pid, "SIGHUP");
    const { signal } = await run.exited;
    assert.equal(signal, "SIGHUP");

    await waitGone(run, [server.pid, run.supervisor], "the server to end");
    assert.equal(await portInUse(run.port), false, "a listener survived");
  },
);

test(
  "the launcher's pipe does not reach the build",
  { skip: skip || !existsSync("/proc/self/fd"), timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, { env: { FAKE_PHASE: "fd" } });
    await run.exited;

    // The supervisor's descriptor 3 is the pipe to the launcher. Its child
    // gets /dev/null there, so the pipe does not reach the build.
    const fds = readFileSync(join(run.markerDir, "fds"), "utf8");
    assert.match(fds, /done\n$/);
    assert.match(fds, /^3 \/dev\/null$/m);
  },
);

test(
  "a group SIGINT reaches the server once and the drain completes",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t);
    await waitServer(run);

    process.kill(-run.child.pid, "SIGINT");
    await waitForClose(run);
    const { code } = await run.exited;

    assert.equal(code, 130, run.stderr);
    assert.deepEqual(
      events(run.stdout, "fake_signal").map(({ signal, n }) => [signal, n]),
      [["SIGINT", 1]],
    );
    assert.equal(events(run.stdout, "fake_shutdown_completed").length, 1);
    assert.equal(events(run.stderr, SignalEvent).length, 1);
    assert.deepEqual(
      readdirSync(run.buildTmp),
      [],
      "build output was not removed",
    );
    assert.equal(await portInUse(run.port), false);
  },
);

test(
  "a second group SIGINT during the drain ends the server",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, { env: { FAKE_MODE: "hold" } });
    await waitServer(run);

    process.kill(-run.child.pid, "SIGINT");
    await waitFor(
      run,
      () => events(run.stdout, "fake_signal").length === 1,
      "the drain",
    );
    // The drain never ends by itself in this mode: the launcher is still
    // running until the second signal arrives.
    assert.equal(run.exit, null);
    process.kill(-run.child.pid, "SIGINT");
    await waitForClose(run);
    const { code } = await run.exited;

    assert.equal(code, 130, run.stderr);
    assert.deepEqual(
      events(run.stdout, "fake_signal").map(({ signal, n }) => [signal, n]),
      [
        ["SIGINT", 1],
        ["SIGINT", 2],
      ],
    );
    assert.equal(events(run.stdout, "fake_shutdown_completed").length, 0);
    assert.deepEqual(
      readdirSync(run.buildTmp),
      [],
      "build output was not removed",
    );
  },
);

test(
  "a direct SIGTERM to the launcher reaches the server once",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t);
    await waitServer(run);

    process.kill(run.child.pid, "SIGTERM");
    await waitForClose(run);
    const { code } = await run.exited;

    assert.equal(code, 143, run.stderr);
    assert.deepEqual(
      events(run.stdout, "fake_signal").map(({ signal, n }) => [signal, n]),
      [["SIGTERM", 1]],
    );
    assert.equal(events(run.stdout, "fake_shutdown_completed").length, 1);
    assert.deepEqual(
      readdirSync(run.buildTmp),
      [],
      "build output was not removed",
    );
    assert.equal(await portInUse(run.port), false);
  },
);

test(
  "a group SIGQUIT reaches the server once and the launcher exits 131",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t);
    const server = await waitServer(run);

    process.kill(-run.child.pid, "SIGQUIT");
    await waitForClose(run);
    const { code } = await run.exited;

    assert.equal(code, 131, run.stderr);
    assert.deepEqual(
      events(run.stdout, "fake_signal").map(({ signal, n }) => [signal, n]),
      [["SIGQUIT", 1]],
    );
    assert.equal(events(run.stdout, "fake_shutdown_completed").length, 0);
    assert.equal(events(run.stderr, SignalEvent).length, 1);
    await waitGone(run, [server.pid, run.supervisor], "the server to end");
    assert.deepEqual(
      readdirSync(run.buildTmp),
      [],
      "build output was not removed",
    );
  },
);

// Unit tests of the port probe with a stubbed server, so they do not depend on
// the launcher, on POSIX or on the state of any real port. They run on every
// platform.
function stubListener({ listenError } = {}) {
  const probe = new EventEmitter();
  probe.calls = [];
  probe.listen = (port, host, onListening) => {
    probe.calls.push(["listen", port, host]);
    if (listenError) queueMicrotask(() => probe.emit("error", listenError));
    else queueMicrotask(onListening);
  };
  probe.close = (onClosed) => {
    probe.calls.push(["close"]);
    queueMicrotask(onClosed);
  };
  return probe;
}

test("portInUse resolves true for an address-in-use error", async () => {
  const probe = stubListener({
    listenError: Object.assign(new Error("in use"), { code: "EADDRINUSE" }),
  });

  assert.equal(await portInUse(4321, () => probe), true);
  assert.deepEqual(probe.calls, [["listen", 4321, "127.0.0.1"]]);
});

test("portInUse rejects with the original object for another listen error", async () => {
  const error = Object.assign(new Error("too many open files"), {
    code: "EMFILE",
  });
  const probe = stubListener({ listenError: error });

  await assert.rejects(
    portInUse(4321, () => probe),
    (caught) => {
      assert.equal(caught, error);
      return true;
    },
  );
  assert.deepEqual(probe.calls, [["listen", 4321, "127.0.0.1"]]);
});

test("portInUse resolves false only after the close callback of a bound probe", async () => {
  const probe = stubListener();
  const result = portInUse(4321, () => probe);
  const order = [];
  probe.close = (onClosed) => {
    order.push("close");
    setImmediate(() => {
      order.push("closed");
      onClosed();
    });
  };

  assert.equal(await result, false);
  order.push("resolved");
  assert.deepEqual(order, ["close", "closed", "resolved"]);
});

test("portInUse reports a free loopback port as available", async () => {
  const holder = createServer();
  await new Promise((resolve) => holder.listen(0, "127.0.0.1", resolve));
  const { port } = holder.address();
  assert.equal(await portInUse(port), true);
  await new Promise((resolve) => holder.close(resolve));
  assert.equal(await portInUse(port), false);
});
