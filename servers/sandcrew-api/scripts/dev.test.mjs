// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFile, execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { promisify } from "node:util";
import test from "node:test";
import { resolveChildEnv } from "./dev.mjs";

// These tests start the real launcher without a database and with a fake
// `go` whose build output prints the environment it received.
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const Timeout = 120_000;
// Allow the POSIX supervisor's five-second grace period plus time for stdio.
const CleanupTimeout = 10_000;
// The tests that put a fake `go` first on PATH run a POSIX shell script, so
// Windows is skipped like the accounts-api launcher tests.
const skip = process.platform === "win32";
const ProductionOrigin = "https://console.delino.io";
const DefaultCorsOrigins = [
  ProductionOrigin,
  "http://127.0.0.1:14100",
  "https://console.delino.localhost",
  "http://console.delino.localhost",
].join(",");

const DefaultSettings = {
  CORS_ORIGINS: DefaultCorsOrigins,
  METRICS_ADDR: "127.0.0.1:19700",
};

for (const [label, spelling] of [
  ["uppercase", (name) => name],
  ["lowercase", (name) => name.toLowerCase()],
  ["mixed case", (name) => name[0] + name.slice(1).toLowerCase()],
]) {
  test(`Windows preserves explicit ${label} settings`, () => {
    const env = Object.freeze({
      [spelling("CORS_ORIGINS")]: " https://a.example ",
      [spelling("METRICS_ADDR")]: " 127.0.0.1:9999 ",
      Unrelated: "keep",
    });

    assert.deepEqual(resolveChildEnv(env, "win32"), env);
  });

  test(`Windows applies defaults to blank ${label} settings`, () => {
    const blank = {};
    const expected = {};
    for (const [name, value] of Object.entries(DefaultSettings)) {
      blank[spelling(name)] = " \t\n\v\f\r";
      expected[spelling(name)] = value;
    }

    assert.deepEqual(resolveChildEnv(blank, "win32"), expected);
  });
}

test("Windows applies defaults to absent settings", () => {
  assert.deepEqual(resolveChildEnv({}, "win32"), DefaultSettings);
});

test("Windows keeps one explicit value per setting in spawn sort order", () => {
  assert.deepEqual(
    resolveChildEnv(
      {
        Cors_Origins: "https://b.example",
        CORS_ORIGINS: "",
        cors_origins: "https://a.example",
        METRICS_ADDR: "\t",
        metrics_addr: "\u00a0",
      },
      "win32",
    ),
    {
      Cors_Origins: "https://b.example",
      metrics_addr: "\u00a0",
    },
  );
});

test("POSIX keeps differently cased settings distinct", () => {
  const env = {
    Cors_Origins: "https://a.example",
    metrics_addr: "127.0.0.1:9999",
  };

  assert.deepEqual(resolveChildEnv(env, "linux"), {
    ...env,
    ...DefaultSettings,
  });
});

function start(t, env, buildTmp) {
  const child = spawn(process.execPath, [launcher], {
    env,
    stdio: ["ignore", "pipe", "pipe"],
    shell: false,
  });
  let output = "";
  child.stdout.on("data", (d) => (output += d));
  child.stderr.on("data", (d) => (output += d));
  const closed = once(child, "close").then(([code, signal]) => ({
    code,
    signal,
  }));
  t.after(async () => {
    let timer;
    try {
      if (child.pid && child.exitCode === null && child.signalCode === null) {
        // Killing the launcher closes the supervisor's private channel and
        // makes it stop the entire phase group on POSIX.
        child.kill("SIGKILL");
      }
      const deadline = new Promise((_, reject) => {
        timer = setTimeout(() => {
          const error = new Error(
            `launcher output did not close within ${CleanupTimeout}ms\n${output}`,
          );
          // Node reports the test timeout in preference to a teardown error.
          t.diagnostic(error.message);
          reject(error);
        }, CleanupTimeout);
      });
      await Promise.race([closed, deadline]);
    } finally {
      clearTimeout(timer);
      // Release our ends even if an inherited pipe missed the cleanup deadline.
      child.stdout.destroy();
      child.stderr.destroy();
      child.unref();
      if (buildTmp) rmSync(buildTmp, { recursive: true, force: true });
    }
  });
  return { child, closed, output: () => output };
}

test("skips without DATABASE_URL", { timeout: Timeout }, async (t) => {
  const env = { ...process.env };
  // Windows looks up environment variables without regard to case.
  for (const key of Object.keys(env)) {
    const name = process.platform === "win32" ? key.toUpperCase() : key;
    if (name === "DATABASE_URL") delete env[key];
  }
  const run = start(t, env);
  const { code } = await run.closed;
  assert.equal(code, 0);
  assert.match(run.output(), /sandcrew_api_dev_skipped/);
});

function readPids(file) {
  if (!existsSync(file)) return [];
  return readFileSync(file, "utf8")
    .trim()
    .split(/\s+/)
    .map(Number)
    .filter((pid) => Number.isInteger(pid) && pid > 1);
}

// The one-shot synchronous inspection of a process that the launcher already
// ended. Bound it so that a stalled `ps` fails the test instead of hanging.
// Observations that must not block the test thread use `observeExit` below.
const PsTimeout = 10_000;

function runningPids(pids, { env = process.env, timeout = PsTimeout } = {}) {
  try {
    const states = execFileSync(
      "ps",
      ["-o", "pid=,stat=", "-p", pids.join(",")],
      { encoding: "utf8", env, timeout, killSignal: "SIGKILL" },
    );
    return states
      .trim()
      .split("\n")
      .flatMap((line) => {
        const [pid, state] = line.trim().split(/\s+/);
        // An orphaned zombie has exited and holds no output pipe.
        return state && !state.startsWith("Z") ? [Number(pid)] : [];
      });
  } catch (error) {
    if (error.code === "ETIMEDOUT") {
      throw new Error(
        `ps -o pid=,stat= -p ${pids.join(",")} did not answer within ${timeout} ms`,
        { cause: error },
      );
    }
    if (error.status !== 1) throw error;
    return [];
  }
}

// A synchronous probe would stop the timers and the cleanup that must still
// run while a stalled `ps` holds the test thread. The inspection below is
// asynchronous: every call gets the time left in its observation budget (at most
// `PsTimeout`) and reports a stall or a failure as unverified processes, so
// that it can never satisfy an "all exited" assertion.
const ObservePollMs = 25;

