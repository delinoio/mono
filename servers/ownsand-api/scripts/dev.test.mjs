// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFile, execFileSync, spawn, spawnSync } from "node:child_process";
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
import { delimiter, join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import test from "node:test";

// These tests start the real launcher without a database. The test that runs
// the real server through the launcher needs Postgres and owns a generated
// database, so it is a Go test:
// TestLauncherForwardsSIGTERMToServerOnGeneratedDatabase in
// ../cmd/ownsand-api/launcher_signal_test.go.
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const Timeout = 120_000;
// Allow the POSIX supervisor's five-second grace period plus time for stdio.
const TeardownTimeout = 10_000;
// The tests that put a fake `go` first on PATH run a POSIX shell script, so
// Windows is skipped like the accounts-api launcher tests.
const skip = process.platform === "win32";
const ProductionOrigin = "https://ownsand.delino.io";
const DefaultCorsOrigins = [
  ProductionOrigin,
  "http://127.0.0.1:13300",
  "https://ownsand.delino.localhost",
  "http://ownsand.delino.localhost",
].join(",");

// `wrapper` is a command that starts the launcher as its last arguments.
function start(t, env, scratch, { wrapper } = {}) {
  const command = wrapper ?? [];
  const child = spawn(
    command[0] ?? process.execPath,
    [...command.slice(1), ...(wrapper ? [process.execPath] : []), launcher],
    {
      env,
      stdio: ["ignore", "pipe", "pipe"],
      shell: false,
    },
  );
  let output = "";
  child.stdout.on("data", (d) => (output += d));
  child.stderr.on("data", (d) => (output += d));
  child.on("error", (error) => (output += `${error}\n`));
  const closed = new Promise((resolve) => {
    child.once("close", (code, signal) => resolve({ code, signal }));
  });
  t.after(async () => {
    let timer;
    try {
      if (child.pid && child.exitCode === null && child.signalCode === null) {
        // The launcher holds the supervisor's lifetime channel. Killing the
        // launcher makes the POSIX supervisor stop the whole phase group.
        child.kill("SIGKILL");
      }
      const deadline = new Promise((_, reject) => {
        timer = setTimeout(() => {
          const error = new Error(
            `launcher output did not close within ${TeardownTimeout}ms\n${output}`,
          );
          // Node reports the test timeout in preference to a teardown error.
          t.diagnostic(error.message);
          reject(error);
        }, TeardownTimeout);
      });
      // The close event waits for both process exit and inherited output pipes.
      await Promise.race([closed, deadline]);
    } finally {
      clearTimeout(timer);
      // A pipe that stays open past the deadline must not keep Node running.
      child.stdout.destroy();
      child.stderr.destroy();
      child.unref();
    }
    // Retain scratch if the deadline expired before the child closed.
    if (scratch) rmSync(scratch, { recursive: true, force: true });
  });
  return { child, closed, output: () => output };
}

// Returns a copy of env without DATABASE_URL. Windows looks up environment
// variables without regard to case, so a child there would still see a key such
// as Database_Url; POSIX is case-sensitive, so only the exact key is removed.
function withoutDatabaseURL(env, platform = process.platform) {
  const result = { ...env };
  for (const key of Object.keys(result)) {
    const name = platform === "win32" ? key.toUpperCase() : key;
    if (name === "DATABASE_URL") delete result[key];
  }
  return result;
}

test("withoutDatabaseURL removes every case variant on win32", () => {
  const env = {
    DATABASE_URL: "a",
    Database_Url: "b",
    database_url: "c",
    PATH: "p",
    DATABASE_URL_READ: "d",
  };
  assert.deepEqual(withoutDatabaseURL(env, "win32"), {
    PATH: "p",
    DATABASE_URL_READ: "d",
  });
});

test("withoutDatabaseURL removes only the exact key on POSIX", () => {
  const env = {
    DATABASE_URL: "a",
    Database_Url: "b",
    database_url: "c",
    PATH: "p",
  };
  for (const platform of ["linux", "darwin"]) {
    assert.deepEqual(withoutDatabaseURL(env, platform), {
      Database_Url: "b",
      database_url: "c",
      PATH: "p",
    });
  }
});

test("withoutDatabaseURL does not modify its input", () => {
  const env = { Database_Url: "b" };
  withoutDatabaseURL(env, "win32");
  assert.deepEqual(env, { Database_Url: "b" });
});

test("skips without DATABASE_URL", { timeout: Timeout }, async (t) => {
  const env = withoutDatabaseURL(process.env);
  const run = start(t, env);
  const { code } = await run.closed;
  assert.equal(code, 0, run.output());
  assert.match(run.output(), /ownsand_api_dev_skipped/);
});

// A fake `go` whose "build" writes a program that prints the variables it
// received and exits.
function envPrinterBuildScript() {
  const program = `#!/bin/sh
exec "$FIXTURE_NODE" - <<'SERVER_JS'
console.log(JSON.stringify({ event: "env", cors: process.env.CORS_ORIGINS, direct: process.env.ALLOW_DIRECT_CLIENT_ADDRESS, database: process.env.DATABASE_URL }));
SERVER_JS
`;
  return [
    'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
    `cat > "$out" <<'PROGRAM'\n${program}PROGRAM`,
    'chmod 755 "$out"',
  ].join("\n");
}

// Runs the launcher with a test-owned TMPDIR, so a build directory is visible.
function startWithFakeGo(t, { env, goScript, wrapper }) {
  const scratch = mkdtempSync(join(tmpdir(), "ownsand-api-dev-test-"));
  const tmp = join(scratch, "builds");
  const go = join(scratch, "go");
  try {
    mkdirSync(tmp);
    writeFileSync(go, `#!/bin/sh\n${goScript}\n`, { mode: 0o755 });
    const childEnv = {
      ...withoutDatabaseURL(process.env),
      FIXTURE_NODE: process.execPath,
      PATH: `${scratch}${delimiter}${process.env.PATH}`,
      TMPDIR: tmp,
    };
    delete childEnv.CORS_ORIGINS;
    delete childEnv.ALLOW_DIRECT_CLIENT_ADDRESS;
    Object.assign(childEnv, env);
    return { ...start(t, childEnv, scratch, { wrapper }), tmp };
  } catch (error) {
    rmSync(scratch, { recursive: true, force: true });
    throw error;
  }
}

async function runLauncher(t, options) {
  const run = startWithFakeGo(t, options);
  const { code } = await run.closed;
  return { code, output: run.output(), tmp: run.tmp };
}

// The one-shot synchronous inspection of a process that the launcher already
// ended. Bound it so that a stalled `ps` fails the test instead of hanging or
// reading as "nothing is running". Observations that must not block the test
// thread use `observeExit` below.
const PsTimeout = 10_000;

function runningPids(pids, { env = process.env, timeout = PsTimeout } = {}) {
  if (pids.length === 0) return [];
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
        // Orphaned zombies have exited and hold no output pipes.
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

const TimeoutProbe = "stalled launcher fixture";
const ProbeTimeout = 3_000;
// The records of the timeout fixture. The inner test writes the launcher's pid;
// the fake build writes the rest. The first one names the stop marker.
const TimeoutRecords = Object.freeze(["fixture-pids", "launcher-pid"]);
const probeDir = process.env.OWNSAND_LAUNCHER_TIMEOUT_PROBE;

if (probeDir) {
  test(TimeoutProbe, { skip, timeout: ProbeTimeout }, async (t) => {
    const run = startWithFakeGo(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        PIDS_FILE: join(probeDir, TimeoutRecords[0]),
      },
      goScript: [
        // Both processes keep their inherited output pipes open through SIGTERM.
        "trap '' TERM",
        `(${descendantLoop}) &`,
        'printf "%s %s %s\\n" "$PPID" "$$" "$!" > "$PIDS_FILE.tmp"',
        'mv "$PIDS_FILE.tmp" "$PIDS_FILE"',
        "wait",
        // Only the stop control ends the wait. Fail the build so that a
        // launcher that is still alive starts no server.
        "exit 1",
      ].join("\n"),
    });
    writeFileSync(join(probeDir, "launcher-pid"), String(run.child.pid));
    await run.closed;
  });
} else {
  test(
    "a fixture timeout stops the launcher and removes its scratch directory",
    { skip, timeout: Timeout },
    async (t) => {
      const fixture = createDescendantFixture({
        prefix: "ownsand-api-timeout-probe-",
        recordNames: TimeoutRecords,
      });
      const { dir } = fixture;
      const env = {
        ...process.env,
        OWNSAND_LAUNCHER_TIMEOUT_PROBE: dir,
        TMPDIR: dir,
      };
      // The subprocess must report its timeout through its own TAP reporter.
      delete env.NODE_TEST_CONTEXT;
      try {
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
              env,
              timeout: ProbeTimeout + TeardownTimeout + 10_000,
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
        const pids = fixture.pids();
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
        assert.deepEqual(
          readdirSync(dir).sort(),
          [...TimeoutRecords],
          "fixture scratch directory survived the timeout",
        );
        // Every recorded process exited, so the teardown has nothing to stop.
        fixture.confirmStopped();
      } finally {
        // The outer deadline can stop the test subprocess even if the fixture
        // leaks. The recorded numbers are observations, not ownership: the
        // teardown asks the fake build to leave through its stop marker and
        // removes the directory, and it never signals.
        const survivors = await fixture.teardown();
        if (survivors.length) {
          t.diagnostic(`fixture processes still running: ${survivors}`);
        }
      }
    },
  );
}

