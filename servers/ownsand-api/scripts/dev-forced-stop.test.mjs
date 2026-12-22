// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";

// Process lifecycle of the ownsand-api development launcher with a fake `go`
// and a fake server, so no Go toolchain, database or real build is involved.
// They cover the forced stop (SIGKILL of the task's process group) during the
// build and during the server phase, and the signal forwarding that the
// supervisor of each phase must keep: one delivery per signal. They use POSIX
// signals and process groups, so Windows is skipped.
const skip = process.platform === "win32";
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const SignalEvent = "ownsand_api_dev_signal";
const Timeout = 60_000;
const StopObservationTimeout = 4_000;
// Stays below Timeout so that the diagnostic of waitFor is printed before the
// runner reports a bare timeout.
const WaitTimeout = 45_000;

const pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The owned stop control of every fake process: it leaves once the scratch root
// of its launcher fixture (the parent of MARKER_DIR) is removed, which the
// fixture teardown does. The teardown therefore never signals a recorded PID,
// whose number may belong to an unrelated process by then. The self-exit bound
// stays above `Timeout` and ends a fake process whose teardown never ran.
const FixtureSelfExitMs = 120_000;
const fixtureWatch = `const scratchRoot = process.getBuiltinModule("node:path").dirname(process.env.MARKER_DIR);
const selfExitAt = Date.now() + ${FixtureSelfExitMs};
setInterval(() => {
  if (!process.getBuiltinModule("node:fs").existsSync(scratchRoot) || Date.now() > selfExitAt) process.exit(3);
}, 100);`;

// An address-in-use error confirms that a listener holds the port.
function portInUse(port) {
  return new Promise((resolve, reject) => {
    const probe = createServer();
    probe.once("error", (error) => {
      if (error.code === "EADDRINUSE") resolve(true);
      else reject(error);
    });
    probe.listen(port, "127.0.0.1", () => probe.close(() => resolve(false)));
  });
}

// The inspection runs synchronously on the test thread, so a stalled `ps`
// would also stop the timers and cleanup that must still run. Bound every
// call and report the stall as a diagnostic failure instead of hanging or
// reading it as "not running".
const PsTimeout = 10_000;

// Returns the trimmed `ps` output for one pid. `ps` exits 1 when no process
// matches, which is an empty answer. A stall (ETIMEDOUT, after SIGKILL of the
// probe) and any other failure throw with the probe as context.
function ps(field, pid, { env = process.env, timeout = PsTimeout } = {}) {
  try {
    return execFileSync("ps", ["-o", `${field}=`, "-p", String(pid)], {
      encoding: "utf8",
      env,
      timeout,
      killSignal: "SIGKILL",
    }).trim();
  } catch (error) {
    if (error.code === "ETIMEDOUT") {
      throw new Error(
        `ps -o ${field}= -p ${pid} did not answer within ${timeout} ms`,
        { cause: error },
      );
    }
    if (error.status !== 1) throw error;
    return "";
  }
}

// A killed process that has not been reaped yet is a zombie: it holds no port
// and is not running, so it counts as gone.
function isRunning(pid, options) {
  const state = ps("stat", pid, options);
  return state !== "" && !state.startsWith("Z");
}