// Inspects `pids` with one `ps` call. It reports the pids that are running and
// the pids whose state could not be verified. A zombie has exited and holds no
// output pipe, so it counts as gone. When `ps` does not answer within
// `timeoutMs`, the call settles at once and kills `ps`, even if a stub's child
// keeps the output pipe open.
function inspectPids(pids, { env = process.env, timeoutMs = PsTimeout } = {}) {
  if (pids.length === 0) {
    return Promise.resolve({ running: [], unverified: [] });
  }
  return new Promise((resolve) => {
    let settled = false;
    let timer;
    const settle = (result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(result);
    };
    const unverified = () => settle({ running: [], unverified: [...pids] });
    const child = execFile(
      "ps",
      ["-o", "pid=,stat=", "-p", pids.join(",")],
      { encoding: "utf8", env, killSignal: "SIGKILL" },
      (error, stdout) => {
        // `ps` exits with status 1 when none of the processes exists.
        if (error && !(error.code === 1 && stdout.trim() === "")) {
          unverified();
          return;
        }
        const running = stdout
          .trim()
          .split("\n")
          .flatMap((line) => {
            const [pid, state] = line.trim().split(/\s+/);
            return state && !state.startsWith("Z") ? [Number(pid)] : [];
          });
        settle({ running, unverified: [] });
      },
    );
    timer = setTimeout(
      () => {
        child.kill("SIGKILL");
        child.stdout?.destroy();
        unverified();
      },
      Math.max(1, timeoutMs),
    );
  });
}

// Observes `pids` until they all exited or `budgetMs` has passed, and reports
// what the last inspection found. No inspection starts after the deadline, and
// each one gets only the time that is left. When no inspection could finish,
// every pid is unverified. `probe`, `now` and `sleep` are replaceable for tests.
async function observeExit(
  pids,
  {
    budgetMs,
    probe = inspectPids,
    now = () => performance.now(),
    sleep = delay,
  },
) {
  const deadline = now() + budgetMs;
  let state = { running: [], unverified: [...pids] };
  while (pids.length) {
    const remaining = deadline - now();
    if (remaining <= 0) break;
    state = await probe(pids, { timeoutMs: Math.min(remaining, PsTimeout) });
    if (state.running.length === 0 && state.unverified.length === 0) break;
    const left = deadline - now();
    if (left <= 0) break;
    await sleep(Math.min(ObservePollMs, left));
  }
  return pids.length ? state : { running: [], unverified: [] };
}

// Asserts that the observation verified every recorded process as exited.
function assertExited({ running, unverified }, what) {
  assert.deepEqual(running, [], what);
  assert.deepEqual(
    unverified,
    [],
    `the exit of these fixture processes could not be verified: ${what}`,
  );
}

// Fixture teardown must never signal a PID taken from a file: the recorded
// process may have exited and its number may belong to an unrelated process by
// now. Fixture scripts instead poll a private stop marker (and carry a short
// self-exit deadline), so teardown creates the marker, observes with `probe`
// and reports what is still running without sending any signal.
async function stopFixture({
  stopFile,
  pids,
  probe = inspectPids,
  timeout = 5_000,
}) {
  writeFileSync(stopFile, "");
  return observeExit(pids, { budgetMs: timeout, probe });
}

test("fixture teardown observes recorded PIDs without signalling them", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-stop-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const stopFile = join(dir, "stop");
  // Stub the observation to report a reassigned PID that stays alive.
  const reassigned = process.pid;
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const probe = t.mock.fn(async () => ({
    running: [reassigned],
    unverified: [],
  }));

  const result = await stopFixture({
    stopFile,
    pids: [reassigned],
    probe,
    timeout: 100,
  });

  assert.deepEqual(result, { running: [reassigned], unverified: [] });
  assert.ok(probe.mock.callCount() > 0);
  assert.equal(existsSync(stopFile), true, "the stop marker was not written");
  assert.equal(kill.mock.callCount(), 0);
});

test("fixture teardown writes the stop marker before it inspects any process", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-stop-order-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const stopFile = join(dir, "stop");
  const markerSeen = [];

  await stopFixture({
    stopFile,
    pids: [ProbePid],
    probe: async () => {
      markerSeen.push(existsSync(stopFile));
      return { running: [], unverified: [] };
    },
  });

  assert.deepEqual(markerSeen, [true]);
});

// macOS may spend several seconds checking a newly written executable on
// first launch. Until the stubs no longer need that check, do it before
// measuring ps and supervisor deadlines, without running the fixture body.
function writeStub(file, script) {
  writeFileSync(
    file,
    `#!/bin/sh\n[ "$1" = --warm-fixture ] && exit 0\n${script}\n`,
    {
      mode: 0o755,
    },
  );
  if (process.platform === "darwin") {
    execFileSync(file, ["--warm-fixture"], { timeout: 30_000 });
  }
}

// PATH-shadowed `ps` programs for the inspection tests. Each test gets its own
// directory; the programs start no process that outlives the test, except the
// short `sleep` of the slow stub.
function psStub(t, prefix, script) {
  const dir = mkdtempSync(join(tmpdir(), `${prefix}-ps-`));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeStub(join(dir, "ps"), script);
  return {
    dir,
    env: { ...process.env, PATH: dir + delimiter + process.env.PATH },
  };
}

const ProbePid = 12345;
// The scheduling tolerance of the timing assertions.
const ProbeSlackMs = 250;

test(
  "a slow ps ends the observation within its budget and lets queued timers run",
  { skip, timeout: Timeout },
  async (t) => {
    // The stub answers after 350 ms; the budget is 100 ms. A synchronous probe
    // would block the whole test thread for the 350 ms.
    const { env, dir } = psStub(
      t,
      "sandcrew-api",
      `sleep 0.35\necho "${ProbePid} S"`,
    );
    const stopFile = join(dir, "stop");
    let queuedTimerFired = false;
    setTimeout(() => (queuedTimerFired = true), 40);

    const started = performance.now();
    const result = await stopFixture({
      stopFile,
      pids: [ProbePid],
      probe: (pids, options) => inspectPids(pids, { ...options, env }),
      timeout: 100,
    });
    const elapsed = performance.now() - started;

    assert.deepEqual(result, { running: [], unverified: [ProbePid] });
    assert.ok(
      elapsed < 100 + ProbeSlackMs,
      `the observation took ${elapsed} ms`,
    );
    assert.ok(elapsed < 350, "the observation waited for the slow ps");
    assert.equal(queuedTimerFired, true, "the test thread was blocked");
    assert.equal(existsSync(stopFile), true, "the stop marker was not written");
  },
);

