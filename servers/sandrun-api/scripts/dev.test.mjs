// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import {
  existsSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  descendantPid,
  envRecord,
  fakeGo as writeFakeGo,
  runningPids,
} from "../../internal/devlauncher/common-test-fixtures.mjs";
import {
  CleanupTimeout,
  failingBuildScript,
  readServerStartRecord,
  serverStartRecordProblem,
  succeedingBuildScript,
  supervisedLauncherFixtures,
  writeStub,
} from "../../internal/devlauncher/supervised-launcher-test-fixtures.mjs";
import { resolveChildEnv } from "./dev.mjs";

// These tests start the real launcher without a database and with a fake
// `go` whose build output prints the environment it received.
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const Timeout = 120_000;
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
  ALLOW_DIRECT_CLIENT_ADDRESS: "true",
  CORS_ORIGINS: DefaultCorsOrigins,
  METRICS_ADDR: "127.0.0.1:19400",
};

const {
  start,
  descendantPidsFile,
  fakePsReportingLiveMember,
  fakePsFailingAfter,
  groupKillFault,
  failureRecords,
  liveGroupRecords,
  assertUnconfirmedStop,
} = supervisedLauncherFixtures({
  launcher,
  tmpPrefix: "sandrun-api",
  eventPrefix: "sandrun_api_dev",
});

const fakeGo = (t, script) => writeFakeGo(t, "sandrun-api", script);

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

// A fake `go` whose build succeeds, writes a server that records that it ran
// and publishes the process group of the build.
function fakeGoPublishingGroup(t) {
  return fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      `cat > "$out" <<'SERVER'\n#!/bin/sh\n: > "$SERVER_MARKER"\nSERVER`,
      'chmod 755 "$out"',
      '"$REAL_PS" -o pgid= -p $$ | tr -d " " > "$GROUP_FILE"',
      "exit 0",
    ].join("\n"),
  );
}

test(
  "a group that stays live after SIGKILL ends the launcher with a failure and keeps the build directory",
  { skip, timeout: Timeout },
  async (t) => {
    const { psDir, groupFile, realPs } = fakePsReportingLiveMember(t, {
      liveListings: null,
    });
    const markerDir = mkdtempSync(join(tmpdir(), "sandrun-api-server-ran-"));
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
    const markerDir = mkdtempSync(join(tmpdir(), "sandrun-api-server-ran-"));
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

test(
  "a failed ps and an expired fallback wait start no server and keep the build directory",
  { skip, timeout: Timeout },
  async (t) => {
    const { psDir, failFile } = fakePsFailingAfter(t);
    const fault = groupKillFault(t, "ignored");
    const markerDir = mkdtempSync(join(tmpdir(), "sandrun-api-server-ran-"));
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
    const tmp = mkdtempSync(join(tmpdir(), "sandrun-api-dev-test-"));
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

test("Fly routes sandrun to the packaged h2c server", () => {
  const { deploy } = JSON.parse(
    readFileSync(new URL("../package.json", import.meta.url), "utf8"),
  );
  assert.equal(deploy.target, "fly");
  assert.equal(deploy.hostname, "sandrun.api.delino.io");
  assert.equal(deploy.upstreamProtocol ?? "http1", "h2c");
  const image = readFileSync(new URL("../Dockerfile", import.meta.url), "utf8");
  assert.ok(image.includes(`ENTRYPOINT ["/usr/local/bin/${deploy.service}"]`));
});
