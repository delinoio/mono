// SPDX-License-Identifier: Apache-2.0
// Covers state directory selection and propagation to the proxy and app tasks.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, sep } from "node:path";
import { createInterface } from "node:readline";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  fakeProbe,
  installProbeStub,
  probeImportArgs,
} from "./fixture-portless-probe.mjs";
import { createPsFixture } from "./fixture-portless-ps.mjs";
import { spawnProcessGroup } from "./fixture-process.mjs";

// Preflight ignores state that a group can write to. Keep the fixture
// directories private where the developer's umask is 0002.
process.umask(0o022);

const root = fileURLToPath(new URL("../..", import.meta.url));
const preflight = "start-portless-proxy.mjs";
const launcher = "start-dev.mjs";
const appNames = ["web", "web-sibling"];

const pinnedVersion = "0.18.1";
const outdatedVersion = "0.15.8";
const stubProxyPid = 12345;

// The version check reads the proxy command with `ps`, which Windows lacks.
const psSkip =
  process.platform === "win32" ? "needs POSIX proxy lookup" : false;
const windowsOnly = {
  skip: process.platform !== "win32" && "covers the Windows netstat lookup",
};

// A fake portless CLI that records its arguments, cwd and state override.
const fakeCli = `
import { appendFileSync } from "node:fs";
const args = process.argv.slice(2);
appendFileSync(
  process.env.FAKE_PORTLESS_RECORD,
  JSON.stringify({
    args,
    cwd: process.cwd(),
    stateDir: process.env.PORTLESS_STATE_DIR ?? null,
  }) + "\\n",
);
if (args[0] === "proxy") process.exitCode = Number(process.env.FAKE_PORTLESS_STATUS);
`;

// Keep the Portless command alive with status zero until the test closes stdin.
const signalCountingPortless =
  fakeCli +
  `
for (const signal of ["SIGTERM", "SIGINT"]) {
  process.on(signal, () => console.log(signal));
}
process.stdin.on("end", () => console.log("Portless exiting with status 0"));
process.stdin.resume();
console.log("ready", args.join(" "));
`;

// A fake Turbo CLI that runs Portless from each task's working directory.
const fakeTurbo = `
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { join } from "node:path";
assert.deepEqual(process.argv.slice(2, 4), ["run", "dev"]);
assert.match(process.argv[4], /^--concurrency=[0-9]+$/);
assert.equal(process.argv.length, 5);
for (const name of ${JSON.stringify(appNames)}) {
  const result = spawnSync(
    process.execPath,
    [join("node_modules", "portless", "dist", "cli.js"), "run"],
    { cwd: join(process.cwd(), "apps", name), stdio: "inherit" },
  );
  assert.equal(result.status, 0);
}
`;

// A fake Turbo CLI that waits for the test to close stdin after a signal.
const signalCountingTurbo = `
import assert from "node:assert/strict";
assert.deepEqual(process.argv.slice(2, 4), ["run", "dev"]);
assert.match(process.argv[4], /^--concurrency=[0-9]+$/);
assert.deepEqual(process.argv.slice(5), ["--filter=web"]);
assert.equal(process.env.PORTLESS, "0");
for (const signal of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  process.on(signal, () => console.log(signal));
}
process.stdin.on("end", () => { process.exitCode = 42; });
process.stdin.resume();
console.log("ready");
`;

const recordTurboArgs = "console.log(JSON.stringify(process.argv.slice(2)));";

// Creates a repository fixture with two Portless apps and a Turbo CLI.
function fixture(t, turboCli = fakeTurbo) {
  // The real path keeps working directories comparable where the temporary
  // directory is a symbolic link, as on macOS.
  const dir = realpathSync(mkdtempSync(join(tmpdir(), "portless-state-dir-")));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "scripts", "dev"), { recursive: true });
  mkdirSync(join(dir, "scripts", "ci"), { recursive: true });
  copyFileSync(
    join(root, "scripts", "ci", "workspace-node.mjs"),
    join(dir, "scripts", "ci", "workspace-node.mjs"),
  );
  for (const script of [
    preflight,
    launcher,
    "with-infisical.mjs",
    "turbo-signal-hold.cjs",
  ]) {
    copyFileSync(
      join(root, "scripts", "dev", script),
      join(dir, "scripts", "dev", script),
    );
  }
  installProbeStub(dir);
  const turboDir = join(dir, "node_modules", "turbo");
  mkdirSync(turboDir, { recursive: true });
  writeFileSync(
    join(turboDir, "package.json"),
    JSON.stringify({ bin: { turbo: "./cli.mjs" } }),
  );
  writeFileSync(join(turboDir, "cli.mjs"), turboCli);
  const [appDir, siblingDir] = appNames.map((name) => addFakeApp(dir, name));
  return { dir, appDir, siblingDir };
}

function proxyCliPath(dir) {
  return join(dir, "global", "portless", "dist", "cli.js");
}

function proxyCliPathHasWhitespace(dir) {
  return /\s/.test(proxyCliPath(dir));
}

function versionedProxyFixture(t) {
  const repo = fixture(t);
  // Preflight splits the ps command on whitespace. Keep these PID checks
  // skipped for spaced CLI paths until preflight can detect their versions.
  if (proxyCliPathHasWhitespace(repo.dir)) {
    t.skip("whitespace in the proxy CLI path prevents version detection");
    return null;
  }
  return repo;
}

function addFakeApp(dir, name) {
  const appDir = join(dir, "apps", name);
  mkdirSync(appDir, { recursive: true });
  writeFileSync(
    join(appDir, "package.json"),
    JSON.stringify({
      name,
      scripts: { dev: "portless run --prefix=" },
    }),
  );
  const portlessDir = join(appDir, "node_modules", "portless");
  mkdirSync(join(portlessDir, "dist"), { recursive: true });
  writeFileSync(
    join(portlessDir, "package.json"),
    JSON.stringify({
      name: "portless",
      version: pinnedVersion,
      type: "module",
      bin: { portless: "./dist/cli.js" },
    }),
  );
  writeFileSync(join(portlessDir, "dist", "cli.js"), fakeCli);
  return appDir;
}

function writeProxyPid(stateDir, pid) {
  mkdirSync(stateDir, { recursive: true, mode: 0o700 });
  writeFileSync(join(stateDir, "proxy.pid"), String(pid), { mode: 0o600 });
}

// Install the package that the command from ps points to.
function recordOutdatedProxy(dir, stateDir, pid = stubProxyPid) {
  const cli = proxyCliPath(dir);
  const dist = dirname(cli);
  mkdirSync(dist, { recursive: true });
  writeFileSync(
    join(dist, "..", "package.json"),
    JSON.stringify({ name: "portless", version: outdatedVersion }),
  );
  writeFileSync(cli, "");
  writeProxyPid(stateDir, pid);
  // The proxy writes its log, which shows that the state directory owns it.
  const proxyLog = join(stateDir, "proxy.log");
  writeFileSync(proxyLog, "", { mode: 0o600 });
  return { pid, command: `node ${cli} proxy start --foreground`, proxyLog };
}

// Linux reads /proc for process identity. The unsafe-state cases also check
// that the recorded process stays alive.
function startLiveProcess(t) {
  const proxy = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], {
    stdio: "ignore",
  });
  t.after(() => proxy.kill());
  assert.ok(proxy.pid);
  return proxy.pid;
}

function fixtureStartTime(pid) {
  if (process.platform !== "linux") return "Sat Nov 28 10:00:00 2026";
  return /^\d+ \(.*\) (?:\S+ ){19}(\d+)/.exec(
    readFileSync(`/proc/${pid}/stat`, "utf8"),
  )[1];
}

// Returns the inherited shell environment without the Portless variables that
// select the proxy mode, port and state directory. A developer shell with
// PORTLESS_HTTPS=0 or PORTLESS_PORT set would otherwise change which port the
// launcher probes and break fixtures that assume the default HTTPS proxy.
function shellEnvWithoutPortless() {
  const {
    PORTLESS: _shellPortless,
    PORTLESS_HTTPS: _shellHttps,
    PORTLESS_PORT: _shellPort,
    PORTLESS_STATE_DIR: _shellStateDir,
    PORTLESS_UNPRIVILEGED: _shellUnprivileged,
    ...shellEnv
  } = process.env;
  return shellEnv;
}

// Runs the requested entry point from the fixture root.
function run(
  dir,
  {
    stateDir,
    home = dir,
    script = preflight,
    portless,
    proxyStatus = 0,
    probe = "refused",
    netstat = {},
    stubProbe = true,
    mode,
    psOptions,
    infisical,
    pgCtl,
    args = [],
  },
) {
  const record = join(dir, "record.jsonl");
  const ps = createPsFixture(dir, psOptions);
  if (infisical) {
    writeFileSync(join(dir, "bin", "infisical"), infisical, { mode: 0o700 });
  }
  if (pgCtl) {
    writeFileSync(join(dir, "bin", "pg_ctl"), pgCtl, { mode: 0o700 });
  }
  const env = {
    ...shellEnvWithoutPortless(),
    HOME: home,
    USERPROFILE: home,
    FAKE_PORTLESS_RECORD: record,
    FAKE_PORTLESS_STATUS: String(proxyStatus),
    FAKE_PORTLESS_PROBE: JSON.stringify(
      typeof probe === "string" ? { 443: probe } : probe,
    ),
    FAKE_PORTLESS_NETSTAT: JSON.stringify(netstat),
    ...mode,
    ...ps.env,
  };
  if (portless !== undefined) env.PORTLESS = portless;
  if (stateDir !== undefined) env.PORTLESS_STATE_DIR = stateDir;
  const result = spawnSync(
    process.execPath,
    [
      ...(stubProbe ? probeImportArgs(dir) : []),
      join(dir, "scripts", "dev", script),
      ...args,
    ],
    { encoding: "utf8", env, cwd: dir },
  );
  const calls = existsSync(record)
    ? readFileSync(record, "utf8")
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line))
    : [];
  return { ...result, calls, psCalls: ps.readCalls() };
}

function stopThenStart(appDir, stateDir = null) {
  return [
    { args: ["proxy", "stop"], cwd: appDir, stateDir },
    ...startOnly(appDir, stateDir),
  ];
}

function startOnly(appDir, stateDir = null) {
  return [{ args: ["proxy", "start"], cwd: appDir, stateDir }];
}