test(
  "a retry gets the time that is left, and a stalled retry reports the process as unverified",
  { skip, timeout: Timeout },
  async (t) => {
    // The first call reports a live process at once; every later call stalls.
    const counter = mkdtempSync(join(tmpdir(), "sandcrew-api-ps-count-"));
    t.after(() => rmSync(counter, { recursive: true, force: true }));
    const { env, dir } = psStub(
      t,
      "sandcrew-api",
      `if [ ! -e "${counter}/first" ]; then : > "${counter}/first"; echo "${ProbePid} S"; exit 0; fi\nexec sleep 30`,
    );
    const budgetMs = 400;
    const calls = [];
    const origin = performance.now();

    const result = await stopFixture({
      stopFile: join(dir, "stop"),
      pids: [ProbePid],
      probe: (pids, options) => {
        calls.push({ at: performance.now() - origin, ...options });
        return inspectPids(pids, { ...options, env });
      },
      timeout: budgetMs,
    });
    const elapsed = performance.now() - origin;

    assert.deepEqual(result, { running: [], unverified: [ProbePid] });
    assert.ok(calls.length >= 2, "the live process was not inspected again");
    // Every call starts before the deadline, and no call may reach past it.
    for (const call of calls) {
      assert.ok(call.at < budgetMs, `a probe started at ${call.at} ms`);
      assert.ok(
        call.at + call.timeoutMs <= budgetMs + ProbeSlackMs,
        `a probe started at ${call.at} ms with ${call.timeoutMs} ms`,
      );
    }
    assert.ok(
      calls.at(-1).timeoutMs < budgetMs,
      "the retry got a fresh timeout",
    );
    assert.ok(elapsed < budgetMs + ProbeSlackMs, `the wait took ${elapsed} ms`);
  },
);

test("the observation starts no probe after its deadline and shrinks each probe's time", async () => {
  // A fake clock: every probe takes 70 ms and finds the process alive.
  let clock = 0;
  const calls = [];
  const result = await observeExit([ProbePid], {
    budgetMs: 100,
    now: () => clock,
    sleep: async (ms) => {
      clock += ms;
    },
    probe: async (pids, { timeoutMs }) => {
      calls.push([clock, timeoutMs]);
      clock += 70;
      return { running: [...pids], unverified: [] };
    },
  });

  // 0 ms: 100 ms left; the probe ends at 70 ms, the poll sleeps 25 ms and the
  // next probe gets the 5 ms that are left; it ends past the deadline.
  assert.deepEqual(calls, [
    [0, 100],
    [95, 5],
  ]);
  assert.deepEqual(result, { running: [ProbePid], unverified: [] });
});

test("the observation reports no process as exited when its budget is spent", async () => {
  const probe = async () => assert.fail("a probe started without time left");
  assert.deepEqual(await observeExit([ProbePid], { budgetMs: 0, probe }), {
    running: [],
    unverified: [ProbePid],
  });
  assert.deepEqual(await observeExit([], { budgetMs: 100, probe }), {
    running: [],
    unverified: [],
  });
});

test(
  "the inspection tells live, zombie, exited and failed processes apart",
  { skip, timeout: Timeout },
  async (t) => {
    const cases = [
      [
        "a live process",
        `echo "${ProbePid} S"`,
        { running: [ProbePid], unverified: [] },
      ],
      ["a zombie", `echo "${ProbePid} Z"`, { running: [], unverified: [] }],
      ["a gone process", "exit 1", { running: [], unverified: [] }],
      [
        "one live and one zombie",
        `echo "${ProbePid} S+"\necho "${ProbePid + 1} Z+"`,
        { running: [ProbePid], unverified: [] },
      ],
      ["a failing ps", "exit 2", { running: [], unverified: [ProbePid] }],
    ];
    for (const [name, script, expected] of cases) {
      const { env } = psStub(t, "sandcrew-api", script);
      assert.deepEqual(await inspectPids([ProbePid], { env }), expected, name);
    }
    // ps is not on PATH at all.
    assert.deepEqual(
      await inspectPids([ProbePid], { env: { ...process.env, PATH: "" } }),
      { running: [], unverified: [ProbePid] },
    );
    // The control: the real ps reports this process and a finished one.
    const gone = spawnSync(process.execPath, ["-e", ""]).pid;
    assert.deepEqual(await inspectPids([]), { running: [], unverified: [] });
    assert.deepEqual(await inspectPids([process.pid]), {
      running: [process.pid],
      unverified: [],
    });
    assert.deepEqual(await inspectPids([gone, process.pid]), {
      running: [process.pid],
      unverified: [],
    });
  },
);

test(
  "a stalled ps leaves its pids unverified within the probe budget and cannot satisfy the exit assertion",
  { skip, timeout: Timeout },
  async (t) => {
    // The `exec` makes the sleeper the process that the probe timeout kills,
    // so no real process is signalled and nothing is left behind.
    const { env, dir } = psStub(t, "sandcrew-api", "exec sleep 30");
    const stopFile = join(dir, "stop");

    const started = performance.now();
    const result = await stopFixture({
      stopFile,
      pids: [process.pid],
      probe: (pids, options) => inspectPids(pids, { ...options, env }),
      timeout: 200,
    });

    assert.deepEqual(result, { running: [], unverified: [process.pid] });
    assert.throws(
      () => assertExited(result, "fixture processes survived"),
      /could not be verified/,
    );
    assert.equal(existsSync(stopFile), true, "the stop marker was not written");
    assert.ok(
      performance.now() - started < 200 + ProbeSlackMs,
      "the stalled probe was not bounded by its deadline",
    );
  },
);

test("a confirmed survivor fails the exit assertion with its pid", () => {
  assert.throws(
    () => assertExited({ running: [ProbePid], unverified: [] }, "survived"),
    {
      message: /survived/,
      actual: [ProbePid],
    },
  );
  assertExited({ running: [], unverified: [] }, "all exited");
});

