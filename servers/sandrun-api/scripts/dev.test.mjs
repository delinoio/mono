// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFile, execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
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
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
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
const ProductionOrigin = "https://sandrun.delino.io";
const DefaultCorsOrigins = [
  ProductionOrigin,
  "http://127.0.0.1:13400",
  "https://sandrun.delino.localhost",
  "http://sandrun.delino.localhost",
].join(",");

const DefaultSettings = {
  ALLOW_DIRECT_CLIENT_ADDRESS: "true",
  CORS_ORIGINS: DefaultCorsOrigins,
  METRICS_ADDR: "127.0.0.1:19400",
};

for (const [label, spelling] of [
  ["uppercase", (name) => name],
  ["lowercase", (name) => name.toLowerCase()],
  ["mixed case", (name) => name[0] + name.slice(1).toLowerCase()],
]) {
  test(`Windows preserves explicit ${label} settings`, () => {
    const env = Object.freeze({
      [spelling("ALLOW_DIRECT_CLIENT_ADDRESS")]: " false ",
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
        allow_direct_client_address: "true",
        ALLOW_DIRECT_CLIENT_ADDRESS: "false",
        Cors_Origins: "https://b.example",
        CORS_ORIGINS: "",
        cors_origins: "https://a.example",
        METRICS_ADDR: "\t",
        metrics_addr: "\u00a0",
      },
      "win32",
    ),
    {
      ALLOW_DIRECT_CLIENT_ADDRESS: "false",
      Cors_Origins: "https://b.example",
      metrics_addr: "\u00a0",
    },
  );
});

test("POSIX keeps differently cased settings distinct", () => {
  const env = {
    allow_direct_client_address: "false",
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
  assert.match(run.output(), /sandrun_api_dev_skipped/);
});

function readPids(file) {
  if (!existsSync(file)) return [];
  return readFileSync(file, "utf8")
    .trim()
    .split(/\s+/)
    .map(Number)
    .filter((pid) => Number.isInteger(pid) && pid > 1);
}

// The inspection runs synchronously on the test thread, so a stalled `ps`
// would also stop the timers and cleanup that must still run. Bound every
// call and report the stall as a diagnostic failure instead of hanging.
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

// Fixture teardown must never signal a PID taken from a file: the recorded
// process may have exited and its number may belong to an unrelated process by
// now. Fixture scripts instead poll a private stop marker (and carry a short
// self-exit deadline), so teardown creates the marker, observes with `observe`
// and reports what is still running without sending any signal.
async function stopFixture({
  stopFile,
  pids,
  observe = runningPids,
  timeout = 5_000,
}) {
  writeFileSync(stopFile, "");
  const deadline = performance.now() + timeout;
  let running = pids.length ? observe(pids) : [];
  while (running.length && performance.now() < deadline) {
    await delay(25);
    running = observe(pids);
  }
  return running;
}

test("fixture teardown observes recorded PIDs without signalling them", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandrun-api-stop-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const stopFile = join(dir, "stop");
  // Stub the observation to report a reassigned PID that stays alive.
  const reassigned = process.pid;
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const observe = t.mock.fn(() => [reassigned]);

  const running = await stopFixture({
    stopFile,
    pids: [reassigned],
    observe,
    timeout: 100,
  });

  assert.deepEqual(running, [reassigned]);
  assert.ok(observe.mock.callCount() > 0);
  assert.equal(existsSync(stopFile), true, "the stop marker was not written");
  assert.equal(kill.mock.callCount(), 0);
});

