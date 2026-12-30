// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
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
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  descendantPid,
  envRecord,
  observeExit,
  recordedPids,
  runningPids,
} from "../../internal/devlauncher/common-test-fixtures.mjs";
import {
  DescendantSelfExitSeconds,
  DescendantStopTimeoutMs,
  descendantPidsFile as registerDescendantFixture,
  drainBuildScripts,
  hasPython,
  ServerStartRecord,
  serverStartRecordFile,
  subreaperWrapper,
  ZombieWaitBudgetMs,
} from "../../internal/devlauncher/launcher-test-fixtures.mjs";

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
const ProductionOrigin = "https://console.delino.io";
const DefaultCorsOrigins = [
  ProductionOrigin,
  "http://127.0.0.1:14100",
  "https://console.delino.localhost",
  "http://console.delino.localhost",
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

// The descendant of the build drain tests is a shell loop that leaves on its
// own once the private stop marker `$PIDS_FILE.stop` appears, the fixture
// directory is removed, or after `DescendantSelfExitSeconds`. The fixture
// teardown therefore asks a descendant that is still active to leave by
// creating the marker and never signals a PID read from a file: the recorded
// process may have exited and its number may belong to an unrelated process by
// now.
const descendantLoop = `n=0; while [ -d "\${PIDS_FILE%/*}" ] && [ ! -e "$PIDS_FILE.stop" ] && [ "$n" -lt ${DescendantSelfExitSeconds} ]; do sleep 1; n=$((n+1)); done`;
const {
  failingBuildScript,
  succeedingBuildScript,
  zombieRecordingBuildScript,
} = drainBuildScripts(descendantLoop);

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

const descendantPidsFile = (t) =>
  registerDescendantFixture(t, createDescendantFixture());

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