function parentOf(pid, options) {
  const out = ps("ppid", pid, options);
  return out === "" ? null : Number(out);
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
// SIGQUIT ends the server at once like the Go runtime does. In every mode the
// server and its descendant also leave through `fixtureWatch`.
const fakeServer = `#!/bin/sh
exec "$FIXTURE_NODE" - <<'SERVER_JS'
const net = process.getBuiltinModule("node:net");
const { spawn } = process.getBuiltinModule("node:child_process");
const mode = process.env.FAKE_MODE || "drain";
const counts = { SIGINT: 0, SIGTERM: 0, SIGQUIT: 0 };
const log = (event) => console.log(JSON.stringify(event));
${fixtureWatch}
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
  descendant = spawn(process.execPath, ["-e", ${JSON.stringify(fixtureWatch)}], { stdio: "ignore" });
  descendant.unref();
}
const listener = net.createServer().listen(0, "127.0.0.1", () => {
  const { address, port } = listener.address();
  log({ event: "fake_server", pid: process.pid, descendant: descendant && descendant.pid, addr: address + ":" + port });
});
SERVER_JS
`;

// The fake build reports readiness after both processes install handlers.
// Its descendant records forwarded signals and stays alive. The direct
// build can ignore SIGTERM, wait for permission to exit, or exit immediately.
// Both also leave through `fixtureWatch`.
const fakeBuild = `import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const isDescendant = process.argv[2] === "descendant";
const report = (record) => writeFileSync(1, JSON.stringify(record) + "\\n");
const mode = process.env.FAKE_BUILD_STOP;
let canExit = false;
${fixtureWatch}
for (const signal of ["SIGINT", "SIGTERM", "SIGQUIT"]) {
  process.on(signal, () => {
    report({ event: isDescendant ? "descendant_signal" : "build_signal", signal });
    if (isDescendant || (mode === "ignore-term" && signal === "SIGTERM")) return;
    canExit = true;
  });
}
if (isDescendant) {
  process.send("ready");
} else {
  const child = spawn(process.execPath, [process.argv[1], "descendant"], {
    stdio: ["ignore", "inherit", "inherit", "ipc"],
  });
  await once(child, "message");
  report({ event: "build_ready", pid: process.pid, descendant: child.pid });
  setInterval(() => {
    if (!canExit) return;
    if (mode === "wait" && !existsSync(join(process.env.MARKER_DIR, "exit"))) return;
    report({ event: "build_completed" });
    process.exit(0);
  }, 20);
}
`;

function fakeGo(t) {
  const dir = mkdtempSync(join(tmpdir(), "ownsand-api-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, "go");
  writeFileSync(join(dir, "go.mjs"), fakeBuild);
  writeFileSync(
    file,
    `#!/bin/sh
if [ "$FAKE_PHASE" = fd ]; then
  # Lists the open descriptors of the build; sh opens none of its own.
  for fd in /proc/$$/fd/*; do echo "$(basename "$fd") $(readlink "$fd")"; done > "$MARKER_DIR/fds" 2>/dev/null
  echo done >> "$MARKER_DIR/fds"
  exit 0
fi
while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done
cat > "$out" <<'PROGRAM'
${fakeServer}PROGRAM
chmod 755 "$out"
if [ "$FAKE_PHASE" = build ]; then exec "$FIXTURE_NODE" "$0.mjs"; fi
`,
  );
  chmodSync(file, 0o755);
  return dir;
}

// Hold the target supervisor's first timer until the test verifies that the
// phase received SIGTERM and is still running. Record the delay the supervisor
// requested, including an incorrect delay, before replacing the timer. Also
// release the timer when the marker directory no longer exists: the fixture
// teardown removes it, and a supervisor that stays held after a failed setup
// would leave its resistant build alive.
function graceTimerPreload(markerDir, phase) {
  const file = join(markerDir, "hold-grace.mjs");
  writeFileSync(
    file,
    `import { existsSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";
import { clearInterval, setInterval } from "node:timers";

if (process.argv[1] === ${JSON.stringify(launcher)} &&
    process.argv[2] === "--supervise" &&
    process.argv[3] === ${JSON.stringify(phase)}) {
  const releaseFile = ${JSON.stringify(join(markerDir, "release-grace"))};
  const report = (record) => writeFileSync(2, JSON.stringify(record) + "\\n");
  const setTimeout = globalThis.setTimeout;
  globalThis.setTimeout = (callback, delay, ...args) => {
    globalThis.setTimeout = setTimeout;
    const timer = setInterval(() => {
      if (existsSync(dirname(releaseFile)) && !existsSync(releaseFile)) return;
      clearInterval(timer);
      const kill = process.kill;
      process.kill = (pid, signal) => {
        report({ event: "fixture_escalation", pid, signal });
        return kill(pid, signal);
      };
      try {
        callback(...args);
      } finally {
        process.kill = kill;
      }
    }, 20);
    report({ event: "fixture_grace_timer", delay });
    return timer;
  };
}
`,
  );
  return `--import=${pathToFileURL(file)}`;
}

// Records, in the launcher process only, every liveness probe of a process
// group (`kill(-group, 0)`) and every removal of a build directory, in the
// order in which the launcher makes them. The supervisors are not affected.
function cleanupTracePreload(markerDir) {
  const file = join(markerDir, "trace-cleanup.mjs");
  writeFileSync(
    file,
    `import { writeFileSync } from "node:fs";
import fsPromises from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";

if (process.argv[1] === ${JSON.stringify(launcher)} &&
    process.argv[2] !== "--supervise") {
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
`,
  );
  return `--import=${pathToFileURL(file)}`;
}

// Creates the scratch root of one launcher fixture and registers its cleanup
// before anything else can fail. A setup failure after the root exists (for
// example a failed `mkdir`) must neither leak the root nor hide the original
// error, so the cleanup is registered first. Once the launcher has started,
// `scratch.run` is set and the cleanup stops the launcher before it removes the
// root; the removal then ends the fake processes. It runs even when stopping
// throws.
function createScratch(t, { mkdir = mkdirSync } = {}) {
  const tmp = mkdtempSync(join(tmpdir(), "ownsand-api-forced-stop-"));
  const scratch = {
    tmp,
    markerDir: join(tmp, "markers"),
    buildTmp: join(tmp, "tmp"),
    run: null,
  };
  t.after(() => {
    try {
      if (scratch.run) stopLauncher(scratch.run);
    } finally {
      rmSync(tmp, { recursive: true, force: true });
    }
  });
  mkdir(scratch.markerDir);
  mkdir(scratch.buildTmp);
  return scratch;
}

// Starts the launcher as the leader of a process group of its own, as a task
// runner does, so a test can signal the group. `traceCleanup` records the
// group probes and the build directory removals of the launcher on stderr.
function startLauncher(t, { env = {}, holdGraceFor, traceCleanup } = {}) {
  const scratch = createScratch(t);
  const { tmp, markerDir, buildTmp } = scratch;
  const childEnv = {
    ...process.env,
    DATABASE_URL: "postgres://placeholder@127.0.0.1:1/placeholder",
    ADDR: "127.0.0.1:0",
    FIXTURE_NODE: process.execPath,
    MARKER_DIR: markerDir,
    PATH: `${fakeGo(t)}${delimiter}${process.env.PATH}`,
    TMPDIR: buildTmp,
    ...env,
  };
  delete childEnv.LOG_LEVEL;
  const preloads = [];
  if (holdGraceFor) preloads.push(graceTimerPreload(markerDir, holdGraceFor));
  if (traceCleanup) preloads.push(cleanupTracePreload(markerDir));
  if (preloads.length > 0) {
    childEnv.NODE_OPTIONS = [childEnv.NODE_OPTIONS, ...preloads]
      .filter(Boolean)
      .join(" ");
  }
  const child = spawn(process.execPath, [launcher], {
    env: childEnv,
    stdio: ["ignore", "pipe", "pipe"],
    detached: true,
  });
  const run = {
    child,
    tmp,
    markerDir,
    buildTmp,
    stdout: "",
    stderr: "",
    pids: new Set(),
    exit: null,
  };
  child.stdout.on("data", (chunk) => (run.stdout += chunk));
  child.stderr.on("data", (chunk) => (run.stderr += chunk));
  // "exit", not "close": a survivor that holds the output pipes open would
  // delay "close" until it ends.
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
  scratch.run = run;
  return run;
}

// Stops the launcher through its child handle, which does nothing after the
// launcher has exited. The launcher is the only member of its group. The death
// of the launcher makes each supervisor stop its phase, and the removal of the
// scratch root ends a fake process that is left (`fixtureWatch`), so a
// supervisor whose child has ended exits too. The recorded pids are
// observations for assertions only and are never signal targets.
function stopLauncher(run) {
  run.child.kill("SIGKILL");
}

// Observes the supervisor of the phase as the parent of `pid` and records it.
// A missing observation (no such process) or init (an orphan) is no supervisor:
// it fails the test and is never recorded. `observe` is replaceable for tests.
function recordSupervisor(run, pid, observe = parentOf) {
  const parent = observe(pid);
  assert.ok(
    Number.isInteger(parent) && parent > 1,
    `no supervisor observed for pid ${pid}: ${parent}`,
  );
  run.supervisor = parent;
  run.pids.add(parent);
}

async function waitFor(run, predicate, what, timeout = WaitTimeout) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await pause(25);
  }
  assert.fail(
    `timed out waiting for ${what}\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
  );
}

async function waitForOutputClose(run) {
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
        }, StopObservationTimeout);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

const events = (output, event) =>
  output
    .split("\n")
    .slice(0, -1)
    .filter((line) => line.includes(`"event":"${event}"`))
    .map((line) => JSON.parse(line));

test("events waits for the newline after a matching JSON record", () => {
  let output = '{"event":"fake_server","pid":';
  assert.deepEqual(events(output, "fake_server"), []);

  output += '123,"descendant":null}';
  assert.deepEqual(events(output, "fake_server"), []);

  output += "\n";
  assert.deepEqual(events(output, "fake_server"), [
    { event: "fake_server", pid: 123, descendant: null },
  ]);
});

test("events keeps complete matching records in order", () => {
  const first = { event: "fake_signal", signal: "SIGINT", n: 1 };
  const second = { event: "fake_signal", signal: "SIGTERM", n: 1 };
  let output = `${JSON.stringify(first)}\n{"event":"fake_signal","signal":"SIGTERM","n":`;
  assert.deepEqual(events(output, "fake_signal"), [first]);

  output += "1}\n";
  assert.deepEqual(events(output, "fake_signal"), [first, second]);
});

test("events rejects a malformed matching record once it ends with a newline", () => {
  const output = '{"event":"fake_server","pid":';
  assert.deepEqual(events(output, "fake_server"), []);
  assert.throws(() => events(`${output}\n`, "fake_server"), SyntaxError);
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
  recordSupervisor(run, server.pid);
  return server;
}

// Waits for the fake build and records its pid, its descendant and its
// supervisor.
async function waitBuild(run) {
  await waitFor(
    run,
    () => events(run.stdout, "build_ready").length > 0,
    "the build",
  );
  const [{ pid, descendant }] = events(run.stdout, "build_ready");
  const pids = { go: pid, descendant };
  for (const pid of Object.values(pids)) run.pids.add(pid);
  recordSupervisor(run, pids.go);
  return pids;
}

const waitGone = (run, pids, what, timeout) =>
  waitFor(run, () => pids.every((pid) => !isRunning(pid)), what, timeout);

const buildSignals = (run, source) =>
  events(run.stdout, source).map(({ signal }) => signal);

const waitBuildSignal = (run, index, signal) =>
  waitFor(
    run,
    () =>
      buildSignals(run, "build_signal").length > index &&
      buildSignals(run, "descendant_signal").length > index,
    `the build group to receive ${signal}`,
    StopObservationTimeout,
  );

function assertCanceledBuild(run, requests, completions) {
  assert.deepEqual(buildSignals(run, "build_signal"), requests);
  assert.deepEqual(buildSignals(run, "descendant_signal"), requests);
  assert.equal(events(run.stdout, "build_completed").length, completions);
  assert.equal(events(run.stdout, "fake_server").length, 0);
  assert.deepEqual(readdirSync(run.buildTmp), []);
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
        env: { FAKE_PHASE: phase, FAKE_MODE: "child" },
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
        const build = await waitBuild(run);
        assert.equal(parentOf(run.supervisor), run.child.pid);
        all = [build.go, build.descendant, run.supervisor];
      }
      assert.ok(
        all.every((pid) => isRunning(pid)),
        "a recorded process is not running",
      );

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

test(
  "removing the fixture directory releases a held escalation",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      holdGraceFor: "build",
      env: { FAKE_PHASE: "build", FAKE_BUILD_STOP: "ignore-term" },
    });
    // Read the readiness record without registering it, as a setup does that
    // fails before waitBuild finishes. The fixture teardown needs no pid.
    await waitFor(
      run,
      () => events(run.stdout, "build_ready").length > 0,
      "the build",
    );
    const [{ pid: go, descendant }] = events(run.stdout, "build_ready");
    assert.equal(run.pids.size, 0);
    const supervisor = parentOf(go);
    assert.ok(supervisor > 1, "no supervisor observed for the build");

    // A forced stop of the task: the supervisor arms its escalation timer
    // and the preload holds it.
    process.kill(-run.child.pid, "SIGKILL");
    await run.exited;
    await waitFor(
      run,
      () => events(run.stderr, "fixture_grace_timer").length > 0,
      "the supervisor to arm the escalation timer",
      StopObservationTimeout,
    );
    await waitBuildSignal(run, 0, "SIGTERM");
    assert.ok(
      [go, descendant, supervisor].every((pid) => isRunning(pid)),
      "a process stopped before the teardown",
    );

    // Remove the marker directory, which the held timer watches, without a
    // release file. The scratch root stays, so the fake build does not leave
    // on its own and only the released escalation can end the group.
    rmSync(run.markerDir, { recursive: true, force: true });
    await waitGone(
      run,
      [go, descendant, supervisor],
      "the build group to end after the marker directory is removed",
      15_000,
    );
    await run.closed;
    assert.deepEqual(events(run.stderr, "fixture_escalation"), [
      { event: "fixture_escalation", pid: -supervisor, signal: "SIGKILL" },
    ]);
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
        holdGraceFor: phase,
        env:
          phase === "server"
            ? { FAKE_MODE: "ignore-term" }
            : { FAKE_PHASE: "build", FAKE_BUILD_STOP: "ignore-term" },
      });
      let all;
      if (phase === "server") {
        const server = await waitServer(run);
        all = [server.pid, run.supervisor];
      } else {
        const build = await waitBuild(run);
        all = [build.go, build.descendant, run.supervisor];
      }

      process.kill(-run.child.pid, "SIGKILL");
      assert.deepEqual(await run.exited, { code: null, signal: "SIGKILL" });

      const graceTimers = () => events(run.stderr, "fixture_grace_timer");
      await waitFor(
        run,
        () => graceTimers().length > 0,
        `the ${phase} supervisor to request a grace timer`,
        StopObservationTimeout,
      );
      assert.equal(graceTimers()[0].delay, 5_000, "grace period in ms");
      if (phase === "server") {
        const signals = () => events(run.stdout, "fake_signal");
        await waitFor(
          run,
          () => signals().length > 0,
          "the server to receive SIGTERM",
          StopObservationTimeout,
        );
        assert.deepEqual(
          signals().map(({ signal, n }) => [signal, n]),
          [["SIGTERM", 1]],
        );
        assert.equal(
          await portInUse(run.port),
          true,
          "the server stopped listening during grace",
        );
      } else {
        await waitBuildSignal(run, 0, "SIGTERM");
        assert.deepEqual(buildSignals(run, "build_signal"), ["SIGTERM"]);
        assert.deepEqual(buildSignals(run, "descendant_signal"), ["SIGTERM"]);
      }
      assert.ok(
        all.every((pid) => isRunning(pid)),
        `a ${phase} process stopped during grace`,
      );

      writeFileSync(join(run.markerDir, "release-grace"), "");
      await waitGone(
        run,
        all,
        `the ${phase} group to be killed after releasing the timer`,
        StopObservationTimeout,
      );
      await run.closed;
      assert.deepEqual(events(run.stderr, "fixture_escalation"), [
        {
          event: "fixture_escalation",
          pid: -run.supervisor,
          signal: "SIGKILL",
        },
      ]);
      if (phase === "server") {
        assert.equal(await portInUse(run.port), false, "a listener survived");
      }
    },
  );
}

for (const [requests, code] of [
  [["SIGINT"], 130],
  [["SIGTERM"], 143],
  [["SIGQUIT", "SIGINT"], 131],
]) {
  test(
    `${requests.join(" then ")} reaches the build group once per request (status ${code})`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: { FAKE_PHASE: "build", FAKE_BUILD_STOP: "wait" },
      });
      const build = await waitBuild(run);
      const pids = [build.go, build.descendant, run.supervisor];
      for (const [index, signal] of requests.entries()) {
        process.kill(
          signal === "SIGTERM" ? run.child.pid : -run.child.pid,
          signal,
        );
        await waitBuildSignal(run, index, signal);
      }
      assert.equal(run.exit, null, "the launcher exited before the build");
      assert.ok(pids.every((pid) => isRunning(pid)));
      assert.equal(readdirSync(run.buildTmp).length, 1);
      writeFileSync(join(run.markerDir, "exit"), "");

      await waitGone(run, pids, "the build group to stop promptly", 4_000);
      assert.deepEqual(await run.exited, { code, signal: null });
      await run.closed;
      assertCanceledBuild(run, requests, 1);
    },
  );
}

test(
  "SIGTERM kills a resistant build group at the deadline",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { FAKE_PHASE: "build", FAKE_BUILD_STOP: "ignore-term" },
    });
    const build = await waitBuild(run);
    const pids = [build.go, build.descendant, run.supervisor];

    const started = performance.now();
    process.kill(run.child.pid, "SIGTERM");
    await waitBuildSignal(run, 0, "SIGTERM");
    assert.equal(run.exit, null);
    assert.ok(pids.every((pid) => isRunning(pid)));
    assert.equal(readdirSync(run.buildTmp).length, 1);
    await waitGone(
      run,
      pids,
      "the build group to stop at the deadline",
      12_000,
    );
    assert.ok(performance.now() - started >= 4_900);

    assert.deepEqual(await run.exited, { code: 143, signal: null });
    await run.closed;
    assertCanceledBuild(run, ["SIGTERM"], 0);
  },
);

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
      env: { FAKE_PHASE: "build", FAKE_BUILD_STOP: "ignore-term" },
    });
    const build = await waitBuild(run);
    const group = run.supervisor;
    assert.equal(readdirSync(run.buildTmp).length, 1);

    process.kill(run.child.pid, "SIGTERM");
    assert.deepEqual(await run.exited, { code: 143, signal: null });
    await run.closed;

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
    assert.equal(
      [build.go, build.descendant, run.supervisor].some((pid) =>
        isRunning(pid),
      ),
      false,
      "a build process survived the launcher",
    );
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
    const { code } = await run.exited;

    assert.equal(code, 130, run.stderr);
    await waitForOutputClose(run);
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
    const { code } = await run.exited;

    assert.equal(code, 130, run.stderr);
    await waitForOutputClose(run);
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
    const { code } = await run.exited;

    assert.equal(code, 143, run.stderr);
    await waitForOutputClose(run);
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
    const { code } = await run.exited;

    assert.equal(code, 131, run.stderr);
    await waitGone(run, [server.pid, run.supervisor], "the server to end");
    await waitForOutputClose(run);
    assert.deepEqual(
      events(run.stdout, "fake_signal").map(({ signal, n }) => [signal, n]),
      [["SIGQUIT", 1]],
    );
    assert.equal(events(run.stdout, "fake_shutdown_completed").length, 0);
    assert.equal(events(run.stderr, SignalEvent).length, 1);
    assert.deepEqual(
      readdirSync(run.buildTmp),
      [],
      "build output was not removed",
    );
  },
);

test(
  "a stalled ps probe fails within its deadline and fixture cleanup still runs",
  { skip, timeout: Timeout },
  async (t) => {
    // A PATH-shadowed `ps` that never answers. The `exec` makes the sleeper
    // the process that the probe timeout kills, so no real process is
    // signalled and nothing is left behind.
    const stub = mkdtempSync(join(tmpdir(), "ownsand-api-stalled-ps-"));
    t.after(() => rmSync(stub, { recursive: true, force: true }));
    writeFileSync(join(stub, "ps"), "#!/bin/sh\nexec sleep 30\n");
    chmodSync(join(stub, "ps"), 0o755);
    const stalled = {
      env: { ...process.env, PATH: stub + delimiter + process.env.PATH },
      timeout: 200,
    };

    // The control: a prompt `ps` reports the same data as before the bound.
    const gone = spawnSync(process.execPath, ["-e", ""]).pid;
    assert.equal(isRunning(process.pid), true);
    assert.equal(parentOf(process.pid), process.ppid);
    assert.equal(isRunning(gone), false);
    assert.equal(parentOf(gone), null);

    const started = performance.now();
    assert.throws(
      () => ps("stat", process.pid, stalled),
      (error) => {
        assert.match(
          error.message,
          /^ps -o stat= -p \d+ did not answer within 200 ms$/,
        );
        assert.equal(error.cause.code, "ETIMEDOUT");
        return true;
      },
    );
    // A stall is an inspection failure, never "not running" or "no parent".
    assert.throws(
      () => isRunning(process.pid, stalled),
      /did not answer within 200 ms/,
    );
    assert.throws(
      () => parentOf(process.pid, stalled),
      /ps -o ppid= -p \d+ did not answer within 200 ms/,
    );
    assert.ok(
      performance.now() - started < 5_000,
      "the stalled probe was not bounded by its deadline",
    );

    // The observation failure is reported inside the subtest, and the
    // launcher cleanup that does not depend on `ps` still completes.
    let run;
    await t.test("a launcher whose observation stalls", async (st) => {
      run = startLauncher(st);
      const server = await waitServer(run);
      assert.throws(
        () => isRunning(server.pid, stalled),
        /did not answer within 200 ms/,
      );
    });
    await waitFor(
      run,
      () => run.outputClosed,
      "the launcher output to close after cleanup",
    );
    assert.equal(existsSync(run.tmp), false, "fixture files survived");
    assert.equal(await portInUse(run.port), false, "a listener survived");
    assert.equal(
      [...run.pids].some((pid) => isRunning(pid)),
      false,
      "a fixture process survived cleanup",
    );
  },
);

// Stand-ins for a launched fixture: the handle records the signals that the
// teardown sends through it, and every `process.kill` is a failure.
for (const [name, observe, recorded] of [
  // A normal teardown after processes that already ended.
  ["disappeared processes", () => 4243, [4242, 4243]],
  // Early failures of the setup.
  [
    "a failed process probe",
    () => {
      throw new Error("injected ps failure");
    },
    [4242],
  ],
  ["a missing parent", () => null, [4242]],
  ["an orphan's parent", () => 1, [4242]],
]) {
  test(`teardown after ${name} signals only through the launcher handle`, (t) => {
    const kill = t.mock.method(process, "kill", () => {
      throw new Error("teardown must not signal a recorded PID");
    });
    const cleanups = [];
    const scratch = createScratch({
      after: (callback) => cleanups.push(callback),
    });
    const child = { pid: 4241, kill: t.mock.fn() };
    const run = { child, pids: new Set([4242]) };
    scratch.run = run;
    if (recorded.length > 1) {
      recordSupervisor(run, 4242, observe);
    } else {
      assert.throws(() => recordSupervisor(run, 4242, observe));
      assert.equal(run.supervisor, undefined);
    }
    assert.deepEqual([...run.pids], recorded);

    for (const cleanup of cleanups) cleanup();

    assert.deepEqual(
      child.kill.mock.calls.map((call) => call.arguments),
      [["SIGKILL"]],
    );
    assert.equal(kill.mock.callCount(), 0);
    assert.equal(existsSync(scratch.tmp), false, "scratch root leaked");
  });
}

for (const phase of ["server", "build"]) {
  test(
    `removing the scratch root ends the ${phase} fixture processes without a signal`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: { FAKE_PHASE: phase, FAKE_MODE: "child" },
      });
      let all;
      if (phase === "server") {
        const server = await waitServer(run);
        all = [server.pid, server.descendant, run.supervisor];
      } else {
        const build = await waitBuild(run);
        all = [build.go, build.descendant, run.supervisor];
      }

      rmSync(run.tmp, { recursive: true, force: true });

      // The fake server or build leaves with status 3, which the launcher
      // reports as its own.
      await waitGone(run, all, `the ${phase} fixture processes to leave`);
      assert.deepEqual(await run.exited, { code: 3, signal: null });
      await run.closed;
      if (phase === "server") {
        assert.equal(await portInUse(run.port), false, "a listener survived");
      }
    },
  );
}

test(
  "a failed fixture setup removes the scratch root and keeps the original error",
  { skip, timeout: Timeout },
  async () => {
    // A stand-in for the test context that records the cleanup callbacks, so
    // the cleanup that a failed setup leaves behind can be run explicitly.
    const cleanups = [];
    const fake = { after: (callback) => cleanups.push(callback) };
    const failure = new Error("injected mkdir failure");
    let calls = 0;
    let scratchRoot;
    assert.throws(
      () =>
        createScratch(fake, {
          mkdir: (path) => {
            calls += 1;
            scratchRoot = join(path, "..");
            // The first directory is made, the second one fails.
            if (calls === 2) throw failure;
            mkdirSync(path);
          },
        }),
      (error) => error === failure,
    );
    assert.equal(cleanups.length, 1, "cleanup was not registered before setup");
    assert.equal(existsSync(scratchRoot), true, "scratch root was not created");
    for (const cleanup of cleanups) cleanup();
    assert.equal(existsSync(scratchRoot), false, "scratch root leaked");
  },
);