test(
  "a stalled ps probe fails within its deadline and teardown still writes its stop marker",
  { skip, timeout: Timeout },
  async (t) => {
    // A PATH-shadowed `ps` that never answers. The `exec` makes the sleeper
    // the process that the probe timeout kills, so no real process is
    // signalled and nothing is left behind.
    const dir = mkdtempSync(join(tmpdir(), "sandrun-api-stalled-ps-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    writeFileSync(join(dir, "ps"), "#!/bin/sh\nexec sleep 30\n");
    chmodSync(join(dir, "ps"), 0o755);
    const stalled = {
      env: { ...process.env, PATH: dir + delimiter + process.env.PATH },
      timeout: 200,
    };
    const stopFile = join(dir, "stop");

    const started = performance.now();
    assert.throws(
      () => runningPids([process.pid], stalled),
      (error) => {
        assert.match(
          error.message,
          /^ps -o pid=,stat= -p \d+ did not answer within 200 ms$/,
        );
        assert.equal(error.cause.code, "ETIMEDOUT");
        return true;
      },
    );
    // Teardown writes its marker before it observes, so the fixture processes
    // can still leave when the observation fails, and the failure propagates.
    await assert.rejects(
      stopFixture({
        stopFile,
        pids: [process.pid],
        observe: (pids) => runningPids(pids, stalled),
      }),
      /did not answer within 200 ms/,
    );
    assert.equal(existsSync(stopFile), true, "the stop marker was not written");
    assert.ok(
      performance.now() - started < 5_000,
      "the stalled probe was not bounded by its deadline",
    );
  },
);

const TimeoutProbe = "stalled launcher fixture";
const ProbeTimeout = 3_000;
const probeDir = process.env.SANDRUN_LAUNCHER_TIMEOUT_PROBE;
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
      const dir = mkdtempSync(join(tmpdir(), "sandrun-api-timeout-probe-"));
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
                SANDRUN_LAUNCHER_TIMEOUT_PROBE: dir,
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
        const deadline = performance.now() + 1_000;
        let running = runningPids(pids);
        while (running.length && performance.now() < deadline) {
          await delay(25);
          running = runningPids(pids);
        }
        assert.deepEqual(running, [], "fixture processes survived the timeout");
        assert.equal(
          existsSync(buildTmp),
          false,
          "fixture build directory survived",
        );
      } finally {
        // Ask the fixture processes to leave and wait for them by observation
        // only; recorded PIDs are never signalled.
        try {
          const survivors = await stopFixture({
            stopFile: fixtureStop,
            pids: getPids(),
          });
          if (survivors.length) {
            t.diagnostic(`fixture processes still running: ${survivors}`);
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
  const dir = mkdtempSync(join(tmpdir(), "sandrun-api-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, "go");
  writeFileSync(file, `#!/bin/sh\n${script}\n`);
  chmodSync(file, 0o755);
  return dir;
}

// A fake `go` whose "build" writes a program that prints the variables it
// received and exits.
function fakeGoBuildingEnvPrinter(t) {
  // A shebang cannot preserve spaces in the Node executable path.
  const program = `#!/bin/sh
exec "$FIXTURE_NODE" - <<'JS'
console.log(JSON.stringify({ event: "env", database: process.env.DATABASE_URL, cors: process.env.CORS_ORIGINS, direct: process.env.ALLOW_DIRECT_CLIENT_ADDRESS, metrics: process.env.METRICS_ADDR }));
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
  const tmp = mkdtempSync(join(tmpdir(), "sandrun-api-dev-test-"));
  const childEnv = {
    ...process.env,
    PATH: `${goDir}${delimiter}${process.env.PATH}`,
    TMPDIR: tmp,
    FIXTURE_NODE: process.execPath,
  };
  delete childEnv.DATABASE_URL;
  delete childEnv.CORS_ORIGINS;
  delete childEnv.ALLOW_DIRECT_CLIENT_ADDRESS;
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
      assert.match(output, /sandrun_api_dev_skipped/);
      assert.deepEqual(readdirSync(tmp), [], "a build directory was created");
    },
  );

  test(
    `CORS_ORIGINS, ALLOW_DIRECT_CLIENT_ADDRESS and METRICS_ADDR that are ${label} use the defaults`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          ALLOW_DIRECT_CLIENT_ADDRESS: value,
          METRICS_ADDR: value,
        },
        goDir: fakeGoBuildingEnvPrinter(t),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        database: "postgres://launcher-test",
        cors: DefaultCorsOrigins,
        direct: "true",
        metrics: "127.0.0.1:19400",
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
      assert.doesNotMatch(output, /sandrun_api_dev_skipped/);
      assert.equal(envRecord(output).database, value);
    },
  );

  test(
    `CORS_ORIGINS, ALLOW_DIRECT_CLIENT_ADDRESS and METRICS_ADDR that are only ${label} reach the child unchanged`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          ALLOW_DIRECT_CLIENT_ADDRESS: value,
          METRICS_ADDR: value,
        },
        goDir: fakeGoBuildingEnvPrinter(t),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        database: "postgres://launcher-test",
        cors: value,
        direct: value,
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
      direct: "true",
      metrics: "127.0.0.1:19400",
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
        ALLOW_DIRECT_CLIENT_ADDRESS: " false ",
        METRICS_ADDR: " 127.0.0.1:9999 ",
      },
      goDir: fakeGoBuildingEnvPrinter(t),
    });

    assert.equal(code, 0, output);
    assert.deepEqual(envRecord(output), {
      event: "env",
      database: " postgres://launcher-test ",
      cors: " https://a.example ",
      direct: " false ",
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
  observe = runningPids,
  timeout,
}) {
  try {
    const survivors = await stopFixture({
      stopFile,
      pids: readPids(file),
      observe,
      timeout,
    });
    if (survivors.length) {
      diagnostic(`fixture processes still running: ${survivors}`);
    }
  } catch (error) {
    diagnostic(`fixture teardown could not observe: ${error.message}`);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

function descendantPidsFile(t) {
  const dir = mkdtempSync(join(tmpdir(), "sandrun-api-drain-"));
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
  const dir = mkdtempSync(join(tmpdir(), "sandrun-api-drain-stub-"));
  const file = join(dir, "pids");
  const stopFile = join(dir, "stop");
  // A PID that stays alive after the stop marker, as if it were reassigned.
  const reassigned = process.pid;
  writeFileSync(file, `${reassigned}\n`);
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const observe = t.mock.fn(() => [reassigned]);
  const diagnostic = t.mock.fn();

  await stopDescendants({
    dir,
    file,
    stopFile,
    diagnostic,
    observe,
    timeout: 100,
  });

  assert.ok(observe.mock.callCount() > 0);
  assert.equal(kill.mock.callCount(), 0);
  assert.match(diagnostic.mock.calls[0].arguments[0], /still running/);
  assert.equal(existsSync(dir), false, "the fixture directory survived");
});

test("drain teardown with no PID file signals nothing and still cleans up", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "sandrun-api-drain-stub-"));
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const observe = t.mock.fn(() => []);
  const diagnostic = t.mock.fn();

  await stopDescendants({
    dir,
    file: join(dir, "missing"),
    stopFile: join(dir, "stop"),
    diagnostic,
    observe,
  });

  assert.equal(observe.mock.callCount(), 0);
  assert.equal(kill.mock.callCount(), 0);
  assert.equal(diagnostic.mock.callCount(), 0);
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
  output.split("\n").filter((line) => line.includes("sandrun_api_dev_failed"));

test(
  "a missing ps stops the launcher with one prerequisite diagnostic before any phase starts",
  { skip, timeout: Timeout },
  async (t) => {
    const marker = join(
      mkdtempSync(join(tmpdir(), "sandrun-api-go-ran-")),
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
      .filter((line) => line.includes("sandrun_api_dev_prerequisite_missing"));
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
    const shimDir = mkdtempSync(join(tmpdir(), "sandrun-api-flaky-ps-"));
    t.after(() => rmSync(shimDir, { recursive: true, force: true }));
    const realPs = ["/bin/ps", "/usr/bin/ps"].find((file) => existsSync(file));
    const state = join(shimDir, "called");
    writeFileSync(
      join(shimDir, "ps"),
      `#!/bin/sh\nif [ ! -e "${state}" ]; then : > "${state}"; exec ${realPs} "$@"; fi\nexit 1\n`,
    );
    chmodSync(join(shimDir, "ps"), 0o755);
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