const TimeoutProbe = "stalled launcher fixture";
const ProbeTimeout = 3_000;
const probeDir = process.env.SANDCREW_LAUNCHER_TIMEOUT_PROBE;
if (probeDir) {
  test(TimeoutProbe, { skip, timeout: ProbeTimeout }, async (t) => {
    const buildTmp = join(probeDir, "builds");
    const run = start(t, { ...process.env, TMPDIR: buildTmp }, buildTmp);
    writeFileSync(join(probeDir, "launcher-pid"), String(run.child.pid));
    await run.closed;
  });
} else {
  test(
    "a fixture timeout stops the launcher and clears its build output",
    { skip, timeout: Timeout },
    async (t) => {
      const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-timeout-probe-"));
      const buildTmp = join(dir, "builds");
      mkdirSync(buildTmp);
      const fixturePids = join(dir, "fixture-pids");
      const fixtureStop = join(dir, "fixture-stop");
      const getPids = () => [
        ...readPids(join(dir, "launcher-pid")),
        ...readPids(fixturePids),
      ];
      const goDir = fakeGo(
        t,
        [
          // The build and its descendant hold inherited output through SIGTERM.
          // Both leave on their own once the private stop marker appears, or
          // after a short deadline, so teardown never has to signal a PID.
          "trap '' TERM",
          '(n=0; while [ ! -e "$FIXTURE_STOP" ] && [ "$n" -lt 30 ]; do sleep 1; n=$((n+1)); done) &',
          'printf "%s %s %s\\n" "$PPID" "$$" "$!" > "$FIXTURE_PIDS.tmp"',
          'mv "$FIXTURE_PIDS.tmp" "$FIXTURE_PIDS"',
          'n=0; while [ ! -e "$FIXTURE_STOP" ] && [ "$n" -lt 30 ]; do sleep 1; n=$((n+1)); done',
        ].join("\n"),
      );
      const env = { ...process.env };
      // Run an independent TAP reporter instead of sending events to our runner.
      delete env.NODE_TEST_CONTEXT;
      try {
        // The subprocess must report an actual node:test timeout. The independent
        // deadline and PID cleanup also bound the regression if the fixture leaks.
        await assert.rejects(
          promisify(execFile)(
            process.execPath,
            [
              "--test",
              "--test-isolation=none",
              "--test-reporter=tap",
              `--test-name-pattern=^${TimeoutProbe}$`,
              fileURLToPath(import.meta.url),
            ],
            {
              env: {
                ...env,
                DATABASE_URL: "postgres://launcher-test",
                PATH: `${goDir}${delimiter}${process.env.PATH}`,
                SANDCREW_LAUNCHER_TIMEOUT_PROBE: dir,
                FIXTURE_PIDS: fixturePids,
                FIXTURE_STOP: fixtureStop,
              },
              timeout: ProbeTimeout + CleanupTimeout + 10_000,
              killSignal: "SIGKILL",
            },
          ),
          (error) => {
            const output = error.stdout + error.stderr;
            assert.equal(error.code, 1, output);
            assert.match(output, /failureType: 'testTimeoutFailure'/);
            assert.doesNotMatch(output, /launcher output did not close/);
            return true;
          },
        );
        const pids = getPids();
        assert.equal(
          new Set(pids).size,
          4,
          "expected launcher, supervisor, build and descendant PIDs",
        );
        // A stalled or failing inspection leaves the pids unverified, which
        // fails the assertion like a survivor.
        assertExited(
          await observeExit(pids, { budgetMs: 1_000 }),
          "fixture processes survived the timeout",
        );
        assert.equal(
          existsSync(buildTmp),
          false,
          "fixture build directory survived",
        );
      } finally {
        // Ask the fixture processes to leave and wait for them by observation
        // only; recorded PIDs are never signalled.
        try {
          const { running, unverified } = await stopFixture({
            stopFile: fixtureStop,
            pids: getPids(),
          });
          if (running.length) {
            t.diagnostic(`fixture processes still running: ${running}`);
          }
          if (unverified.length) {
            t.diagnostic(`fixture processes not verified: ${unverified}`);
          }
        } catch (error) {
          // A failed observation must not skip removing the fixture files.
          t.diagnostic(`fixture teardown could not observe: ${error.message}`);
        } finally {
          rmSync(dir, { recursive: true, force: true });
        }
      }
    },
  );
}

function fakeGo(t, script) {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeStub(join(dir, "go"), script);
  return dir;
}

// A fake `go` whose "build" writes a program that prints the variables it
// received and exits.
function fakeGoBuildingEnvPrinter(t) {
  // A shebang cannot preserve spaces in the Node executable path.
  const program = `#!/bin/sh
exec "$FIXTURE_NODE" - <<'JS'
console.log(JSON.stringify({ event: "env", database: process.env.DATABASE_URL, cors: process.env.CORS_ORIGINS, metrics: process.env.METRICS_ADDR }));
JS
`;
  return fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      `cat > "$out" <<'PROGRAM'\n${program}PROGRAM`,
      'chmod 755 "$out"',
    ].join("\n"),
  );
}

// Runs the launcher with a test-owned TMPDIR, so a build directory is visible.
async function runLauncher(t, { env, goDir }) {
  const tmp = mkdtempSync(join(tmpdir(), "sandcrew-api-dev-test-"));
  const childEnv = {
    ...process.env,
    PATH: `${goDir}${delimiter}${process.env.PATH}`,
    TMPDIR: tmp,
    FIXTURE_NODE: process.execPath,
  };
  delete childEnv.DATABASE_URL;
  delete childEnv.CORS_ORIGINS;
  delete childEnv.METRICS_ADDR;
  Object.assign(childEnv, env);
  const run = start(t, childEnv, tmp);
  const { code } = await run.closed;
  return { code, output: run.output(), tmp };
}

const envRecord = (output) =>
  JSON.parse(output.split("\n").find((line) => line.includes('"event":"env"')));

for (const [label, value] of [
  ["empty", ""],
  ["ASCII white space", " \t\n\v\f\r"],
]) {
  test(
    `DATABASE_URL that is ${label} skips and starts no build`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output, tmp } = await runLauncher(t, {
        env: { DATABASE_URL: value },
        // A build would fail with this status; the launcher must not run it.
        goDir: fakeGo(t, "exit 3"),
      });

      assert.equal(code, 0, output);
      assert.match(output, /sandcrew_api_dev_skipped/);
      assert.deepEqual(readdirSync(tmp), [], "a build directory was created");
    },
  );

  test(
    `CORS_ORIGINS and METRICS_ADDR that are ${label} use the defaults`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          METRICS_ADDR: value,
        },
        goDir: fakeGoBuildingEnvPrinter(t),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        database: "postgres://launcher-test",
        cors: DefaultCorsOrigins,
        metrics: "127.0.0.1:19700",
      });
    },
  );
}

