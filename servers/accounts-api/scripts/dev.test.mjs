// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";

import { waitForGroupGone } from "./dev.mjs";

// These tests start the real launcher, which builds and runs the real server.
// They use POSIX signals and process groups, so Windows is skipped like the
// formatter signal tests.
const skip = process.platform === "win32";
const launcher = fileURLToPath(new URL("./dev.mjs", import.meta.url));
const StatusSigint = 130;
const StatusSigterm = 143;
const StatusSigquit = 131;
const Timeout = 60_000;
// The deadline of waitFor. It must stay below the smallest per-test timeout
// (Timeout) minus the setup time before the first wait. The node:test timer
// starts with the test. An equal deadline could let the runner time out before
// waitFor prints stdout and stderr.
const WaitTimeout = 45_000;
// The deadline of the tests that use a 10 s per-test timeout. It leaves time
// for the launcher to build before waitFor reports its output.
const EarlyExitWaitTimeout = 5_000;

// Binds a port and keeps it occupied until the test closes the listener.
async function occupy() {
  const holder = createServer();
  await new Promise((resolve, reject) => {
    holder.once("error", reject);
    holder.listen(0, "127.0.0.1", resolve);
  });
  return holder;
}

// Resolves true when binding the port fails, which means a listener holds it.
function portInUse(port) {
  return new Promise((resolve) => {
    const probe = createServer();
    probe.once("error", () => resolve(true));
    probe.listen(port, "127.0.0.1", () => probe.close(() => resolve(false)));
  });
}

// Lists the direct children of a process through pgrep (procps on Linux, a
// system binary on macOS), so no dependency is added. pgrep exits 1 when there
// is no match and also fails when the process is gone; both mean "no children".
function childPids(pid) {
  try {
    return execFileSync("pgrep", ["-P", String(pid)], { encoding: "utf8" })
      .split("\n")
      .filter(Boolean)
      .map(Number);
  } catch {
    return [];
  }
}

// Reports whether a process still runs. A killed orphan that its new parent has
// not reaped yet is a zombie: it holds no port and is not running, so it counts
// as gone.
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

// Remembers the launcher's current children (the supervisor of the build or the
// server) and their children (the build or the server). Call it while the
// launcher is alive: once the launcher dies, its children are reparented and
// `pgrep -P <launcher pid>` no longer finds them.
function recordChildren(run) {
  for (const pid of childPids(run.child.pid)) {
    run.childPids.add(pid);
    for (const grandchild of childPids(pid)) run.childPids.add(grandchild);
  }
}

// Kills everything a launcher test may have left behind. The launcher runs each
// child (the build and the server) under a supervisor in a process group of its
// own (see dev.mjs), so signalling the launcher's group never reaches them; the
// recorded pids and their groups are killed instead. The supervisor leads its
// group, so killing the group of a recorded pid ends the supervisor and the
// server together (for the server's pid the group kill finds no group and the
// pid kill ends it). Children go first, while the launcher is still alive. The
// pids are recorded moments earlier in the same test, so a pid reused by an
// unrelated process is not a practical risk.
function stopLauncher(run) {
  recordChildren(run);
  for (const pid of run.childPids) {
    for (const target of [-pid, pid]) {
      try {
        process.kill(target, "SIGKILL");
      } catch {
        // The process or its group is already gone.
      }
    }
  }
  try {
    process.kill(-run.child.pid, "SIGKILL");
  } catch {
    // The launcher's group is already gone.
  }
  rmSync(run.tmp, { recursive: true, force: true });
}

// Starts the launcher in its own process group so a test can signal the group
// of the launcher itself. The launcher's children are not in that group, so
// cleanup (`stopLauncher`) kills them by pid and group. The dev-forced-stop
// tests cover a launcher that dies. The temporary build output goes
// to a test-owned TMPDIR.
// Configuration that lets the real server start without external services.
// The server opens its database pool lazily and skips the migrations with
// RUN_MIGRATIONS=false, so the unreachable database (port 1 refuses
// connections) is never contacted: these tests cover the launcher and the
// process lifecycle, not the billing APIs, which the Go integration tests
// cover with a real Postgres. Logto, the Logto Management API, Resend and
// Paddle are contacted only by RPCs and by billing work found in the
// database, which these tests do not reach.
const serverEnv = Object.freeze({
  DATABASE_URL: "postgres://accounts@127.0.0.1:1/accounts?connect_timeout=1",
  RUN_MIGRATIONS: "false",
  LOGTO_ISSUER: "http://127.0.0.1:1/oidc",
  LOGTO_MANAGEMENT_ENDPOINT: "http://127.0.0.1:1",
  LOGTO_M2M_CLIENT_ID: "launcher-test",
  LOGTO_M2M_CLIENT_SECRET: "launcher-test-secret",
  RESEND_API_KEY: "re_launcher_test",
  EMAIL_FROM: "billing@example.com",
  PADDLE_ENVIRONMENT: "sandbox",
  PADDLE_API_KEY: "pdl_launcher_test",
  PADDLE_WEBHOOK_SECRET: "pdl_ntfset_launcher_test",
  PADDLE_SUBSCRIPTION_PRICE_ID: "pri_01aaaaaaaaaaaaaaaaaaaaaaaa",
  PADDLE_TOP_UP_PRODUCT_ID: "pro_01bbbbbbbbbbbbbbbbbbbbbbbb",
});