// Windows is skipped because `runningPids` needs a POSIX `ps` with `-o`: Windows
// has no `ps`, and the one that Git for Windows adds rejects that option. Remove
// the skip when the inspection no longer depends on POSIX `ps`.
test(
  "the synchronous inspection still reports live, gone and zombie processes",
  { skip },
  () => {
    const gone = spawnSync(process.execPath, ["-e", ""]).pid;
    assert.deepEqual(runningPids([]), []);
    assert.deepEqual(runningPids([process.pid]), [process.pid]);
    assert.deepEqual(runningPids([gone]), []);
    assert.deepEqual(runningPids([gone, process.pid]), [process.pid]);
  },
);

// PATH-shadowed `ps` programs for the inspection tests. Each test gets its own
// directory; the programs start no process that outlives the test, except the
// short `sleep` of the slow stub.
function psStub(t, prefix, script) {
  const dir = mkdtempSync(join(tmpdir(), `${prefix}-ps-`));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, "ps"), `#!/bin/sh\n${script}\n`, { mode: 0o755 });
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
    const { env } = psStub(
      t,
      "ownsand-api",
      `sleep 0.35\necho "${ProbePid} S"`,
    );
    let queuedTimerFired = false;
    setTimeout(() => (queuedTimerFired = true), 40);

    const started = performance.now();
    const result = await observeExit([ProbePid], {
      budgetMs: 100,
      probe: (pids, options) => inspectPids(pids, { ...options, env }),
    });
    const elapsed = performance.now() - started;

    assert.deepEqual(result, { running: [], unverified: [ProbePid] });
    assert.ok(
      elapsed < 100 + ProbeSlackMs,
      `the observation took ${elapsed} ms`,
    );
    assert.ok(elapsed < 350, "the observation waited for the slow ps");
    assert.equal(queuedTimerFired, true, "the test thread was blocked");
  },
);