test(
  "resolves a relative state directory against the app directory",
  { skip: psSkip },
  (t) => {
    const repo = versionedProxyFixture(t);
    if (repo === null) return;
    const { dir, appDir } = repo;
    const stateDir = join(appDir, ".portless-probe");
    const psOptions = recordOutdatedProxy(dir, stateDir);
    const result = run(dir, { stateDir: ".portless-probe", psOptions });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, stopThenStart(appDir, stateDir));
    assert.match(result.stderr, /portless_proxy_outdated/);
  },
);

test("uses an absolute state directory as written", { skip: psSkip }, (t) => {
  const repo = versionedProxyFixture(t);
  if (repo === null) return;
  const { dir, appDir } = repo;
  const stateDir = join(dir, "absolute-state");
  const psOptions = recordOutdatedProxy(dir, stateDir);
  const result = run(dir, { stateDir, psOptions });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, stopThenStart(appDir, stateDir));
});

test(
  "reads ~/.portless when the state directory is unset",
  { skip: psSkip },
  (t) => {
    const repo = versionedProxyFixture(t);
    if (repo === null) return;
    const { dir, appDir } = repo;
    const home = join(dir, "home");
    const psOptions = recordOutdatedProxy(dir, join(home, ".portless"));
    const result = run(dir, { home, psOptions });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, stopThenStart(appDir));
  },
);

function appCalls(appDir, siblingDir, stateDir) {
  return [appDir, siblingDir].map((cwd) => ({ args: ["run"], cwd, stateDir }));
}

test("root dev shares the preflight app's relative state directory", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const stateDir = join(appDir, ".portless-probe");
  const psOptions = psSkip ? undefined : recordOutdatedProxy(dir, stateDir);
  const detectsOutdatedProxy = !psSkip && !proxyCliPathHasWhitespace(dir);
  const result = run(dir, {
    script: launcher,
    stateDir: ".portless-probe",
    psOptions,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(
    result.psCalls,
    psSkip
      ? []
      : [{ args: ["-o", "command=", "-p", String(stubProxyPid)], status: 0 }],
  );
  assert.deepEqual(result.calls, [
    ...(detectsOutdatedProxy
      ? stopThenStart(appDir, stateDir)
      : startOnly(appDir, stateDir)),
    ...appCalls(appDir, siblingDir, stateDir),
  ]);
  if (detectsOutdatedProxy) {
    assert.match(result.stderr, /portless_proxy_outdated/);
  } else {
    assert.doesNotMatch(result.stderr, /portless_proxy_outdated/);
  }
});

test("root dev passes the absolute override through as supplied", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const stateDir = join(dir, "absolute-state") + sep + ".";
  const result = run(dir, { script: launcher, stateDir });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    ...startOnly(appDir, stateDir),
    ...appCalls(appDir, siblingDir, stateDir),
  ]);
});

test("root dev leaves the state directory unset by default", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const result = run(dir, { script: launcher });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    ...startOnly(appDir),
    ...appCalls(appDir, siblingDir, null),
  ]);
});

test("root dev exits before Turbo when the proxy preflight fails", (t) => {
  const { dir, appDir } = fixture(t);
  const result = run(dir, { script: launcher, proxyStatus: 3 });
  assert.equal(result.status, 3, result.stderr);
  assert.deepEqual(result.calls, startOnly(appDir));
  assert.match(result.stderr, /portless_proxy_start_failed/);
});

const fakeInfisical = `#!/bin/sh
printf '"%s"\\n' "$*" >> "$FAKE_PORTLESS_RECORD"
[ -f .infisical.yaml ] || exit 11
[ -z "$INFISICAL_TOKEN$INFISICAL_PROFILE$TOKEN$LOG_LEVEL" ] || exit 12
case "$*" in
  "login status --silent")
    echo "private session details"
    [ -f session ] ;;
  login)
    echo "interactive login"
    case "$FAKE_LOGIN" in
      fail) exit 7 ;;
      cancel) exit 0 ;;
      interrupt)
        # Stay in login until the launcher relays SIGTERM. An immediate exit
        # can report success before the launcher handles the signal.
        exec "$FAKE_LOGIN_NODE" -e '
          const guard = setTimeout(() => process.exit(1), 5000);
          process.once("SIGTERM", () => {
            clearTimeout(guard);
            console.log("login received SIGTERM");
          });
          process.kill(process.ppid, "SIGTERM");
        ' ;;
      *) : > session ;;
    esac ;;
  *) exit 13 ;;
esac
`;
const loginStatus = "login status --silent";
const posixCli = {
  skip: process.platform === "win32" && "needs a POSIX CLI fixture",
};

test("root dev signs in once before the proxy and Turbo", posixCli, (t) => {
  const { dir, appDir } = fixture(t, recordTurboArgs);
  writeFileSync(join(dir, ".infisical.yaml"), "");
  const result = run(dir, {
    script: launcher,
    infisical: fakeInfisical,
    mode: {
      INFISICAL_TOKEN: "unused",
      INFISICAL_PROFILE: "other",
      TOKEN: "unused",
      LOG_LEVEL: "debug",
    },
    args: ["--", "--help"],
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    loginStatus,
    "login",
    loginStatus,
    ...startOnly(appDir),
  ]);
  assert.match(result.stdout, /^interactive login\n\["run","dev"/);
  assert.doesNotMatch(result.stdout + result.stderr, /private session details/);
});

test(
  "root dev reuses the session even with Portless disabled",
  posixCli,
  (t) => {
    const { dir } = fixture(t, recordTurboArgs);
    writeFileSync(join(dir, ".infisical.yaml"), "");
    writeFileSync(join(dir, "session"), "");
    const result = run(dir, {
      script: launcher,
      infisical: fakeInfisical,
      portless: "0",
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [loginStatus]);
    assert.deepEqual(JSON.parse(result.stdout).slice(0, 2), ["run", "dev"]);
  },
);

for (const [outcome, status, calls] of [
  ["fail", 7, [loginStatus, "login"]],
  ["cancel", 1, [loginStatus, "login", loginStatus]],
  ["interrupt", 143, [loginStatus, "login"]],
  ["missing", 1, []],
]) {
  test(
    `root dev stops before the proxy and Turbo on Infisical login failure (${outcome})`,
    posixCli,
    (t) => {
      const { dir } = fixture(t, recordTurboArgs);
      writeFileSync(join(dir, ".infisical.yaml"), "");
      const result = run(dir, {
        script: launcher,
        infisical: outcome === "missing" ? undefined : fakeInfisical,
        mode: { FAKE_LOGIN: outcome, FAKE_LOGIN_NODE: process.execPath },
      });
      assert.equal(result.status, status, result.stderr);
      assert.deepEqual(result.calls, calls);
      assert.doesNotMatch(result.stdout, /"run"/);
      if (outcome === "missing")
        assert.match(result.stderr, /infisical ENOENT/);
      else if (outcome === "interrupt") {
        assert.match(result.stderr, /root_dev_signal/);
        assert.match(result.stdout, /^login received SIGTERM$/m);
      } else assert.match(result.stderr, /root_dev_infisical_login_failed/);
    },
  );
}

function linkPostgres(dir) {
  const config = join(dir, ".config", "delino");
  const data = join(dir, "Postgres data");
  mkdirSync(config, { recursive: true });
  mkdirSync(data);
  symlinkSync(data, join(config, "dev-postgres"), "dir");
}

function fakePgCtl(status, start = 0) {
  return `#!/bin/sh
[ "$1" = "-D" ] && [ "$2" = "$HOME/Postgres data" ] || exit 11
[ -z "$DATABASE_URL$PGDATA$INFISICAL_TOKEN" ] || exit 12
[ "$LC_ALL" = C ] || exit 15
printf '"pg_ctl %s"\\n' "$3" >> "$HOME/record.jsonl"
case "$3" in
  status)
    echo "private server arguments"
    exit ${status} ;;
  start)
    [ "$4" = "-w" ] && [ "$5" = "-l" ] && [ "$6" = "$2/dev-postgres.log" ] || exit 13
    exit ${start} ;;
  *) exit 14 ;;
esac
`;
}

for (const [scenario, status, start, expected] of [
  ["reuses a running cluster", 0, 0, 0],
  ["starts a stopped cluster", 3, 0, 0],
  ["stops on a status error", 4, 0, 4],
  ["stops on failed startup", 3, 1, 1],
]) {
  test(`root dev PostgreSQL preflight ${scenario}`, posixCli, (t) => {
    const { dir } = fixture(t, recordTurboArgs);
    linkPostgres(dir);
    const result = run(dir, {
      script: launcher,
      portless: "0",
      pgCtl: fakePgCtl(status, start),
      mode: {
        DATABASE_URL: "unused",
        PGDATA: "other",
        INFISICAL_TOKEN: "unused",
      },
    });
    assert.equal(result.status, expected, result.stderr);
    assert.deepEqual(result.calls, [
      "pg_ctl status",
      ...(status === 3 ? ["pg_ctl start"] : []),
    ]);
    assert.doesNotMatch(
      result.stdout + result.stderr,
      /private server arguments/,
    );
    if (expected === 0) assert.match(result.stdout, /^\["run","dev"/);
    else {
      assert.equal(result.stdout, "");
      assert.match(result.stderr, /root_dev_postgres_failed/);
    }
  });
}

test(
  "root dev requires pg_ctl only for a configured cluster",
  posixCli,
  (t) => {
    const { dir } = fixture(t, recordTurboArgs);
    linkPostgres(dir);
    const result = run(dir, { script: launcher, portless: "0" });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /pg_ctl ENOENT/);
    assert.equal(result.stdout, "");
  },
);

test("root dev skips all preflights for Turbo inspection flags", (t) => {
  for (const flag of [
    "--dry=json",
    "--dry-run",
    "--dry",
    "--graph",
    "--graph=graph.html",
    "--help",
    "-h",
  ]) {
    const { dir } = fixture(t, recordTurboArgs);
    writeFileSync(join(dir, ".infisical.yaml"), "");
    if (process.platform !== "win32") linkPostgres(dir);
    const result = run(dir, { script: launcher, proxyStatus: 3, args: [flag] });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [], flag);
    const [runCommand, task, option, ...remaining] = JSON.parse(result.stdout);
    assert.deepEqual([runCommand, task], ["run", "dev"]);
    assert.match(option, /^--concurrency=\d+$/);
    assert.deepEqual(remaining, [flag]);
  }
});

test("root dev still runs the preflight for inspection flags after --", (t) => {
  for (const flag of ["--help", "--graph"]) {
    const { dir, appDir } = fixture(t);
    const result = run(dir, {
      script: launcher,
      proxyStatus: 3,
      args: ["--", flag],
    });
    assert.equal(result.status, 3, `${flag}: ${result.stderr}`);
    assert.deepEqual(result.calls, startOnly(appDir), flag);
    assert.match(result.stderr, /portless_proxy_start_failed/);
  }
});

test("root dev starts Turbo without a proxy when PORTLESS=0", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const result = run(dir, {
    script: launcher,
    portless: "0",
    probe: "portless",
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, appCalls(appDir, siblingDir, null));
  assert.match(result.stderr, /portless_proxy_preflight_disabled/);
});

test("root dev concurrency covers the workspace's persistent tasks", (t) => {
  const { dir } = fixture(t, recordTurboArgs);
  const args = ["--dry=json", "--", "--concurrency", "1"];
  const forwarded = run(dir, { script: launcher, portless: "0", args });
  assert.equal(forwarded.status, 0, forwarded.stderr);
  const [runCommand, task, option, ...remaining] = JSON.parse(forwarded.stdout);
  assert.deepEqual([runCommand, task], ["run", "dev"]);
  assert.match(option, /^--concurrency=\d+$/);
  assert.deepEqual(remaining, args);

  const dryRun = spawnSync(
    process.execPath,
    [join(root, "scripts", "dev", launcher), "--dry=json"],
    {
      cwd: root,
      env: { ...shellEnvWithoutPortless(), PORTLESS: "0" },
      encoding: "utf8",
    },
  );
  assert.equal(dryRun.status, 0, dryRun.stderr);
  // Turbo can print warnings before the JSON graph.
  const { tasks } = JSON.parse(dryRun.stdout.slice(dryRun.stdout.indexOf("{")));
  const persistent = tasks.filter(
    ({ command, resolvedTaskDefinition }) =>
      command !== "<NONEXISTENT>" && resolvedTaskDefinition.persistent,
  );
  const concurrency = Number(option.split("=")[1]);
  assert.ok(
    concurrency > persistent.length,
    `Root dev concurrency ${concurrency} must exceed ${persistent.length} runnable persistent tasks`,
  );
});

test("root dev forwards both explicit concurrency spellings", (t) => {
  for (const concurrency of [["--concurrency=7"], ["--concurrency", "7"]]) {
    const { dir } = fixture(t, recordTurboArgs);
    const args = ["--filter=web", ...concurrency, "--", "--watch"];
    const result = run(dir, { script: launcher, portless: "0", args });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), ["run", "dev", ...args]);
  }
});

