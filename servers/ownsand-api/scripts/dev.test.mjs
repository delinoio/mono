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

function readPids(file) {
  if (!existsSync(file)) return [];
  return readFileSync(file, "utf8")
    .trim()
    .split(/\s+/)
    .map(Number)
    .filter((pid) => Number.isInteger(pid) && pid > 1);
}

// The inspection runs synchronously on the test thread, so a stalled `ps`
// would also stop the timers and cleanup that must still run. Bound the call
// and report a stall as an inspection failure instead of hanging or reading it
// as "nothing is running".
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

const TimeoutProbe = "stalled launcher fixture";
const ProbeTimeout = 3_000;
const probeDir = process.env.OWNSAND_LAUNCHER_TIMEOUT_PROBE;

if (probeDir) {
  test(TimeoutProbe, { skip, timeout: ProbeTimeout }, async (t) => {
    const run = startWithFakeGo(t, {
      env: {
        DATABASE_URL: "postgres://launcher-test",
        FIXTURE_PIDS: join(probeDir, "fixture-pids"),
      },
      goScript: [
        // Both processes keep their inherited output pipes open through SIGTERM.
        "trap '' TERM",
        "sleep 90 &",
        'printf "%s %s %s\\n" "$PPID" "$$" "$!" > "$FIXTURE_PIDS.tmp"',
        'mv "$FIXTURE_PIDS.tmp" "$FIXTURE_PIDS"',
        "wait",
      ].join("\n"),
    });
    writeFileSync(join(probeDir, "launcher-pid"), String(run.child.pid));
    await run.closed;
  });
} else {
  test(
    "a fixture timeout stops the launcher and removes its scratch directory",
    { skip, timeout: Timeout },
    async () => {
      const dir = mkdtempSync(join(tmpdir(), "ownsand-api-timeout-probe-"));
      const getPids = () => [
        ...readPids(join(dir, "launcher-pid")),
        ...readPids(join(dir, "fixture-pids")),
      ];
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
        assert.deepEqual(
          readdirSync(dir).sort(),
          ["fixture-pids", "launcher-pid"],
          "fixture scratch directory survived the timeout",
        );
      } finally {
        // The outer deadline can stop the test subprocess even if the fixture
        // leaks. In that case, kill only the processes the fixture recorded.
        let leaked;
        try {
          leaked = runningPids(getPids());
        } catch {
          // A stalled probe must not stop the cleanup: kill every recorded
          // pid instead. ESRCH below covers the ones that are already gone.
          leaked = getPids();
        }
        for (const pid of leaked) {
          try {
            process.kill(pid, "SIGKILL");
          } catch (error) {
            if (error.code !== "ESRCH") throw error;
          }
        }
        rmSync(dir, { recursive: true, force: true });
      }
    },
  );
}

test(
  "a stalled ps probe fails within its deadline instead of reporting nothing running",
  { skip, timeout: Timeout },
  (t) => {
    // A PATH-shadowed `ps` that never answers. The `exec` makes the sleeper
    // the process that the probe timeout kills, so no real process is
    // signalled and nothing is left behind.
    const stub = mkdtempSync(join(tmpdir(), "ownsand-api-stalled-ps-"));
    t.after(() => rmSync(stub, { recursive: true, force: true }));
    writeFileSync(join(stub, "ps"), "#!/bin/sh\nexec sleep 30\n", {
      mode: 0o755,
    });
    const stalled = {
      env: { ...process.env, PATH: stub + delimiter + process.env.PATH },
      timeout: 200,
    };

    // The control: a prompt `ps` reports the same data as before the bound.
    const gone = spawnSync(process.execPath, ["-e", ""]).pid;
    assert.deepEqual(runningPids([]), []);
    assert.deepEqual(runningPids([process.pid]), [process.pid]);
    assert.deepEqual(runningPids([gone]), []);
    assert.deepEqual(runningPids([gone, process.pid]), [process.pid]);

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
    assert.ok(
      performance.now() - started < 5_000,
      "the stalled probe was not bounded by its deadline",
    );
  },
);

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
// marker `$PIDS_FILE.stop` appears, or after `DescendantSelfExitSeconds`. The
// fixture teardown therefore asks a descendant that is still active to leave
// by creating the marker and never signals a PID read from a file: the
// recorded process may have exited and its number may belong to an unrelated
// process by now.
const DescendantSelfExitSeconds = 60;
const descendantLoop = `n=0; while [ ! -e "$PIDS_FILE.stop" ] && [ "$n" -lt ${DescendantSelfExitSeconds} ]; do sleep 1; n=$((n+1)); done`;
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

