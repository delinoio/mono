// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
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
import { delimiter, dirname, join, posix } from "node:path";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

import { startProcessGroup } from "../ci/fixture-process.mjs";
import { readWorkspacePackages } from "../ci/workspace-packages.mjs";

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
  StartGateName,
  StartGateScript,
  startGateShell,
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
// directory, optionally waits for a release file, and then prints
// FAKE_INFISICAL_OUTPUT on standard output and exits with FAKE_INFISICAL_EXIT.
// The file uses require() and has no extension, so fixture() writes a
// CommonJS package.json next to it.
const fakeInfisical = `#!/usr/bin/env node
const { spawn } = require("node:child_process");
const { appendFileSync, existsSync, writeFileSync } = require("node:fs");
const argsFile = process.env.FAKE_INFISICAL_ARGS;
writeFileSync(argsFile + ".pid", String(process.pid));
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
if (process.env.FAKE_INFISICAL_HOLD_FETCH === "1") {
  if (process.env.FAKE_INFISICAL_HOLD_PIPE === "1") {
    // A descendant that ignores the stop signals and keeps stdout open after
    // the CLI itself exits.
    const holder = spawn(
      process.execPath,
      [
        "-e",
        "process.on('SIGINT', () => {}); process.on('SIGTERM', () => {}); require('node:fs').writeFileSync(process.argv[1] + '.holder-ready', ''); setTimeout(() => {}, 30000)",
        argsFile,
      ],
      { stdio: ["ignore", "inherit", "ignore"] },
    );
    writeFileSync(argsFile + ".holder", String(holder.pid));
    holder.unref();
  }
  if (process.env.FAKE_INFISICAL_IGNORE_TERM === "1") {
    process.on("SIGTERM", () => appendFileSync(argsFile + ".signals", "SIGTERM\\n"));
  }
  const waitForRelease = setInterval(() => {
    if (existsSync(argsFile + ".release")) {
      clearInterval(waitForRelease);
      finish();
    }
  }, 20);
  writeFileSync(argsFile + ".ready", "");
} else {
  finish();
}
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
function fixture(
  t,
  { config = null, cli = true, holdFetch = false, env = {} } = {},
) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "with-infisical-")));
  // Stop the launchers before removing the files they use.
  const teardowns = [];
  t.after(async () => {
    try {
      const results = await Promise.allSettled(
        teardowns.map((teardown) => teardown()),
      );
      for (const result of results) {
        if (result.status === "rejected") throw result.reason;
      }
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
      // Only the fake CLI directory (plus Node.js for the fake CLI's
      // `#!/usr/bin/env node` shebang): a real `infisical` on the host PATH,
      // including one installed beside Node.js, must not be found. Without a
      // fake CLI the directory of Node.js stays off PATH, because the launcher
      // starts the dev command through an absolute `process.execPath`.
      PATH: cli ? [bin, dirname(process.execPath)].join(delimiter) : bin,
      HOME: root,
      FAKE_INFISICAL_ARGS: join(root, "infisical-args.json"),
      FAKE_INFISICAL_HOLD_FETCH: holdFetch ? "1" : "0",
      DEV_COMMAND_OUT: out,
      ...env,
    },
  };
}

