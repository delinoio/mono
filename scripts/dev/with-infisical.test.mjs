// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  DevelopmentEnvironment,
  exportArguments,
  exportEnvironment,
  FailureReason,
  mergeEnvironment,
  parseArguments,
  parseExport,
  ProjectConfigFile,
  projectConfigFile,
} from "./with-infisical.mjs";

const launcherSource = fileURLToPath(
  new URL("./with-infisical.mjs", import.meta.url),
);
const posixOnly = {
  skip:
    process.platform === "win32" &&
    "process groups and the fake CLI shebang are POSIX-only",
};

// A value that must never appear in launcher output.
const secretValue = "s3cr3t-value-that-must-not-be-logged";

// A fake `infisical` CLI. For `export` it records its arguments and working
// directory, optionally waits, and then prints FAKE_INFISICAL_OUTPUT on
// standard output and exits with FAKE_INFISICAL_EXIT. The file has no
// extension, so Node.js picks its module type from the nearest enclosing
// package.json; fixture() writes a CommonJS one next to it, because the file
// uses require().
const fakeInfisical = `#!/usr/bin/env node
const { spawn } = require("node:child_process");
const { appendFileSync, writeFileSync } = require("node:fs");
const argsFile = process.env.FAKE_INFISICAL_ARGS;
writeFileSync(
  argsFile,
  JSON.stringify({
    args: process.argv.slice(2),
    cwd: process.cwd(),
    LOG_LEVEL: process.env.LOG_LEVEL ?? null,
  }),
);
const mode = process.env.FAKE_INFISICAL_SIZE_MODE;
if (mode) {
  const limit = 16 * 1024 * 1024;
  writeFileSync(argsFile + ".pid", String(process.pid));
  if (mode === "exact") {
    const output = Buffer.alloc(limit, 0x20);
    output.write("[]");
    process.stdout.write(output);
  } else {
    process.on("SIGTERM", () => {
      appendFileSync(argsFile + ".signals", "SIGTERM\\n");
      if (mode === "cooperative") process.exit(0);
    });
    if (mode === "held-pipe") {
      const holder = spawn(process.execPath, ["-e", "setTimeout(() => {}, 30000)"], {
        stdio: ["ignore", "inherit", "ignore"],
      });
      writeFileSync(argsFile + ".holder", String(holder.pid));
      holder.unref();
    } else {
      setInterval(() => {}, 1000);
    }
    const extraBytes = mode === "stubborn" ? 256 * 1024 : 1;
    const output = Buffer.alloc(limit + extraBytes, 0x78);
    output.write(${JSON.stringify(secretValue)});
    process.stdout.write(output);
  }
  return;
}
const finish = () => {
  process.stdout.write(process.env.FAKE_INFISICAL_OUTPUT ?? "[]");
  process.exitCode = Number(process.env.FAKE_INFISICAL_EXIT ?? "0");
};
setTimeout(finish, Number(process.env.FAKE_INFISICAL_DELAY_MS ?? "0"));
`;

// The development command. It records its process ID, arguments and selected
// variables, prints a ready line, and on SIGINT records the signal and exits
// shortly afterwards, so that a duplicate delivery is also recorded. In the
// "stubborn" mode it records the signal but keeps running and keeps its output
// open, so that the exit wait of a test has to hit its deadline.
const devCommand = `import { appendFileSync, writeFileSync } from "node:fs";
const out = process.env.DEV_COMMAND_OUT;
writeFileSync(out + ".start", JSON.stringify({
  pid: process.pid,
  args: process.argv.slice(2),
  DEV_VALUE: process.env.DEV_VALUE ?? null,
  SHELL_ONLY: process.env.SHELL_ONLY ?? null,
  HOME: process.env.HOME ?? null,
  LOG_LEVEL: process.env.LOG_LEVEL ?? null,
  PROTO_OWN: Object.hasOwn(process.env, "__proto__"),
  PROTO_VALUE: Object.hasOwn(process.env, "__proto__")
    ? process.env["__proto__"]
    : null,
}));
process.on("SIGINT", () => {
  appendFileSync(out + ".signals", "SIGINT\\n");
  if (process.argv[3] !== "stubborn") setTimeout(() => process.exit(0), 300);
});
if (process.argv[3] === "wait" || process.argv[3] === "stubborn") {
  console.log("ready");
  setInterval(() => {}, 1000);
} else {
  process.exit(Number(process.argv[2] ?? "0"));
}
`;

