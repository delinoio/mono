// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  installProbeStub,
  probeImportArgs,
} from "./fixture-portless-probe.mjs";
import { createPsFixture } from "./fixture-portless-ps.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const preflight = join(root, "scripts", "dev", "start-portless-proxy.mjs");

// The portless version that the fixture apps pin.
const pinnedVersion = "0.18.1";
const outdatedVersion = "0.15.8";
const proxyPid = 12345;
const commandArgs = ["-o", "command=", "-p", String(proxyPid)];

// A fake portless CLI that records its arguments and working directory and
// exits with FAKE_PORTLESS_STOP_STATUS for `proxy stop` and with
// FAKE_PORTLESS_STATUS otherwise.
const fakeCli = `
import { appendFileSync } from "node:fs";
appendFileSync(
  process.env.FAKE_PORTLESS_RECORD,
  JSON.stringify({ args: process.argv.slice(2), cwd: process.cwd() }) + "\\n",
);
const status =
  process.argv[3] === "stop"
    ? process.env.FAKE_PORTLESS_STOP_STATUS
    : process.env.FAKE_PORTLESS_STATUS;
process.exit(Number(status ?? "0"));
`;

// Creates a repository fixture with a copy of the preflight script and the
// given apps. Each app is { name, dev, installed }.
function fixture(t, apps, prefix = "portless-preflight-") {
  // The real path keeps working directories comparable where the temporary
  // directory is a symbolic link, as on macOS.
  const dir = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "scripts", "dev"), { recursive: true });
  mkdirSync(join(dir, "scripts", "ci"), { recursive: true });
  copyFileSync(
    join(root, "scripts", "ci", "workspace-node.mjs"),
    join(dir, "scripts", "ci", "workspace-node.mjs"),
  );
  copyFileSync(
    preflight,
    join(dir, "scripts", "dev", "start-portless-proxy.mjs"),
  );
  // The fixture state directory selects a proxy port that the preflight
  // probes. Without a stub, a listener of the developer's machine on port 443,
  // 80 or 1355 would change the outcome.
  installProbeStub(dir);
  for (const app of apps) {
    const appDir = join(dir, "apps", app.name);
    mkdirSync(appDir, { recursive: true });
    writeFileSync(
      join(appDir, "package.json"),
      JSON.stringify({ name: app.name, scripts: { dev: app.dev } }),
    );
    if (app.installed) {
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
    }
  }
  return dir;
}

function proxyCliPath(dir) {
  return join(dir, "global", "portless", "dist", "cli.js");
}

function recordProxyPid(dir) {
  mkdirSync(join(dir, "state"));
  writeFileSync(join(dir, "state", "proxy.pid"), String(proxyPid));
}

// Install the package that the command from ps points to.
function recordProxy(dir, version) {
  const cli = proxyCliPath(dir);
  const dist = dirname(cli);
  mkdirSync(dist, { recursive: true });
  writeFileSync(
    join(dist, "..", "package.json"),
    JSON.stringify({ name: "portless", version }),
  );
  writeFileSync(cli, "");
  recordProxyPid(dir);
  return { pid: proxyPid, command: `node ${cli} proxy start --foreground` };
}

function run(dir, env = {}, psOptions) {
  const record = join(dir, "record.jsonl");
  const ps = createPsFixture(dir, psOptions);
  // PORTLESS, PORTLESS_PORT, PORTLESS_HTTPS and PORTLESS_UNPRIVILEGED values
  // from the developer's shell must not select a branch or change the
  // recorded `proxy start` arguments.
  const {
    PORTLESS: _shellPortless,
    PORTLESS_PORT: _shellPort,
    PORTLESS_HTTPS: _shellHttps,
    PORTLESS_UNPRIVILEGED: _shellUnprivileged,
    ...shellEnv
  } = process.env;
  // The proxy of the developer's machine must not select a branch either.
  const childEnv = {
    ...shellEnv,
    PORTLESS_STATE_DIR: join(dir, "state"),
    FAKE_PORTLESS_RECORD: record,
    FAKE_PORTLESS_STATUS: "0",
    FAKE_PORTLESS_STOP_STATUS: "0",
    ...env,
    ...ps.env,
  };
  const result = spawnSync(
    process.execPath,
    [
      ...probeImportArgs(dir),
      join(dir, "scripts", "dev", "start-portless-proxy.mjs"),
    ],
    { encoding: "utf8", env: childEnv },
  );
  const calls = existsSync(record)
    ? readFileSync(record, "utf8")
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line))
    : [];
  return { ...result, calls, psCalls: ps.readCalls() };
}