// `packageType` puts a package.json with that "type" in the launcher's TMPDIR,
// so the build output runs under that Node.js package scope, as it does when
// the host's temporary directory lies inside a package.
function startLauncher(
  t,
  { port = 0, env = {}, pathPrefix, packageType, wrapper } = {},
) {
  const tmp = mkdtempSync(join(tmpdir(), "accounts-api-dev-test-"));
  if (packageType) {
    writeFileSync(
      join(tmp, "package.json"),
      JSON.stringify({ type: packageType }),
    );
  }
  const childEnv = {
    ...process.env,
    ...serverEnv,
    ADDR: `127.0.0.1:${port}`,
    TMPDIR: tmp,
  };
  delete childEnv.LOG_LEVEL;
  // Settings the server validates or binds at startup must not leak in from the
  // environment that runs the tests: an occupied inherited METRICS_ADDR makes
  // the server exit before server_started, and an invalid inherited
  // CORS_ORIGINS or WEB_ORIGIN is rejected. A blank METRICS_ADDR disables the
  // metrics listener, and an unset origin selects the launcher default. A test
  // can still set or unset any of them through `env`, which is applied next.
  childEnv.METRICS_ADDR = "";
  delete childEnv.CORS_ORIGINS;
  delete childEnv.WEB_ORIGIN;
  // The optional Logto Management resource, usage client allow list and direct
  // database URL are validated or parsed at startup too (the direct URL before
  // RUN_MIGRATIONS is consulted), so an invalid inherited value would stop the
  // default fixture. Tests that need any of them set it through `env`.
  delete childEnv.LOGTO_MANAGEMENT_RESOURCE;
  delete childEnv.USAGE_SERVICE_CLIENTS;
  delete childEnv.DIRECT_DATABASE_URL;
  // pgx reads the profile that PGSERVICE names, from PGSERVICEFILE, even for a
  // fully explicit DATABASE_URL, so an inherited missing service would stop the
  // server while it parses the fixture URL.
  delete childEnv.PGSERVICE;
  delete childEnv.PGSERVICEFILE;
  // Keep the fixture independent of the host's telemetry configuration.
  for (const name of Object.keys(childEnv)) {
    if (
      name.startsWith("OTEL_") ||
      name.startsWith("SENTRY_") ||
      name.startsWith("PYROSCOPE_")
    ) {
      delete childEnv[name];
    }
  }
  Object.assign(childEnv, env);
  for (const [name, value] of Object.entries(childEnv)) {
    if (value === undefined) delete childEnv[name];
  }
  if (pathPrefix) {
    childEnv.PATH = `${pathPrefix}${delimiter}${process.env.PATH}`;
  }
  // `wrapper` is a command that starts the launcher as its last arguments.
  const command = wrapper ?? [];
  const child = spawn(
    command[0] ?? process.execPath,
    [...command.slice(1), ...(wrapper ? [process.execPath] : []), launcher],
    {
      env: childEnv,
      stdio: ["ignore", "pipe", "pipe"],
      detached: true,
    },
  );
  const run = { child, tmp, stdout: "", stderr: "", childPids: new Set() };
  child.stdout.on("data", (chunk) => (run.stdout += chunk));
  child.stderr.on("data", (chunk) => (run.stderr += chunk));
  // Wait for close so that an early-exit failure includes the final output.
  run.exited = new Promise((resolve) =>
    child.once("close", (code, signal) => {
      run.exit = { code, signal };
      resolve(run.exit);
    }),
  );
  t.after(() => stopLauncher(run));
  return run;
}

// timeoutMs lets a test with a short per-test timeout shorten the deadline so
// that waitFor still prints stdout and stderr before the runner times out.
async function waitFor(
  run,
  predicate,
  what,
  { allowExit = false, timeoutMs = WaitTimeout } = {},
) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    if (!allowExit && run.exit) {
      assert.fail(
        `launcher exited before ${what} (${run.exit.signal ?? run.exit.code})\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  assert.fail(
    `timed out waiting for ${what}\nstdout: ${run.stdout}\nstderr: ${run.stderr}`,
  );
}

// Waits for the server to run and records the launcher's children while the
// launcher is alive, so cleanup can still find the server after a kill.
async function waitReady(run, { timeoutMs } = {}) {
  let started;
  await waitFor(
    run,
    () => {
      const line = run.stdout
        .split("\n")
        .slice(0, -1)
        .find((line) => line.includes('"msg":"server_started"'));
      if (!line) return false;
      started = JSON.parse(line);
      return true;
    },
    "server_started",
    { timeoutMs },
  );
  recordChildren(run);
  assert.match(started.addr, /^127\.0\.0\.1:[1-9]\d*$/);
  return { started, port: Number(started.addr.split(":")[1]) };
}

// The server must be gone and the port reusable once the launcher has exited.
async function assertNoListener(port) {
  assert.equal(await portInUse(port), false, "a listener survived");
}

function fakeGo(t, script) {
  const dir = mkdtempSync(join(tmpdir(), "accounts-api-fake-go-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, "go");
  writeFileSync(file, `#!/bin/sh\n${script}\n`);
  chmodSync(file, 0o755);
  return dir;
}

// The kernel splits a shebang interpreter path at whitespace. Use sh to pass
// the Node.js path as one argument, and exec so signal tests keep the child PID.
// The program is written as an .mjs file, so it is an ES module under every
// package scope: a .js file would be CommonJS under a "type": "commonjs"
// package.json above the temporary directory, and a static import would fail.
function buildNodeFixture(program, nodePath = process.execPath) {
  const node = `'${nodePath.replaceAll("'", "'\\''")}'`;
  return `cat > "$out.mjs" <<'PROGRAM' &&
${program}PROGRAM
cat > "$out" <<'LAUNCHER' &&
#!/bin/sh
exec ${node} "$0.mjs" "$@"
LAUNCHER
chmod 755 "$out"`;
}

// A fake `go` whose "build" writes a signal-counting program to the -o path.
// The program mirrors the server's signal contract: the first SIGINT starts a
// drain that ends after DrainMs with server_shutdown_completed in timed mode.
// Hold mode keeps the drain open until the second SIGINT. In either mode, a
// second SIGINT ends the drain without a completion event.
const DrainMs = 1500;
const countingServer = `
import { createServer } from "node:net";
const mode = process.env.FAKE_MODE;
let sigints = 0;
process.on("SIGINT", () => {
  sigints += 1;
  console.log(JSON.stringify({ event: "child_sigint", n: sigints }));
  if (sigints > 1) process.exit(2);
  if (mode === "hold") return;
  setTimeout(() => {
    console.log(JSON.stringify({ event: "server_shutdown_completed" }));
    process.exit(0);
  }, ${DrainMs});
});
const listener = createServer().listen(0, "127.0.0.1", () => {
  const { address, port } = listener.address();
  console.log(JSON.stringify({ msg: "server_started", addr: address + ":" + port }));
});
`;

function fakeGoBuildingCountingServer(t) {
  return fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      buildNodeFixture(countingServer),
    ].join("\n"),
  );
}

const countEvents = (output, event) =>
  output.split("\n").filter((line) => line.includes(`"${event}"`)).length;

function serverExitError(stdout) {
  const record = stdout
    .split("\n")
    .filter((line) => line.trim())
    .map((line) => JSON.parse(line))
    .find((record) => record.msg === "server_exited");
  assert.ok(record, `missing server_exited record in stdout: ${stdout}`);
  return record.error;
}

const childSigintCounts = (output) =>
  output
    .split("\n")
    // The fragment after the last newline can still be incomplete.
    .slice(0, -1)
    .filter((line) => line.includes('"event":"child_sigint"'))
    .map((line) => JSON.parse(line).n);

test(
  "skips without DATABASE_URL and starts no build",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { DATABASE_URL: undefined },
      // A build would fail with this status; the launcher must not run it.
      pathPrefix: fakeGo(t, "exit 3"),
    });
    const { code } = await run.exited;

    assert.equal(code, 0, run.stderr);
    assert.match(run.stderr, /"accounts_api_dev_skipped"/);
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.deepEqual(readdirSync(run.tmp), [], "a build directory was created");
  },
);

test(
  "ASCII white space only in DATABASE_URL counts as unset",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { DATABASE_URL: " \t\n\v\f\r " },
      pathPrefix: fakeGo(t, "exit 3"),
    });
    const { code } = await run.exited;

    assert.equal(code, 0, run.stderr);
    assert.match(run.stderr, /"accounts_api_dev_skipped"/);
    assert.deepEqual(readdirSync(run.tmp), [], "a build directory was created");
  },
);

