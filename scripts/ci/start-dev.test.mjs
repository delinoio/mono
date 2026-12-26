// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { once } from "node:events";
import {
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
import { join } from "node:path";
import { createInterface } from "node:readline";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { spawnProcessGroup } from "./fixture-process.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const launcher = "start-dev.mjs";

// A fake Turbo CLI that waits for the test to close stdin after a signal.
const signalCountingTurbo = `
import assert from "node:assert/strict";
assert.deepEqual(process.argv.slice(2, 4), ["run", "dev"]);
assert.match(process.argv[4], /^--concurrency=[0-9]+$/);
assert.deepEqual(process.argv.slice(5), ["--filter=web"]);
for (const signal of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  process.on(signal, () => console.log(signal));
}
process.stdin.on("end", () => { process.exitCode = 42; });
process.stdin.resume();
console.log("ready");
`;

const recordTurboArgs = "console.log(JSON.stringify(process.argv.slice(2)));";

function fixture(t, turboCli = recordTurboArgs) {
  // The real path keeps working directories comparable where the temporary
  // directory is a symbolic link, as on macOS.
  const dir = realpathSync(mkdtempSync(join(tmpdir(), "start-dev-")));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "scripts", "dev"), { recursive: true });
  mkdirSync(join(dir, "scripts", "ci"), { recursive: true });
  copyFileSync(
    join(root, "scripts", "ci", "workspace-node.mjs"),
    join(dir, "scripts", "ci", "workspace-node.mjs"),
  );
  for (const script of [
    "start-portless-proxy.mjs",
    launcher,
    "with-infisical.mjs",
    "turbo-signal-hold.cjs",
  ]) {
    copyFileSync(
      join(root, "scripts", "dev", script),
      join(dir, "scripts", "dev", script),
    );
  }
  mkdirSync(join(dir, "bin"));
  const turboDir = join(dir, "node_modules", "turbo");
  mkdirSync(turboDir, { recursive: true });
  writeFileSync(
    join(turboDir, "package.json"),
    JSON.stringify({ bin: { turbo: "./cli.mjs" } }),
  );
  writeFileSync(join(turboDir, "cli.mjs"), turboCli);
  return { dir };
}

function launcherEnv(dir) {
  return {
    ...process.env,
    HOME: dir,
    USERPROFILE: dir,
    PORTLESS: "0",
    PATH: join(dir, "bin"),
  };
}

function run(dir, { mode, infisical, pgCtl, args = [] } = {}) {
  const record = join(dir, "record.jsonl");
  if (infisical) {
    writeFileSync(join(dir, "bin", "infisical"), infisical, { mode: 0o700 });
  }
  if (pgCtl) {
    writeFileSync(join(dir, "bin", "pg_ctl"), pgCtl, { mode: 0o700 });
  }
  const result = spawnSync(
    process.execPath,
    [join(dir, "scripts", "dev", launcher), ...args],
    {
      encoding: "utf8",
      cwd: dir,
      env: { ...launcherEnv(dir), ...mode },
    },
  );
  const calls = existsSync(record)
    ? readFileSync(record, "utf8")
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line))
    : [];
  return { ...result, calls };
}

const fakeInfisical = `#!/bin/sh
printf '"%s"\\n' "$*" >> "$HOME/record.jsonl"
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

test("root dev signs in once before Turbo", posixCli, (t) => {
  const { dir } = fixture(t);
  writeFileSync(join(dir, ".infisical.yaml"), "");
  const result = run(dir, {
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
  assert.deepEqual(result.calls, [loginStatus, "login", loginStatus]);
  assert.match(result.stdout, /^interactive login\n\["run","dev"/);
  assert.doesNotMatch(result.stdout + result.stderr, /private session details/);
});

test("root dev reuses the session", posixCli, (t) => {
  const { dir } = fixture(t);
  writeFileSync(join(dir, ".infisical.yaml"), "");
  writeFileSync(join(dir, "session"), "");
  const result = run(dir, {
    infisical: fakeInfisical,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [loginStatus]);
  assert.deepEqual(JSON.parse(result.stdout).slice(0, 2), ["run", "dev"]);
});

for (const [outcome, status, calls] of [
  ["fail", 7, [loginStatus, "login"]],
  ["cancel", 1, [loginStatus, "login", loginStatus]],
  ["interrupt", 143, [loginStatus, "login"]],
  ["missing", 1, []],
]) {
  test(
    `root dev stops before Turbo on Infisical login failure (${outcome})`,
    posixCli,
    (t) => {
      const { dir } = fixture(t);
      writeFileSync(join(dir, ".infisical.yaml"), "");
      const result = run(dir, {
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
    const { dir } = fixture(t);
    linkPostgres(dir);
    const result = run(dir, {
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
    const { dir } = fixture(t);
    linkPostgres(dir);
    const result = run(dir);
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
    const { dir } = fixture(t);
    writeFileSync(join(dir, ".infisical.yaml"), "");
    if (process.platform !== "win32") linkPostgres(dir);
    const result = run(dir, { args: [flag] });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [], flag);
    const [runCommand, task, option, ...remaining] = JSON.parse(result.stdout);
    assert.deepEqual([runCommand, task], ["run", "dev"]);
    assert.match(option, /^--concurrency=\d+$/);
    assert.deepEqual(remaining, [flag]);
  }
});

test(
  "root dev still runs preflights for inspection flags after --",
  posixCli,
  (t) => {
    for (const flag of ["--help", "--graph"]) {
      const { dir } = fixture(t);
      writeFileSync(join(dir, ".infisical.yaml"), "");
      const result = run(dir, {
        infisical: fakeInfisical,
        mode: { FAKE_LOGIN: "fail" },
        args: ["--", flag],
      });
      assert.equal(result.status, 7, result.stderr);
      assert.deepEqual(result.calls, [loginStatus, "login"]);
    }
  },
);

test("root dev concurrency covers the workspace's persistent tasks", (t) => {
  const { dir } = fixture(t);
  const args = ["--dry=json", "--", "--concurrency", "1"];
  const forwarded = run(dir, { args });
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
      env: { ...process.env, PORTLESS: "0" },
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
    const { dir } = fixture(t);
    const args = ["--filter=web", ...concurrency, "--", "--watch"];
    const result = run(dir, { args });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.stdout), ["run", "dev", ...args]);
  }
});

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
      const { dir } = fixture(t, signalCountingTurbo);
      const { child, done, signalGroup } = spawnProcessGroup(
        t,
        process.execPath,
        [join(dir, "scripts", "dev", launcher), "--filter=web"],
        {
          cwd: dir,
          env: launcherEnv(dir),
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
              ...launcherEnv(dir),
              FAKE_STARTUP_SIGNAL_BOUNDARY: boundary,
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
        env: launcherEnv(dir),
      },
    );
    // The captured streams end only after the native process also ends.
    const result = await done;
    assert.equal(result.stdout, "", result.stderr);
    assert.equal(result.status, 143, result.stderr);
  },
);