test("root dev rejects a Portless listener with no matching default state", async (t) => {
  for (const stateDir of [undefined, ""]) {
    await t.test(
      stateDir === undefined ? "unset override" : "empty override",
      (t) => {
        const { dir } = fixture(t);
        const result = run(dir, {
          stateDir,
          script: launcher,
          probe: "portless",
        });
        assert.equal(result.status, 1, result.stderr);
        assert.deepEqual(result.calls, []);
        assert.deepEqual(JSON.parse(result.stderr), {
          event: "portless_proxy_state_mismatch",
          address: "127.0.0.1",
          port: 443,
          expectedStateDir: join(dir, ".portless"),
          hint: "Stop the proxy with `portless proxy stop` from the Portless installation that started it, then rerun `pnpm dev`.",
        });
      },
    );
  }
});

test(
  "root dev ignores PID files from writable or linked default state",
  { skip: psSkip },
  async (t) => {
    for (const location of ["directory", "directory symlink", "PID symlink"]) {
      await t.test(location, (t) => {
        const { dir } = fixture(t);
        const stateDir = join(dir, ".portless");
        const legacyDir =
          location === "directory" ? stateDir : join(dir, "legacy");
        const pid = startLiveProcess(t);
        const psOptions = recordOutdatedProxy(dir, legacyDir, pid);
        chmodSync(legacyDir, 0o1777);
        const legacyPid = join(legacyDir, "proxy.pid");
        const legacyRoutes = join(legacyDir, "routes.json");
        writeFileSync(legacyRoutes, "legacy routes sentinel");
        if (location === "directory symlink") symlinkSync(legacyDir, stateDir);
        if (location === "PID symlink") {
          mkdirSync(stateDir);
          symlinkSync(legacyPid, join(stateDir, "proxy.pid"));
        }

        const result = run(dir, {
          script: launcher,
          probe: "portless",
          psOptions,
        });
        assert.equal(result.status, 1, result.stderr);
        assert.equal(
          JSON.parse(result.stderr).event,
          "portless_proxy_state_mismatch",
        );
        assert.deepEqual(result.calls, []);
        assert.deepEqual(result.psCalls, []);
        assert.equal(readFileSync(legacyPid, "utf8"), String(pid));
        assert.equal(
          readFileSync(legacyRoutes, "utf8"),
          "legacy routes sentinel",
        );
        assert.doesNotThrow(() => process.kill(pid, 0));
      });
    }
  },
);

test(
  "root dev checks the recorded listener port and process start time",
  { skip: psSkip },
  async (t) => {
    for (const record of ["matching", "wrong port", "stale start time"]) {
      await t.test(record, (t) => {
        const repo = versionedProxyFixture(t);
        if (repo === null) return;
        const { dir, appDir, siblingDir } = repo;
        const stateDir = join(dir, ".portless");
        const linux = process.platform === "linux";
        const pid = linux ? startLiveProcess(t) : stubProxyPid;
        const psOptions = recordOutdatedProxy(dir, stateDir, pid);
        const start = fixtureStartTime(pid);
        writeFileSync(
          join(stateDir, "proxy.port"),
          record === "wrong port" ? "80" : "443",
          { mode: 0o600 },
        );
        writeFileSync(
          join(stateDir, "proxy.start"),
          record === "stale start time" ? "stale" : start,
          { mode: 0o600 },
        );

        const result = run(dir, {
          script: launcher,
          probe: "portless",
          psOptions: { ...psOptions, startTime: start },
        });
        const expectedPsCalls = [];
        if (!linux && record !== "wrong port") {
          expectedPsCalls.push({
            args: ["-o", "stat=", "-o", "lstart=", "-p", String(pid)],
            status: 0,
          });
        }
        if (record === "matching") {
          expectedPsCalls.push({
            args: ["-o", "command=", "-p", String(pid)],
            status: 0,
          });
        }
        assert.deepEqual(result.psCalls, expectedPsCalls);
        if (record === "matching") {
          assert.equal(result.status, 0, result.stderr);
          assert.deepEqual(result.calls, [
            ...stopThenStart(appDir),
            ...appCalls(appDir, siblingDir, null),
          ]);
        } else {
          assert.equal(result.status, 1, result.stderr);
          assert.equal(
            JSON.parse(result.stderr).event,
            "portless_proxy_state_mismatch",
          );
          assert.deepEqual(result.calls, []);
        }
      });
    }
  },
);

// A proxy without `proxy.start` can be a later process than the one that the
// state directory recorded, for example the proxy of another state directory.
// `recordOutdatedProxy` records such a legacy proxy. The recorded PID listens on
// `port`, and `owned` selects whether it writes to this state's log.
function recordLegacyProxy(t, dir, stateDir, { port, owned }) {
  const linux = process.platform === "linux";
  const pid = linux ? startLiveProcess(t) : stubProxyPid;
  const recorded = recordOutdatedProxy(dir, stateDir, pid);
  writeFileSync(join(stateDir, "proxy.port"), String(port), { mode: 0o600 });
  const otherLog = join(dir, "other-state", "proxy.log");
  mkdirSync(dirname(otherLog), { recursive: true });
  writeFileSync(otherLog, "");
  return {
    ...recorded,
    proxyLog: owned === "log" ? recorded.proxyLog : otherLog,
    startTime: fixtureStartTime(pid),
    listenPort: port,
  };
}

const ownershipEvent = "portless_proxy_ownership_unverified";

function events(result) {
  return result.stderr
    .split("\n")
    .filter((line) => line.startsWith("{"))
    .map((line) => JSON.parse(line));
}

test(
  "root dev does not stop a legacy proxy that another state directory owns",
  { skip: psSkip },
  async (t) => {
    for (const [name, { port, mode, event }] of Object.entries({
      "default port": {
        port: 443,
        event: "portless_proxy_state_mismatch",
      },
      "requested port": {
        port: 15443,
        mode: { PORTLESS_PORT: "15443" },
        event: "portless_proxy_state_mismatch",
      },
      // Nothing answers on the default port, so only the stop check remains.
      "recorded port": { port: 1355, event: ownershipEvent },
    })) {
      await t.test(name, (t) => {
        const repo = versionedProxyFixture(t);
        if (repo === null) return;
        const { dir } = repo;
        const stateDir = join(dir, ".portless");
        const psOptions = recordLegacyProxy(t, dir, stateDir, { port });

        const result = run(dir, {
          script: launcher,
          mode,
          probe: { [port]: "portless" },
          psOptions,
        });
        assert.equal(result.status, 1, result.stderr);
        // Neither `proxy stop`, `proxy start` nor a Turbo task runs.
        assert.deepEqual(result.calls, []);
        assert.deepEqual(
          events(result).map((record) => record.event),
          [event],
        );
      });
    }
  },
);

test(
  "root dev starts the proxy without a stop for a stale legacy record at a free port",
  { skip: psSkip },
  (t) => {
    const repo = versionedProxyFixture(t);
    if (repo === null) return;
    const { dir, appDir, siblingDir } = repo;
    const stateDir = join(dir, ".portless");
    const psOptions = recordLegacyProxy(t, dir, stateDir, { port: 1355 });

    const result = run(dir, { script: launcher, psOptions });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...startOnly(appDir),
      ...appCalls(appDir, siblingDir, null),
    ]);
    const [unverified] = events(result);
    assert.equal(unverified.event, ownershipEvent);
    assert.equal(unverified.answering, false);
  },
);