// The server removes only ASCII white space, so Unicode white space is a value
// that the server rejects, not an unset one: the launcher must build and start
// the server instead of skipping.
test(
  "Unicode white space only in DATABASE_URL is not unset",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { DATABASE_URL: "\u00a0" },
      // The build fails with a distinct status that proves it ran.
      pathPrefix: fakeGo(t, "exit 3"),
    });
    const { code } = await run.exited;

    assert.equal(code, 3, run.stderr);
    assert.doesNotMatch(run.stderr, /"accounts_api_dev_skipped"/);
  },
);

// A fake `go` whose "build" writes a program that prints the origins it
// received and exits.
function fakeGoBuildingEnvPrinter(t) {
  const program = `
console.log(JSON.stringify({ event: "env", cors: process.env.CORS_ORIGINS, web: process.env.WEB_ORIGIN }));
`;
  return fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      buildNodeFixture(program),
    ].join("\n"),
  );
}

const envRecord = (output) =>
  JSON.parse(output.split("\n").find((line) => line.includes('"event":"env"')));

test(
  "the build and server receive only explicit OpenTelemetry settings",
  { skip, timeout: Timeout },
  async (t) => {
    const inherited = {
      OTEL_EXPORTER_OTLP_ENDPOINT: "http://127.0.0.1:1",
      OTEL_EXPORTER_OTLP_METRICS_ENDPOINT: "http://127.0.0.1:1/v1/metrics",
      OTEL_EXPORTER_OTLP_LOGS_ENDPOINT: "http://127.0.0.1:1/v1/logs",
      OTEL_EXPORTER_OTLP_HEADERS: "test=generic",
      OTEL_EXPORTER_OTLP_METRICS_HEADERS: "test=metrics",
      OTEL_EXPORTER_OTLP_LOGS_HEADERS: "test=logs",
      OTEL_RESOURCE_ATTRIBUTES: "invalid_fixture_attribute",
      OTEL_METRIC_EXPORT_INTERVAL: "100",
      OTEL_SDK_DISABLED: "true",
    };
    const names = Object.keys(inherited);
    for (const [name, value] of Object.entries(inherited)) {
      const previous = process.env[name];
      t.after(() => {
        if (previous === undefined) delete process.env[name];
        else process.env[name] = previous;
      });
      process.env[name] = value;
    }

    const probe = `
const names = ${JSON.stringify(names)};
const present = Object.fromEntries(names.map((name) => [name, Object.hasOwn(process.env, name)]));
console.log(JSON.stringify({ present, metricsDisabled: process.env.METRICS_ADDR === "" }));
`;
    const pathPrefix = fakeGo(
      t,
      [
        'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
        buildNodeFixture(probe),
        '"$out"',
      ].join("\n"),
    );
    const endpoint = "OTEL_EXPORTER_OTLP_ENDPOINT";
    for (const env of [
      {},
      {
        [endpoint]: "http://127.0.0.1:2",
        OTEL_EXPORTER_OTLP_LOGS_HEADERS: undefined,
      },
    ]) {
      const run = startLauncher(t, { env, pathPrefix });
      assert.equal((await run.exited).code, 0, run.stderr);
      const expected = {
        present: Object.fromEntries(
          names.map((name) => [name, env[name] !== undefined]),
        ),
        metricsDisabled: true,
      };
      // The fake build runs the probe once and the launcher runs it again.
      const records = run.stdout
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line));
      assert.deepEqual(records, [expected, expected]);
    }

    for (const [name, value] of Object.entries(inherited)) {
      assert.ok(process.env[name] === value, `parent ${name} changed`);
    }
  },
);

// A fake `go` whose "build" writes a program that prints whether the optional
// startup settings reached it, and their values.
function fakeGoBuildingOptionalSettingsPrinter(t) {
  const program = `
const read = (name) => (Object.hasOwn(process.env, name) ? process.env[name] : null);
console.log(JSON.stringify({
  event: "env",
  resource: read("LOGTO_MANAGEMENT_RESOURCE"),
  clients: read("USAGE_SERVICE_CLIENTS"),
  directDatabaseUrl: read("DIRECT_DATABASE_URL"),
}));
`;
  return fakeGo(
    t,
    [
      'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
      buildNodeFixture(program),
    ].join("\n"),
  );
}

test(
  "invalid inherited optional startup settings do not reach the server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const inherited = {
      LOGTO_MANAGEMENT_RESOURCE: "not-a-url",
      USAGE_SERVICE_CLIENTS: "garbage",
      DIRECT_DATABASE_URL: "not a url",
    };
    for (const [name, value] of Object.entries(inherited)) {
      const previous = process.env[name];
      t.after(() => {
        if (previous === undefined) delete process.env[name];
        else process.env[name] = previous;
      });
      process.env[name] = value;
    }

    const pathPrefix = fakeGoBuildingOptionalSettingsPrinter(t);
    const absent = startLauncher(t, { pathPrefix });
    assert.equal((await absent.exited).code, 0, absent.stderr);
    assert.deepEqual(envRecord(absent.stdout), {
      event: "env",
      resource: null,
      clients: null,
      directDatabaseUrl: null,
    });

    // The real server must start although the parent holds invalid values.
    const run = startLauncher(t);
    await waitReady(run);
  },
);

test(
  "an inherited PostgreSQL service does not reach the server",
  { skip, timeout: Timeout },
  async (t) => {
    const inherited = {
      PGSERVICE: "accounts_missing",
      PGSERVICEFILE: join(tmpdir(), "accounts-api-missing-pg-service.conf"),
    };
    for (const [name, value] of Object.entries(inherited)) {
      const previous = process.env[name];
      t.after(() => {
        if (previous === undefined) delete process.env[name];
        else process.env[name] = previous;
      });
      process.env[name] = value;
    }

    const run = startLauncher(t);
    const { port } = await waitReady(run);
    process.kill(run.child.pid, "SIGTERM");
    assert.equal((await run.exited).code, StatusSigterm, run.stderr);
    assert.match(run.stdout, /"server_shutdown_completed"/);
    await assertNoListener(port);
  },
);

test(
  "explicit optional startup settings reach the server",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: {
        LOGTO_MANAGEMENT_RESOURCE: "https://management.example/api",
        USAGE_SERVICE_CLIENTS: "client-a",
        DIRECT_DATABASE_URL: "postgres://direct@127.0.0.1:1/accounts",
      },
      pathPrefix: fakeGoBuildingOptionalSettingsPrinter(t),
    });
    assert.equal((await run.exited).code, 0, run.stderr);
    assert.deepEqual(envRecord(run.stdout), {
      event: "env",
      resource: "https://management.example/api",
      clients: "client-a",
      directDatabaseUrl: "postgres://direct@127.0.0.1:1/accounts",
    });
  },
);