// Builds a repository-like directory with the launcher at
// `scripts/dev/with-infisical.mjs`, so that the launcher resolves the
// fixture as its repository root.
function fixture(t, { config = null, cli = true, env = {} } = {}) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "with-infisical-")));
  // Launchers started from this fixture register their teardown here. It runs
  // before the directory is removed, because the teardown reads the command's
  // start record from that directory and `t.after` hooks run in order.
  const teardowns = [];
  t.after(async () => {
    try {
      for (const teardown of teardowns.reverse()) await teardown();
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
  mkdirSync(join(root, "scripts", "dev"), { recursive: true });
  const launcher = join(root, "scripts", "dev", "with-infisical.mjs");
  copyFileSync(launcherSource, launcher);
  mkdirSync(join(root, "scripts", "ci"), { recursive: true });
  copyFileSync(
    new URL("../ci/workspace-node.mjs", import.meta.url),
    join(root, "scripts", "ci", "workspace-node.mjs"),
  );
  if (config) writeFileSync(join(root, config), "version: 1\n");
  const bin = join(root, "bin");
  mkdirSync(bin);
  // The fake CLI uses require(); keep it CommonJS even when the temporary
  // directory sits inside a package with "type": "module" (for example when
  // TMPDIR points into the repository checkout).
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  if (cli) {
    writeFileSync(join(bin, "infisical"), fakeInfisical);
    chmodSync(join(bin, "infisical"), 0o755);
  }
  // The command runs from a package directory, as a package script does.
  const packageDir = join(root, "apps", "example");
  mkdirSync(packageDir, { recursive: true });
  writeFileSync(join(packageDir, "dev-command.mjs"), devCommand);
  const out = join(root, "out");
  return {
    root,
    packageDir,
    launcher,
    out,
    teardowns,
    infisicalArgs: join(root, "infisical-args.json"),
    env: {
      // Only the fake CLI directory and Node.js: a real `infisical` on the
      // host PATH must not be found.
      PATH: [bin, dirname(process.execPath)].join(delimiter),
      HOME: root,
      FAKE_INFISICAL_ARGS: join(root, "infisical-args.json"),
      DEV_COMMAND_OUT: out,
      ...env,
    },
  };
}

// Sends SIGKILL to a process or, for a negative ID, to a process group, and
// ignores a target that is already gone.
function forceKill(id) {
  try {
    process.kill(id, "SIGKILL");
  } catch (error) {
    if (error.code !== "ESRCH") throw error;
  }
}

// Starts the launcher in its own process group, as a terminal or Turborepo
// starts a job, and collects its output. The fixture's teardown force-stops
// the group, a command that left it, and the output pipes when the test ends
// for any reason, for example when a readiness wait fails before the test
// signals the launcher. Without it, the detached group and its pipes outlive
// the failed test and keep the test runner from exiting.
function startLauncher(f, args) {
  const child = spawn(process.execPath, [f.launcher, ...args], {
    cwd: f.packageDir,
    env: f.env,
    stdio: ["ignore", "pipe", "pipe"],
    shell: false,
    detached: true,
  });
  let stdout = "";
  let stderr = "";
  child.stdout.on("data", (chunk) => (stdout += chunk));
  child.stderr.on("data", (chunk) => (stderr += chunk));
  const exited = new Promise((resolve, reject) => {
    child.once("error", reject);
    child.once("close", (code, signal) =>
      resolve({ code, signal, stdout, stderr }),
    );
  });
  f.teardowns.push(async () => {
    if (child.pid === undefined) return;
    let commandPid = null;
    try {
      commandPid = JSON.parse(readFileSync(`${f.out}.start`, "utf8")).pid;
    } catch {
      // The command did not start, or its record is unreadable.
    }
    forceKill(-child.pid);
    if (commandPid !== null) forceKill(commandPid);
    // A survivor would keep the pipes open, so close them from this side.
    child.stdout.destroy();
    child.stderr.destroy();
    let timer;
    try {
      await Promise.race([
        exited,
        new Promise((_, reject) => {
          timer = setTimeout(
            () => reject(new Error("the launcher did not exit after SIGKILL")),
            10_000,
          );
        }),
      ]);
    } finally {
      clearTimeout(timer);
    }
  });
  return { child, exited, output: () => stdout };
}

const records = (stderr) =>
  stderr
    .split("\n")
    .filter((line) => line.startsWith("{"))
    .map((line) => JSON.parse(line));

const commandArgs = (exitCode, ...rest) => [
  "--",
  process.execPath,
  "dev-command.mjs",
  String(exitCode),
  ...rest,
];

const started = (f) => JSON.parse(readFileSync(`${f.out}.start`, "utf8"));

function respondsToSignalZero(id) {
  try {
    process.kill(id, 0);
    return true;
  } catch (error) {
    if (error.code === "ESRCH") return false;
    throw error;
  }
}

function readLinuxProcessStat(procRoot, pid) {
  let stat;
  try {
    stat = readFileSync(join(procRoot, String(pid), "stat"), "utf8");
  } catch {
    return null;
  }
  // The command name can contain spaces and closing parentheses.
  const commandEnd = stat.lastIndexOf(")");
  if (commandEnd === -1) return null;
  const fields = /^ (\S) \d+ (\d+) /.exec(stat.slice(commandEnd + 1));
  return fields ? { state: fields[1], groupId: Number(fields[2]) } : null;
}

function groupHasOnlyZombies(procRoot, groupId) {
  let entries;
  try {
    entries = readdirSync(procRoot);
  } catch {
    return false;
  }

  let foundZombie = false;
  for (const pid of entries) {
    if (!/^\d+$/.test(pid)) continue;
    const stat = readLinuxProcessStat(procRoot, pid);
    if (stat === null) {
      // The PID may have disappeared since readdirSync. If it still
      // exists, its group membership may be unknown.
      if (respondsToSignalZero(Number(pid))) return false;
      continue;
    }
    if (stat.groupId !== groupId) continue;
    if (stat.state !== "Z") return false;
    foundZombie = true;
  }
  return foundZombie;
}

function alive(id, procRoot = "/proc") {
  if (!respondsToSignalZero(id)) return false;
  if (process.platform !== "linux") return true;

  // Linux keeps accepting signal zero until the parent reaps the zombie.
  // Group members can still run after the group leader has been reaped.
  if (id < 0) {
    return !groupHasOnlyZombies(procRoot, -id) && respondsToSignalZero(id);
  }
  const stat = readLinuxProcessStat(procRoot, id);
  return stat === null ? respondsToSignalZero(id) : stat.state !== "Z";
}

async function waitFor(predicate, what) {
  const deadline = Date.now() + 10_000;
  while (!predicate()) {
    if (Date.now() > deadline) assert.fail(`timed out waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}

// How long a test waits for the launcher to exit after it signals it. The
// command of the fixture exits 300 ms after the signal, so this only expires
// when the launcher or the command hangs.
const exitDeadlineMs = 10_000;

// Settles like `promise`, but rejects with a message that names `what` when
// `promise` is still pending after `ms`. The timer is cleared as soon as the
// wait settles, so it cannot keep the test runner alive. A timeout does not
// stop the awaited work: the fixture teardown force-stops the launcher.
async function within(promise, ms, what) {
  let timer;
  try {
    return await Promise.race([
      promise,
      new Promise((_, reject) => {
        timer = setTimeout(
          () => reject(new Error(`timed out waiting for ${what}`)),
          ms,
        );
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

const exported = (entries) => JSON.stringify(entries);

test("parseArguments accepts one folder and a command", () => {
  assert.deepEqual(
    parseArguments([
      "--path=/servers/accounts-api",
      "--",
      "node",
      "dev.mjs",
      "--x",
    ]),
    { folder: "/servers/accounts-api", command: ["node", "dev.mjs", "--x"] },
  );
  assert.deepEqual(parseArguments(["--path=/", "--", "node"]), {
    folder: "/",
    command: ["node"],
  });
  assert.deepEqual(parseArguments(["--path=/a/b-c_d.e", "--", "node"]), {
    folder: "/a/b-c_d.e",
    command: ["node"],
  });
  // Arguments after `--`, including a second `--`, belong to the command.
  assert.deepEqual(
    parseArguments(["--path=/a", "--", "x", "--", "--path=/b"]),
    { folder: "/a", command: ["x", "--", "--path=/b"] },
  );
});

// Every package `dev` script that uses the launcher reads the Infisical folder
// equal to its package directory, so the folder tree mirrors the repository
// layout. See docs/repository-environment-contract.md#local-development-injection.
test("each launcher folder is the package directory", () => {
  const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url));
  const launcherPrefix = "node ../../scripts/dev/with-infisical.mjs ";
  const found = [];
  for (const parent of ["apps", "servers", "packages"]) {
    if (!existsSync(join(repositoryRoot, parent))) continue;
    for (const entry of readdirSync(join(repositoryRoot, parent), {
      withFileTypes: true,
    })) {
      const manifestPath = join(
        repositoryRoot,
        parent,
        entry.name,
        "package.json",
      );
      if (!entry.isDirectory() || !existsSync(manifestPath)) continue;
      const dev = JSON.parse(readFileSync(manifestPath, "utf8")).scripts?.dev;
      if (typeof dev !== "string" || !dev.startsWith(launcherPrefix)) continue;
      const directory = `${parent}/${entry.name}`;
      const { folder } = parseArguments(
        dev.slice(launcherPrefix.length).split(" "),
      );
      assert.equal(folder, `/${directory}`, `${directory} dev script`);
      found.push(directory);
    }
  }
  assert.deepEqual(found.sort(), [
    "apps/delino-accounts",
    "apps/ownsand",
    "apps/sandcrew",
    "apps/sandrun",
    "servers/accounts-api",
    "servers/ownsand-api",
    "servers/sandrun-api",
  ]);
});

test("parseArguments rejects invalid launcher arguments", async (t) => {
  for (const argv of [
    ["--path=/a", "node"],
    ["--path=/a", "--"],
    ["--", "node"],
    ["--path", "/a", "--", "node"],
    ["--path", "--", "node"],
    ["-p", "--", "node"],
    ["--path=/a", "x", "--", "node"],
    ["--path=/a", "--path=/b", "--", "node"],
    ["--env=prod", "--path=/a", "--", "node"],
    ["--path=accounts-api", "--", "node"],
    ["--path=", "--", "node"],
    ["--path=/a/", "--", "node"],
    ["--path=//a", "--", "node"],
    ["--path=/a/../b", "--", "node"],
    ["--path=/./a", "--", "node"],
    ["--path=/a b", "--", "node"],
    ["--path=/a\\b", "--", "node"],
    ["--path=/a\nb", "--", "node"],
  ]) {
    await t.test(JSON.stringify(argv), () => {
      assert.throws(
        () => parseArguments(argv),
        (error) => error.constructor.name === "UsageError",
      );
    });
  }
});

test("projectConfigFile reads only .infisical.yaml", async (t) => {
  for (const [files, expected] of [
    [[], null],
    [[ProjectConfigFile.Yaml], ProjectConfigFile.Yaml],
    // The `.infisical.json` file of older CLI versions is not read.
    [[".infisical.json"], null],
    [[".infisical.json", ProjectConfigFile.Yaml], ProjectConfigFile.Yaml],
    // The CLI does not read `.infisical.yml`.
    [[".infisical.yml"], null],
  ]) {
    await t.test(JSON.stringify(files), (t) => {
      const dir = mkdtempSync(join(tmpdir(), "with-infisical-config-"));
      t.after(() => rmSync(dir, { recursive: true, force: true }));
      for (const file of files) writeFileSync(join(dir, file), "");
      assert.equal(projectConfigFile(dir), expected);
    });
  }
});

test("exportArguments pins the dev environment, the folder and logging", () => {
  assert.equal(DevelopmentEnvironment, "dev");
  assert.deepEqual(exportArguments("/api"), [
    "export",
    "--env=dev",
    "--path=/api",
    "--format=json",
    "--silent",
    "--log-level=warn",
    "--log-destination=stderr",
  ]);
});

test("exportEnvironment removes only the CLI logging variables", () => {
  assert.deepEqual(
    exportEnvironment({
      LOG_LEVEL: "debug",
      LOG_DESTINATION: "stdout",
      LOG_FORMAT: "json",
      HOME: "/home/user",
      DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/bus",
    }),
    { HOME: "/home/user", DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/bus" },
  );
});

test("exportEnvironment on win32 removes the CLI logging variables in any case", () => {
  assert.deepEqual(
    exportEnvironment(
      {
        Log_Level: "debug",
        log_destination: "stdout",
        LOG_FORMAT: "json",
        Log_Level_Extra: "kept",
        APP_SETTING: "kept",
        Path: "C:\\Windows",
      },
      "win32",
    ),
    { Log_Level_Extra: "kept", APP_SETTING: "kept", Path: "C:\\Windows" },
  );
});

test("exportEnvironment removes only uppercase logging variables elsewhere", () => {
  for (const platform of ["linux", "darwin"]) {
    assert.deepEqual(
      exportEnvironment(
        {
          Log_Level: "kept",
          log_destination: "kept",
          LOG_LEVEL: "debug",
          LOG_DESTINATION: "stdout",
          LOG_FORMAT: "json",
          APP_SETTING: "kept",
        },
        platform,
      ),
      { Log_Level: "kept", log_destination: "kept", APP_SETTING: "kept" },
      platform,
    );
  }
});

test("exportEnvironment does not change its input", () => {
  const env = { LOG_LEVEL: "debug", KEPT: "1" };
  exportEnvironment(env, "win32");
  assert.deepEqual(env, { LOG_LEVEL: "debug", KEPT: "1" });
});

test("parseExport on win32 skips reserved names and prefixes in any case", () => {
  assert.deepEqual(
    parseExport(
      exported([
        { key: "path", value: "/evil" },
        { key: "Path", value: "/evil" },
        { key: "Home", value: "/evil" },
        { key: "xdg_data_home", value: "/evil" },
        { key: "Lc_All", value: "C" },
        { key: "APP_SETTING", value: "kept" },
        { key: "lc", value: "kept" },
      ]),
      "win32",
    ),
    {
      variables: { APP_SETTING: "kept", lc: "kept" },
      reserved: 5,
      invalid: 0,
    },
  );
});

test("parseExport elsewhere skips only the exact reserved spellings", () => {
  for (const platform of ["linux", "darwin"]) {
    assert.deepEqual(
      parseExport(
        exported([
          { key: "PATH", value: "/evil" },
          { key: "XDG_DATA_HOME", value: "/evil" },
          { key: "path", value: "lower" },
          { key: "Home", value: "mixed" },
          { key: "xdg_data_home", value: "lower" },
        ]),
        platform,
      ),
      {
        variables: { path: "lower", Home: "mixed", xdg_data_home: "lower" },
        reserved: 2,
        invalid: 0,
      },
      platform,
    );
  }
});

test("parseExport on win32 merges names that differ by case", () => {
  assert.deepEqual(
    parseExport(
      exported([
        { key: "FOO", value: "first" },
        { key: "OTHER", value: "kept" },
        { key: "Foo", value: "second" },
      ]),
      "win32",
    ).variables,
    { Foo: "second", OTHER: "kept" },
  );
  // POSIX keeps both spellings.
  assert.deepEqual(
    parseExport(
      exported([
        { key: "FOO", value: "first" },
        { key: "Foo", value: "second" },
      ]),
      "linux",
    ).variables,
    { FOO: "first", Foo: "second" },
  );
});

test("mergeEnvironment on win32 replaces an inherited name that differs by case", () => {
  // Both orders matter: Windows keeps the first spelling in sorted order, so
  // the stale inherited spelling must not reach the child at all.
  for (const [inheritedName, fetchedName] of [
    ["FIXTURE_VALUE", "fixture_value"],
    ["fixture_value", "FIXTURE_VALUE"],
    ["Fixture_Value", "FIXTURE_VALUE"],
    ["FIXTURE_VALUE", "FIXTURE_VALUE"],
  ]) {
    assert.deepEqual(
      mergeEnvironment(
        { [inheritedName]: "stale", UNRELATED: "kept", Unrelated2: "kept2" },
        { [fetchedName]: "fresh" },
        "win32",
      ),
      { UNRELATED: "kept", Unrelated2: "kept2", [fetchedName]: "fresh" },
      `${inheritedName} inherited, ${fetchedName} fetched`,
    );
  }
});

test("mergeEnvironment on win32 removes every inherited spelling of a name", () => {
  assert.deepEqual(
    mergeEnvironment(
      { FOO: "a", Foo: "b", foo: "c", BAR: "kept" },
      { Foo: "fresh" },
      "win32",
    ),
    { BAR: "kept", Foo: "fresh" },
  );
});

test("mergeEnvironment keeps differently cased names distinct elsewhere", () => {
  for (const platform of ["linux", "darwin"]) {
    assert.deepEqual(
      mergeEnvironment(
        { FIXTURE_VALUE: "stale", other: "kept" },
        { fixture_value: "fresh", OTHER: "x" },
        platform,
      ),
      {
        FIXTURE_VALUE: "stale",
        other: "kept",
        fixture_value: "fresh",
        OTHER: "x",
      },
      platform,
    );
    // An exact-name override still replaces the inherited value.
    assert.deepEqual(
      mergeEnvironment({ A: "old", B: "kept" }, { A: "new" }, platform),
      { A: "new", B: "kept" },
    );
  }
});

test("mergeEnvironment uses the host platform by default and keeps __proto__", () => {
  const injected = Object.fromEntries([["__proto__", "own"]]);
  const merged = mergeEnvironment({ KEPT: "1" }, injected);
  assert.equal(Object.getPrototypeOf(merged), Object.prototype);
  assert.equal(Object.hasOwn(merged, "__proto__"), true);
  assert.deepEqual(Object.keys(merged), ["KEPT", "__proto__"]);
  assert.deepEqual(mergeEnvironment({ A: "1" }, {}, "win32"), { A: "1" });
});

test("parseExport keeps valid names and skips reserved and invalid ones", () => {
  assert.deepEqual(
    parseExport(
      exported([
        { key: "DATABASE_URL", value: "postgres://x", type: "shared" },
        { key: "EMPTY", value: "" },
        { key: "PATH", value: "/evil" },
        { key: "HOME", value: "/evil" },
        { key: "XDG_CONFIG_HOME", value: "/evil" },
        { key: "LC_ALL", value: "C" },
        { key: "1BAD", value: "x" },
        { key: "BAD-NAME", value: "x" },
        { key: "BAD=NAME", value: "x" },
        { key: "NUL_VALUE", value: "a\0b" },
      ]),
    ),
    {
      variables: { DATABASE_URL: "postgres://x", EMPTY: "" },
      reserved: 4,
      invalid: 4,
    },
  );
  assert.deepEqual(parseExport("[]"), {
    variables: {},
    reserved: 0,
    invalid: 0,
  });
});

test("parseExport keeps a variable named __proto__ as an own property", () => {
  const { variables, reserved, invalid } = parseExport(
    exported([
      { key: "DATABASE_URL", value: "postgres://x" },
      { key: "__proto__", value: "first" },
      { key: "PATH", value: "/evil" },
      { key: "BAD-NAME", value: "x" },
      { key: "__proto__", value: "second" },
    ]),
  );
  assert.equal(Object.hasOwn(variables, "__proto__"), true);
  assert.equal(
    Object.getOwnPropertyDescriptor(variables, "__proto__").value,
    "second",
  );
  assert.equal(Object.getPrototypeOf(variables), Object.prototype);
  assert.deepEqual(Object.keys(variables), ["DATABASE_URL", "__proto__"]);
  assert.equal(reserved, 1);
  assert.equal(invalid, 1);
});

test("parseExport rejects output that is not the export array", async (t) => {
  for (const output of [
    "",
    "KEY=value",
    "{}",
    "null",
    exported([{ key: "A" }]),
    exported([{ key: 1, value: "x" }]),
    exported(["A=b"]),
    exported([null]),
  ]) {
    await t.test(JSON.stringify(output), () => {
      assert.throws(
        () => parseExport(output),
        (error) => error.reason === FailureReason.OutputInvalid,
      );
    });
  }
});

test(
  "without a project configuration the command runs directly",
  posixOnly,
  async (t) => {
    const f = fixture(t);
    const result = await startLauncher(f, ["--path=/api", ...commandArgs(7)])
      .exited;
    assert.equal(result.code, 7, result.stderr);
    assert.equal(existsSync(f.infisicalArgs), false, "the CLI must not run");
    assert.deepEqual(started(f).args, ["7"]);
    assert.deepEqual(records(result.stderr), [
      {
        event: "dev_env_direct",
        reason: "no_infisical_project_config",
        folder: "/api",
      },
    ]);
  },
);

test(
  "with a project configuration the command receives the exported variables",
  posixOnly,
  async (t) => {
    for (const config of Object.values(ProjectConfigFile)) {
      await t.test(config, async (t) => {
        const f = fixture(t, {
          config,
          env: {
            DEV_VALUE: "from-shell",
            SHELL_ONLY: "kept",
            LOG_LEVEL: "debug",
            FAKE_INFISICAL_OUTPUT: exported([
              { key: "DEV_VALUE", value: secretValue },
              { key: "HOME", value: "/from-infisical" },
              { key: "not-a-name", value: "x" },
            ]),
          },
        });
        const result = await startLauncher(f, [
          "--path=/servers/accounts-api",
          ...commandArgs(3),
        ]).exited;
        assert.equal(result.code, 3, result.stderr);
        // The CLI runs in the repository root, where it finds the project
        // configuration, with the pinned arguments.
        // The CLI does not see the servers' LOG_LEVEL; the command does.
        assert.deepEqual(JSON.parse(readFileSync(f.infisicalArgs, "utf8")), {
          args: exportArguments("/servers/accounts-api"),
          cwd: f.root,
          LOG_LEVEL: null,
        });
        const start = started(f);
        assert.deepEqual(start.args, ["3"]);
        // Infisical values replace shell values; other shell values stay, and
        // reserved names keep their inherited values.
        assert.equal(start.DEV_VALUE, secretValue);
        assert.equal(start.SHELL_ONLY, "kept");
        assert.equal(start.HOME, f.root);
        assert.equal(start.LOG_LEVEL, "debug");
        assert.deepEqual(records(result.stderr), [
          {
            event: "dev_env_infisical",
            environment: "dev",
            folder: "/servers/accounts-api",
            config,
            variables: 1,
            reservedSkipped: 1,
            invalidSkipped: 1,
          },
        ]);
        assert.equal(result.stderr.includes(secretValue), false);
        assert.equal(result.stdout.includes(secretValue), false);
      });
    }
  },
);

test(
  "the command receives a variable named __proto__ over an inherited one",
  posixOnly,
  async (t) => {
    const f = fixture(t, {
      config: ProjectConfigFile.Yaml,
      env: {
        // A computed key creates an own property; a literal `__proto__` key
        // would set the prototype of the object instead.
        ["__proto__"]: "from-shell",
        FAKE_INFISICAL_OUTPUT: exported([
          { key: "__proto__", value: secretValue },
        ]),
      },
    });
    const result = await startLauncher(f, ["--path=/api", ...commandArgs(0)])
      .exited;
    assert.equal(result.code, 0, result.stderr);
    const start = started(f);
    assert.equal(start.PROTO_OWN, true);
    assert.equal(start.PROTO_VALUE, secretValue);
    assert.deepEqual(
      records(result.stderr).map(({ variables, invalidSkipped }) => ({
        variables,
        invalidSkipped,
      })),
      [{ variables: 1, invalidSkipped: 0 }],
    );
    assert.equal(result.stderr.includes(secretValue), false);
  },
);

test(
  "a configured checkout stops before the command when the fetch fails",
  posixOnly,
  async (t) => {
    for (const [name, options, reason] of [
      ["missing CLI", { cli: false }, FailureReason.CliMissing],
      [
        "failed export",
        { env: { FAKE_INFISICAL_EXIT: "1" } },
        FailureReason.FetchFailed,
      ],
      [
        "invalid output",
        { env: { FAKE_INFISICAL_OUTPUT: "KEY=value" } },
        FailureReason.OutputInvalid,
      ],
    ]) {
      await t.test(name, async (t) => {
        const f = fixture(t, { config: ProjectConfigFile.Yaml, ...options });
        const result = await startLauncher(f, [
          "--path=/api",
          ...commandArgs(0),
        ]).exited;
        assert.equal(result.code, 1, result.stderr);
        assert.equal(existsSync(`${f.out}.start`), false);
        const failure = records(result.stderr).find(
          (record) => record.event === "dev_env_failed",
        );
        assert.equal(failure?.reason, reason, result.stderr);
      });
    }
  },
);

// Spellings of the launcher path that reach it through a symlink. Node.js
// keeps the symlink spelling in process.argv[1] and resolves import.meta.url to
// the real path, so a guard that compares the two skips main() silently.
function symlinkedLaunchers(f) {
  const fileLink = join(f.root, "linked-file", "with-infisical.mjs");
  mkdirSync(dirname(fileLink));
  symlinkSync(f.launcher, fileLink);
  const directoryLink = join(f.root, "linked-directory");
  symlinkSync(join(f.root, "scripts"), directoryLink, "dir");
  return [
    ["symlinked file", fileLink],
    ["symlinked directory", join(directoryLink, "dev", "with-infisical.mjs")],
  ];
}

test(
  "a symlinked launcher path runs the command directly like the real path",
  posixOnly,
  async (t) => {
    const reference = fixture(t);
    const expected = await startLauncher(reference, [
      "--path=/api",
      ...commandArgs(7),
    ]).exited;
    assert.equal(expected.code, 7, expected.stderr);
    const base = fixture(t);
    for (const [name, launcher] of symlinkedLaunchers(base)) {
      await t.test(name, async () => {
        rmSync(`${base.out}.start`, { force: true });
        const result = await startLauncher({ ...base, launcher }, [
          "--path=/api",
          ...commandArgs(7),
        ]).exited;
        assert.equal(result.code, 7, result.stderr);
        assert.equal(existsSync(base.infisicalArgs), false);
        assert.deepEqual(started(base).args, ["7"]);
        assert.deepEqual(records(result.stderr), records(expected.stderr));
      });
    }
  },
);

test(
  "a symlinked launcher path stops before the command when the CLI is missing",
  posixOnly,
  async (t) => {
    // The counterfactual of the old guard: it exited with status 0, no record
    // and no fetch attempt, so only a launcher that runs main() reports the
    // failure.
    const base = fixture(t, { config: ProjectConfigFile.Yaml, cli: false });
    for (const [name, launcher] of symlinkedLaunchers(base)) {
      await t.test(name, async () => {
        const result = await startLauncher({ ...base, launcher }, [
          "--path=/api",
          ...commandArgs(0),
        ]).exited;
        assert.equal(result.code, 1, result.stderr);
        assert.equal(existsSync(`${base.out}.start`), false);
        const failure = records(result.stderr).find(
          (record) => record.event === "dev_env_failed",
        );
        assert.equal(failure?.reason, FailureReason.CliMissing, result.stderr);
      });
    }
  },
);

test(
  "a symlinked launcher path injects the exported variables",
  posixOnly,
  async (t) => {
    const base = fixture(t, {
      config: ProjectConfigFile.Yaml,
      env: {
        FAKE_INFISICAL_OUTPUT: exported([
          { key: "DEV_VALUE", value: secretValue },
        ]),
      },
    });
    for (const [name, launcher] of symlinkedLaunchers(base)) {
      await t.test(name, async () => {
        rmSync(`${base.out}.start`, { force: true });
        const result = await startLauncher({ ...base, launcher }, [
          "--path=/api",
          ...commandArgs(3),
        ]).exited;
        assert.equal(result.code, 3, result.stderr);
        assert.equal(started(base).DEV_VALUE, secretValue);
        assert.deepEqual(
          records(result.stderr).map(({ event, folder, config }) => ({
            event,
            folder,
            config,
          })),
          [
            {
              event: "dev_env_infisical",
              folder: "/api",
              config: ProjectConfigFile.Yaml,
            },
          ],
        );
        assert.equal(result.stderr.includes(secretValue), false);
      });
    }
  },
);

test("invalid launcher arguments exit with status 2", posixOnly, async (t) => {
  for (const options of [
    ["--path=api"],
    ["--path", "/api"],
    ["--path=/api", "--path=/other"],
    ["--path=/api", "extra"],
    ["--env=prod", "--path=/api"],
  ]) {
    await t.test(JSON.stringify(options), async (t) => {
      const f = fixture(t);
      const result = await startLauncher(f, [...options, ...commandArgs(0)])
        .exited;
      assert.equal(result.code, 2, result.stderr);
      assert.equal(existsSync(`${f.out}.start`), false);
      assert.deepEqual(
        records(result.stderr).map(({ event }) => event),
        ["dev_env_usage_error"],
      );
    });
  }
});

test(
  "a terminal interrupt reaches the command exactly once",
  posixOnly,
  async (t) => {
    for (const config of [null, ProjectConfigFile.Yaml]) {
      await t.test(config ?? "direct", async (t) => {
        const f = fixture(t, { config });
        const launcher = startLauncher(f, [
          "--path=/api",
          ...commandArgs(0, "wait"),
        ]);
        await waitFor(() => launcher.output().includes("ready"), "the command");
        // A terminal Ctrl-C signals the whole foreground process group.
        process.kill(-launcher.child.pid, "SIGINT");
        const result = await within(
          launcher.exited,
          exitDeadlineMs,
          "the launcher to exit after SIGINT",
        );
        // The launcher waits for the command and exits with its status.
        assert.equal(result.code, 0, result.stderr);
        assert.equal(readFileSync(`${f.out}.signals`, "utf8"), "SIGINT\n");
      });
    }
  },
);

test(
  "Linux liveness distinguishes zombies, live group members and unknown state",
  { skip: process.platform !== "linux" },
  (t) => {
    const procRoot = mkdtempSync(join(tmpdir(), "with-infisical-proc-"));
    t.after(() => rmSync(procRoot, { recursive: true, force: true }));
    const writeStat = (pid, state, groupId) => {
      const directory = join(procRoot, String(pid));
      mkdirSync(directory, { recursive: true });
      writeFileSync(
        join(directory, "stat"),
        `${pid} (command ) S 1 1 name) ${state} 1 ${groupId} 1\n`,
      );
    };
    const leader = 100;
    const member = 101;
    const otherMember = 102;
    const noSuchProcess = Object.assign(new Error("no such process"), {
      code: "ESRCH",
    });
    let signalZeroError;
    let reapedPid;
    t.mock.method(process, "kill", (id, signal) => {
      assert.equal(signal, 0);
      if (id === reapedPid) throw noSuchProcess;
      if (signalZeroError) throw signalZeroError;
      return true;
    });

    assert.equal(alive(member, procRoot), true, "PID state is unavailable");
    assert.equal(alive(-leader, procRoot), true, "the scan found no members");

    writeStat(member, "Z", leader);
    writeStat(otherMember, "S", leader);
    assert.equal(alive(member, procRoot), false, "the PID is a zombie");
    assert.equal(alive(otherMember, procRoot), true, "the PID is live");
    assert.equal(alive(-leader, procRoot), true, "a group member is live");

    writeStat(otherMember, "Z", leader);
    writeStat(103, "S", 103);
    assert.equal(alive(-leader, procRoot), false, "the group has only zombies");

    rmSync(join(procRoot, String(otherMember), "stat"));
    assert.equal(alive(-leader, procRoot), true, "a member's state is missing");
    assert.equal(
      alive(otherMember, procRoot),
      true,
      "the PID state is missing",
    );

    reapedPid = otherMember;
    assert.equal(alive(otherMember, procRoot), false, "the PID disappeared");
    assert.equal(alive(-leader, procRoot), false, "an entry vanished mid-scan");

    reapedPid = undefined;
    signalZeroError = noSuchProcess;
    assert.equal(alive(-leader, procRoot), false, "the group disappeared");

    signalZeroError = Object.assign(new Error("permission denied"), {
      code: "EPERM",
    });
    assert.throws(() => alive(otherMember, procRoot), signalZeroError);
    assert.throws(() => alive(-leader, procRoot), signalZeroError);
  },
);

test("within rejects with the awaited phase and clears its timer", async () => {
  await assert.rejects(
    within(new Promise(() => {}), 20, "the launcher to exit after SIGINT"),
    { message: "timed out waiting for the launcher to exit after SIGINT" },
  );
  assert.equal(
    await within(Promise.resolve("done"), 60_000, "a value"),
    "done",
  );
  await assert.rejects(within(Promise.reject(new Error("boom")), 60_000, "x"), {
    message: "boom",
  });
});

test(
  "a command that ignores the terminal interrupt fails the exit wait and is cleaned up",
  posixOnly,
  async (t) => {
    let launcherPid;
    let commandPid;
    await t.test("stubborn command", async (t) => {
      const f = fixture(t);
      const launcher = startLauncher(f, [
        "--path=/api",
        ...commandArgs(0, "stubborn"),
      ]);
      await waitFor(() => launcher.output().includes("ready"), "the command");
      launcherPid = launcher.child.pid;
      commandPid = started(f).pid;
      process.kill(-launcher.child.pid, "SIGINT");
      await assert.rejects(
        within(launcher.exited, 500, "the launcher to exit after SIGINT"),
        { message: "timed out waiting for the launcher to exit after SIGINT" },
      );
      // The command received the signal but is still running.
      assert.equal(readFileSync(`${f.out}.signals`, "utf8"), "SIGINT\n");
      assert.equal(alive(commandPid), true);
    });
    // The fixture teardown ran when the subtest ended.
    await waitFor(() => !alive(commandPid), "the command to be stopped");
    assert.equal(alive(launcherPid), false);
  },
);

test(
  "a forced stop of the process group also stops the command",
  posixOnly,
  async (t) => {
    // Turborepo force-stops a task with SIGKILL to the task's process group.
    for (const config of [null, ProjectConfigFile.Yaml]) {
      await t.test(config ?? "direct", async (t) => {
        const f = fixture(t, { config });
        const launcher = startLauncher(f, [
          "--path=/api",
          ...commandArgs(0, "wait"),
        ]);
        await waitFor(() => launcher.output().includes("ready"), "the command");
        const { pid } = started(f);
        process.kill(-launcher.child.pid, "SIGKILL");
        try {
          // Check the command first: a command that survives keeps the
          // launcher's output pipes open, so `exited` would never resolve.
          await waitFor(() => !alive(pid), "the command to stop");
        } finally {
          if (alive(pid)) process.kill(pid, "SIGKILL");
        }
        await launcher.exited;
      });
    }
  },
);

test(
  "an export of exactly 16 MiB starts the development command",
  posixOnly,
  async (t) => {
    const f = fixture(t, {
      config: ProjectConfigFile.Yaml,
      env: { FAKE_INFISICAL_SIZE_MODE: "exact" },
    });
    const launcher = startLauncher(f, ["--path=/api", ...commandArgs(7)]);
    const result = await within(launcher.exited, exitDeadlineMs, "the command");
    assert.equal(result.code, 7, result.stderr);
    assert.deepEqual(started(f).args, ["7"]);
  },
);

test("an oversized export stops the launcher", posixOnly, async (t) => {
  for (const [mode, deadlineMs] of [
    ["cooperative", 4_000],
    ["held-pipe", 4_000],
    ["stubborn", 9_000],
  ]) {
    await t.test(mode, async (t) => {
      const f = fixture(t, {
        config: ProjectConfigFile.Yaml,
        env: { FAKE_INFISICAL_SIZE_MODE: mode },
      });
      // startLauncher also force-stops the fixture group, including the pipe
      // holder, if the launcher fails to meet this deadline.
      const startTime = performance.now();
      const launcher = startLauncher(f, ["--path=/api", ...commandArgs(0)]);
      const result = await within(
        launcher.exited,
        deadlineMs,
        "export shutdown",
      );
      assert.equal(result.code, 1, result.stderr);
      assert.deepEqual(records(result.stderr), [
        {
          event: "dev_env_failed",
          reason: FailureReason.OutputInvalid,
          error: "infisical export printed more than 16777216 bytes",
        },
      ]);
      assert.equal(result.stdout, "");
      assert.equal(result.stderr.includes(secretValue), false);
      assert.equal(existsSync(`${f.out}.start`), false);

      const pid = Number(readFileSync(`${f.infisicalArgs}.pid`, "utf8"));
      assert.equal(alive(pid), false, "the export process exited");
      if (mode === "held-pipe") {
        const holder = Number(
          readFileSync(`${f.infisicalArgs}.holder`, "utf8"),
        );
        assert.equal(alive(holder), true, "the fixture still holds stdout");
      } else {
        assert.equal(
          readFileSync(`${f.infisicalArgs}.signals`, "utf8"),
          "SIGTERM\n",
        );
      }
      if (mode === "stubborn") {
        assert.ok(
          performance.now() - startTime >= 4_900,
          "SIGTERM grace period",
        );
      }
    });
  }
});

test(
  "a signal during the fetch prevents the command from starting",
  posixOnly,
  async (t) => {
    const f = fixture(t, {
      config: ProjectConfigFile.Yaml,
      env: { FAKE_INFISICAL_DELAY_MS: "5000" },
    });
    const launcher = startLauncher(f, ["--path=/api", ...commandArgs(0)]);
    await waitFor(() => existsSync(f.infisicalArgs), "the fetch");
    process.kill(-launcher.child.pid, "SIGINT");
    const result = await launcher.exited;
    assert.equal(result.code, 130, result.stderr);
    assert.equal(existsSync(`${f.out}.start`), false);
  },
);

test(
  "the teardown removes a launcher group whose test failed before it signalled",
  posixOnly,
  async () => {
    // A fake `t` collects the fixture hooks, so that the test runs the
    // teardown itself, as it runs after a failed readiness wait.
    const hooks = [];
    const fakeT = { after: (hook) => hooks.push(hook) };
    let hooksRan = false;
    const runHooks = async () => {
      hooksRan = true;
      for (const hook of hooks) await hook();
    };
    const waiting = (config) => ({
      config,
      args: commandArgs(0, "wait"),
      ready: (launcher) => launcher.output().includes("ready"),
    });
    const scenarios = [
      ["direct", waiting(null)],
      ["configured", waiting(ProjectConfigFile.Yaml)],
      [
        "fetching",
        {
          config: ProjectConfigFile.Yaml,
          env: { FAKE_INFISICAL_DELAY_MS: "30000" },
          args: commandArgs(0),
          ready: (_launcher, f) => existsSync(f.infisicalArgs),
        },
      ],
    ];
    for (const [name, scenario] of scenarios) {
      hooks.length = 0;
      hooksRan = false;
      const f = fixture(fakeT, scenario);
      const launcher = startLauncher(f, ["--path=/api", ...scenario.args]);
      const groupId = launcher.child.pid;
      let commandPid = null;
      try {
        await waitFor(() => scenario.ready(launcher, f), name);
        if (name !== "fetching") commandPid = started(f).pid;
        assert.equal(alive(-groupId), true, `${name}: the group is running`);
      } finally {
        await runHooks();
      }
      assert.equal(hooksRan, true);
      await waitFor(() => !alive(-groupId), `${name}: the group to stop`);
      if (commandPid !== null) {
        await waitFor(() => !alive(commandPid), `${name}: the command to stop`);
      }
      assert.equal(launcher.child.stdout.destroyed, true, name);
      assert.equal(launcher.child.stderr.destroyed, true, name);
      assert.equal(existsSync(f.root), false, `${name}: fixture removed`);
    }
  },
);

test("the fixture pins its fake CLI to CommonJS", (t) => {
  const f = fixture(t);
  assert.deepEqual(
    JSON.parse(readFileSync(join(f.root, "bin", "package.json"), "utf8")),
    { type: "commonjs" },
  );
});

test(
  "the fake CLI runs when the temporary directory is inside the repository",
  posixOnly,
  async (t) => {
    // The repository root package.json has "type": "module", so an
    // unpinned extensionless fake CLI would fail with "require is not
    // defined" whenever TMPDIR points into the checkout.
    const repositoryRoot = join(dirname(launcherSource), "..", "..");
    const inside = mkdtempSync(join(repositoryRoot, "with-infisical-tmp-"));
    const previous = process.env.TMPDIR;
    t.after(() => {
      if (previous === undefined) delete process.env.TMPDIR;
      else process.env.TMPDIR = previous;
      rmSync(inside, { recursive: true, force: true });
    });
    process.env.TMPDIR = inside;
    const f = fixture(t, {
      config: ProjectConfigFile.Yaml,
      env: {
        FAKE_INFISICAL_OUTPUT: exported([
          { key: "DEV_VALUE", value: secretValue },
        ]),
      },
    });
    assert.ok(f.root.startsWith(inside), "the fixture must be inside TMPDIR");
    const result = await startLauncher(f, ["--path=/api", ...commandArgs(0)])
      .exited;
    assert.equal(result.code, 0, result.stderr);
    assert.equal(started(f).DEV_VALUE, secretValue);
  },
);