for (const [label, value] of [
  ["U+00A0", "\u00a0"],
  ["U+3000", "\u3000"],
]) {
  test(
    `DATABASE_URL that is only ${label} reaches the child unchanged`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: { DATABASE_URL: value },
        goDir: fakeGoBuildingEnvPrinter(t),
      });

      assert.equal(code, 0, output);
      assert.doesNotMatch(output, /sandcrew_api_dev_skipped/);
      assert.equal(envRecord(output).database, value);
    },
  );

  test(
    `CORS_ORIGINS and METRICS_ADDR that are only ${label} reach the child unchanged`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          METRICS_ADDR: value,
        },
        goDir: fakeGoBuildingEnvPrinter(t),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        database: "postgres://launcher-test",
        cors: value,
        metrics: value,
      });
    },
  );
}

test(
  "unset development variables use the defaults",
  { skip, timeout: Timeout },
  async (t) => {
    const { code, output } = await runLauncher(t, {
      env: { DATABASE_URL: "postgres://launcher-test" },
      goDir: fakeGoBuildingEnvPrinter(t),
    });

    assert.equal(code, 0, output);
    assert.deepEqual(envRecord(output), {
      event: "env",
      database: "postgres://launcher-test",
      cors: DefaultCorsOrigins,
      metrics: "127.0.0.1:19700",
    });
  },
);

test(
  "explicit values pass through unchanged",
  { skip, timeout: Timeout },
  async (t) => {
    const { code, output } = await runLauncher(t, {
      env: {
        DATABASE_URL: " postgres://launcher-test ",
        CORS_ORIGINS: " https://a.example ",
        METRICS_ADDR: " 127.0.0.1:9999 ",
      },
      goDir: fakeGoBuildingEnvPrinter(t),
    });

    assert.equal(code, 0, output);
    assert.deepEqual(envRecord(output), {
      event: "env",
      database: " postgres://launcher-test ",
      cors: " https://a.example ",
      metrics: " 127.0.0.1:9999 ",
    });
  },
);

// Fake `go` scripts for the build drain tests. The build leaves a background
// subshell with ignored standard streams, so it holds none of the launcher's
// pipes, publishes its pid and ends without any signal to the launcher. The
// descendant polls a private stop marker and carries a finite self-exit
// deadline, so fixture teardown never has to signal a recorded PID. The
// `lingering` part publishes the pid first; the 37 build then exits.
const lingeringDescendant = [
  '(n=0; while [ ! -e "$FIXTURE_STOP" ] && [ "$n" -lt 30 ]; do sleep 1; n=$((n+1)); done) >/dev/null 2>&1 </dev/null &',
  'echo "$!" > "$PIDS_FILE"',
];
const failingBuildScript = [...lingeringDescendant, "exit 37"].join("\n");
// The built server records that it started and whether the descendant the
// build published was still running at that moment, so a launcher that skips
// the server or starts it before the drain fails the test. A zombie counts as
// ended because it has exited and holds no output pipe.
const startRecordSuffix = ".server";
const recordingServerScript = [
  "#!/bin/sh",
  'pid=$(cat "$PIDS_FILE")',
  'state=$(ps -o stat= -p "$pid" 2>/dev/null | tr -d " ")',
  'case "$state" in ""|Z*) alive=0 ;; *) alive=1 ;; esac',
  `echo "started alive=$alive" > "$PIDS_FILE${startRecordSuffix}"`,
  "exit 0",
].join("\n");
const succeedingBuildScript = [
  'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
  `cat > "$out" <<'SERVER'\n${recordingServerScript}\nSERVER`,
  'chmod 755 "$out"',
  ...lingeringDescendant,
  "exit 0",
].join("\n");

// Teardown for the drain fixtures. It never signals a PID taken from a file:
// the recorded process may have exited and its number may belong to an
// unrelated process by now. It asks the descendant to leave through the stop
// marker, observes it and reports survivors as a diagnostic. A missing PID
// file or a failed observation must not skip removing the fixture files.
async function stopDescendants({
  dir,
  file,
  stopFile,
  diagnostic,
  probe,
  timeout,
}) {
  try {
    const { running, unverified } = await stopFixture({
      stopFile,
      pids: readPids(file),
      probe,
      timeout,
    });
    if (running.length) {
      diagnostic(`fixture processes still running: ${running}`);
    }
    if (unverified.length) {
      diagnostic(`fixture processes not verified: ${unverified}`);
    }
  } catch (error) {
    diagnostic(`fixture teardown could not observe: ${error.message}`);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

function descendantPidsFile(t) {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-drain-"));
  const file = join(dir, "pids");
  const stopFile = join(dir, "stop");
  // The drain under test ends the descendant; this only covers a failed test.
  t.after(() =>
    stopDescendants({
      dir,
      file,
      stopFile,
      diagnostic: (message) => t.diagnostic(message),
    }),
  );
  writeFileSync(file, "");
  return { file, stopFile };
}

const descendantPid = (file) => Number(readFileSync(file, "utf8").trim());

// Returns why the record proves the server did not start with the build's
// descendant still running, or an empty string when it does.
function serverStartRecordProblem(record) {
  if (record === undefined) return "the server never recorded its startup";
  const match = /^started alive=([01])\s*$/.exec(record);
  if (!match) return `the startup record is invalid: ${JSON.stringify(record)}`;
  return match[1] === "0"
    ? ""
    : "the server started while a build descendant was still running";
}

const readServerStartRecord = (pidsFile) => {
  try {
    return readFileSync(`${pidsFile}${startRecordSuffix}`, "utf8");
  } catch (error) {
    if (error.code === "ENOENT") return undefined;
    throw error;
  }
};

test("drain teardown observes a live recorded PID without signalling it", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-drain-stub-"));
  const file = join(dir, "pids");
  const stopFile = join(dir, "stop");
  // A PID that stays alive after the stop marker, as if it were reassigned.
  const reassigned = process.pid;
  writeFileSync(file, `${reassigned}\n`);
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const probe = t.mock.fn(async () => ({
    running: [reassigned],
    unverified: [],
  }));
  const diagnostic = t.mock.fn();

  await stopDescendants({
    dir,
    file,
    stopFile,
    diagnostic,
    probe,
    timeout: 100,
  });

  assert.ok(probe.mock.callCount() > 0);
  assert.equal(kill.mock.callCount(), 0);
  assert.match(diagnostic.mock.calls[0].arguments[0], /still running/);
  assert.equal(existsSync(dir), false, "the fixture directory survived");
});

test("drain teardown with no PID file signals nothing and still cleans up", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-drain-stub-"));
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const probe = t.mock.fn(async () => ({ running: [], unverified: [] }));
  const diagnostic = t.mock.fn();

  await stopDescendants({
    dir,
    file: join(dir, "missing"),
    stopFile: join(dir, "stop"),
    diagnostic,
    probe,
  });

  assert.equal(probe.mock.callCount(), 0);
  assert.equal(kill.mock.callCount(), 0);
  assert.equal(diagnostic.mock.callCount(), 0);
  assert.equal(existsSync(dir), false, "the fixture directory survived");
});