// Keep the group owner alive until teardown so it can stop descendants even
// after the launcher exits.
function startLauncher(f, args) {
  const { child, done, reap, signalGroup } = startProcessGroup(
    process.execPath,
    [...(f.nodeArgs ?? []), f.launcher, ...args],
    { cwd: f.packageDir, env: f.env },
  );
  child.stdin.end();
  let stdout = "";
  child.stdout.on("data", (chunk) => (stdout += chunk));
  const exited = done.then(({ status, stdout, stderr }) => ({
    code: status,
    signal: child.signalCode,
    stdout,
    stderr,
  }));
  // A failed readiness check can end the test before it awaits the result.
  exited.catch(() => {});
  const stop = () =>
    within(reap(), exitDeadlineMs, "the fixture group to stop");
  f.teardowns.push(stop);
  // Every wait for the exit needs a deadline: `exited` also waits for both
  // captured streams, so a hung child or a held pipe would leave the test
  // pending and its teardown would never run.
  const exit = (what, ms = exitDeadlineMs) => within(exited, ms, what);
  return { child, exit, output: () => stdout, reap: stop, signalGroup };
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

function alive(pid, procRoot = "/proc") {
  if (!respondsToSignalZero(pid)) return false;
  if (process.platform !== "linux") return true;

  // Signal zero still succeeds until the parent reaps a Linux zombie.
  let stat;
  try {
    stat = readFileSync(join(procRoot, String(pid), "stat"), "utf8");
  } catch {
    return respondsToSignalZero(pid);
  }
  // The command name can contain spaces and closing parentheses.
  const commandEnd = stat.lastIndexOf(")");
  return !(stat.startsWith(pid + " (") && stat.startsWith(") Z ", commandEnd));
}

async function waitFor(predicate, what) {
  const deadline = Date.now() + 10_000;
  while (!predicate()) {
    if (Date.now() > deadline) assert.fail(`timed out waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}

// The process group owner sends the launcher PID over IPC, and the launcher
// writes its output through a separate pipe. The output can arrive first.
async function startedPid(launcher) {
  await waitFor(() => launcher.child.pid !== undefined, "the launcher PID");
  return launcher.child.pid;
}

// The default time a test waits for the launcher to exit and for its output to
// end. The fixture commands end at once, or 300 ms after a signal, so this only
// expires when the launcher, a command or an output stream hangs.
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

// The Gateway and the Delino Accounts web app keep their
// existing development settings across source moves.
const movedPackageFolders = new Map([
  ["oss-servers/gateway/dev", "/gateway"],
  ["apps/accounts", "/apps/delino-accounts"],
]);
test("each launcher uses its documented Infisical folder", () => {
  const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url));
  const found = [];
  for (const { dir, manifest } of readWorkspacePackages(repositoryRoot)) {
    const launcher = posix.relative(dir, "scripts/dev/with-infisical.mjs");
    const prefix = `node ${launcher} `;
    for (const task of ["dev", "dev:gateway"]) {
      const script = manifest.scripts?.[task];
      if (!script?.startsWith(prefix)) continue;
      const { folder } = parseArguments(script.slice(prefix.length).split(" "));
      assert.equal(
        folder,
        movedPackageFolders.get(dir) ?? `/${dir}`,
        `${dir} ${task} script`,
      );
      found.push(`${dir}#${task}`);
    }
  }
  assert.deepEqual(found.sort(), [
    "apps/accounts#dev",
    "apps/console#dev",
    "oss-servers/gateway/dev#dev",
    "oss-servers/gateway/dev#dev:gateway",
    "servers/accounts-api#dev",
    "servers/gateway-api#dev",
    "servers/lino-api#dev",
    "servers/ownsand-api#dev",
    "servers/sandcrew-api#dev",
    "servers/sandflow-api#dev",
    "servers/sandrun-api#dev",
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

test("exportEnvironment removes the CLI logging and selector variables", () => {
  assert.deepEqual(
    exportEnvironment({
      LOG_LEVEL: "debug",
      LOG_DESTINATION: "stdout",
      LOG_FORMAT: "json",
      INFISICAL_PROJECT_ID: "other-project",
      INFISICAL_TOKEN: "other-token",
      INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN: "other-access-token",
      INFISICAL_API_URL: "https://other.example",
      TOKEN: "legacy-token",
      HOME: "/home/user",
      DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/bus",
      // Only the prefix and the exact legacy name are selectors.
      PUBLIC_INFISICAL_NOTE: "kept",
      TOKEN_URL: "kept",
      GITHUB_TOKEN: "kept",
    }),
    {
      HOME: "/home/user",
      DBUS_SESSION_BUS_ADDRESS: "unix:path=/run/bus",
      PUBLIC_INFISICAL_NOTE: "kept",
      TOKEN_URL: "kept",
      GITHUB_TOKEN: "kept",
    },
  );
});

test("exportEnvironment on win32 removes the CLI variables in any case", () => {
  assert.deepEqual(
    exportEnvironment(
      {
        Log_Level: "debug",
        log_destination: "stdout",
        LOG_FORMAT: "json",
        Infisical_Project_Id: "other-project",
        infisical_token: "other-token",
        Token: "legacy-token",
        Log_Level_Extra: "kept",
        APP_SETTING: "kept",
        Path: "C:\\Windows",
      },
      "win32",
    ),
    { Log_Level_Extra: "kept", APP_SETTING: "kept", Path: "C:\\Windows" },
  );
});

test("exportEnvironment removes only uppercase CLI variables elsewhere", () => {
  for (const platform of ["linux", "darwin"]) {
    assert.deepEqual(
      exportEnvironment(
        {
          Log_Level: "kept",
          log_destination: "kept",
          LOG_LEVEL: "debug",
          LOG_DESTINATION: "stdout",
          LOG_FORMAT: "json",
          infisical_token: "kept",
          Token: "kept",
          INFISICAL_TOKEN: "other-token",
          TOKEN: "legacy-token",
          APP_SETTING: "kept",
        },
        platform,
      ),
      {
        Log_Level: "kept",
        log_destination: "kept",
        infisical_token: "kept",
        Token: "kept",
        APP_SETTING: "kept",
      },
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
    const result = await startLauncher(f, [
      "--path=/api",
      ...commandArgs(7),
    ]).exit("the direct launch");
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
        ]).exit(`the launch with ${config}`);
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
    for (const { exports, expected } of [
      // The launcher observes the inherited value: without an exported value,
      // the command receives it.
      { exports: [], expected: "from-shell" },
      {
        exports: [{ key: "__proto__", value: secretValue }],
        expected: secretValue,
      },
    ]) {
      const f = fixture(t, {
        config: ProjectConfigFile.Yaml,
        env: {
          // A computed key creates an own property; a literal `__proto__` key
          // would set the prototype of the object instead.
          ["__proto__"]: "from-shell",
          FAKE_INFISICAL_OUTPUT: exported(exports),
        },
      });
      const result = await startLauncher(f, [
        "--path=/api",
        ...commandArgs(0),
      ]).exit("the __proto__ launch");
      assert.equal(result.code, 0, result.stderr);
      const start = started(f);
      assert.equal(start.PROTO_OWN, true);
      assert.equal(start.PROTO_VALUE, expected);
      assert.deepEqual(
        records(result.stderr).map(({ variables, invalidSkipped }) => ({
          variables,
          invalidSkipped,
        })),
        [{ variables: exports.length, invalidSkipped: 0 }],
      );
      assert.equal(result.stderr.includes(secretValue), false);
    }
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
        ]).exit(`the launch with a ${name}`);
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
    ]).exit("the reference launch");
    assert.equal(expected.code, 7, expected.stderr);
    const base = fixture(t);
    for (const [name, launcher] of symlinkedLaunchers(base)) {
      await t.test(name, async () => {
        rmSync(`${base.out}.start`, { force: true });
        const result = await startLauncher({ ...base, launcher }, [
          "--path=/api",
          ...commandArgs(7),
        ]).exit(`the direct launch through a ${name}`);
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
        ]).exit(`the launch through a ${name} without the CLI`);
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
        ]).exit(`the configured launch through a ${name}`);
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
      const result = await startLauncher(f, [
        ...options,
        ...commandArgs(0),
      ]).exit(`the usage error for ${options.join(" ")}`);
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
        launcher.signalGroup("SIGINT");
        const result = await launcher.exit("the launcher to exit after SIGINT");
        // The launcher waits for the command and exits with its status.
        assert.equal(result.code, 0, result.stderr);
        assert.equal(readFileSync(`${f.out}.signals`, "utf8"), "SIGINT\n");
      });
    }
  },
);