test("root dev script uses the shared development launcher", () => {
  const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  assert.equal(manifest.scripts.dev, "node scripts/dev/start-dev.mjs");
});

test("starts the proxy once with the portless of a portless app", (t) => {
  const dir = fixture(t, [
    { name: "a-native", dev: "rsbuild dev", installed: false },
    { name: "b-web", dev: "portless run --prefix=", installed: true },
    { name: "c-web", dev: "portless run --prefix=", installed: true },
  ]);
  const result = run(dir);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    { args: ["proxy", "start"], cwd: join(dir, "apps", "b-web") },
  ]);
});

// This test covers the scrubbing in `run()`, not a launcher behavior: the
// launcher honors these variables when they reach it. Either value changes the
// recorded calls if the fixture passes it on. `run()` also scrubs
// PORTLESS_HTTPS and PORTLESS_UNPRIVILEGED, but they do not change these calls.
test("fixture keeps the shell's PORTLESS and PORTLESS_PORT away from the launcher", (t) => {
  const dir = fixture(t, [
    { name: "web", dev: "portless run --prefix=", installed: true },
  ]);
  const shell = { PORTLESS: "0", PORTLESS_PORT: "12345" };
  const saved = Object.keys(shell).map((name) => [name, process.env[name]]);
  Object.assign(process.env, shell);
  t.after(() => {
    for (const [name, value] of saved) {
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });
  const result = run(dir);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
  ]);
});

test("finds a portless app behind the Infisical development launcher", async (t) => {
  for (const dev of [
    "node ../../scripts/dev/with-infisical.mjs --path=/web -- node node_modules/portless/dist/cli.js run --prefix=",
    "node ../../scripts/dev/with-infisical.mjs --path=/web -- portless run --prefix=",
    "node node_modules/portless/dist/cli.js run --prefix=",
  ]) {
    await t.test(dev, (t) => {
      const dir = fixture(t, [
        { name: "a-native", dev: "rsbuild dev", installed: false },
        { name: "b-web", dev, installed: true },
      ]);
      const result = run(dir);
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.calls, [
        { args: ["proxy", "start"], cwd: join(dir, "apps", "b-web") },
      ]);
    });
  }
  // The launcher in front of a command other than portless is not a portless
  // app.
  const dir = fixture(t, [
    {
      name: "api",
      dev: "node ../../scripts/dev/with-infisical.mjs --path=/api -- node scripts/dev.mjs",
      installed: true,
    },
  ]);
  const result = run(dir);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, []);
});

for (const value of ["0", "false", "skip"]) {
  test(`does not start the proxy when PORTLESS=${value}`, (t) => {
    const dir = fixture(t, [
      { name: "web", dev: "portless run --prefix=", installed: true },
    ]);
    const result = run(dir, { PORTLESS: value });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, []);
    assert.match(result.stderr, /portless_proxy_preflight_disabled/);
  });
}

test("does nothing when no app runs portless", (t) => {
  const dir = fixture(t, [
    { name: "web", dev: "rsbuild dev", installed: false },
  ]);
  const result = run(dir);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, []);
  assert.match(result.stderr, /portless_proxy_preflight_skipped/);
});

test("fails when portless is not installed", (t) => {
  const dir = fixture(t, [
    { name: "web", dev: "portless run --prefix=", installed: false },
  ]);
  const result = run(dir);
  assert.equal(result.status, 1);
  assert.match(result.stderr, /portless_proxy_start_failed/);
  assert.match(result.stderr, /portless is not installed/);
});

test("exits with the status of a failed proxy start", (t) => {
  const dir = fixture(t, [
    { name: "web", dev: "portless run --prefix=", installed: true },
  ]);
  const result = run(dir, { FAKE_PORTLESS_STATUS: "3" });
  assert.equal(result.status, 3);
  assert.equal(result.calls.length, 1);
  assert.match(result.stderr, /portless_proxy_start_failed/);
});