test(
  "a retry gets the time that is left, and a stalled retry reports the process as unverified",
  { skip, timeout: Timeout },
  async (t) => {
    // The first call reports a live process at once; every later call stalls.
    const counter = mkdtempSync(join(tmpdir(), "ownsand-api-ps-count-"));
    t.after(() => rmSync(counter, { recursive: true, force: true }));
    const { env } = psStub(
      t,
      "ownsand-api",
      `if [ ! -e "${counter}/first" ]; then : > "${counter}/first"; echo "${ProbePid} S"; exit 0; fi\nexec sleep 30`,
    );
    const budgetMs = 400;
    const calls = [];
    const origin = performance.now();

    const result = await observeExit([ProbePid], {
      budgetMs,
      probe: (pids, options) => {
        calls.push({ at: performance.now() - origin, ...options });
        return inspectPids(pids, { ...options, env });
      },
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
      const { env } = psStub(t, "ownsand-api", script);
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
    const { env } = psStub(t, "ownsand-api", "exec sleep 30");

    const started = performance.now();
    const result = await observeExit([process.pid], {
      budgetMs: 200,
      probe: (pids, options) => inspectPids(pids, { ...options, env }),
    });

    assert.deepEqual(result, { running: [], unverified: [process.pid] });
    assert.throws(
      () => assertExited(result, "fixture processes survived"),
      /could not be verified/,
    );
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

const envRecord = (output) =>
  JSON.parse(output.split("\n").find((line) => line.includes('"event":"env"')));

for (const [label, value] of [
  ["empty", ""],
  ["white space", "   "],
]) {
  test(
    `DATABASE_URL that is ${label} skips and starts no build`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output, tmp } = await runLauncher(t, {
        env: { DATABASE_URL: value },
        // A build would fail with this status; the launcher must not run it.
        goScript: "exit 3",
      });

      assert.equal(code, 0, output);
      assert.match(output, /ownsand_api_dev_skipped/);
      assert.deepEqual(readdirSync(tmp), [], "a build directory was created");
    },
  );

  test(
    `CORS_ORIGINS and ALLOW_DIRECT_CLIENT_ADDRESS that are ${label} use the defaults`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          ALLOW_DIRECT_CLIENT_ADDRESS: value,
        },
        goScript: envPrinterBuildScript(),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        cors: DefaultCorsOrigins,
        direct: "true",
        database: "postgres://launcher-test",
      });
    },
  );
}