test(
  "Linux liveness distinguishes zombies, live processes and unknown state",
  { skip: process.platform !== "linux" },
  (t) => {
    const procRoot = mkdtempSync(join(tmpdir(), "with-infisical-proc-"));
    t.after(() => rmSync(procRoot, { recursive: true, force: true }));
    const pid = 101;
    const directory = join(procRoot, String(pid));
    mkdirSync(directory);
    const stat = join(directory, "stat");
    let signalZeroError;
    t.mock.method(process, "kill", (id, signal) => {
      assert.equal(id, pid);
      assert.equal(signal, 0);
      if (signalZeroError) throw signalZeroError;
      return true;
    });

    assert.equal(alive(pid, procRoot), true, "PID state is unavailable");
    writeFileSync(stat, `${pid} (command ) Z 1 1 name) S 1 100 1\n`);
    assert.equal(alive(pid, procRoot), true, "the PID is live");
    writeFileSync(stat, `${pid} (command ) S 1 1 name) Z 1 100 1\n`);
    assert.equal(alive(pid, procRoot), false, "the PID is a zombie");

    signalZeroError = Object.assign(new Error("no such process"), {
      code: "ESRCH",
    });
    assert.equal(alive(pid, procRoot), false, "the PID disappeared");

    signalZeroError = Object.assign(new Error("permission denied"), {
      code: "EPERM",
    });
    assert.throws(() => alive(pid, procRoot), signalZeroError);
  },
);

