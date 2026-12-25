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

function runningPids(pids) {
  if (pids.length === 0) return [];
  try {
    const states = execFileSync(
      "ps",
      ["-o", "pid=,stat=", "-p", pids.join(",")],
      { encoding: "utf8", timeout: PsTimeout, killSignal: "SIGKILL" },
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
        `ps -o pid=,stat= -p ${pids.join(",")} did not answer within ${PsTimeout} ms`,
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
function inspectPids(pids, { timeoutMs }) {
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
      { encoding: "utf8", killSignal: "SIGKILL" },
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
// every pid is unverified.
async function observeExit(pids, { budgetMs }) {
  const deadline = performance.now() + budgetMs;
  let state = { running: [], unverified: [...pids] };
  while (pids.length) {
    const remaining = deadline - performance.now();
    if (remaining <= 0) break;
    state = await inspectPids(pids, {
      timeoutMs: Math.min(remaining, PsTimeout),
    });
    if (state.running.length === 0 && state.unverified.length === 0) break;
    const left = deadline - performance.now();
    if (left <= 0) break;
    await delay(Math.min(ObservePollMs, left));
  }
  return pids.length ? state : { running: [], unverified: [] };
}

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

// A fixture directory that records the build descendant in one file, `pids`.
// The test calls `confirmStopped` once it
// observed that they ended, which clears the records, so the teardown has
// nothing left to stop. Only processes that are still recorded get one stop
// request (the marker); the teardown then observes them (it never signals) and
// removes the directory, which also releases a process that no record names.
function createDescendantFixture() {
  const dir = mkdtempSync(join(tmpdir(), "ownsand-api-drain-"));
  const pidsFile = join(dir, "pids");
  const clear = () => writeFileSync(pidsFile, "");
  clear();
  let stopRequested = false;
  return {
    pidsFile,
    confirmStopped: clear,
    // Returns the recorded pids whose exit was not verified after the stop
    // request: those still running and those that could not be inspected.
    async teardown() {
      try {
        const pids = recordedPids(pidsFile);
        if (stopRequested || pids.length === 0) return [];
        stopRequested = true;
        writeFileSync(`${pidsFile}.stop`, "");
        const { running, unverified } = await observeExit(pids, {
          budgetMs: DescendantStopTimeoutMs,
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