test(
  "root dev replaces a legacy proxy that the state directory owns",
  { skip: psSkip },
  async (t) => {
    for (const port of [443, 1355]) {
      // The log shows ownership, and so does the CA where `lsof` cannot read
      // the process, as for a proxy that runs as root.
      for (const owned of ["log", "CA"]) {
        await t.test(`port ${port}, ${owned}`, (t) => {
          const repo = versionedProxyFixture(t);
          if (repo === null) return;
          const { dir, appDir, siblingDir } = repo;
          const stateDir = join(dir, ".portless");
          const psOptions = recordLegacyProxy(t, dir, stateDir, {
            port,
            owned,
          });
          if (owned === "CA") {
            writeFileSync(join(stateDir, "ca.pem"), "state CA", {
              mode: 0o600,
            });
          }

          const result = run(dir, {
            script: launcher,
            probe: { [port]: "portless" },
            psOptions,
          });
          assert.equal(result.status, 0, result.stderr);
          assert.deepEqual(result.calls, [
            ...stopThenStart(appDir),
            ...appCalls(appDir, siblingDir, null),
          ]);
        });
      }
    }
  },
);

test(
  "root dev reuses a compatible legacy proxy that the state directory owns",
  { skip: psSkip },
  (t) => {
    const repo = versionedProxyFixture(t);
    if (repo === null) return;
    const { dir, appDir, siblingDir } = repo;
    const stateDir = join(dir, ".portless");
    const psOptions = recordLegacyProxy(t, dir, stateDir, {
      port: 443,
      owned: "log",
    });
    writeFileSync(
      join(dirname(proxyCliPath(dir)), "..", "package.json"),
      JSON.stringify({ name: "portless", version: pinnedVersion }),
    );

    const result = run(dir, {
      script: launcher,
      probe: "portless",
      psOptions,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...startOnly(appDir),
      ...appCalls(appDir, siblingDir, null),
    ]);
  },
);

test("root dev keeps the pinned startup path for unrelated listeners and ignores port 443 in plain HTTP modes", async (t) => {
  for (const [name, config] of [
    ["unrelated listener", { probe: "unrelated" }],
    ["plain HTTP", { mode: { PORTLESS_HTTPS: "0" }, probe: "portless" }],
    [
      "unprivileged HTTP",
      { mode: { PORTLESS_UNPRIVILEGED: "1" }, probe: "portless" },
    ],
  ]) {
    await t.test(name, (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const result = run(dir, { script: launcher, ...config });
      const stateDir = config.stateDir ? join(appDir, config.stateDir) : null;
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.calls, [
        ...startOnly(appDir, stateDir),
        ...appCalls(appDir, siblingDir, stateDir),
      ]);
    });
  }
});

// Default state directory in plain HTTP mode: Portless 0.18.1 starts at port 80
// and treats any Portless listener there as the running proxy, even one that
// uses another state directory. The preflight guards port 80 like port 443.
// `writeUnprivilegedMarker` is a function declaration, so these tests can use
// it before its definition.
const defaultHttpModes = [
  { name: "PORTLESS_UNPRIVILEGED=1", mode: { PORTLESS_UNPRIVILEGED: "1" } },
  {
    name: "PORTLESS_UNPRIVILEGED=true",
    mode: { PORTLESS_UNPRIVILEGED: "true" },
  },
  { name: "PORTLESS_HTTPS=0", mode: { PORTLESS_HTTPS: "0" } },
  { name: "PORTLESS_HTTPS=false", mode: { PORTLESS_HTTPS: "false" } },
  { name: "non-empty saved marker", marker: "1" },
  { name: "empty saved marker", marker: "" },
];

function prepareDefaultHttp(dir, { marker }) {
  const stateDir = join(dir, ".portless");
  if (marker !== undefined) writeUnprivilegedMarker(stateDir, marker);
  return stateDir;
}

test("root dev rejects a Portless listener on port 80 with no matching default state", async (t) => {
  for (const { name, mode, marker } of defaultHttpModes) {
    for (const stateDir of [undefined, ""]) {
      await t.test(
        `${name}, ${stateDir === undefined ? "unset" : "empty"} override`,
        (t) => {
          const { dir } = fixture(t);
          const expected = prepareDefaultHttp(dir, { marker });
          const result = run(dir, {
            stateDir,
            script: launcher,
            mode,
            // Port 443 stays unused in plain HTTP mode.
            probe: { 80: "portless", 443: "refused" },
          });
          assert.equal(result.status, 1, result.stderr);
          // Neither the proxy command nor a Turbo task runs.
          assert.deepEqual(result.calls, []);
          assert.deepEqual(JSON.parse(result.stderr), {
            event: "portless_proxy_state_mismatch",
            address: "127.0.0.1",
            port: 80,
            expectedStateDir: expected,
            hint: "Stop the proxy with `portless proxy stop` from the Portless installation that started it, then rerun `pnpm dev`.",
          });
        },
      );
    }
  }
});

test("root dev rejects a port 80 listener whose record names another port", async (t) => {
  for (const { name, mode, marker } of defaultHttpModes) {
    await t.test(name, (t) => {
      const { dir } = fixture(t);
      const stateDir = prepareDefaultHttp(dir, { marker });
      // The state records a live proxy on port 1355, which nothing serves.
      recordLiveProxy(t, stateDir, 1355);
      const result = run(dir, {
        script: launcher,
        mode,
        probe: { 80: "portless" },
      });
      assert.equal(result.status, 1, result.stderr);
      assert.deepEqual(result.calls, []);
      const error = JSON.parse(result.stderr);
      assert.equal(error.event, "portless_proxy_state_mismatch");
      assert.equal(error.port, 80);
      assert.equal(error.expectedStateDir, stateDir);
    });
  }
});

test("root dev rejects a port 80 listener when the recorded process start time is stale", async (t) => {
  for (const { name, mode, marker } of defaultHttpModes) {
    await t.test(name, (t) => {
      const { dir } = fixture(t);
      const stateDir = prepareDefaultHttp(dir, { marker });
      const { pid } = recordLiveProxy(t, stateDir, 80, "stale");
      const result = run(dir, {
        script: launcher,
        mode,
        probe: { 80: "portless" },
        psOptions: { pid, startTime: "other" },
      });
      assert.equal(result.status, 1, result.stderr);
      assert.deepEqual(result.calls, []);
      assert.equal(
        JSON.parse(result.stderr).event,
        "portless_proxy_state_mismatch",
      );
    });
  }
});