test("within rejects with the awaited phase and clears its timer", async (t) => {
  await assert.rejects(
    within(new Promise(() => {}), 20, "the launcher to exit after SIGINT"),
    { message: "timed out waiting for the launcher to exit after SIGINT" },
  );

  // Record the timers of the early paths. A leaked timer would only delay the
  // runner's exit, so the assertions must observe the clearTimeout call.
  const { setTimeout: realSetTimeout, clearTimeout: realClearTimeout } =
    globalThis;
  const created = [];
  const cleared = new Set();
  t.mock.method(globalThis, "setTimeout", (...args) => {
    const timer = realSetTimeout(...args);
    created.push(timer);
    return timer;
  });
  t.mock.method(globalThis, "clearTimeout", (timer) => {
    cleared.add(timer);
    realClearTimeout(timer);
  });
  // Release leaked timers so that a failing run still exits promptly.
  t.after(() => created.forEach((timer) => realClearTimeout(timer)));
  const assertTimerCleared = (path) => {
    assert.equal(created.length, 1, `${path} creates one timer`);
    assert.ok(cleared.has(created[0]), `${path} clears its timer`);
    realClearTimeout(created.pop());
  };

  assert.equal(
    await within(Promise.resolve("done"), 60_000, "a value"),
    "done",
  );
  assertTimerCleared("early fulfillment");
  await assert.rejects(within(Promise.reject(new Error("boom")), 60_000, "x"), {
    message: "boom",
  });
  assertTimerCleared("early rejection");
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
      launcherPid = await startedPid(launcher);
      commandPid = started(f).pid;
      launcher.signalGroup("SIGINT");
      await assert.rejects(
        launcher.exit("the launcher to exit after SIGINT", 500),
        { message: "timed out waiting for the launcher to exit after SIGINT" },
      );
      // The command received the signal but is still running.
      assert.equal(readFileSync(`${f.out}.signals`, "utf8"), "SIGINT\n");
      assert.equal(alive(commandPid), true);
    });
    // The fixture teardown ran when the subtest ended.
    await waitFor(() => !alive(commandPid), "the command to be stopped");
    // The group kill ends both processes, but the teardown returns when their
    // pipes close. The launcher can exist for a short time after that.
    await waitFor(() => !alive(launcherPid), "the launcher to be stopped");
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
        await launcher.reap();
        const result = await launcher.exit("the force-stopped launcher");
        assert.equal(result.code, null);
        assert.equal(result.signal, "SIGKILL");
        await waitFor(() => !alive(pid), "the command to stop");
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
    const result = await launcher.exit("the command after a 16 MiB export");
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
      const result = await launcher.exit("export shutdown", deadlineMs);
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
        await launcher.reap();
        await waitFor(() => !alive(holder), "the export pipe holder to stop");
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
      holdFetch: true,
    });
    const launcher = startLauncher(f, ["--path=/api", ...commandArgs(0)]);
    await waitFor(() => existsSync(`${f.infisicalArgs}.ready`), "the fetch");
    // Give the fake CLI more time than the old five-second fetch delay.
    await delay(5_100);
    const fetchPid = Number(readFileSync(`${f.infisicalArgs}.pid`, "utf8"));
    assert.equal(alive(fetchPid), true, "the export is still waiting");
    assert.equal(existsSync(`${f.out}.start`), false);
    launcher.signalGroup("SIGINT");
    const result = await launcher.exit("the launcher");
    assert.equal(result.code, 130, result.stderr);
    assert.equal(existsSync(`${f.out}.start`), false);
  },
);