// A fixture directory that records the build descendant. The test calls
// `confirmStopped` once it observed that the descendant ended, which clears the
// record, so the teardown has nothing left to stop. Only a descendant that is
// still recorded gets one stop request (the marker); the teardown then observes
// it (it never signals) and removes the directory. `requestStop` and `observe`
// are replaceable so that tests can count stop requests.
function createDescendantFixture({
  requestStop = (stopFile) => writeFileSync(stopFile, ""),
  observe = (pids) => runningPids(pids),
  timeoutMs = DescendantStopTimeoutMs,
} = {}) {
  const dir = mkdtempSync(join(tmpdir(), "ownsand-api-drain-"));
  const pidsFile = join(dir, "pids");
  const stopFile = `${pidsFile}.stop`;
  writeFileSync(pidsFile, "");
  let stopRequested = false;
  return {
    dir,
    pidsFile,
    stopFile,
    confirmStopped() {
      writeFileSync(pidsFile, "");
    },
    // Returns the recorded pids that were still running after the stop request.
    async teardown() {
      try {
        const pids = recordedPids(pidsFile);
        if (stopRequested || pids.length === 0) return [];
        stopRequested = true;
        requestStop(stopFile);
        const deadline = performance.now() + timeoutMs;
        let running = await observe(pids);
        while (running.length && performance.now() < deadline) {
          await new Promise((done) => setTimeout(done, DescendantPollMs));
          running = await observe(pids);
        }
        return running;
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
const subreaperWrapper = `
import ctypes, os, signal, subprocess, sys, time
PR_SET_PDEATHSIG = 1
PR_SET_CHILD_SUBREAPER = 36
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != 0:
    sys.exit(97)
pids_file, started_file = sys.argv[1], sys.argv[2]
launcher = subprocess.Popen(
    sys.argv[3:],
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
        break
    time.sleep(0.01)
sys.exit(launcher.wait())
`;
const zombieRecordingServerProgram = `#!/bin/sh
pid=$(cat "$PIDS_FILE")
ps -o stat= -p "$pid" > "$PIDS_FILE.descendant-state" 2>/dev/null
echo started > "$PIDS_FILE.started"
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
    const { code, output, tmp } = await runLauncher(t, {
      env: { DATABASE_URL: "postgres://launcher-test", PIDS_FILE: pidsFile },
      goScript: zombieRecordingBuildScript,
      wrapper: ["python3", "-I", wrapperFile, pidsFile, startedFile],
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
  const observe = t.mock.fn(() => []);
  const fixture = createDescendantFixture({ requestStop, observe });
  // The record of a test that observed the stop of its descendant (the build
  // succeeded or failed on its own) is cleared by `confirmStopped`.
  writeFileSync(fixture.pidsFile, "4242\n");
  fixture.confirmStopped();

  assert.deepEqual(await fixture.teardown(), []);

  assert.equal(requestStop.mock.callCount(), 0);
  assert.equal(observe.mock.callCount(), 0);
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
  const observe = t.mock.fn(() => (stopped ? [] : [4242]));
  const fixture = createDescendantFixture({ requestStop, observe });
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
    observe: () => [4242],
    timeoutMs: 100,
  });
  writeFileSync(fixture.pidsFile, "4242\n");

  assert.deepEqual(await fixture.teardown(), [4242]);

  assert.equal(requestStop.mock.callCount(), 1);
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
    const observe = t.mock.fn(() => [4242]);
    const fixture = createDescendantFixture({ requestStop, observe });
    if (record === null) rmSync(fixture.pidsFile);
    else writeFileSync(fixture.pidsFile, record);

    assert.deepEqual(await fixture.teardown(), []);

    assert.equal(requestStop.mock.callCount(), 0);
    assert.equal(observe.mock.callCount(), 0);
    assert.equal(kill.mock.callCount(), 0);
    assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
  });
}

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