// The server removes only ASCII white space, so Unicode white space is a value,
// not an unset variable. The launcher must neither skip nor replace it.
for (const [label, value] of [
  ["U+00A0", "\u00a0"],
  ["U+3000", "\u3000"],
]) {
  test(
    `DATABASE_URL that is only ${label} is set and starts the build`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: { DATABASE_URL: value },
        goScript: envPrinterBuildScript(),
      });

      assert.equal(code, 0, output);
      assert.doesNotMatch(output, /ownsand_api_dev_skipped/);
      assert.equal(envRecord(output).database, value);
    },
  );

  test(
    `CORS_ORIGINS and ALLOW_DIRECT_CLIENT_ADDRESS that are only ${label} pass through unchanged`,
    { skip, timeout: Timeout },
    async (t) => {
      const { code, output } = await runLauncher(t, {
        env: {
          DATABASE_URL: "postgres://launcher-test",
          CORS_ORIGINS: value,
          ALLOW_DIRECT_CLIENT_ADDRESS: value,
        },
        goScript: envPrinterBuildScript(),
      });

      assert.equal(code, 0, output);
      assert.deepEqual(envRecord(output), {
        event: "env",
        cors: value,
        direct: value,
        database: "postgres://launcher-test",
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
      goScript: envPrinterBuildScript(),
    });

    assert.equal(code, 0, output);
    assert.deepEqual(envRecord(output), {
      event: "env",
      cors: DefaultCorsOrigins,
      direct: "true",
      database: "postgres://launcher-test",
    });
  },
);

test(
  "explicit values pass through unchanged",
  { skip, timeout: Timeout },
  async (t) => {
    const { code, output } = await runLauncher(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        CORS_ORIGINS: "https://a.example",
        ALLOW_DIRECT_CLIENT_ADDRESS: "false",
      },
      goScript: envPrinterBuildScript(),
    });

    assert.equal(code, 0, output);
    assert.deepEqual(envRecord(output), {
      event: "env",
      cors: "https://a.example",
      direct: "false",
      database: "postgres://launcher-test",
    });
  },
);