test(
  "development origins are the defaults and explicit values win",
  { skip, timeout: Timeout },
  async (t) => {
    const defaults = startLauncher(t, {
      env: { CORS_ORIGINS: undefined, WEB_ORIGIN: undefined },
      pathPrefix: fakeGoBuildingEnvPrinter(t),
    });
    assert.equal((await defaults.exited).code, 0, defaults.stderr);
    assert.deepEqual(envRecord(defaults.stdout), {
      event: "env",
      cors: "https://accounts.delino.io,http://127.0.0.1:13100,https://accounts.delino.localhost,http://accounts.delino.localhost",
      web: "https://accounts.delino.localhost",
    });

    const explicit = startLauncher(t, {
      env: {
        CORS_ORIGINS: "https://a.example",
        WEB_ORIGIN: "https://b.example",
      },
      pathPrefix: fakeGoBuildingEnvPrinter(t),
    });
    assert.equal((await explicit.exited).code, 0, explicit.stderr);
    assert.deepEqual(envRecord(explicit.stdout), {
      event: "env",
      cors: "https://a.example",
      web: "https://b.example",
    });
  },
);

test(
  "ASCII white space only CORS_ORIGINS and WEB_ORIGIN select the defaults",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { CORS_ORIGINS: " \t\n\v\f\r ", WEB_ORIGIN: "\r\n" },
      pathPrefix: fakeGoBuildingEnvPrinter(t),
    });
    assert.equal((await run.exited).code, 0, run.stderr);
    assert.deepEqual(envRecord(run.stdout), {
      event: "env",
      cors: "https://accounts.delino.io,http://127.0.0.1:13100,https://accounts.delino.localhost,http://accounts.delino.localhost",
      web: "https://accounts.delino.localhost",
    });
  },
);

test(
  "Unicode white space only CORS_ORIGINS and WEB_ORIGIN reach the server unchanged",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      env: { CORS_ORIGINS: "\u00a0", WEB_ORIGIN: "\u3000" },
      pathPrefix: fakeGoBuildingEnvPrinter(t),
    });
    assert.equal((await run.exited).code, 0, run.stderr);
    assert.deepEqual(envRecord(run.stdout), {
      event: "env",
      cors: "\u00a0",
      web: "\u3000",
    });
  },
);

// The signal-counting fixtures run under every Node.js package scope: the host's
// temporary directory can lie inside a package of either type.
const packageScopes = [
  { name: "no package scope", packageType: undefined, entries: [] },
  {
    name: "a commonjs package scope",
    packageType: "commonjs",
    entries: ["package.json"],
  },
  {
    name: "a module package scope",
    packageType: "module",
    entries: ["package.json"],
  },
];

for (const { name, packageType, entries } of packageScopes) {
  test(
    `a process-group SIGINT reaches the server once and the drain completes under ${name}`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: { FAKE_MODE: "timed" },
        packageType,
        pathPrefix: fakeGoBuildingCountingServer(t),
      });
      await waitReady(run);

      // A terminal Ctrl-C signals every process of the foreground group. The
      // server must not be in that group, or the launcher's forward would be a
      // second delivery that ends the drain early.
      process.kill(-run.child.pid, "SIGINT");
      const { code } = await run.exited;

      assert.equal(code, StatusSigint, run.stderr);
      assert.equal(countEvents(run.stdout, "child_sigint"), 1, run.stdout);
      assert.match(run.stdout, /"server_shutdown_completed"/);
      assert.equal(countEvents(run.stderr, "accounts_api_dev_signal"), 1);
      assert.deepEqual(
        readdirSync(run.tmp),
        entries,
        "build output was not removed",
      );
    },
  );

  test(
    `a second process-group SIGINT during the drain still ends the server under ${name}`,
    { skip, timeout: Timeout },
    async (t) => {
      const run = startLauncher(t, {
        env: { FAKE_MODE: "hold" },
        packageType,
        pathPrefix: fakeGoBuildingCountingServer(t),
      });
      await waitReady(run);

      process.kill(-run.child.pid, "SIGINT");
      await waitFor(
        run,
        () => {
          assert.equal(
            run.child.exitCode ?? run.child.signalCode,
            null,
            "launcher exited before the second SIGINT",
          );
          return childSigintCounts(run.stdout).includes(1);
        },
        "the first child_sigint record",
      );
      process.kill(-run.child.pid, "SIGINT");
      const { code } = await run.exited;

      assert.equal(code, StatusSigint, run.stderr);
      assert.deepEqual(childSigintCounts(run.stdout), [1, 2], run.stdout);
      assert.doesNotMatch(run.stdout, /"server_shutdown_completed"/);
      assert.deepEqual(
        readdirSync(run.tmp),
        entries,
        "build output was not removed",
      );
    },
  );
}

test(
  "SIGTERM to the launcher shuts the server down gracefully",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t);
    const { started, port } = await waitReady(run);
    assert.equal(started.otlp_metrics_export, false);
    assert.equal(started.otlp_logs_export, false);
    assert.equal(started.error_reports, false);
    assert.equal(started.continuous_profiling, false);
    const health = await fetch(`http://${started.addr}/healthz`);
    assert.equal(health.status, 200);
    assert.deepEqual(await health.json(), { status: "ok" });

    // Only the launcher receives the signal, as `kill <pid>` would deliver it.
    process.kill(run.child.pid, "SIGTERM");
    const { code } = await run.exited;

    assert.equal(code, StatusSigterm, run.stderr);
    assert.match(run.stdout, /"server_shutdown_started"/);
    assert.match(run.stdout, /"server_shutdown_completed"/);
    await assertNoListener(port);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

test(
  "waiting for server_started reports an early server exit with its output",
  { skip, timeout: 10_000 },
  async (t) => {
    const run = startLauncher(t, {
      pathPrefix: fakeGo(
        t,
        [
          'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
          buildNodeFixture(`
console.log("fixture stdout before exit");
console.error("fixture stderr before exit");
process.exitCode = 7;
`),
        ].join("\n"),
      ),
    });
    await assert.rejects(
      waitReady(run, { timeoutMs: EarlyExitWaitTimeout }),
      /launcher exited before server_started \(7\)\nstdout: fixture stdout before exit\n\nstderr: [\s\S]*fixture stderr before exit/,
    );
  },
);

test(
  "waiting for server_started reports a stalled server with its output",
  { skip, timeout: 10_000 },
  async (t) => {
    const run = startLauncher(t, {
      pathPrefix: fakeGo(
        t,
        [
          'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
          buildNodeFixture(`
console.log("fixture stdout before stall");
console.error("fixture stderr before stall");
setInterval(() => {}, 1000);
`),
        ].join("\n"),
      ),
    });
    await assert.rejects(
      waitReady(run, { timeoutMs: 2_000 }),
      /timed out waiting for server_started\nstdout: fixture stdout before stall\n\nstderr: [\s\S]*fixture stderr before stall/,
    );
  },
);

test(
  "an explicitly set malformed OpenTelemetry resource fails startup",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t, {
      env: { OTEL_RESOURCE_ATTRIBUTES: "invalid_fixture_attribute" },
    });
    assert.equal((await run.exited).code, 1, run.stderr);
    assert.match(serverExitError(run.stdout), /missing value/);
    assert.doesNotMatch(run.stdout, /"server_started"/);
  },
);