test("drain teardown reports an unverified recorded PID without signalling it", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-drain-stub-"));
  const file = join(dir, "pids");
  writeFileSync(file, `${ProbePid}\n`);
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const diagnostic = t.mock.fn();

  await stopDescendants({
    dir,
    file,
    stopFile: join(dir, "stop"),
    diagnostic,
    probe: async () => ({ running: [], unverified: [ProbePid] }),
    timeout: 100,
  });

  assert.equal(kill.mock.callCount(), 0);
  assert.match(diagnostic.mock.calls[0].arguments[0], /not verified: 12345/);
  assert.equal(existsSync(dir), false, "the fixture directory survived");
});

test("the startup record check accepts only a server that saw no descendant", () => {
  assert.equal(serverStartRecordProblem("started alive=0\n"), "");
  assert.match(serverStartRecordProblem(undefined), /never recorded/);
  assert.match(serverStartRecordProblem("started alive=1\n"), /still running/);
  assert.match(serverStartRecordProblem(""), /invalid/);
  assert.match(serverStartRecordProblem("started alive=x\n"), /invalid/);
});

test(
  "a build that exits on its own ends its remaining descendants first",
  { skip, timeout: Timeout },
  async (t) => {
    const { file: pidsFile, stopFile } = descendantPidsFile(t);
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        PIDS_FILE: pidsFile,
        FIXTURE_STOP: stopFile,
      },
      goDir: fakeGo(t, failingBuildScript),
    });

    // The build status survives the drain, and no server ran.
    assert.equal(code, 37, output);

    const pid = descendantPid(pidsFile);
    assert.ok(pid > 1, "the fake build did not publish its descendant");
    assert.equal(
      runningPids([pid]).length > 0,
      false,
      "a build descendant survived the launcher",
    );
    assert.deepEqual(
      readdirSync(tmp),
      [],
      "the build directory was not removed",
    );
  },
);

test(
  "a successful build ends its remaining descendants before the server starts",
  { skip, timeout: Timeout },
  async (t) => {
    const { file: pidsFile, stopFile } = descendantPidsFile(t);
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        PIDS_FILE: pidsFile,
        FIXTURE_STOP: stopFile,
      },
      goDir: fakeGo(t, succeedingBuildScript),
    });

    assert.equal(code, 0, output);
    assert.equal(
      serverStartRecordProblem(readServerStartRecord(pidsFile)),
      "",
      output,
    );
    const pid = descendantPid(pidsFile);
    assert.ok(pid > 1, "the fake build did not publish its descendant");
    assert.equal(
      runningPids([pid]).length > 0,
      false,
      "a build descendant survived the launcher",
    );
    assert.deepEqual(
      readdirSync(tmp),
      [],
      "the build directory was not removed",
    );
  },
);

const failureRecords = (output) =>
  output.split("\n").filter((line) => line.includes("sandcrew_api_dev_failed"));

test(
  "a missing ps stops the launcher with one prerequisite diagnostic before any phase starts",
  { skip, timeout: Timeout },
  async (t) => {
    const marker = join(
      mkdtempSync(join(tmpdir(), "sandcrew-api-go-ran-")),
      "ran",
    );
    t.after(() => rmSync(join(marker, ".."), { recursive: true, force: true }));
    // The fake `go` uses only shell built-ins, and PATH holds only its
    // directory, so no `ps` can be found.
    const goDir = fakeGo(t, ': > "$GO_RAN_MARKER"');
    const started = performance.now();
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        GO_RAN_MARKER: marker,
        PATH: goDir,
      },
      goDir,
    });

    assert.equal(code, 1, output);
    const records = output
      .split("\n")
      .filter((line) => line.includes("sandcrew_api_dev_prerequisite_missing"));
    assert.equal(records.length, 1, output);
    const record = JSON.parse(records[0]);
    assert.equal(record.prerequisite, "ps");
    assert.match(record.reason, /not found on PATH/);
    assert.match(record.action, /Install a POSIX `ps`/);
    assert.deepEqual(failureRecords(output), [], output);
    assert.equal(existsSync(marker), false, "the build started without ps");
    assert.deepEqual(readdirSync(tmp), [], "a build directory was created");
    assert.ok(
      performance.now() - started < 4_000,
      "the launcher waited instead of failing fast",
    );
  },
);

test(
  "a ps that fails after the prerequisite check never counts as an empty group",
  { skip, timeout: Timeout },
  async (t) => {
    // The first `ps` call (the prerequisite check) runs the real `ps`; every
    // later call fails, like a probe that stalls or breaks under load.
    const shimDir = mkdtempSync(join(tmpdir(), "sandcrew-api-flaky-ps-"));
    t.after(() => rmSync(shimDir, { recursive: true, force: true }));
    const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
    const state = join(shimDir, "called");
    writeStub(
      join(shimDir, "ps"),
      `if [ ! -e "${state}" ]; then : > "${state}"; exec ${realPs} "$@"; fi\nexit 1`,
    );
    const { file: pidsFile, stopFile } = descendantPidsFile(t);
    const goDir = fakeGo(t, failingBuildScript);
    const started = performance.now();
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        PIDS_FILE: pidsFile,
        FIXTURE_STOP: stopFile,
        PATH: [shimDir, goDir, process.env.PATH].join(delimiter),
      },
      goDir,
    });

    // The build status survives, the probe failure is reported and the build
    // descendant is gone before the build directory is removed.
    assert.equal(code, 37, output);
    assert.ok(failureRecords(output).length > 0, output);
    const pid = descendantPid(pidsFile);
    assert.ok(pid > 1, "the fake build did not publish its descendant");
    assert.equal(
      runningPids([pid]).length > 0,
      false,
      "a build descendant survived the launcher",
    );
    assert.deepEqual(
      readdirSync(tmp),
      [],
      "the build directory was not removed",
    );
    assert.ok(
      performance.now() - started < CleanupTimeout,
      "the bounded shutdown took too long",
    );
  },
);