test("probes only through the fixture stub", async (t) => {
  const apps = [
    { name: "web", dev: "portless run --prefix=", installed: true },
  ];
  const dir = fixture(t, apps);
  // Every port refuses the connection by default, so a listener of the
  // developer's machine on port 443 cannot change the outcome.
  const free = run(dir);
  assert.equal(free.status, 0, free.stderr);
  assert.deepEqual(free.calls, [
    { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
  ]);
  // The stub answers for the fixture, and the preflight reports that answer.
  const answered = fixture(t, apps);
  const result = run(answered, {
    FAKE_PORTLESS_PROBE: JSON.stringify({ 443: "unrelated" }),
  });
  assert.equal(result.status, 1, result.stderr);
  assert.deepEqual(result.calls, []);
  assert.equal(JSON.parse(result.stderr).port, 443);
});

// The version check reads the proxy command with `ps`, which Windows lacks.
const psSkip = process.platform === "win32" ? "needs POSIX ps lookup" : false;

function versionedProxyFixture(t) {
  const dir = fixture(t, [
    { name: "web", dev: "portless run --prefix=", installed: true },
  ]);
  if (/\s/.test(proxyCliPath(dir))) {
    t.skip("whitespace in the proxy CLI path prevents version detection");
    return null;
  }
  return dir;
}

test("stops a proxy that an older portless runs", { skip: psSkip }, (t) => {
  const dir = versionedProxyFixture(t);
  if (dir === null) return;
  const ps = recordProxy(dir, outdatedVersion);
  const result = run(dir, {}, ps);
  assert.equal(result.status, 0, result.stderr);
  const cwd = join(dir, "apps", "web");
  assert.deepEqual(result.calls, [
    { args: ["proxy", "stop"], cwd },
    { args: ["proxy", "start"], cwd },
  ]);
  const outdated = result.stderr
    .split("\n")
    .filter((line) => line.includes("portless_proxy_outdated"))
    .map((line) => JSON.parse(line));
  assert.deepEqual(outdated, [
    {
      event: "portless_proxy_outdated",
      pid: proxyPid,
      runningVersion: outdatedVersion,
      pinnedVersion,
    },
  ]);
});

for (const version of [pinnedVersion, "0.19.0"]) {
  test(`keeps a proxy that portless ${version} runs`, { skip: psSkip }, (t) => {
    const dir = versionedProxyFixture(t);
    if (dir === null) return;
    const ps = recordProxy(dir, version);
    const result = run(dir, {}, ps);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
    ]);
    assert.deepEqual(result.psCalls, [{ args: commandArgs, status: 0 }]);
    assert.doesNotMatch(result.stderr, /portless_proxy_outdated/);
  });
}

test(
  "keeps an older proxy with a space in its CLI path",
  { skip: psSkip },
  (t) => {
    const dir = fixture(
      t,
      [{ name: "web", dev: "portless run --prefix=", installed: true }],
      "portless preflight-",
    );
    const ps = recordProxy(dir, outdatedVersion);
    const result = run(dir, {}, ps);
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
    ]);
    assert.deepEqual(result.psCalls, [{ args: commandArgs, status: 0 }]);
    assert.doesNotMatch(result.stderr, /portless_proxy_outdated/);
  },
);

test("ignores a recorded PID of a process that is not portless", (t) => {
  const dir = fixture(t, [
    { name: "web", dev: "portless run --prefix=", installed: true },
  ]);
  recordProxyPid(dir);
  const result = run(dir, {}, { pid: proxyPid, command: "node unrelated.mjs" });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
  ]);
  assert.deepEqual(
    result.psCalls,
    psSkip ? [] : [{ args: commandArgs, status: 0 }],
  );
});

test(
  "fails without a start when the outdated proxy does not stop",
  {
    skip: psSkip,
  },
  (t) => {
    const dir = versionedProxyFixture(t);
    if (dir === null) return;
    const ps = recordProxy(dir, outdatedVersion);
    const result = run(dir, { FAKE_PORTLESS_STOP_STATUS: "4" }, ps);
    assert.equal(result.status, 4);
    assert.deepEqual(result.calls, [
      { args: ["proxy", "stop"], cwd: join(dir, "apps", "web") },
    ]);
    assert.match(result.stderr, /portless_proxy_stop_failed/);
  },
);

for (const mode of ["missing", "failing"]) {
  test(`starts the proxy when ps is ${mode}`, { skip: psSkip }, async (t) => {
    for (const status of [0, 3]) {
      await t.test(`start returns ${status}`, (t) => {
        const dir = versionedProxyFixture(t);
        if (dir === null) return;
        const ps = recordProxy(dir, outdatedVersion);
        const result = run(
          dir,
          { FAKE_PORTLESS_STATUS: String(status) },
          { ...ps, mode },
        );
        assert.equal(result.status, status, result.stderr);
        assert.deepEqual(result.calls, [
          { args: ["proxy", "start"], cwd: join(dir, "apps", "web") },
        ]);
        assert.deepEqual(
          result.psCalls,
          mode === "missing" ? [] : [{ args: commandArgs, status: 1 }],
        );
        assert.doesNotMatch(
          result.stderr,
          /portless_proxy_(outdated|stop_failed)/,
        );
      });
    }
  });
}