// Signals the launcher's process group around the creation of the process that
// becomes the development command, after the launcher's last earlier check.
const boundarySignalPreload = `
import { ChildProcess } from "node:child_process";
const { BOUNDARY, BOUNDARY_SIGNAL } = process.env;
const spawn = ChildProcess.prototype.spawn;
ChildProcess.prototype.spawn = function (options) {
  const command = options.args.includes("dev-command.mjs");
  if (command && BOUNDARY === "before") process.kill(0, BOUNDARY_SIGNAL);
  const result = spawn.call(this, options);
  if (command && BOUNDARY === "after") process.kill(0, BOUNDARY_SIGNAL);
  return result;
};
`;

test(
  "a group signal at the command start boundary prevents the start",
  posixOnly,
  async (t) => {
    for (const config of [null, ProjectConfigFile.Yaml]) {
      for (const boundary of ["before", "after"]) {
        for (const [signal, status] of [
          ["SIGINT", 130],
          ["SIGTERM", 143],
          ["SIGHUP", 129],
          ["SIGQUIT", 131],
        ]) {
          const name = `${signal} ${boundary} the spawn, ${config ?? "direct"}`;
          await t.test(name, async (t) => {
            const f = fixture(t, {
              config,
              env: { BOUNDARY: boundary, BOUNDARY_SIGNAL: signal },
            });
            const preload = join(f.root, "boundary-signal.mjs");
            writeFileSync(preload, boundarySignalPreload);
            // The command would keep running if the launcher started it.
            const result = await startLauncher(
              { ...f, nodeArgs: ["--import", preload] },
              ["--path=/api", ...commandArgs(0, "wait")],
            ).exit(`the launcher to exit after ${name}`);
            assert.equal(result.code, status, result.stderr);
            assert.equal(existsSync(`${f.out}.start`), false);
          });
        }
      }
    }
  },
);

test(
  "the start gate keeps the command's arguments, environment and descriptors",
  posixOnly,
  async (t) => {
    const f = fixture(t, {
      // Names that are not shell identifiers, as package managers set them.
      env: { "npm_config_dotted.name-part": "kept" },
    });
    const args = ["two words", "$HOME", "'quoted'", ""];
    const printed = await startLauncher(f, [
      "--path=/api",
      "--",
      process.execPath,
      "-e",
      'console.log(JSON.stringify([process.argv.slice(1), process.env["npm_config_dotted.name-part"]]))',
      "--",
      ...args,
    ]).exit("the command that prints its input");
    assert.equal(printed.code, 0, printed.stderr);
    assert.deepEqual(JSON.parse(printed.stdout), [args, "kept"]);

    // The gate's pipe does not stay open in the command.
    const descriptor = await startLauncher(f, [
      "--path=/api",
      "--",
      "/bin/sh",
      "-c",
      "if (: <&3) 2>/dev/null; then exit 9; fi",
    ]).exit("the command that checks descriptor 3");
    assert.equal(descriptor.code, 0, descriptor.stderr);
  },
);