// A `ps` shim for the group wait after a forced stop. Its first call (the
// prerequisite check) and the rows of real processes come from the real `ps`.
// Once the fake build has published its process group, every later listing
// also reports one extra non-zombie member of that group (state `D`, as for a
// process in uninterruptible sleep that SIGKILL has not ended yet) for the
// first `liveListings` listings, or for all of them when it is null.
function fakePsReportingLiveMember(t, { liveListings }) {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-live-ps-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
  const groupFile = join(dir, "group");
  const calls = join(dir, "called");
  const limit = liveListings === null ? "" : `&& [ "$n" -le ${liveListings} ]`;
  writeStub(
    join(dir, "ps"),
    [
      `if [ ! -e "${calls}" ]; then : > "${calls}"; exec ${realPs} "$@"; fi`,
      `${realPs} "$@"`,
      `if [ -s "${groupFile}" ]; then`,
      `  echo x >> "${calls}"; n=$(wc -l < "${calls}")`,
      `  if :${limit}; then echo "2147483646 $(cat "${groupFile}") D"; fi`,
      "fi",
      "",
    ].join("\n"),
  );
  return { psDir: dir, groupFile, realPs };
}

// A fake `go` whose build succeeds, writes a server that records that it ran
// and publishes the process group of the build.
function fakeGoPublishingGroup(t) {
  const dir = fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      'mv "${0%/*}/server" "$out" || exit 1',
      '"$REAL_PS" -o pgid= -p $$ | tr -d " " > "$GROUP_FILE"',
      "exit 0",
    ].join("\n"),
  );
  // Until macOS no longer checks new executables on first launch, prepare
  // the server with the other stubs before timing process group cleanup.
  writeStub(join(dir, "server"), ': > "$SERVER_MARKER"');
  return dir;
}

const liveGroupRecords = (output) =>
  output
    .split("\n")
    .filter((line) => line.includes("sandcrew_api_dev_group_still_live"));

test(
  "a group that stays live after SIGKILL ends the launcher with a failure and keeps the build directory",
  { skip, timeout: Timeout },
  async (t) => {
    const { psDir, groupFile, realPs } = fakePsReportingLiveMember(t, {
      liveListings: null,
    });
    const markerDir = mkdtempSync(join(tmpdir(), "sandcrew-api-server-ran-"));
    t.after(() => rmSync(markerDir, { recursive: true, force: true }));
    const serverMarker = join(markerDir, "ran");
    const goDir = fakeGoPublishingGroup(t);
    const started = performance.now();
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        GROUP_FILE: groupFile,
        REAL_PS: realPs,
        SERVER_MARKER: serverMarker,
        PATH: [psDir, goDir, process.env.PATH].join(delimiter),
      },
      goDir,
    });
    const elapsed = performance.now() - started;

    // The wait ends at its five-second deadline with one structured failure
    // record instead of the build's own status or a stop status.
    assert.equal(code, 1, output);
    const records = liveGroupRecords(output);
    assert.equal(records.length, 1, output);
    const record = JSON.parse(records[0]);
    assert.equal(record.phase, "build");
    assert.equal(
      record.processGroupId,
      Number(readFileSync(groupFile, "utf8")),
    );
    assert.ok(elapsed >= 4_500, `the wait ended early after ${elapsed} ms`);
    assert.ok(elapsed < CleanupTimeout, `the wait took ${elapsed} ms`);
    // The group is not reported stopped: no server phase ran and the build
    // output named in the record is still in place.
    assert.equal(existsSync(serverMarker), false, "the server started");
    assert.deepEqual(readdirSync(tmp), [record.buildDir.split("/").pop()]);
    assert.equal(existsSync(record.buildDir), true);
    assert.deepEqual(failureRecords(output), [], output);
  },
);

test(
  "a group that becomes empty after a delay is waited for and then cleaned up",
  { skip, timeout: Timeout },
  async (t) => {
    // The member leaves after about one second of listings.
    const { psDir, groupFile, realPs } = fakePsReportingLiveMember(t, {
      liveListings: 10,
    });
    const markerDir = mkdtempSync(join(tmpdir(), "sandcrew-api-server-ran-"));
    t.after(() => rmSync(markerDir, { recursive: true, force: true }));
    const serverMarker = join(markerDir, "ran");
    const goDir = fakeGoPublishingGroup(t);
    const started = performance.now();
    const { code, output, tmp } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        GROUP_FILE: groupFile,
        REAL_PS: realPs,
        SERVER_MARKER: serverMarker,
        PATH: [psDir, goDir, process.env.PATH].join(delimiter),
      },
      goDir,
    });
    const elapsed = performance.now() - started;

    assert.equal(code, 0, output);
    assert.deepEqual(liveGroupRecords(output), [], output);
    assert.ok(elapsed >= 1_000, `the launcher did not wait: ${elapsed} ms`);
    assert.ok(elapsed < 4_500, `the wait took ${elapsed} ms`);
    // Cleanup and the next phase are unchanged once the group is empty.
    assert.equal(existsSync(serverMarker), true, "the server did not start");
    assert.deepEqual(readdirSync(tmp), [], "the build directory stayed");
  },
);

// A `ps` whose listings start to fail once `failFile` exists. The launcher's
// prerequisite check runs before that, with the real `ps`.
function fakePsFailingAfter(t) {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-failing-ps-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
  const failFile = join(dir, "fail");
  writeStub(
    join(dir, "ps"),
    `if [ -e "${failFile}" ]; then exit 1; fi\nexec ${realPs} "$@"\n`,
  );
  return { psDir: dir, failFile };
}