test(
  "a process-group SIGINT stops the launcher and the server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t);
    const { port } = await waitReady(run);

    // A terminal Ctrl-C reaches every process of the foreground group.
    process.kill(-run.child.pid, "SIGINT");
    const { code } = await run.exited;

    assert.equal(code, StatusSigint, run.stderr);
    assert.match(run.stdout, /"server_shutdown_completed"/);
    await assertNoListener(port);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

test(
  "a process-group SIGQUIT reaches the server once and leaves no orphan",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t);
    const { port } = await waitReady(run);
    const pids = [...run.childPids];
    assert.ok(pids.length > 0, "the server pid was not recorded");

    // A terminal Ctrl-\ signals every process of the foreground group. Only the
    // launcher is in that group; it must forward the signal to the server
    // instead of dying and orphaning the server.
    process.kill(-run.child.pid, "SIGQUIT");
    const { code } = await run.exited;

    assert.equal(code, StatusSigquit, run.stderr);
    assert.equal(countEvents(run.stderr, "accounts_api_dev_signal"), 1);
    assert.match(run.stderr, /"signal":"SIGQUIT"/);
    // The Go runtime prints one goroutine dump for the one SIGQUIT it receives.
    assert.equal(
      (`${run.stdout}\n${run.stderr}`.match(/SIGQUIT: quit/g) ?? []).length,
      1,
      `stdout: ${run.stdout}\nstderr: ${run.stderr}`,
    );
    // The Go runtime exits at once, so no graceful shutdown completes.
    assert.doesNotMatch(run.stdout, /"server_shutdown_completed"/);
    await waitGone(run, pids, "the server to exit");
    await assertNoListener(port);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

test(
  "an occupied port fails without a server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const holder = await occupy();
    const { port } = holder.address();
    t.after(() => holder.close());
    const run = startLauncher(t, { port });
    const { code } = await run.exited;

    assert.equal(code, 1, run.stderr);
    assert.match(
      serverExitError(run.stdout),
      new RegExp(
        `^listen tcp 127\\.0\\.0\\.1:${port}: .*address already in use$`,
      ),
    );
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

test(
  "an invalid LOG_LEVEL fails without a server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t, { env: { LOG_LEVEL: "bogus" } });
    const { code } = await run.exited;

    assert.equal(code, 1, run.stderr);
    assert.equal(
      serverExitError(run.stdout),
      'LOG_LEVEL must be one of debug, info, warn, error; got "bogus"',
    );
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

test(
  "a build failure exits with the build status and starts no server",
  { skip, timeout: Timeout },
  async (t) => {
    const run = startLauncher(t, {
      pathPrefix: fakeGo(t, "exit 3"),
    });
    const { code } = await run.exited;

    assert.equal(code, 3, run.stderr);
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

// The build output's JavaScript can run under either Node.js package type.
function executionMarkerProgram(marker) {
  return `
import("node:fs").then(({ writeFileSync }) => {
  writeFileSync(${JSON.stringify(marker)}, "");
});
`;
}

for (const type of ["module", "commonjs"]) {
  test(
    `the build-signal executable writes its marker with a spaced Node.js path under ${type} scope`,
    { skip, timeout: Timeout },
    (t) => {
      const dir = mkdtempSync(join(tmpdir(), "accounts-api-execution-"));
      t.after(() => rmSync(dir, { recursive: true, force: true }));
      const executable = join(dir, "accounts-api");
      const marker = join(dir, "executed");
      const nodePath = join(dir, "test runner's node");
      symlinkSync(process.execPath, nodePath);
      writeFileSync(join(dir, "package.json"), JSON.stringify({ type }));
      const pathPrefix = fakeGo(
        t,
        `out="$2"\n${buildNodeFixture(executionMarkerProgram(marker), nodePath)}`,
      );
      execFileSync(join(pathPrefix, "go"), ["-o", executable]);

      execFileSync(executable);
      assert.ok(existsSync(marker), "the fake server did not write its marker");
    },
  );
}

// A fake `go` for the tests that signal the launcher during the build. It
// installs its signal trap before it publishes the ready marker, so a test that
// waits for the marker never signals a build that cannot handle the signal yet.
// On the signal it completes a build and exits 0: it writes a runnable program
// to the -o path, then records "build-ok" as its last step. The program records
// "executed" when it starts. The markers live in a test-owned directory outside
// the launcher's TMPDIR (which the launcher's own cleanup assertion inspects).
// The launcher reports the signal status whether or not the build succeeded and
// whether or not the built program ran, so the tests assert both markers:
// without them a failed build and a launcher that runs the program after the
// signal would pass every other assertion.
function signalDuringBuildFixture(t, signal) {
  const markerDir = mkdtempSync(join(tmpdir(), "accounts-api-marker-"));
  t.after(() => rmSync(markerDir, { recursive: true, force: true }));
  const markers = {
    ready: join(markerDir, "trap-ready"),
    buildOk: join(markerDir, "build-ok"),
    executed: join(markerDir, "executed"),
  };
  const program = executionMarkerProgram(markers.executed);
  const script = [
    'while [ $# -gt 0 ]; do if [ "$1" = "-o" ]; then out="$2"; fi; shift; done',
    "sleep 60 &",
    "pid=$!",
    "finish() {",
    "  kill $pid",
    `  ${buildNodeFixture(program)} && touch "$BUILD_OK"`,
    "  exit 0",
    "}",
    `trap finish ${signal}`,
    'touch "$READY"',
    "wait $pid",
  ].join("\n");
  return {
    markers,
    env: { READY: markers.ready, BUILD_OK: markers.buildOk },
    pathPrefix: fakeGo(t, script),
  };
}

function assertBuiltAndNeverRan(markers) {
  assert.equal(
    existsSync(markers.buildOk),
    true,
    "the signal handler did not complete a successful build",
  );
  assert.equal(
    existsSync(markers.executed),
    false,
    "the built program ran after the signal",
  );
}

test(
  "SIGTERM during the build never starts the server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    // The fake go waits, then on SIGTERM completes a build and exits 0. A
    // launcher that ignored the termination would run the built program next.
    const { markers, env, pathPrefix } = signalDuringBuildFixture(t, "TERM");
    const run = startLauncher(t, { env, pathPrefix });
    await waitFor(run, () => existsSync(markers.ready), "the build trap");

    process.kill(run.child.pid, "SIGTERM");
    const { code } = await run.exited;

    assert.equal(code, StatusSigterm, run.stderr);
    assertBuiltAndNeverRan(markers);
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
  },
);

for (const [signal, status] of [
  ["INT", StatusSigint],
  ["QUIT", StatusSigquit],
]) {
  test(
    `a process-group SIG${signal} during the build never starts the server`,
    { skip, timeout: Timeout * 2 },
    async (t) => {
      const { markers, env, pathPrefix } = signalDuringBuildFixture(t, signal);
      const run = startLauncher(t, { env, pathPrefix });
      await waitFor(run, () => existsSync(markers.ready), "the build trap");

      process.kill(-run.child.pid, `SIG${signal}`);
      const { code } = await run.exited;

      assert.equal(code, status, run.stderr);
      assert.equal(countEvents(run.stderr, "accounts_api_dev_signal"), 1);
      assertBuiltAndNeverRan(markers);
      assert.doesNotMatch(run.stdout, /"server_started"/);
      assert.deepEqual(
        readdirSync(run.tmp),
        [],
        "build output was not removed",
      );
    },
  );
}

// Polls until none of the processes runs.
const waitGone = (run, pids, what) =>
  waitFor(run, () => pids.every((pid) => !isRunning(pid)), what, {
    allowExit: true,
  });

test(
  "the test cleanup kills the running server and frees its port",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const run = startLauncher(t);
    const { port } = await waitReady(run);
    const pids = [...run.childPids];
    assert.ok(pids.length > 0, "the server pid was not recorded");
    assert.ok(pids.every(isRunning), "the recorded server is not running");
    assert.equal(await portInUse(port), true, "the server is not listening");

    stopLauncher(run);

    await run.exited;
    await waitGone(run, pids, "the server to be killed");
    await assertNoListener(port);
    assert.equal(existsSync(run.tmp), false, "the test TMPDIR was not removed");
  },
);

// A fake `go` whose build leaves a background descendant in the build's process
// group, like the signal fixtures do, but never cleans it up itself. The
// descendant is a shell loop around `sleep`, and it publishes "<shell pid>
// <loop pid>" in the fixture's pids file (written to a temporary name first and
// renamed, so a reader never sees a partial line). It inherits the launcher's
// output pipes, so the launcher's `close` event cannot settle while it runs. Its
// self-exit deadline is far above every test timeout, so a cleanup that misses
// it fails the test instead of waiting it out. With `ignoreTerm` the shell and
// the loop ignore SIGTERM (an ignored disposition survives fork and exec), so
// the supervisor's SIGTERM after the launcher died does not end them and only a
// group SIGKILL does.
//
// The fixture teardown is independent of the launcher cleanup under test. As in
// `createDescendantFixture`, it asks processes that are still recorded to leave
// through the stop marker and never signals a PID read from a file.
const BackgroundDescendantSelfExitSeconds = 300;
function backgroundDescendantFixture(t, { ignoreTerm = false } = {}) {
  const fixture = descendantPidsFile(t);
  const script = [
    ...(ignoreTerm ? ["trap '' TERM"] : []),
    `(${descendantLoopFor(BackgroundDescendantSelfExitSeconds)}) &`,
    'echo "$$ $!" > "$PIDS_FILE.tmp" && mv "$PIDS_FILE.tmp" "$PIDS_FILE"',
    "wait",
    // Reached only after the stop request or the self-exit deadline: fail the
    // build so the launcher does not start a server that was never built.
    "exit 1",
  ].join("\n");
  return Object.assign(fixture, {
    env: { PIDS_FILE: fixture.pidsFile },
    pathPrefix: fakeGo(t, script),
    // Resolves once the fake build has published its pids and returns them.
    async waitForPids(run) {
      await waitFor(
        run,
        () => recordedPids(fixture.pidsFile).length === 2,
        "the build descendant",
      );
      return recordedPids(fixture.pidsFile);
    },
  });
}

// Resolves once the launcher's `close` event fired, which needs every output
// pipe closed. A leftover descendant that holds a pipe keeps it pending.
async function waitClosed(run) {
  await waitFor(run, () => run.exit, "the launcher's output pipes to close");
}

test(
  "the test cleanup kills a background descendant of the build group",
  { skip, timeout: Timeout },
  async (t) => {
    const fixture = backgroundDescendantFixture(t);
    const run = startLauncher(t, {
      env: fixture.env,
      pathPrefix: fixture.pathPrefix,
    });
    const pids = await fixture.waitForPids(run);
    assert.ok(pids.every(isRunning), "the fake build did not start");

    // No signal reaches the fake build's trap or the launcher beforehand: the
    // shell and the sleep end only through the cleanup's group kill.
    stopLauncher(run);

    await waitClosed(run);
    await waitGone(run, pids, "the build and its descendant to be killed");
    // They stopped, so the fixture teardown has nothing left to stop.
    fixture.confirmStopped();
    assert.equal(existsSync(run.tmp), false, "the test TMPDIR was not removed");
  },
);

test(
  "the test cleanup kills a recorded build group after the launcher died",
  { skip, timeout: Timeout },
  async (t) => {
    // The shell and the sleep ignore the supervisor's SIGTERM, so after the
    // launcher died they live until the supervisor's SIGKILL, five seconds later.
    const fixture = backgroundDescendantFixture(t, { ignoreTerm: true });
    const run = startLauncher(t, {
      env: fixture.env,
      pathPrefix: fixture.pathPrefix,
    });
    const pids = await fixture.waitForPids(run);
    recordChildren(run);
    assert.ok(run.childPids.size > 0, "no child of the launcher was recorded");

    // The launcher's own group holds the launcher only, so the build group, with
    // the descendant that holds the output pipes, survives its death.
    process.kill(-run.child.pid, "SIGKILL");
    assert.ok(pids.every(isRunning), "the build group ended with the launcher");

    // The launcher is gone, so the cleanup finds no children of it and has only
    // the recorded pids to work with.
    stopLauncher(run);

    await waitClosed(run);
    await waitGone(run, pids, "the build and its descendant to be killed");
    // They stopped, so the fixture teardown has nothing left to stop.
    fixture.confirmStopped();
    assert.equal(existsSync(run.tmp), false, "the test TMPDIR was not removed");
  },
);

for (const ignoreTerm of [false, true]) {
  const variant = ignoreTerm ? "a build that ignores SIGTERM" : "a build";
  test(
    `the background descendant teardown stops ${variant} without signalling it`,
    { skip, timeout: Timeout },
    async (t) => {
      const kill = t.mock.method(process, "kill", () => {
        throw new Error("teardown must not signal a recorded PID");
      });
      const fixture = backgroundDescendantFixture(t, { ignoreTerm });
      // The fake build runs without a launcher, so only the fixture teardown
      // can end it, as after a test that failed while it was still running.
      const build = spawn(join(fixture.pathPrefix, "go"), [], {
        env: { ...process.env, ...fixture.env },
        stdio: "ignore",
      });
      const exited = new Promise((resolve) =>
        build.once("exit", (code, signal) => resolve([code, signal])),
      );
      const pids = await fixture.waitForPids({ stdout: "", stderr: "" });
      assert.ok(pids.every(isRunning), "the fake build did not start");

      assert.deepEqual(await fixture.teardown(), []);

      assert.deepEqual(await exited, [1, null]);
      assert.equal(kill.mock.callCount(), 0);
    },
  );
}

// The launcher installs its signal handlers before calling mkdtemp. Hold that
// call until the test observes the signal acknowledgement so a delay in the
// test runner cannot let the build start early.
const mkdtempHoldPreload = `
import { existsSync } from "node:fs";
import fs from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { setTimeout } from "node:timers/promises";
const mkdtemp = fs.mkdtemp;
fs.mkdtemp = async (...args) => {
  console.error(JSON.stringify({ event: "test_mkdtemp_waiting" }));
  while (!existsSync(process.env.MKDTEMP_RELEASE_FILE)) {
    await setTimeout(50);
  }
  return mkdtemp(...args);
};
// Propagate the replacement to the named ESM imports of node:fs/promises.
syncBuiltinESMExports();
`;

test(
  "SIGTERM before the build starts never runs the build or the server",
  { skip, timeout: Timeout * 2 },
  async (t) => {
    const supportDir = mkdtempSync(join(tmpdir(), "accounts-api-preload-"));
    t.after(() => rmSync(supportDir, { recursive: true, force: true }));
    const preload = join(supportDir, "hold-mkdtemp.mjs");
    const releaseFile = join(supportDir, "release-mkdtemp");
    writeFileSync(preload, mkdtempHoldPreload);
    const marker = join(supportDir, "go-started");
    // Any invocation of go leaves the marker. It exits non-zero at once so a
    // launcher that wrongly starts the build does not hang the test.
    const run = startLauncher(t, {
      env: {
        MARKER: marker,
        MKDTEMP_RELEASE_FILE: releaseFile,
        NODE_OPTIONS: `--import=${pathToFileURL(preload).href}`,
      },
      pathPrefix: fakeGo(t, ['touch "$MARKER"', "exit 1"].join("\n")),
    });
    await waitFor(
      run,
      () => countEvents(run.stderr, "test_mkdtemp_waiting") > 0,
      "mkdtemp to wait for release",
    );

    // The launcher is waiting for mkdtemp, so there is no child to forward the
    // signal to; the launcher has to act on it before it starts the build.
    process.kill(run.child.pid, "SIGTERM");
    await waitFor(
      run,
      () =>
        run.stderr
          .split("\n")
          .slice(0, -1)
          .some(
            (line) =>
              line.includes('"event":"accounts_api_dev_signal"') &&
              JSON.parse(line).signal === "SIGTERM",
          ),
      "the launcher's SIGTERM acknowledgement",
    );
    writeFileSync(releaseFile, "");
    const { code } = await run.exited;

    assert.equal(code, StatusSigterm, run.stderr);
    assert.equal(existsSync(marker), false, "go was started after the signal");
    assert.doesNotMatch(run.stdout, /"server_started"/);
    assert.equal(countEvents(run.stderr, "accounts_api_dev_signal"), 1);
    assert.deepEqual(readdirSync(run.tmp), [], "build output was not removed");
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
const descendantLoopFor = (seconds) =>
  `n=0; while [ ! -e "$PIDS_FILE.stop" ] && [ "$n" -lt ${seconds} ]; do sleep 1; n=$((n+1)); done`;
const descendantLoop = descendantLoopFor(DescendantSelfExitSeconds);
const lingeringDescendant = [
  `(${descendantLoop}) >/dev/null 2>&1 </dev/null &`,
  'echo "$!" > "$PIDS_FILE"',
];
const failingBuildScript = [...lingeringDescendant, "exit 37"].join("\n");
// The built "server" records, as its first action, whether the build
// descendant is still running, and then exits. A zombie has ended, so it counts
// as gone like in `isRunning`. The record is the only evidence of the order of
// events: after the launcher exits, the descendant is gone in either order.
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
  observe = (pids) => pids.filter(isRunning),
  timeoutMs = DescendantStopTimeoutMs,
} = {}) {
  const dir = mkdtempSync(join(tmpdir(), "accounts-api-drain-"));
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
    const run = startLauncher(t, {
      env: { PIDS_FILE: pidsFile },
      pathPrefix: fakeGo(t, failingBuildScript),
    });
    const { code } = await run.exited;
    const tmp = run.tmp;
    const output = run.stdout + run.stderr;

    // The build status survives the drain, and no server ran.
    assert.equal(code, 37, output);
    assert.doesNotMatch(output, /server_started/);
    const pid = descendantPid(pidsFile);
    assert.ok(pid > 1, "the fake build did not publish its descendant");
    assert.equal(
      isRunning(pid),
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
    const run = startLauncher(t, {
      env: { PIDS_FILE: pidsFile },
      pathPrefix: fakeGo(t, succeedingBuildScript),
    });
    const { code } = await run.exited;
    const tmp = run.tmp;
    const output = run.stdout + run.stderr;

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
      isRunning(pid),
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
    assert.equal(isRunning(child.pid), true);

    assert.deepEqual(await fixture.teardown(), []);

    assert.equal(existsSync(fixture.dir), false, "the fixture was not removed");
    // The descendant left on its own, with its exit status and no signal.
    assert.deepEqual(await exited, [0, null]);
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
    const wrapperDir = mkdtempSync(join(tmpdir(), "accounts-api-subreaper-"));
    t.after(() => rmSync(wrapperDir, { recursive: true, force: true }));
    const wrapperFile = join(wrapperDir, "subreaper.py");
    writeFileSync(wrapperFile, subreaperWrapper);
    const startedFile = `${pidsFile}.started`;
    const releasedFile = `${pidsFile}.released`;
    const run = startLauncher(t, {
      env: { PIDS_FILE: pidsFile },
      pathPrefix: fakeGo(t, zombieRecordingBuildScript),
      wrapper: [
        "python3",
        "-I",
        wrapperFile,
        pidsFile,
        startedFile,
        releasedFile,
      ],
    });
    const { code } = await run.exited;
    const output = run.stdout + run.stderr;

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
      readdirSync(run.tmp),
      [],
      "the build directory was not removed",
    );
    // The wrapper reaped the descendant, so nothing is left to stop.
    fixture.confirmStopped();
  },
);

// Linux build group wait with a process table. The tests drive
// `waitForGroupGone` with a simulated clock, group probe and process table, so
// they spawn nothing and run on every platform.
const ProbeGroupId = 4321;
const ProbeGroupPollMs = 50;
const ProbeGroupGraceMs = 5000;
const ProbeTimeoutMs = 500;
const esrch = () =>
  Object.assign(new Error("no such process"), { code: "ESRCH" });
const processRows = (...rows) =>
  `${rows.map(([pid, group, state]) => `${pid} ${group} ${state}`).join("\n")}\n`;

function simulatedProcessTable({ rowsAt, groupGoneAfterMs = Infinity }) {
  let timeMs = 1_000;
  const startMs = timeMs;
  const sim = {
    probes: 0,
    inspections: [],
    sleeps: [],
    elapsedMs: () => timeMs - startMs,
    options: {
      platform: "linux",
      now: () => timeMs,
      sleep: async (ms) => {
        sim.sleeps.push(ms);
        timeMs += ms;
      },
      kill: () => {
        sim.probes += 1;
        if (timeMs - startMs >= groupGoneAfterMs) throw esrch();
      },
      listProcesses: (budgetMs) => {
        sim.inspections.push(budgetMs);
        return rowsAt(timeMs - startMs);
      },
    },
  };
  return sim;
}

test("the group wait continues while a live member remains and ends at the first poll that finds only zombies", async () => {
  const sim = simulatedProcessTable({
    rowsAt: (elapsedMs) =>
      elapsedMs < 200
        ? processRows(
            [900, 100, "S"],
            [901, ProbeGroupId, "Z"],
            [902, ProbeGroupId, "S"],
          )
        : processRows([900, 100, "S"], [901, ProbeGroupId, "Z"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  // The live member leaves at 200 ms; the wait ends at that poll.
  assert.equal(sim.elapsedMs(), 200);
  assert.equal(sim.sleeps.length, 200 / ProbeGroupPollMs);
  assert.equal(sim.inspections.length, 200 / ProbeGroupPollMs + 1);
});

test("the group wait ends at the first poll when the group has only zombies", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () =>
      processRows([901, ProbeGroupId, "Z"], [902, ProbeGroupId, "Z+"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), 0);
  assert.deepEqual(sim.sleeps, []);
  assert.equal(sim.probes, 1);
});

test("the group wait ignores live processes of other groups and the group leader's zombie", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () =>
      processRows(
        [1, 1, "Ss"],
        [900, 100, "S"],
        [4321, ProbeGroupId, "Z"],
        [43210, 43210, "S"],
      ),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), 0);
});

test("the group wait stays bounded by the grace period while a live member remains", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () => processRows([902, ProbeGroupId, "S"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.equal(sim.elapsedMs(), ProbeGroupGraceMs);
  assert.equal(sim.probes, ProbeGroupGraceMs / ProbeGroupPollMs);
});

test("the group wait falls back to the group check when the process table is unavailable", async () => {
  for (const failure of [
    () => {
      throw Object.assign(new Error("spawn ps ENOENT"), { code: "ENOENT" });
    },
    () => {
      throw Object.assign(new Error("spawnSync ps ETIMEDOUT"), {
        code: "ETIMEDOUT",
      });
    },
  ]) {
    // The group stays: the wait lasts the whole grace period.
    const stays = simulatedProcessTable({ rowsAt: failure });
    await waitForGroupGone(ProbeGroupId, stays.options);
    assert.equal(stays.elapsedMs(), ProbeGroupGraceMs);
    assert.equal(stays.probes, ProbeGroupGraceMs / ProbeGroupPollMs);
    // The group ends: the group check ends the wait, as without the table.
    const ends = simulatedProcessTable({
      rowsAt: failure,
      groupGoneAfterMs: 300,
    });
    await waitForGroupGone(ProbeGroupId, ends.options);
    assert.equal(ends.elapsedMs(), 300);
  }
});

test("the group wait never reads the process table of a group that is gone or off Linux", async () => {
  const gone = simulatedProcessTable({
    rowsAt: () => assert.fail("the table of a gone group was read"),
    groupGoneAfterMs: 0,
  });
  await waitForGroupGone(ProbeGroupId, gone.options);
  assert.deepEqual(gone.inspections, []);

  for (const platform of ["darwin", "win32", "freebsd"]) {
    const other = simulatedProcessTable({
      rowsAt: () => assert.fail(`the table was read on ${platform}`),
    });
    await waitForGroupGone(ProbeGroupId, { ...other.options, platform });
    assert.equal(other.elapsedMs(), ProbeGroupGraceMs);
    assert.deepEqual(other.inspections, []);
  }
});

test("the group wait gives each inspection only the time left before its deadline", async () => {
  const sim = simulatedProcessTable({
    rowsAt: () => processRows([902, ProbeGroupId, "S"]),
  });
  await waitForGroupGone(ProbeGroupId, sim.options);
  assert.ok(sim.inspections.length > 0);
  assert.ok(sim.inspections.every((ms) => ms >= 1 && ms <= ProbeTimeoutMs));
  const last = sim.inspections.at(-1);
  assert.equal(last, ProbeGroupPollMs);
});

// The group wait is measured with the monotonic clock. These tests drive
// `waitForGroupGone` with a simulated monotonic clock that only the injected
// sleep advances, and they step `Date.now` by a wall-clock offset at the first
// poll. They spawn nothing, so they run on every platform.
const GroupGraceMs = 5000;
const GroupPollMs = 50;
const WallClockSteps = [0, 60_000, -60_000];

function simulatedGroupWait(t, { wallStepMs, goneAfterMs = Infinity }) {
  let monotonicMs = 1_000;
  let wallMs = 1_700_000_000_000;
  const startMs = monotonicMs;
  const sleeps = [];
  const kills = [];
  t.mock.method(Date, "now", () => wallMs);
  t.mock.method(performance, "now", () => monotonicMs);
  return {
    sleeps,
    kills,
    elapsedMs: () => monotonicMs - startMs,
    wait: () =>
      waitForGroupGone(4242, {
        // A live member keeps the group, so the group check decides.
        platform: "linux",
        listProcesses: () => "4300 4242 S\n",
        kill: (pid, signal) => {
          kills.push([pid, signal]);
          if (monotonicMs - startMs >= goneAfterMs) {
            throw Object.assign(new Error("no such process"), {
              code: "ESRCH",
            });
          }
        },
        sleep: async (ms) => {
          sleeps.push(ms);
          // The wall clock steps once, at the first poll, and then follows
          // the monotonic clock.
          wallMs += (sleeps.length === 1 ? wallStepMs : 0) + ms;
          monotonicMs += ms;
        },
      }),
  };
}

for (const wallStepMs of WallClockSteps) {
  test(`the group wait expires after the grace period of monotonic time with a wall-clock step of ${wallStepMs} ms`, (t) =>
    simulatedGroupWaitExpires(t, wallStepMs));
  test(`the group wait returns at the poll that finds the group gone with a wall-clock step of ${wallStepMs} ms`, (t) =>
    simulatedGroupWaitGone(t, wallStepMs));
}

async function simulatedGroupWaitExpires(t, wallStepMs) {
  const sim = simulatedGroupWait(t, { wallStepMs });
  await sim.wait();
  assert.equal(sim.elapsedMs(), GroupGraceMs, "the wait ignored the grace");
  assert.equal(sim.sleeps.length, GroupGraceMs / GroupPollMs);
  assert.ok(sim.sleeps.every((ms) => ms === GroupPollMs));
  assert.equal(sim.kills.length, GroupGraceMs / GroupPollMs);
  assert.ok(sim.kills.every(([pid, signal]) => pid === -4242 && signal === 0));
}

async function simulatedGroupWaitGone(t, wallStepMs) {
  const sim = simulatedGroupWait(t, { wallStepMs, goneAfterMs: 350 });
  await sim.wait();
  // The probe at 350 ms throws ESRCH, so the wait ends there without sleeping.
  assert.equal(sim.elapsedMs(), 350);
  assert.equal(sim.sleeps.length, 7);
  assert.equal(sim.kills.length, 8);
}

test("the group wait probes a group that is already gone once", async () => {
  const kills = [];
  await waitForGroupGone(4242, {
    kill: (pid, signal) => {
      kills.push([pid, signal]);
      throw Object.assign(new Error("no such process"), { code: "ESRCH" });
    },
    sleep: async () => assert.fail("a gone group must not be waited for"),
  });
  assert.deepEqual(kills, [[-4242, 0]]);
});