test(
  "the start gate leaves an exported release variable as it was",
  posixOnly,
  async (t) => {
    const printRelease = [
      "--",
      process.execPath,
      "-e",
      "console.log(JSON.stringify(process.env.release ?? null))",
    ];
    for (const [name, options, expected] of [
      [
        "an exported value",
        { env: { release: "keep-this-value" } },
        "keep-this-value",
      ],
      ["an empty exported value", { env: { release: "" } }, ""],
      ["an absent variable", {}, null],
      [
        "a value from Infisical",
        {
          config: ProjectConfigFile.Yaml,
          env: {
            release: "from-shell",
            FAKE_INFISICAL_OUTPUT: exported([
              { key: "release", value: "from-infisical" },
            ]),
          },
        },
        "from-infisical",
      ],
    ]) {
      await t.test(name, async (t) => {
        const f = fixture(t, options);
        const result = await startLauncher(f, [
          "--path=/api",
          ...printRelease,
        ]).exit(`the command that prints its release variable (${name})`);
        assert.equal(result.code, 0, result.stderr);
        assert.deepEqual(JSON.parse(result.stdout), expected);
      });
    }
  },
);

test(
  "the start gate does not start the command without a release line",
  posixOnly,
  () => {
    const [shell, ...options] = startGateShell();
    const closed = spawnSync(
      shell,
      [
        ...options,
        "-c",
        StartGateScript,
        StartGateName,
        process.execPath,
        "-e",
        "console.log('started')",
      ],
      {
        encoding: "utf8",
        env: { ...process.env, release: "keep-this-value" },
        // Descriptor 3 is `/dev/null`: it takes the ready mark and then
        // ends before any line, so the gate must fail and run nothing.
        stdio: ["ignore", "pipe", "pipe", "ignore"],
      },
    );
    assert.equal(closed.status, 1, closed.stderr);
    assert.equal(closed.stdout, "");
  },
);

test(
  "a stop signal sent only to the launcher cancels the export",
  posixOnly,
  async (t) => {
    // `signalGroup` is not used: only the launcher receives the signal, as
    // from `kill <pid>`, so the export gets no terminal signal of its own.
    for (const [name, env, deadlineMs, terminated] of [
      ["blocked export", {}, 3_000, false],
      // The CLI ignores SIGTERM, so the launcher must escalate to SIGKILL.
      [
        "export that ignores SIGTERM",
        { FAKE_INFISICAL_IGNORE_TERM: "1" },
        9_000,
        true,
      ],
    ]) {
      await t.test(name, async (t) => {
        const f = fixture(t, {
          config: ProjectConfigFile.Yaml,
          holdFetch: true,
          env,
        });
        const launcher = startLauncher(f, ["--path=/api", ...commandArgs(0)]);
        await waitFor(
          () => existsSync(`${f.infisicalArgs}.ready`),
          "the fetch",
        );
        const startTime = performance.now();
        assert.equal(await launcher.child.kill("SIGTERM"), true);
        const result = await launcher.exit("the launcher", deadlineMs);
        assert.equal(result.code, 143, result.stderr);
        assert.equal(existsSync(`${f.out}.start`), false);
        const pid = Number(readFileSync(`${f.infisicalArgs}.pid`, "utf8"));
        assert.equal(alive(pid), false, "the export process was stopped");
        assert.deepEqual(
          records(result.stderr).filter((r) => r.event === "dev_env_signal"),
          [{ event: "dev_env_signal", signal: "SIGTERM" }],
        );
        if (terminated) {
          assert.ok(performance.now() - startTime >= 4_900, "SIGTERM grace");
        }
      });
    }
  },
);