// Fake `go` scripts for the build drain tests. The build leaves a descendant
// in its own process group with ignored standard streams, so it holds none of
// the launcher's pipes, publishes its pid and ends without any signal to the
// launcher. `lingering` publishes the pid first; the 37 build then exits.
//
// The descendant is a shell loop that leaves on its own once the private stop
// marker `$PIDS_FILE.stop` appears, the fixture directory is removed, or after
// `DescendantSelfExitSeconds`. The fixture teardown therefore asks a
// descendant that is still active to leave by creating the marker and never
// signals a PID read from a file: the recorded process may have exited and its
// number may belong to an unrelated process by now.
const DescendantSelfExitSeconds = 60;
const descendantLoop = `n=0; while [ -d "\${PIDS_FILE%/*}" ] && [ ! -e "$PIDS_FILE.stop" ] && [ "$n" -lt ${DescendantSelfExitSeconds} ]; do sleep 1; n=$((n+1)); done`;
const lingeringDescendant = [
  `(${descendantLoop}) >/dev/null 2>&1 </dev/null &`,
  'echo "$!" > "$PIDS_FILE"',
];
const failingBuildScript = [...lingeringDescendant, "exit 37"].join("\n");
// The built "server" records, as its first action, whether the build
// descendant is still running, and then exits. A zombie has ended, so it counts
// as gone like in `runningPids`. The record is the only evidence of the order
// of events: after the launcher exits, the descendant is gone in either order.
const ServerStartRecord = Object.freeze({
  Ended: "descendant-ended",
  Alive: "descendant-alive",
});
const serverStartRecordFile = (pidsFile) => `${pidsFile}.server-start`;
const recordingServerProgram = `#!/bin/sh
pid=$(cat "$PIDS_FILE")
state=$(ps -o stat= -p "$pid" 2>/dev/null)
case "$state" in
  ""|Z*) echo ${ServerStartRecord.Ended} > "$PIDS_FILE.server-start" ;;
  *) echo ${ServerStartRecord.Alive} > "$PIDS_FILE.server-start" ;;
esac
exit 0
`;
const succeedingBuildScript = [
  'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
  `cat > "$out" <<'PROGRAM'\n${recordingServerProgram}PROGRAM`,
  'chmod 755 "$out"',
  ...lingeringDescendant,
  "exit 0",
].join("\n");

const DescendantStopTimeoutMs = 5_000;
const DescendantPollMs = 25;

// The pids a fixture recorded. Anything that is not a plain process number is
// an unverified record and counts as no record.
function recordedPids(pidsFile) {
  if (!existsSync(pidsFile)) return [];
  return readFileSync(pidsFile, "utf8")
    .split(/\s+/)
    .filter((entry) => /^\d+$/.test(entry))
    .map(Number)
    .filter((pid) => pid > 1);
}

// A fixture directory that records fixture processes (by default the build
// descendant in one file, `pids`). The test calls `confirmStopped` once it
// observed that they ended, which clears the records, so the teardown has
// nothing left to stop. Only processes that are still recorded get one stop
// request (the marker); the teardown then observes them (it never signals) and
// removes the directory, which also releases a process that no record names.
// `requestStop` and `probe` are replaceable so that tests can count stop
// requests.
function createDescendantFixture({
  requestStop = (stopFile) => writeFileSync(stopFile, ""),
  probe = inspectPids,
  timeoutMs = DescendantStopTimeoutMs,
  prefix = "ownsand-api-drain-",
  recordNames = ["pids"],
} = {}) {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  const records = recordNames.map((name) => join(dir, name));
  const [pidsFile] = records;
  const stopFile = `${pidsFile}.stop`;
  const clear = () => records.forEach((file) => writeFileSync(file, ""));
  const recorded = () => records.flatMap(recordedPids);
  clear();
  let stopRequested = false;
  return {
    dir,
    pidsFile,
    stopFile,
    pids: recorded,
    confirmStopped: clear,
    // Returns the recorded pids whose exit was not verified after the stop
    // request: those still running and those that could not be inspected.
    async teardown() {
      try {
        const pids = recorded();
        if (stopRequested || pids.length === 0) return [];
        stopRequested = true;
        requestStop(stopFile);
        const { running, unverified } = await observeExit(pids, {
          budgetMs: timeoutMs,
          probe,
        });
        return [...running, ...unverified];
      } finally {
        rmSync(dir, { recursive: true, force: true });
      }
    },
  };
}

function descendantPidsFile(t) {
  const fixture = createDescendantFixture();
  t.after(async () => {
    const survivors = await fixture.teardown();
    if (survivors.length) {
      t.diagnostic(`fixture processes still running: ${survivors}`);
    }
  });
  return fixture;
}

const descendantPid = (file) => Number(readFileSync(file, "utf8").trim());