// No test can keep a real process group alive through SIGKILL, so this preload
// replaces the coordinator's group SIGKILL: it either reports success while the
// group stays in place or fails with EPERM. The supervisors keep the real call.
function groupKillFault(t, fault) {
  const dir = mkdtempSync(join(tmpdir(), "sandcrew-api-group-kill-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const preload = join(dir, "preload.mjs");
  const calls = join(dir, "calls");
  writeFileSync(
    preload,
    `import { appendFileSync } from "node:fs";
if (process.argv[2] === "--coordinate") {
  const kill = process.kill.bind(process);
  process.kill = (pid, signal) => {
    if (pid >= 0 || signal !== "SIGKILL") return kill(pid, signal);
    appendFileSync(${JSON.stringify(calls)}, "x");
    if (${JSON.stringify(fault)} === "denied") {
      throw Object.assign(new Error("kill EPERM"), { code: "EPERM" });
    }
    return true;
  };
}
`,
  );
  return {
    nodeOptions: [
      process.env.NODE_OPTIONS,
      `--import=${pathToFileURL(preload).href}`,
    ]
      .filter(Boolean)
      .join(" "),
    calls: () => (existsSync(calls) ? readFileSync(calls, "utf8").length : 0),
  };
}

const unconfirmedGroupRecords = (output) =>
  output
    .split("\n")
    .filter((line) =>
      line.includes('"event":"sandcrew_api_dev_group_exit_unconfirmed"'),
    );

function assertUnconfirmedStop({ output, tmp }, phase) {
  const records = unconfirmedGroupRecords(output);
  assert.equal(records.length, 1, output);
  const record = JSON.parse(records[0]);
  assert.equal(record.phase, phase);
  assert.ok(record.processGroupId > 1, output);
  assert.deepEqual(readdirSync(tmp), [record.buildDir.split("/").pop()]);
}

test(
  "a failed ps and an expired fallback wait start no server and keep the build directory",
  { skip, timeout: Timeout },
  async (t) => {
    const { psDir, failFile } = fakePsFailingAfter(t);
    const fault = groupKillFault(t, "ignored");
    const markerDir = mkdtempSync(join(tmpdir(), "sandcrew-api-server-ran-"));
    t.after(() => rmSync(markerDir, { recursive: true, force: true }));
    const serverMarker = join(markerDir, "ran");
    // The build succeeds, and every later listing fails.
    const goDir = fakeGo(
      t,
      [
        'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
        `cat > "$out" <<'SERVER'\n#!/bin/sh\n: > "$SERVER_MARKER"\nSERVER`,
        'chmod 755 "$out"',
        ': > "$PS_FAIL_FILE"',
        "exit 0",
      ].join("\n"),
    );
    const started = performance.now();
    const run = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        NODE_OPTIONS: fault.nodeOptions,
        PS_FAIL_FILE: failFile,
        SERVER_MARKER: serverMarker,
        PATH: [psDir, goDir, process.env.PATH].join(delimiter),
      },
      goDir,
    });
    const elapsed = performance.now() - started;

    assert.equal(run.code, 1, run.output);
    assert.ok(fault.calls() > 1, "the fallback did not repeat its signal");
    assert.ok(elapsed >= 4_500, `the wait ended early after ${elapsed} ms`);
    assert.ok(elapsed < CleanupTimeout, `the wait took ${elapsed} ms`);
    assert.equal(existsSync(serverMarker), false, "the server started");
    assertUnconfirmedStop(run, "build");
  },
);

test(
  "a failed group signal during server shutdown keeps the build directory",
  { skip, timeout: Timeout },
  async (t) => {
    const { psDir, failFile } = fakePsFailingAfter(t);
    const fault = groupKillFault(t, "denied");
    // The server makes later listings fail, then drains on SIGTERM.
    const goDir = fakeGo(
      t,
      [
        'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
        `cat > "$out" <<'SERVER'\n#!/bin/sh\ntrap 'exit 0' TERM\n: > "$PS_FAIL_FILE"\necho server-ready\nsleep 30 &\nwait\nSERVER`,
        'chmod 755 "$out"',
      ].join("\n"),
    );
    const tmp = mkdtempSync(join(tmpdir(), "sandcrew-api-dev-test-"));
    const env = {
      ...process.env,
      DATABASE_URL: "postgres://launcher-test",
      NODE_OPTIONS: fault.nodeOptions,
      PS_FAIL_FILE: failFile,
      PATH: [psDir, goDir, process.env.PATH].join(delimiter),
      TMPDIR: tmp,
    };
    const run = start(t, env, tmp);
    const ready = new Promise((resolveReady) => {
      run.child.stdout.on("data", () => {
        if (run.output().includes("server-ready")) resolveReady(true);
      });
    });
    assert.equal(
      await Promise.race([ready, run.closed.then(() => false)]),
      true,
      run.output(),
    );
    run.child.kill("SIGTERM");
    const { code } = await run.closed;

    // The failure replaces the stop status 143.
    assert.equal(code, 1, run.output());
    assert.ok(fault.calls() > 0, "the group signal was not attempted");
    assertUnconfirmedStop({ output: run.output(), tmp }, "server");
  },
);

test("relative temporary directories follow the invoking directory", () => {
  const env = resolveChildEnv({ TMPDIR: "one", TEMP: "two", TMP: "three" });
  assert.equal(env.TMPDIR, resolve("one"));
  assert.equal(env.TEMP, resolve("two"));
  assert.equal(env.TMP, resolve("three"));
});

test(
  "Ctrl-C drains the server once and removes the build",
  { skip, timeout: Timeout },
  async (t) => {
    const goDir = fakeGo(
      t,
      `while [ "$1" != "-o" ]; do shift; done
cat > "$2" <<'PROGRAM'
#!/bin/sh
exec "$FIXTURE_NODE" -e '
process.on("SIGINT", () => {
  console.log("server-interrupted");
  setTimeout(() => { console.log("server-drained"); process.exit(0); }, 30);
});
console.log("server-ready");
setInterval(() => {}, 1000);
'
PROGRAM
chmod 755 "$2"`,
    );
    const tmp = mkdtempSync(join(tmpdir(), "sandcrew-api-int-"));
    const run = start(
      t,
      {
        ...process.env,
        DATABASE_URL: "fixture",
        PATH: goDir + delimiter + process.env.PATH,
        TMPDIR: tmp,
        FIXTURE_NODE: process.execPath,
      },
      tmp,
    );
    const deadline = performance.now() + 30000;
    while (!run.output().includes("server-ready")) {
      assert.ok(
        run.child.exitCode === null && performance.now() < deadline,
        run.output(),
      );
      await delay(20);
    }
    run.child.kill("SIGINT");
    assert.equal((await run.closed).code, 130, run.output());
    assert.equal(run.output().match(/server-interrupted/g)?.length, 1);
    assert.match(run.output(), /server-drained/);
    assert.deepEqual(readdirSync(tmp), []);
  },
);

test("Fly routes sandcrew to the packaged h2c server", () => {
  const { deploy } = JSON.parse(
    readFileSync(new URL("../package.json", import.meta.url), "utf8"),
  );
  assert.equal(deploy.target, "fly");
  assert.equal(deploy.hostname, "sandcrew.api.delino.io");
  assert.equal(deploy.upstreamProtocol ?? "http1", "h2c");
  const image = readFileSync(new URL("../Dockerfile", import.meta.url), "utf8");
  assert.ok(image.includes(`ENTRYPOINT ["/usr/local/bin/${deploy.service}"]`));
});