test(
  "a terminal interrupt ends the launcher while a descendant holds the export pipe",
  posixOnly,
  async (t) => {
    const f = fixture(t, {
      config: ProjectConfigFile.Yaml,
      holdFetch: true,
      env: { FAKE_INFISICAL_HOLD_PIPE: "1" },
    });
    const launcher = startLauncher(f, ["--path=/api", ...commandArgs(0)]);
    await waitFor(() => existsSync(`${f.infisicalArgs}.ready`), "the fetch");
    // The holder must ignore SIGINT before the group signal arrives.
    await waitFor(
      () => existsSync(`${f.infisicalArgs}.holder-ready`),
      "the pipe holder",
    );
    const holder = Number(readFileSync(`${f.infisicalArgs}.holder`, "utf8"));
    launcher.signalGroup("SIGINT");
    const result = await launcher.exit("the launcher", 3_000);
    assert.equal(result.code, 130, result.stderr);
    assert.equal(existsSync(`${f.out}.start`), false);
    assert.equal(alive(holder), true, "the fixture still holds stdout");
    await launcher.reap();
    await waitFor(() => !alive(holder), "the export pipe holder to stop");
  },
);

test("releasing the fetch starts the command", posixOnly, async (t) => {
  const f = fixture(t, { config: ProjectConfigFile.Yaml, holdFetch: true });
  const launcher = startLauncher(f, ["--path=/api", ...commandArgs(7)]);
  await waitFor(() => existsSync(`${f.infisicalArgs}.ready`), "the fetch");
  assert.equal(existsSync(`${f.out}.start`), false);

  writeFileSync(`${f.infisicalArgs}.release`, "");
  const result = await launcher.exit("the released command");
  assert.equal(result.code, 7, result.stderr);
  assert.deepEqual(started(f).args, ["7"]);
});

test("reaping an exited launcher is idempotent", posixOnly, async (t) => {
  const kill = t.mock.method(process, "kill", () => {
    assert.fail("the runner must not send a numeric signal");
  });
  const f = fixture(t);
  const launcher = startLauncher(f, ["--path=/api", ...commandArgs(7)]);
  const result = await launcher.exit("the launcher");
  assert.equal(result.code, 7, result.stderr);
  assert.equal(result.signal, null);
  assert.equal(started(f).pid > 0, true);
  assert.deepEqual(await launcher.reap(), await launcher.reap());
  assert.deepEqual(await launcher.exit("the reaped launcher"), result);
  assert.equal(kill.mock.callCount(), 0);
});

test(
  "fixture teardown reports loss of its group owner",
  posixOnly,
  async (t) => {
    let cleanup;
    const f = fixture({ after: (hook) => (cleanup = hook) });
    t.after(() => cleanup?.());
    // The helper may send one SIGKILL to the lost owner's process group while
    // the command has not reported an exit. Any other numeric signal fails.
    const kill = t.mock.method(process, "kill", (pid, signal) => {
      if (pid < 0 && signal === "SIGKILL") return true;
      assert.fail("the runner must not send a numeric signal");
    });
    const launcher = startLauncher(f, [
      "--path=/api",
      ...commandArgs(0, "wait"),
    ]);
    await waitFor(() => launcher.output().includes("ready"), "the command");
    // Bypass the stop acknowledgement to model an unexpected owner exit.
    launcher.signalGroup("SIGKILL");
    await assert.rejects(
      launcher.exit("the launcher"),
      /Fixture process owner disconnected/,
    );
    const clean = cleanup;
    cleanup = undefined;
    await assert.rejects(clean(), /Fixture process owner disconnected/);
    await assert.rejects(launcher.reap(), /Fixture process owner disconnected/);
    assert.equal(kill.mock.callCount(), 1);
    assert.equal(
      existsSync(f.root),
      false,
      "the fixture directory was removed",
    );
  },
);

// Replaces the development command with one that exits with status 7 and leaves
// a descendant holding its stdout open. It writes the descendant's process ID to
// the DEV_COMMAND_OUT file.
function holdStdoutAfterExit(f) {
  writeFileSync(
    join(f.packageDir, "dev-command.mjs"),
    [
      'import { spawn } from "node:child_process";',
      'import { writeFileSync } from "node:fs";',
      'for await (const chunk of process.stdin) throw new Error("expected EOF");',
      'const holder = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], {',
      '  stdio: ["ignore", "inherit", "ignore"],',
      "});",
      "writeFileSync(process.env.DEV_COMMAND_OUT, String(holder.pid));",
      "holder.unref();",
      'console.log("stdin reached EOF");',
      "process.exitCode = 7;",
    ].join("\n"),
  );
}