test(
  "a build that exits on its own ends its remaining descendants first",
  { skip, timeout: Timeout },
  async (t) => {
    const fixture = descendantPidsFile(t);
    const pidsFile = fixture.pidsFile;
    const { code, output, tmp } = await runLauncher(t, {
      env: { DATABASE_URL: "postgres://launcher-test", PIDS_FILE: pidsFile },
      goScript: failingBuildScript,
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
    // The descendant stopped, so the teardown has nothing left to stop.
    fixture.confirmStopped();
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
    const fixture = descendantPidsFile(t);
    const pidsFile = fixture.pidsFile;
    const { code, output, tmp } = await runLauncher(t, {
      env: { DATABASE_URL: "postgres://launcher-test", PIDS_FILE: pidsFile },
      goScript: succeedingBuildScript,
    });

    assert.equal(code, 0, output);
    const pid = descendantPid(pidsFile);
    assert.ok(pid > 1, "the fake build did not publish its descendant");
    const startRecord = serverStartRecordFile(pidsFile);
    assert.ok(
      existsSync(startRecord),
      `the fake server did not start\n${output}`,
    );
    assert.equal(
      readFileSync(startRecord, "utf8").trim(),
      ServerStartRecord.Ended,
      "the server started while a build descendant was still running",
    );
    assert.equal(
      runningPids([pid]).length > 0,
      false,
      "a build descendant survived the launcher",
    );
    // The descendant stopped, so the teardown has nothing left to stop.
    fixture.confirmStopped();
    assert.deepEqual(
      readdirSync(tmp),
      [],
      "the build directory was not removed",
    );
  },
);

// Linux subreaper fixture. A zombie stays in its process group until its
// parent reaps it, and a subreaper that reaps late keeps it there. This
// wrapper makes itself a child subreaper, starts the launcher as its child,
// and reaps the fake build's descendant only after the fake server recorded
// that the descendant was still a zombie. It prints how long after the build
// published the descendant the fake server started. The launcher must not wait
// for the zombie: that time stays far below the five-second grace period.
// The launcher exits as soon as the fake server exits, and the wrapper polls
// only every 10 ms. A fake server that exited right after it started could end
// the launcher before the wrapper saw the start, and the wrapper then printed
// nothing. The fake server therefore stays alive until the wrapper has printed
// the measurement and reaped the descendant, and then it exits.
const subreaperWrapper = `
import ctypes, os, signal, subprocess, sys, time
PR_SET_PDEATHSIG = 1
PR_SET_CHILD_SUBREAPER = 36
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != 0:
    sys.exit(97)
pids_file, started_file, released_file = sys.argv[1], sys.argv[2], sys.argv[3]
launcher = subprocess.Popen(
    sys.argv[4:],
    # The launcher must not outlive a wrapper that a test cleanup killed.
    preexec_fn=lambda: libc.prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0),
)
descendant = None
published = None
while launcher.poll() is None:
    now = time.monotonic()
    if descendant is None and os.path.exists(pids_file):
        text = open(pids_file).read().strip()
        if text.isdigit():
            descendant, published = int(text), now
    if descendant is not None and (
        os.path.exists(started_file) or now - published > 20
    ):
        print("server_started_after_ms=%d" % ((now - published) * 1000), flush=True)
        try:
            os.waitpid(descendant, 0)
        except ChildProcessError:
            pass
        open(released_file, "w").close()
        break
    time.sleep(0.01)
sys.exit(launcher.wait())
`;
const zombieRecordingServerProgram = `#!/bin/sh
pid=$(cat "$PIDS_FILE")
ps -o stat= -p "$pid" > "$PIDS_FILE.descendant-state" 2>/dev/null
echo started > "$PIDS_FILE.started"
# Stay alive until the wrapper released this server. The bound keeps a dead
# wrapper from leaving the server running: 1000 polls of 10 ms.
i=0
while [ ! -e "$PIDS_FILE.released" ] && [ "$i" -lt 1000 ]; do
  sleep 0.01
  i=$((i + 1))
done
exit 0
`;
const zombieRecordingBuildScript = [
  'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
  `cat > "$out" <<'PROGRAM'\n${zombieRecordingServerProgram}PROGRAM`,
  'chmod 755 "$out"',
  ...lingeringDescendant,
  "exit 0",
].join("\n");
const hasPython = (() => {
  const probe = spawnSync("python3", ["-c", "import ctypes"], {
    stdio: "ignore",
  });
  return probe.status === 0;
})();
// The 5 s grace period must not elapse: the zombie is the only group member.
const ZombieWaitBudgetMs = 4_000;

test(
  "a build group whose only remaining member is a zombie does not delay the server start",
  { skip: process.platform !== "linux" || !hasPython, timeout: Timeout },
  async (t) => {
    const fixture = descendantPidsFile(t);
    const { pidsFile } = fixture;
    const wrapperDir = mkdtempSync(join(tmpdir(), "ownsand-api-subreaper-"));
    t.after(() => rmSync(wrapperDir, { recursive: true, force: true }));
    const wrapperFile = join(wrapperDir, "subreaper.py");
    writeFileSync(wrapperFile, subreaperWrapper);
    const startedFile = `${pidsFile}.started`;
    const releasedFile = `${pidsFile}.released`;
    const { code, output, tmp } = await runLauncher(t, {
      env: { DATABASE_URL: "postgres://launcher-test", PIDS_FILE: pidsFile },
      goScript: zombieRecordingBuildScript,
      wrapper: [
        "python3",
        "-I",
        wrapperFile,
        pidsFile,
        startedFile,
        releasedFile,
      ],
    });

    assert.equal(code, 0, output);
    const waited = /^server_started_after_ms=(\d+)$/m.exec(output);
    assert.ok(waited, `the wrapper did not see the server start\n${output}`);
    assert.ok(
      Number(waited[1]) < ZombieWaitBudgetMs,
      `the server started ${waited[1]} ms after the build, so the launcher waited for a zombie\n${output}`,
    );
    // The server recorded the descendant before the subreaper reaped it.
    assert.match(
      readFileSync(`${pidsFile}.descendant-state`, "utf8").trim(),
      /^Z/,
      "the build descendant was not a zombie when the server started",
    );
    assert.deepEqual(
      readdirSync(tmp),
      [],
      "the build directory was not removed",
    );
    // The wrapper reaped the descendant, so nothing is left to stop.
    fixture.confirmStopped();
  },
);

test("teardown after a confirmed stop makes no stop request and removes the fixture files", async (t) => {
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const requestStop = t.mock.fn();
  const probe = t.mock.fn(async () => ({ running: [], unverified: [] }));
  const fixture = createDescendantFixture({ requestStop, probe });
  // The record of a test that observed the stop of its descendant (the build
  // succeeded or failed on its own) is cleared by `confirmStopped`.
  writeFileSync(fixture.pidsFile, "4242\n");
  fixture.confirmStopped();

  assert.deepEqual(await fixture.teardown(), []);

  assert.equal(requestStop.mock.callCount(), 0);
  assert.equal(probe.mock.callCount(), 0);
  assert.equal(kill.mock.callCount(), 0);
  assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
});

test("repeated teardown of an active descendant makes one stop request and never signals", async (t) => {
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  let stopped = false;
  const requestStop = t.mock.fn(() => {
    stopped = true;
  });
  const probe = t.mock.fn(async () => ({
    running: stopped ? [] : [4242],
    unverified: [],
  }));
  const fixture = createDescendantFixture({ requestStop, probe });
  // A test that failed early: the descendant is recorded and still active.
  writeFileSync(fixture.pidsFile, "4242\n");

  assert.deepEqual(await fixture.teardown(), []);
  assert.deepEqual(await fixture.teardown(), []);

  assert.equal(requestStop.mock.callCount(), 1);
  assert.equal(requestStop.mock.calls[0].arguments[0], fixture.stopFile);
  assert.equal(kill.mock.callCount(), 0);
  assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
});

test("teardown reports a descendant that ignores the stop request without signalling it", async (t) => {
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const requestStop = t.mock.fn();
  const fixture = createDescendantFixture({
    requestStop,
    probe: async () => ({ running: [4242], unverified: [] }),
    timeoutMs: 100,
  });
  writeFileSync(fixture.pidsFile, "4242\n");

  assert.deepEqual(await fixture.teardown(), [4242]);

  assert.equal(requestStop.mock.callCount(), 1);
  assert.equal(kill.mock.callCount(), 0);
  assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
});

test("teardown reports a recorded pid it could not inspect and still removes the fixture files", async (t) => {
  const kill = t.mock.method(process, "kill", () => {
    throw new Error("teardown must not signal a recorded PID");
  });
  const fixture = createDescendantFixture({
    probe: async () => ({ running: [], unverified: [4242] }),
    timeoutMs: 100,
  });
  writeFileSync(fixture.pidsFile, "4242\n");

  assert.deepEqual(await fixture.teardown(), [4242]);

  assert.equal(kill.mock.callCount(), 0);
  assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
});

for (const [name, record] of [
  ["missing", null],
  ["empty", ""],
  ["unverified", "not-a-pid 0 1 -5 4x2\n"],
]) {
  test(`teardown with a ${name} ownership record makes no stop request and removes the fixture files`, async (t) => {
    const kill = t.mock.method(process, "kill", () => {
      throw new Error("teardown must not signal a recorded PID");
    });
    const requestStop = t.mock.fn();
    const probe = t.mock.fn(async () => ({ running: [4242], unverified: [] }));
    const fixture = createDescendantFixture({ requestStop, probe });
    if (record === null) rmSync(fixture.pidsFile);
    else writeFileSync(fixture.pidsFile, record);

    assert.deepEqual(await fixture.teardown(), []);

    assert.equal(requestStop.mock.callCount(), 0);
    assert.equal(probe.mock.callCount(), 0);
    assert.equal(kill.mock.callCount(), 0);
    assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
  });
}

for (const [name, records, state] of [
  // A normal teardown after processes that already ended.
  [
    "disappeared processes",
    ["4242 4243 4244\n", "4245"],
    { running: [], unverified: [] },
  ],
  [
    "a failed process probe",
    ["4242 4243 4244\n", "4245"],
    { running: [], unverified: [4242, 4243, 4244, 4245] },
  ],
  // Early failures: the fake build published nothing, or it recorded no parent.
  ["only the launcher record", ["", "4245"], { running: [], unverified: [] }],
  [
    "a missing parent",
    [" 4243 4244\n", "undefined"],
    { running: [4244], unverified: [] },
  ],
]) {
  test(`teardown of the timeout fixture with ${name} never signals`, async (t) => {
    const kill = t.mock.method(process, "kill", () => {
      throw new Error("teardown must not signal a recorded PID");
    });
    const requestStop = t.mock.fn();
    const probe = t.mock.fn(async () => state);
    const fixture = createDescendantFixture({
      requestStop,
      probe,
      timeoutMs: 100,
      recordNames: TimeoutRecords,
    });
    TimeoutRecords.forEach((record, index) =>
      writeFileSync(join(fixture.dir, record), records[index]),
    );
    const observed = records
      .join(" ")
      .match(/\b\d+\b/g)
      .map(Number);

    assert.deepEqual(await fixture.teardown(), [
      ...state.running,
      ...state.unverified,
    ]);

    assert.equal(requestStop.mock.callCount(), 1);
    assert.deepEqual(probe.mock.calls[0].arguments[0], observed);
    assert.equal(kill.mock.callCount(), 0);
    assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
  });
}

test(
  "removing the fixture directory ends an unrecorded fixture descendant",
  { skip, timeout: Timeout },
  async (t) => {
    const fixture = createDescendantFixture();
    t.after(() => fixture.teardown());
    // A descendant that was started but not recorded, as when a setup fails.
    const child = spawn("sh", ["-c", descendantLoop], {
      env: { ...process.env, PIDS_FILE: fixture.pidsFile },
      stdio: "ignore",
    });
    const exited = new Promise((resolve) =>
      child.once("exit", (code, signal) => resolve([code, signal])),
    );

    assert.deepEqual(await fixture.teardown(), []);

    assert.deepEqual(await exited, [0, null]);
  },
);

test(
  "teardown stops an active fixture descendant through its stop marker",
  { skip, timeout: Timeout },
  async (t) => {
    const fixture = createDescendantFixture();
    t.after(() => fixture.teardown());
    // A descendant the launcher never ended, as after an early test failure.
    const child = spawn("sh", ["-c", descendantLoop], {
      env: { ...process.env, PIDS_FILE: fixture.pidsFile },
      stdio: "ignore",
    });
    const exited = new Promise((resolve) =>
      child.once("exit", (code, signal) => resolve([code, signal])),
    );
    writeFileSync(fixture.pidsFile, `${child.pid}\n`);
    assert.deepEqual(runningPids([child.pid]), [child.pid]);

    assert.deepEqual(await fixture.teardown(), []);

    assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
    // The descendant left on its own, with its exit status and no signal.
    assert.deepEqual(await exited, [0, null]);
  },
);