test("root dev reuses a Portless listener on port 80 that the default state records", async (t) => {
  for (const { name, mode, marker } of defaultHttpModes) {
    await t.test(name, (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const stateDir = prepareDefaultHttp(dir, { marker });
      const { pid, start } = recordLiveProxy(t, stateDir, 80);
      const result = run(dir, {
        script: launcher,
        mode,
        probe: { 80: "portless" },
        psOptions: { pid, startTime: start },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
      // The pinned start command reuses the proxy, and the app tasks follow.
      assert.deepEqual(result.calls, [
        ...startOnly(appDir),
        ...appCalls(appDir, siblingDir, null),
      ]);
    });
  }
});

test("root dev follows the normal startup path when port 80 is free or unrelated", async (t) => {
  for (const { name, mode, marker } of defaultHttpModes) {
    for (const listener of ["refused", "unrelated"]) {
      await t.test(`${name}, port 80 ${listener}`, (t) => {
        const { dir, appDir, siblingDir } = fixture(t);
        prepareDefaultHttp(dir, { marker });
        const result = run(dir, {
          script: launcher,
          mode,
          // A Portless proxy on the unused HTTPS port does not matter.
          probe: { 80: listener, 443: "portless" },
        });
        assert.equal(result.status, 0, result.stderr);
        assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
        assert.deepEqual(result.calls, [
          ...startOnly(appDir),
          ...appCalls(appDir, siblingDir, null),
        ]);
      });
    }
  }
});

test("root dev keeps the bypass, port and state overrides ahead of the port 80 guard", async (t) => {
  const mode = { PORTLESS_UNPRIVILEGED: "1" };
  await t.test("PORTLESS=0 bypasses Portless", (t) => {
    const { dir, appDir, siblingDir } = fixture(t);
    const result = run(dir, {
      script: launcher,
      portless: "0",
      mode,
      probe: { 80: "portless" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, appCalls(appDir, siblingDir, null));
    assert.match(result.stderr, /portless_proxy_preflight_disabled/);
  });
  await t.test("a valid PORTLESS_PORT replaces port 80", (t) => {
    const { dir, appDir, siblingDir } = fixture(t);
    const result = run(dir, {
      script: launcher,
      mode: { ...mode, PORTLESS_PORT: "15443" },
      probe: { 80: "portless", 15443: "refused" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      {
        args: ["proxy", "start", "--port", "15443"],
        cwd: appDir,
        stateDir: null,
      },
      ...appCalls(appDir, siblingDir, null),
    ]);
  });
  await t.test("a custom state directory keeps its own check", (t) => {
    const { dir, appDir, siblingDir } = fixture(t);
    const stateDir = join(dir, "state");
    // Fresh custom state with free discovery and mode ports starts normally,
    // although a Portless proxy answers on the unrelated default port 443.
    const result = run(dir, {
      script: launcher,
      stateDir,
      mode,
      probe: { 443: "portless" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...startOnly(appDir, stateDir),
      ...appCalls(appDir, siblingDir, stateDir),
    ]);
  });
});

test("root dev keeps port 443 when an explicit mode overrides the saved unprivileged marker", async (t) => {
  for (const mode of [
    { PORTLESS_UNPRIVILEGED: "0" },
    { PORTLESS_HTTPS: "1" },
  ]) {
    await t.test(JSON.stringify(mode), (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      prepareDefaultHttp(dir, { marker: "" });
      // Port 80 does not matter in HTTPS mode, but port 443 is guarded.
      const free = run(dir, {
        script: launcher,
        mode,
        probe: { 80: "portless" },
      });
      assert.equal(free.status, 0, free.stderr);
      assert.deepEqual(free.calls, [
        ...startOnly(appDir),
        ...appCalls(appDir, siblingDir, null),
      ]);
      const { dir: other } = fixture(t);
      prepareDefaultHttp(other, { marker: "" });
      const rejected = run(other, {
        script: launcher,
        mode,
        probe: { 443: "portless" },
      });
      assert.equal(rejected.status, 1, rejected.stderr);
      assert.deepEqual(rejected.calls, []);
      const error = JSON.parse(rejected.stderr);
      assert.equal(error.port, 443);
      assert.equal(error.expectedStateDir, join(other, ".portless"));
    });
  }
});

test(
  "root dev ignores an unprivileged marker in an untrusted default state directory",
  { skip: process.platform === "win32" },
  (t) => {
    const { dir, appDir, siblingDir } = fixture(t);
    const stateDir = prepareDefaultHttp(dir, { marker: "1" });
    // Portless refuses a state directory that other users can write to, so the
    // marker is no evidence and the default HTTPS port stays the one to guard.
    chmodSync(stateDir, 0o777);
    const result = run(dir, {
      script: launcher,
      probe: { 80: "portless" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...startOnly(appDir),
      ...appCalls(appDir, siblingDir, null),
    ]);
  },
);

// A custom state directory without PORTLESS_PORT: Portless 0.18.1 checks the
// recorded `proxy.port` (1355 without a record) and then the mode default
// (443, or 80 for plain HTTP). These tests cover that order with fake probes.
const customStateModes = [
  { name: "default HTTPS", mode: {}, modePort: 443 },
  { name: "PORTLESS_HTTPS=0", mode: { PORTLESS_HTTPS: "0" }, modePort: 80 },
  {
    name: "PORTLESS_UNPRIVILEGED=1",
    mode: { PORTLESS_UNPRIVILEGED: "1" },
    modePort: 80,
  },
];

// Records a live proxy process in the state directory, as Portless does.
function recordLiveProxy(t, stateDir, port, startOverride) {
  // The rejection test checks liveness with kill(pid, 0) even on hosts
  // where the fixture supplies the process identity through a stubbed ps.
  const pid = startLiveProcess(t);
  const start = fixtureStartTime(pid);
  writeProxyPid(stateDir, pid);
  writeFileSync(join(stateDir, "proxy.port"), String(port), { mode: 0o600 });
  writeFileSync(join(stateDir, "proxy.start"), startOverride ?? start, {
    mode: 0o600,
  });
  return { pid, start };
}

function assertCustomStateRejection(result, { port, stateDir }) {
  assert.equal(result.status, 1, result.stderr);
  // Neither the proxy command nor a Turbo task runs.
  assert.deepEqual(result.calls, []);
  const error = JSON.parse(result.stderr);
  assert.equal(error.event, "portless_proxy_state_mismatch");
  assert.equal(error.port, port);
  assert.equal(error.expectedStateDir, stateDir);
  return error;
}

test("root dev rejects a Portless proxy that the custom state does not record", async (t) => {
  for (const { name, mode, modePort } of customStateModes) {
    for (const record of ["no state", "other port", "stale start time"]) {
      await t.test(`${name}, ${record}`, (t) => {
        const { dir } = fixture(t);
        const stateDir = join(dir, "state");
        let pid = null;
        if (record === "no state") {
          mkdirSync(stateDir, { mode: 0o700 });
        } else {
          ({ pid } = recordLiveProxy(
            t,
            stateDir,
            record === "other port" ? 15443 : modePort,
            record === "stale start time" ? "stale" : undefined,
          ));
        }
        const before =
          pid === null
            ? null
            : readFileSync(join(stateDir, "proxy.pid"), "utf8");
        const result = run(dir, {
          script: launcher,
          stateDir,
          mode,
          probe: { [modePort]: "portless" },
          psOptions: pid === null ? undefined : { pid },
        });
        const error = assertCustomStateRejection(result, {
          port: modePort,
          stateDir,
        });
        assert.match(error.reason, /does not match the state directory/);
        // The listener and its recorded state stay untouched.
        if (pid !== null) {
          assert.equal(
            readFileSync(join(stateDir, "proxy.pid"), "utf8"),
            before,
          );
          assert.doesNotThrow(() => process.kill(pid, 0));
        }
      });
    }
  }
});

test(
  "root dev reuses a Portless proxy that the custom state records",
  { skip: psSkip },
  async (t) => {
    for (const { name, mode, modePort } of customStateModes) {
      await t.test(name, (t) => {
        const { dir, appDir, siblingDir } = fixture(t);
        const stateDir = join(dir, "state");
        const { pid, start } = recordLiveProxy(t, stateDir, modePort);
        const result = run(dir, {
          script: launcher,
          stateDir,
          mode,
          probe: { [modePort]: "portless" },
          psOptions: { pid, startTime: start },
        });
        assert.equal(result.status, 0, result.stderr);
        assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
        assert.deepEqual(result.calls, [
          ...startOnly(appDir, stateDir),
          ...appCalls(appDir, siblingDir, stateDir),
        ]);
      });
    }
  },
);

test("root dev starts the proxy when the custom-state ports are free", async (t) => {
  for (const { name, mode } of customStateModes) {
    await t.test(name, (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const stateDir = join(dir, "state");
      const result = run(dir, { script: launcher, stateDir, mode });
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.calls, [
        ...startOnly(appDir, stateDir),
        ...appCalls(appDir, siblingDir, stateDir),
      ]);
    });
  }
});

// A PID record that the trust check rejects is no evidence. At free ports it
// must not make preflight ask Portless to stop a proxy, because a refused stop
// ends the launch.
test(
  "root dev ignores a rejected custom-state PID record at free ports",
  { skip: psSkip },
  async (t) => {
    for (const rejection of [
      "writable directory",
      "directory symlink",
      "writable PID file",
      "PID file symlink",
    ]) {
      await t.test(rejection, (t) => {
        const repo = versionedProxyFixture(t);
        if (repo === null) return;
        const { dir, appDir, siblingDir } = repo;
        const stateDir = join(dir, "state");
        const otherDir = join(dir, "other-state");
        const recordDir = rejection.endsWith("symlink") ? otherDir : stateDir;
        const psOptions = recordOutdatedProxy(dir, recordDir);
        if (rejection === "writable directory") chmodSync(stateDir, 0o777);
        if (rejection === "writable PID file") {
          chmodSync(join(stateDir, "proxy.pid"), 0o666);
        }
        if (rejection === "directory symlink") symlinkSync(otherDir, stateDir);
        if (rejection === "PID file symlink") {
          mkdirSync(stateDir, { mode: 0o700 });
          symlinkSync(join(otherDir, "proxy.pid"), join(stateDir, "proxy.pid"));
        }

        const result = run(dir, { script: launcher, stateDir, psOptions });
        assert.equal(result.status, 0, result.stderr);
        assert.deepEqual(result.psCalls, []);
        assert.deepEqual(result.calls, [
          ...startOnly(appDir, stateDir),
          ...appCalls(appDir, siblingDir, stateDir),
        ]);
      });
    }
  },
);

test(
  "root dev ignores an unrelated listener on the unused mode default of a verified custom state",
  { skip: psSkip },
  async (t) => {
    for (const { name, mode, modePort } of customStateModes) {
      for (const listener of ["unrelated", "silent", "portless"]) {
        await t.test(
          `${name}, ${listener} listener on port ${modePort}`,
          (t) => {
            const { dir, appDir, siblingDir } = fixture(t);
            const stateDir = join(dir, "state");
            const { pid, start } = recordLiveProxy(t, stateDir, 15443);
            const result = run(dir, {
              script: launcher,
              stateDir,
              mode,
              probe: {
                15443: "portless",
                [modePort]: listener,
                1355: "unrelated",
              },
              psOptions: { pid, startTime: start },
            });
            assert.equal(result.status, 0, result.stderr);
            assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
            assert.deepEqual(result.calls, [
              ...startOnly(appDir, stateDir),
              ...appCalls(appDir, siblingDir, stateDir),
            ]);
          },
        );
      }
    }
  },
);

test("root dev rejects an unrelated listener on the discovery port of fresh custom state", async (t) => {
  for (const [listener, reason] of [
    ["unrelated", /does not answer as Portless/],
    ["silent", /does not answer as Portless/],
    ["portless", /does not match the state directory/],
  ]) {
    await t.test(`${listener} listener on port 1355`, (t) => {
      const { dir } = fixture(t);
      const stateDir = join(dir, "state");
      // The mode default is free: only Portless discovery reaches port 1355.
      const result = run(dir, {
        script: launcher,
        stateDir,
        probe: { 443: "refused", 1355: listener },
      });
      const error = assertCustomStateRejection(result, {
        port: 1355,
        stateDir,
      });
      assert.match(error.reason, reason);
    });
  }
});

test("root dev rejects an unrelated listener on a stale recorded port", async (t) => {
  for (const listener of ["unrelated", "portless"]) {
    await t.test(`${listener} listener on the recorded port`, (t) => {
      const { dir } = fixture(t);
      const stateDir = join(dir, "state");
      mkdirSync(stateDir, { mode: 0o700 });
      writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
      writeFileSync(join(stateDir, "proxy.pid"), "999999", { mode: 0o600 });
      const result = run(dir, {
        script: launcher,
        stateDir,
        probe: { 15443: listener },
      });
      assertCustomStateRejection(result, { port: 15443, stateDir });
      assert.equal(readFileSync(join(stateDir, "proxy.port"), "utf8"), "15443");
    });
  }
});

test("root dev falls back to the mode default for stale custom state", async (t) => {
  await t.test("free mode default", (t) => {
    const { dir, appDir, siblingDir } = fixture(t);
    const stateDir = join(dir, "state");
    mkdirSync(stateDir, { mode: 0o700 });
    writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
    writeFileSync(join(stateDir, "proxy.start"), "stale", { mode: 0o600 });
    const result = run(dir, { script: launcher, stateDir });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...startOnly(appDir, stateDir),
      ...appCalls(appDir, siblingDir, stateDir),
    ]);
  });
  await t.test("unrelated mode default", (t) => {
    const { dir } = fixture(t);
    const stateDir = join(dir, "state");
    mkdirSync(stateDir, { mode: 0o700 });
    writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
    const result = run(dir, {
      script: launcher,
      stateDir,
      probe: { 443: "unrelated" },
    });
    assertCustomStateRejection(result, { port: 443, stateDir });
  });
});

// The pinned CLI selects plain HTTP on port 80 for a stopped proxy whose state
// directory holds `proxy.unprivileged` and whose environment does not set the
// mode. The marker counts by its existence, so an empty file selects it too.
function writeUnprivilegedMarker(stateDir, contents) {
  mkdirSync(stateDir, { mode: 0o700 });
  writeFileSync(join(stateDir, "proxy.unprivileged"), contents, {
    mode: 0o600,
  });
}

test("root dev probes port 80 for a stopped proxy with a saved unprivileged marker", async (t) => {
  for (const contents of ["1", ""]) {
    const marker = contents === "" ? "empty" : "non-empty";
    await t.test(`${marker} marker, unrelated listener on port 443`, (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const stateDir = join(dir, "state");
      writeUnprivilegedMarker(stateDir, contents);
      const result = run(dir, {
        script: launcher,
        stateDir,
        probe: { 443: "unrelated", 80: "refused" },
      });
      assert.equal(result.status, 0, result.stderr);
      assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
      assert.deepEqual(result.calls, [
        ...startOnly(appDir, stateDir),
        ...appCalls(appDir, siblingDir, stateDir),
      ]);
    });
    await t.test(`${marker} marker, unrelated listener on port 80`, (t) => {
      const { dir } = fixture(t);
      const stateDir = join(dir, "state");
      writeUnprivilegedMarker(stateDir, contents);
      const result = run(dir, {
        script: launcher,
        stateDir,
        probe: { 443: "refused", 80: "unrelated" },
      });
      const error = assertCustomStateRejection(result, { port: 80, stateDir });
      assert.match(error.reason, /does not answer as Portless/);
    });
  }
});

test("root dev keeps explicit mode and port settings ahead of the saved unprivileged marker", async (t) => {
  for (const { name, mode, probePort, rejects } of [
    {
      name: "PORTLESS_HTTPS=1 selects port 443",
      mode: { PORTLESS_HTTPS: "1" },
      probePort: 443,
      rejects: true,
    },
    {
      name: "PORTLESS_UNPRIVILEGED=0 selects port 443",
      mode: { PORTLESS_UNPRIVILEGED: "0" },
      probePort: 443,
      rejects: true,
    },
    {
      name: "PORTLESS_UNPRIVILEGED=1 selects port 80",
      mode: { PORTLESS_UNPRIVILEGED: "1" },
      probePort: 80,
      rejects: true,
    },
    {
      name: "PORTLESS_HTTPS=0 selects port 80",
      mode: { PORTLESS_HTTPS: "0" },
      probePort: 80,
      rejects: true,
    },
    {
      name: "a valid PORTLESS_PORT replaces the mode default",
      mode: { PORTLESS_PORT: "15443" },
      probePort: 80,
      rejects: false,
    },
  ]) {
    await t.test(name, (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const stateDir = join(dir, "state");
      writeUnprivilegedMarker(stateDir, "1");
      // The other mode default is free, and the checked one is occupied.
      const result = run(dir, {
        script: launcher,
        stateDir,
        mode,
        probe: { [probePort]: "unrelated" },
      });
      if (rejects) {
        assertCustomStateRejection(result, { port: probePort, stateDir });
        return;
      }
      // The requested port is free, so the occupied mode default does not
      // matter and the proxy starts on the requested port.
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.calls, [
        { args: ["proxy", "start", "--port", "15443"], cwd: appDir, stateDir },
        ...appCalls(appDir, siblingDir, stateDir),
      ]);
    });
  }
});

test(
  "root dev ignores an unprivileged marker in an untrusted state directory",
  { skip: process.platform === "win32" },
  (t) => {
    const { dir } = fixture(t);
    const stateDir = join(dir, "state");
    writeUnprivilegedMarker(stateDir, "1");
    // Portless refuses a state directory that other users can write to, so the
    // marker is no evidence and the default HTTPS port stays the one to probe.
    chmodSync(stateDir, 0o777);
    const result = run(dir, {
      script: launcher,
      stateDir,
      probe: { 443: "unrelated", 80: "unrelated" },
    });
    assertCustomStateRejection(result, { port: 443, stateDir });
  },
);

test("root dev rejects an unrelated listener on the effective port", async (t) => {
  for (const [name, config, port] of [
    ["state override, default HTTPS port", { stateDir: "override" }, 443],
    [
      "state override, HTTP port",
      { stateDir: "override", mode: { PORTLESS_HTTPS: "0" } },
      80,
    ],
    [
      "state override, requested port",
      { stateDir: "override", mode: { PORTLESS_PORT: "15443" } },
      15443,
    ],
    [
      "requested port, default state",
      { mode: { PORTLESS_PORT: "15443" } },
      15443,
    ],
    [
      "connected listener that never responds",
      { stateDir: "override", silent: true },
      443,
    ],
  ]) {
    await t.test(name, (t) => {
      const { dir, appDir } = fixture(t);
      const { silent, ...rest } = config;
      const result = run(dir, {
        script: launcher,
        ...rest,
        probe: { [port]: silent ? "silent" : "unrelated" },
      });
      assert.equal(result.status, 1, result.stderr);
      // No proxy command and no Turbo task run behind the unrelated listener.
      assert.deepEqual(result.calls, []);
      const error = JSON.parse(result.stderr);
      assert.equal(error.event, "portless_proxy_state_mismatch");
      assert.equal(error.port, port);
      assert.equal(
        error.expectedStateDir,
        config.stateDir
          ? join(appDir, config.stateDir)
          : join(dir, ".portless"),
      );
    });
  }
});

test("root dev checks the requested port instead of discovering port 443", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const result = run(dir, {
    script: launcher,
    mode: {
      PORTLESS_PORT: " 015443 ",
      PORTLESS_HTTPS: "0",
      FAKE_PORTLESS_PROBE_PORT: "15443",
    },
    probe: { 443: "portless" },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    { ...startOnly(appDir)[0], args: ["proxy", "start", "--port", "15443"] },
    ...appCalls(appDir, siblingDir, null),
  ]);
});

test("root dev reuses the requested port with matching state", (t) => {
  const { dir, appDir, siblingDir } = fixture(t);
  const stateDir = join(dir, "state");
  const linux = process.platform === "linux";
  const pid = linux ? startLiveProcess(t) : stubProxyPid;
  writeProxyPid(stateDir, pid);
  const start = fixtureStartTime(pid);
  writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
  writeFileSync(join(stateDir, "proxy.start"), start, { mode: 0o600 });
  const result = run(dir, {
    script: launcher,
    stateDir,
    mode: { PORTLESS_PORT: "15443" },
    probe: { 15443: "portless" },
    psOptions: { pid, startTime: start },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    { args: ["proxy", "start", "--port", "15443"], cwd: appDir, stateDir },
    ...appCalls(appDir, siblingDir, stateDir),
  ]);
});

test(
  "root dev leaves a verified live proxy on a different recorded port untouched",
  { skip: psSkip },
  (t) => {
    const { dir } = fixture(t);
    const stateDir = join(dir, "state");
    const pid =
      process.platform === "linux" ? startLiveProcess(t) : stubProxyPid;
    const start = fixtureStartTime(pid);
    writeProxyPid(stateDir, pid);
    const portFile = join(stateDir, "proxy.port");
    writeFileSync(portFile, "15443", { mode: 0o600 });
    writeFileSync(join(stateDir, "proxy.start"), start, { mode: 0o600 });
    const result = run(dir, {
      script: launcher,
      stateDir,
      mode: { PORTLESS_PORT: "15444" },
      probe: { 15443: "portless" },
      psOptions: { pid, startTime: start },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.deepEqual(result.calls, []);
    assert.equal(readFileSync(portFile, "utf8"), "15443");
    const error = JSON.parse(result.stderr);
    assert.equal(error.event, "portless_proxy_state_mismatch");
    assert.equal(error.port, 15443);
    assert.equal(error.requestedPort, 15444);
    // Match the whole backtick-delimited command so a longer port such as
    // 154430 or trailing text inside the code span cannot satisfy the check.
    assert.match(error.hint, /`portless proxy stop --port 15443`/);
  },
);

// An unrelated Portless answers on the port that a stale record names. The
// record's process is gone or reused, so this state does not own that proxy.
test(
  "root dev starts on a free requested port when an unrelated Portless answers on a stale recorded port",
  { skip: psSkip },
  async (t) => {
    for (const record of ["stale start time", "no process record"]) {
      await t.test(record, (t) => {
        const { dir, appDir, siblingDir } = fixture(t);
        const stateDir = join(dir, "state");
        mkdirSync(stateDir, { mode: 0o700 });
        writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
        writeFileSync(join(stateDir, "proxy.start"), "stale", { mode: 0o600 });
        let psOptions;
        if (record === "stale start time") {
          const pid =
            process.platform === "linux" ? startLiveProcess(t) : stubProxyPid;
          writeProxyPid(stateDir, pid);
          psOptions = { pid, startTime: fixtureStartTime(pid) };
        }
        const result = run(dir, {
          script: launcher,
          stateDir,
          mode: { PORTLESS_PORT: "15444" },
          probe: { 15443: "portless" },
          psOptions,
        });
        assert.equal(result.status, 0, result.stderr);
        assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
        assert.deepEqual(result.calls, [
          {
            args: ["proxy", "start", "--port", "15444"],
            cwd: appDir,
            stateDir,
          },
          ...appCalls(appDir, siblingDir, stateDir),
        ]);
      });
    }
  },
);

test(
  "root dev still rejects a conflict on the requested port next to a stale recorded port",
  { skip: psSkip },
  (t) => {
    const { dir } = fixture(t);
    const stateDir = join(dir, "state");
    mkdirSync(stateDir, { mode: 0o700 });
    writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
    writeFileSync(join(stateDir, "proxy.start"), "stale", { mode: 0o600 });
    const result = run(dir, {
      script: launcher,
      stateDir,
      mode: { PORTLESS_PORT: "15444" },
      probe: { 15443: "portless", 15444: "portless" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.deepEqual(result.calls, []);
    const error = JSON.parse(result.stderr);
    assert.equal(error.event, "portless_proxy_state_mismatch");
    assert.equal(error.port, 15444);
    assert.equal(error.requestedPort, undefined);
  },
);

test(
  "root dev distinguishes a quiet proxy from stale different-port state",
  { skip: psSkip },
  async (t) => {
    for (const live of [true, false]) {
      await t.test(live ? "live process" : "stale start time", (t) => {
        const { dir, appDir, siblingDir } = fixture(t);
        const stateDir = join(dir, "state");
        const pid =
          process.platform === "linux" ? startLiveProcess(t) : stubProxyPid;
        const start = fixtureStartTime(pid);
        writeProxyPid(stateDir, pid);
        writeFileSync(join(stateDir, "proxy.port"), "15443", { mode: 0o600 });
        writeFileSync(join(stateDir, "proxy.start"), live ? start : "stale", {
          mode: 0o600,
        });
        const result = run(dir, {
          script: launcher,
          stateDir,
          mode: { PORTLESS_PORT: "15444" },
          psOptions: { pid, startTime: start },
        });
        if (live) {
          assert.equal(result.status, 1, result.stderr);
          assert.deepEqual(result.calls, []);
          assert.equal(JSON.parse(result.stderr).port, 15443);
        } else {
          assert.equal(result.status, 0, result.stderr);
          assert.deepEqual(result.calls, [
            {
              args: ["proxy", "start", "--port", "15444"],
              cwd: appDir,
              stateDir,
            },
            ...appCalls(appDir, siblingDir, stateDir),
          ]);
        }
      });
    }
  },
);

test("root dev rejects a requested listener with no matching state", (t) => {
  const { dir } = fixture(t);
  const result = run(dir, {
    script: launcher,
    mode: { PORTLESS_PORT: "15443" },
    probe: { 15443: "portless" },
  });
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.calls, []);
  const error = JSON.parse(result.stderr);
  assert.equal(error.event, "portless_proxy_state_mismatch");
  assert.equal(error.port, 15443);
});

test("root dev keeps discovery for blank and invalid port overrides", async (t) => {
  for (const port of [" ", "15443x", "0", "65536"]) {
    await t.test(JSON.stringify(port), (t) => {
      const { dir, appDir, siblingDir } = fixture(t);
      const result = run(dir, {
        script: launcher,
        stateDir: "state",
        mode: { PORTLESS_PORT: port },
      });
      const stateDir = join(appDir, "state");
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.calls, [
        ...startOnly(appDir, stateDir),
        ...appCalls(appDir, siblingDir, stateDir),
      ]);
    });
  }
});

test(
  "root dev prefers the verified recorded listener over an unrelated port 443",
  { skip: psSkip },
  async (t) => {
    const cases = [
      { name: "matching state on port 80", reuse: true },
      { name: "stale start time on port 80", start: "stale" },
      { name: "recorded port 80 does not answer", probe: { 443: "portless" } },
      { name: "missing state with only port 443", noState: true },
    ];
    for (const {
      name,
      reuse = false,
      start: recorded,
      probe,
      noState,
    } of cases) {
      await t.test(name, (t) => {
        const repo = versionedProxyFixture(t);
        if (repo === null) return;
        const { dir, appDir, siblingDir } = repo;
        const stateDir = join(dir, ".portless");
        const linux = process.platform === "linux";
        const pid = linux ? startLiveProcess(t) : stubProxyPid;
        const psOptions = recordOutdatedProxy(dir, stateDir, pid);
        const start = fixtureStartTime(pid);
        if (!noState) {
          writeFileSync(join(stateDir, "proxy.port"), "80", { mode: 0o600 });
          writeFileSync(join(stateDir, "proxy.start"), recorded ?? start, {
            mode: 0o600,
          });
        }
        const result = run(dir, {
          script: launcher,
          probe: probe ?? { 80: "portless", 443: "portless" },
          psOptions: { ...psOptions, startTime: start },
        });
        if (reuse) {
          assert.equal(result.status, 0, result.stderr);
          assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
          assert.deepEqual(result.calls, [
            ...stopThenStart(appDir),
            ...appCalls(appDir, siblingDir, null),
          ]);
        } else {
          assert.equal(result.status, 1, result.stderr);
          assert.equal(
            JSON.parse(result.stderr).event,
            "portless_proxy_state_mismatch",
          );
          assert.deepEqual(result.calls, []);
        }
      });
    }
  },
);

test(
  "root dev stops when Ctrl-C interrupts the recorded listener lookup",
  { skip: psSkip, timeout: 5000 },
  async (t) => {
    const { dir } = fixture(t);
    const stateDir = join(dir, ".portless");
    const pid = startLiveProcess(t);
    writeProxyPid(stateDir, pid);
    writeFileSync(join(stateDir, "proxy.port"), "80", { mode: 0o600 });
    writeFileSync(join(stateDir, "proxy.start"), fixtureStartTime(pid), {
      mode: 0o600,
    });
    // Deliver Ctrl-C to the group while the recorded port probe runs.
    writeFileSync(
      join(dir, "probe.mjs"),
      fakeProbe.replace(
        "socket.end = () => queueMicrotask(() => {",
        'socket.end = () => queueMicrotask(() => {\n    if (options.port === 80) process.kill(0, "SIGINT");',
      ),
    );
    const record = join(dir, "record.jsonl");
    const { done } = spawnProcessGroup(
      t,
      process.execPath,
      [...probeImportArgs(dir), join(dir, "scripts", "dev", launcher)],
      {
        cwd: dir,
        env: {
          ...shellEnvWithoutPortless(),
          HOME: dir,
          USERPROFILE: dir,
          PORTLESS: "1",
          FAKE_PORTLESS_PROBE: JSON.stringify({
            80: "portless",
            443: "portless",
          }),
          FAKE_PORTLESS_RECORD: record,
          FAKE_PORTLESS_STATUS: "0",
          ...createPsFixture(dir).env,
        },
      },
    );
    const result = await done;
    assert.equal(result.status, 130, result.stderr);
    assert.equal(existsSync(record), false);
  },
);

test(
  "root dev skips Portless when terminal Ctrl-C interrupts proxy lookup",
  { skip: psSkip, timeout: 5000 },
  async (t) => {
    const { dir, appDir } = fixture(t);
    const stateDir = join(appDir, "state");
    writeProxyPid(stateDir, stubProxyPid);
    const ps = createPsFixture(dir);
    // Deliver Ctrl-C to the group while the launcher waits for this lookup.
    writeFileSync(join(dir, "bin", "ps.mjs"), 'process.kill(0, "SIGINT");');
    const record = join(dir, "record.jsonl");
    const { done } = spawnProcessGroup(
      t,
      process.execPath,
      [...probeImportArgs(dir), join(dir, "scripts", "dev", launcher)],
      {
        cwd: dir,
        env: {
          ...shellEnvWithoutPortless(),
          HOME: dir,
          PORTLESS: "1",
          PORTLESS_STATE_DIR: stateDir,
          FAKE_PORTLESS_RECORD: record,
          FAKE_PORTLESS_STATUS: "0",
          ...ps.env,
        },
      },
    );

    const result = await done;
    assert.equal(result.status, 130, result.stderr);
    assert.deepEqual(JSON.parse(result.stderr), {
      event: "root_dev_signal",
      signal: "SIGINT",
    });
    assert.equal(existsSync(record), false);
  },
);

for (const { command, signal, group, status } of [
  { command: "start", signal: "SIGTERM", group: false, status: 143 },
  { command: "stop", signal: "SIGTERM", group: false, status: 143 },
  { command: "start", signal: "SIGINT", group: true, status: 130 },
]) {
  test(
    `root dev cancels proxy ${command} after ${group ? "group" : "PID-directed"} ${signal}`,
    { skip: psSkip, timeout: 5000 },
    async (t) => {
      const repo = command === "stop" ? versionedProxyFixture(t) : fixture(t);
      if (repo === null) return;
      const { dir, appDir } = repo;
      const stateDir = join(appDir, "state");
      const psOptions =
        command === "stop" ? recordOutdatedProxy(dir, stateDir) : undefined;
      const record = join(dir, "record.jsonl");
      writeFileSync(
        join(appDir, "node_modules", "portless", "dist", "cli.js"),
        signalCountingPortless,
      );
      writeFileSync(
        join(dir, "node_modules", "turbo", "cli.mjs"),
        'console.log("Turbo started");',
      );
      const { child, done, signalGroup } = spawnProcessGroup(
        t,
        process.execPath,
        [...probeImportArgs(dir), join(dir, "scripts", "dev", launcher)],
        {
          cwd: dir,
          env: {
            ...shellEnvWithoutPortless(),
            HOME: dir,
            PORTLESS: "1",
            PORTLESS_STATE_DIR: "state",
            FAKE_PORTLESS_RECORD: record,
            FAKE_PORTLESS_STATUS: "0",
            ...createPsFixture(dir, psOptions).env,
          },
        },
      );
      const lines = createInterface({ input: child.stdout });
      const options = { signal: t.signal };
      const ready = `ready proxy ${command}`;
      assert.deepEqual(await once(lines, "line", options), [ready]);

      if (group) signalGroup(signal);
      else child.kill(signal);
      assert.deepEqual(await once(lines, "line", options), [signal]);
      assert.equal(child.exitCode, null);
      assert.equal(child.signalCode, null);

      child.stdin.end();
      const result = await done;
      assert.equal(result.status, status, result.stderr);
      assert.equal(
        result.stdout,
        `${ready}\n${signal}\nPortless exiting with status 0\n`,
      );
      assert.match(result.stderr, /root_dev_signal/);
      assert.doesNotMatch(result.stderr, /portless_proxy_(start|stop)_failed/);
      assert.deepEqual(JSON.parse(readFileSync(record, "utf8")), {
        args: ["proxy", command],
        cwd: appDir,
        stateDir,
      });
    },
  );
}

for (const { signal, group } of [
  { signal: "SIGTERM", group: false },
  { signal: "SIGHUP", group: false },
  { signal: "SIGINT", group: true },
]) {
  test(
    `root dev waits for Turbo after ${group ? "group" : "PID-directed"} ${signal}`,
    {
      skip: process.platform === "win32" && "needs POSIX signals",
      timeout: 5000,
    },
    async (t) => {
      const { dir } = fixture(t);
      writeFileSync(
        join(dir, "node_modules", "turbo", "cli.mjs"),
        signalCountingTurbo,
      );
      const { child, done, signalGroup } = spawnProcessGroup(
        t,
        process.execPath,
        [join(dir, "scripts", "dev", launcher), "--filter=web"],
        {
          cwd: dir,
          env: {
            ...shellEnvWithoutPortless(),
            HOME: dir,
            PORTLESS: "0",
            ...createPsFixture(dir).env,
          },
        },
      );
      const lines = createInterface({ input: child.stdout });
      const options = { signal: t.signal };
      assert.deepEqual(await once(lines, "line", options), ["ready"]);

      if (group) signalGroup(signal);
      else child.kill(signal);
      assert.deepEqual(await once(lines, "line", options), [signal]);
      assert.equal(child.exitCode, null);
      assert.equal(child.signalCode, null);

      child.stdin.end();
      const result = await done;
      assert.equal(result.status, 42, result.stderr);
      assert.equal(result.stdout, `ready\n${signal}\n`);
    },
  );
}

// Sends SIGTERM to the launcher PID alone at one boundary of the Turbo startup:
// when the preflight removes its listeners, or around the Turbo child creation.
const startupSignalPreload = `
import { ChildProcess } from "node:child_process";
const boundary = process.env.FAKE_STARTUP_SIGNAL_BOUNDARY;
let sent = false;
function send() {
  if (sent) return;
  sent = true;
  process.kill(process.pid, "SIGTERM");
}
const off = process.off;
process.off = function (event, listener) {
  if (boundary === "preflight-end" && event === "SIGTERM") send();
  return off.call(this, event, listener);
};
const spawn = ChildProcess.prototype.spawn;
ChildProcess.prototype.spawn = function (options) {
  const turbo = options.args.some((arg) => arg.endsWith("cli.mjs"));
  if (turbo && boundary === "before-turbo") send();
  const result = spawn.call(this, options);
  if (turbo && boundary === "after-turbo") send();
  return result;
};
`;

// A fake Turbo CLI that completes late unless a signal stops it.
const lingeringTurbo = `
setTimeout(() => console.log("Turbo completed"), 2000);
`;

test(
  "root dev stops Turbo after a PID-directed SIGTERM during its startup",
  {
    skip: process.platform === "win32" && "needs POSIX signals",
    timeout: 15_000,
  },
  async (t) => {
    for (const boundary of ["preflight-end", "before-turbo", "after-turbo"]) {
      await t.test(boundary, async (t) => {
        const { dir } = fixture(t, lingeringTurbo);
        const preload = join(dir, "startup-signal.mjs");
        writeFileSync(preload, startupSignalPreload);
        const { done } = spawnProcessGroup(
          t,
          process.execPath,
          ["--import", preload, join(dir, "scripts", "dev", launcher)],
          {
            cwd: dir,
            env: {
              ...shellEnvWithoutPortless(),
              HOME: dir,
              PORTLESS: "0",
              FAKE_STARTUP_SIGNAL_BOUNDARY: boundary,
              ...createPsFixture(dir).env,
            },
          },
        );
        // The captured streams end only after Turbo also ends.
        const result = await done;
        assert.equal(result.stdout, "", result.stderr);
        assert.equal(result.status, 143, result.stderr);
        assert.match(result.stderr, /"signal":"SIGTERM"/);
      });
    }
  },
);

// A fake Turbo wrapper with the order of the installed `turbo` CLI: it creates
// the native process before it registers its relay, and raises the signal of the
// native process on itself. It signals itself in between, as the launcher relay.
const unprotectedTurboWrapper = `
const { spawn } = require("node:child_process");
const child = spawn(
  process.execPath,
  ["-e", "setTimeout(() => console.log('Turbo completed'), 2000)"],
  { stdio: "inherit" },
);
process.kill(process.pid, "SIGTERM");
const relay = () => child.kill("SIGTERM");
process.on("SIGTERM", relay);
child.once("exit", (code, signal) => {
  process.off("SIGTERM", relay);
  if (signal) process.kill(process.pid, signal);
  else process.exitCode = code;
});
`;

test(
  "root dev keeps a SIGTERM that the Turbo wrapper cannot yet relay",
  {
    skip: process.platform === "win32" && "needs POSIX signals",
    timeout: 15_000,
  },
  async (t) => {
    const { dir } = fixture(t);
    const turboDir = join(dir, "node_modules", "turbo");
    writeFileSync(
      join(turboDir, "package.json"),
      JSON.stringify({ bin: { turbo: "./cli.cjs" } }),
    );
    writeFileSync(join(turboDir, "cli.cjs"), unprotectedTurboWrapper);
    const { done } = spawnProcessGroup(
      t,
      process.execPath,
      [join(dir, "scripts", "dev", launcher)],
      {
        cwd: dir,
        env: {
          ...shellEnvWithoutPortless(),
          HOME: dir,
          PORTLESS: "0",
          ...createPsFixture(dir).env,
        },
      },
    );
    // The captured streams end only after the native process also ends.
    const result = await done;
    assert.equal(result.stdout, "", result.stderr);
    assert.equal(result.status, 143, result.stderr);
  },
);

// Records a proxy as Portless does on Windows: no process start time.
function recordWindowsProxy(stateDir, port, pid = stubProxyPid) {
  writeProxyPid(stateDir, pid);
  writeFileSync(join(stateDir, "proxy.port"), String(port));
}

function assertReuse(result, { appDir, siblingDir }, stateDir) {
  assert.equal(result.status, 0, result.stderr);
  assert.doesNotMatch(result.stderr, /portless_proxy_state_mismatch/);
  assert.deepEqual(result.calls, [
    ...startOnly(appDir, stateDir),
    ...appCalls(appDir, siblingDir, stateDir),
  ]);
}

test(
  "root dev reuses a custom-state proxy whose listening PID is recorded",
  windowsOnly,
  async (t) => {
    for (const { name, mode, modePort } of customStateModes) {
      for (const address of ["127.0.0.1", "0.0.0.0"]) {
        await t.test(`${name} on ${address}`, (t) => {
          const repo = fixture(t);
          const stateDir = join(repo.dir, "state");
          recordWindowsProxy(stateDir, modePort);
          const result = run(repo.dir, {
            script: launcher,
            stateDir,
            mode,
            probe: { [modePort]: "portless" },
            netstat: { [`${address}:${modePort}`]: stubProxyPid },
          });
          assertReuse(result, repo, stateDir);
        });
      }
    }
  },
);

test(
  "root dev rejects a custom-state proxy that another process serves",
  windowsOnly,
  async (t) => {
    for (const [name, netstat] of [
      ["another listening PID", { "127.0.0.1:443": 777 }],
      ["no listening row", {}],
      [
        "another process on 127.0.0.1 ahead of the recorded one",
        { "127.0.0.1:443": 777, "0.0.0.0:443": stubProxyPid },
      ],
    ]) {
      await t.test(name, (t) => {
        const { dir } = fixture(t);
        const stateDir = join(dir, "state");
        recordWindowsProxy(stateDir, 443);
        const result = run(dir, {
          script: launcher,
          stateDir,
          probe: "portless",
          netstat,
        });
        assertCustomStateRejection(result, { port: 443, stateDir });
        assert.equal(
          readFileSync(join(stateDir, "proxy.pid"), "utf8"),
          String(stubProxyPid),
        );
        assert.equal(readFileSync(join(stateDir, "proxy.port"), "utf8"), "443");
      });
    }
  },
);

test("root dev fails closed when netstat fails", windowsOnly, (t) => {
  const { dir } = fixture(t);
  recordWindowsProxy(join(dir, ".portless"), 443);
  const result = run(dir, {
    script: launcher,
    probe: "portless",
    netstat: "failing",
  });
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.calls, []);
  assert.deepEqual(
    result.stderr
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line).event),
    ["portless_proxy_listener_lookup_failed", "portless_proxy_state_mismatch"],
  );
});

test(
  "root dev reuses a default-state proxy whose listening PID is recorded",
  windowsOnly,
  async (t) => {
    for (const { name, port, probe } of [
      { name: "on port 443", port: 443, probe: "portless" },
      {
        name: "on port 80 next to an unrelated Portless on port 443",
        port: 80,
        probe: { 80: "portless", 443: "portless" },
      },
    ]) {
      await t.test(name, (t) => {
        const repo = fixture(t);
        recordWindowsProxy(join(repo.dir, ".portless"), port);
        const result = run(repo.dir, {
          script: launcher,
          probe,
          netstat: { [`127.0.0.1:${port}`]: stubProxyPid },
        });
        assertReuse(result, repo, null);
      });
    }
  },
);

test(
  "root dev rejects a default-state record that does not own port 443",
  windowsOnly,
  async (t) => {
    for (const { name, port, netstat } of [
      {
        name: "stale PID",
        port: 443,
        netstat: { "127.0.0.1:443": 777 },
      },
      {
        name: "another recorded port",
        port: 1355,
        netstat: { "127.0.0.1:443": stubProxyPid },
      },
    ]) {
      await t.test(name, (t) => {
        const { dir } = fixture(t);
        const stateDir = join(dir, ".portless");
        recordWindowsProxy(stateDir, port);
        const result = run(dir, {
          script: launcher,
          probe: "portless",
          netstat,
        });
        assertCustomStateRejection(result, { port: 443, stateDir });
      });
    }
  },
);

test(
  "root dev reuses a proxy that the state CA verifies on Windows",
  windowsOnly,
  (t) => {
    const repo = fixture(t);
    const stateDir = join(repo.dir, ".portless");
    recordWindowsProxy(stateDir, 443);
    writeFileSync(join(stateDir, "ca.pem"), "fixture CA");
    // The netstat table does not show the recorded PID.
    const result = run(repo.dir, { script: launcher, probe: "portless" });
    assertReuse(result, repo, null);
  },
);

// Uses the real netstat. The preflight reaches only the port of this listener.
test(
  "root dev reads the listening PID from netstat",
  windowsOnly,
  async (t) => {
    const listener = spawn(
      process.execPath,
      [
        "-e",
        `require("node:http")
          .createServer((request, response) => {
            response.setHeader("x-portless", "1");
            response.end();
          })
          .listen(0, "127.0.0.1", function () {
            console.log(this.address().port);
          });`,
      ],
      { stdio: ["ignore", "pipe", "inherit"] },
    );
    t.after(() => listener.kill());
    const [line] = await once(
      createInterface({ input: listener.stdout }),
      "line",
    );
    const port = Number(line);

    await t.test("the recorded PID", (t) => {
      const repo = fixture(t);
      const stateDir = join(repo.dir, "state");
      recordWindowsProxy(stateDir, port, listener.pid);
      const result = run(repo.dir, {
        script: launcher,
        stateDir,
        stubProbe: false,
      });
      assertReuse(result, repo, stateDir);
    });
    await t.test("another PID", (t) => {
      const { dir } = fixture(t);
      const stateDir = join(dir, "state");
      recordWindowsProxy(stateDir, port, process.pid);
      const result = run(dir, {
        script: launcher,
        stateDir,
        stubProbe: false,
      });
      assertCustomStateRejection(result, { port, stateDir });
    });
  },
);