test(
  "a held output stream fails the exit wait and is cleaned up",
  posixOnly,
  async (t) => {
    let f;
    let holder;
    await t.test("held stdout", async (t) => {
      f = fixture(t);
      holdStdoutAfterExit(f);
      const launcher = startLauncher(f, ["--path=/api", ...commandArgs(7)]);
      await waitFor(() => launcher.child.exitCode !== null, "launcher exit");
      holder = Number(readFileSync(f.out, "utf8"));
      await assert.rejects(launcher.exit("the held output to end", 500), {
        message: "timed out waiting for the held output to end",
      });
      assert.equal(alive(holder), true);
    });
    // The fixture teardown ran when the subtest ended.
    await waitFor(() => !alive(holder), "the stdout holder to stop");
    assert.equal(
      existsSync(f.root),
      false,
      "the fixture directory was removed",
    );
  },
);

test(
  "teardown closes stdout held after launcher exit",
  posixOnly,
  async (t) => {
    const f = fixture(t, { config: ProjectConfigFile.Yaml });
    holdStdoutAfterExit(f);
    const launcher = startLauncher(f, ["--path=/api", ...commandArgs(7)]);
    await waitFor(() => launcher.child.exitCode !== null, "launcher exit");
    assert.equal(launcher.child.exitCode, 7);
    assert.equal(launcher.child.stdout.readableEnded, false);
    const holder = Number(readFileSync(f.out, "utf8"));
    assert.equal(alive(holder), true);

    await launcher.reap();
    const result = await launcher.exit("the output after the reap");
    assert.equal(result.code, 7, result.stderr);
    assert.equal(result.signal, null);
    assert.equal(result.stdout, "stdin reached EOF\n");
    assert.equal(records(result.stderr)[0]?.event, "dev_env_infisical");
    await waitFor(() => !alive(holder), "the stdout holder to stop");
  },
);

test(
  "the teardown stops a launcher whose test ended before sending a signal",
  posixOnly,
  async (t) => {
    for (const [name, config, fetching] of [
      ["direct", null, false],
      ["configured", ProjectConfigFile.Yaml, false],
      ["fetching", ProjectConfigFile.Yaml, true],
    ]) {
      let f;
      let launcher;
      let launcherPid;
      let activePid;
      await t.test(name, async (t) => {
        f = fixture(t, { config, holdFetch: fetching });
        launcher = startLauncher(f, ["--path=/api", ...commandArgs(0, "wait")]);
        if (fetching) {
          await waitFor(
            () => existsSync(`${f.infisicalArgs}.ready`),
            "the fetch",
          );
          activePid = Number(readFileSync(`${f.infisicalArgs}.pid`, "utf8"));
        } else {
          await waitFor(
            () => launcher.output().includes("ready"),
            "the command",
          );
          activePid = started(f).pid;
        }
        launcherPid = await startedPid(launcher);
        assert.equal(alive(launcherPid), true, "the launcher is running");
        assert.equal(alive(activePid), true, "the fixture child is running");
        // Returning without a signal runs the same hook as an early failure.
      });
      await waitFor(() => !alive(launcherPid), "the launcher to stop");
      await waitFor(() => !alive(activePid), "the fixture child to stop");
      assert.equal(launcher.child.stdout.destroyed, true);
      assert.equal(launcher.child.stderr.destroyed, true);
      assert.equal(
        existsSync(f.root),
        false,
        "the fixture directory was removed",
      );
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
    const result = await startLauncher(f, [
      "--path=/api",
      ...commandArgs(0),
    ]).exit("the launch with TMPDIR in the repository");
    assert.equal(result.code, 0, result.stderr);
    assert.equal(started(f).DEV_VALUE, secretValue);
  },
);
