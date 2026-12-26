// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import {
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
import { dirname, join } from "node:path";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";

import {
  FailureReason,
  PreviewOverrideVariables,
  previewEnvironment,
  resolveRspressBin,
} from "./rspress-preview.mjs";

const launcher = fileURLToPath(
  new URL("./rspress-preview.mjs", import.meta.url),
);
const posixOnly = {
  skip: process.platform === "win32" && "POSIX signal exit statuses",
};

// A fake `@rspress/core` package whose bin file records its arguments and
// environment in FAKE_RSPRESS_RECORD, then exits with FAKE_RSPRESS_EXIT or ends
// itself with the signal in FAKE_RSPRESS_SIGNAL. With FAKE_RSPRESS_SERVE it
// first runs like a server: it exits 7 shortly after SIGTERM, and with status 0
// when no signal arrives. FAKE_RSPRESS_LINGER keeps it alive without a handler.
const fakeBin = `
const { writeFileSync } = require("node:fs");
if (process.env.FAKE_RSPRESS_SERVE) {
  process.once("SIGTERM", () => setTimeout(() => process.exit(7), 200));
  setTimeout(() => process.exit(0), 20000);
}
if (process.env.FAKE_RSPRESS_LINGER) {
  setTimeout(() => {}, 5000);
}
writeFileSync(
  process.env.FAKE_RSPRESS_RECORD,
  JSON.stringify({
    args: process.argv.slice(2),
    PORT: process.env.PORT ?? null,
    HOST: process.env.HOST ?? null,
    KEEP: process.env.KEEP ?? null,
    cwd: process.cwd(),
  }),
);
if (process.env.FAKE_RSPRESS_SIGNAL) {
  process.kill(process.pid, process.env.FAKE_RSPRESS_SIGNAL);
  setTimeout(() => {}, 10000);
} else {
  process.exitCode = Number(process.env.FAKE_RSPRESS_EXIT ?? "0");
}
`;

// Creates a package directory whose `node_modules` holds the fake package.
function fixture(
  t,
  manifest = { name: "@rspress/core", bin: { rspress: "./bin/rspress.cjs" } },
) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "rspress-preview-")));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const pkg = join(root, "node_modules", "@rspress", "core");
  mkdirSync(join(pkg, "bin"), { recursive: true });
  writeFileSync(join(pkg, "package.json"), JSON.stringify(manifest));
  writeFileSync(join(pkg, "bin", "rspress.cjs"), fakeBin);
  writeFileSync(join(root, "package.json"), "{}");
  return { root, record: join(root, "record.json") };
}

function run({ root, record }, args = [], env = {}, script = launcher) {
  const result = spawnSync(process.execPath, [script, ...args], {
    cwd: root,
    encoding: "utf8",
    env: {
      ...process.env,
      PORT: undefined,
      HOST: undefined,
      // NODE_PATH is cleared by default so that a parent value cannot leak into
      // a fixture; tests that need it pass NODE_PATH in `env`.
      NODE_PATH: undefined,
      FAKE_RSPRESS_RECORD: record,
      ...env,
    },
  });
  let recorded = null;
  try {
    recorded = JSON.parse(readFileSync(record, "utf8"));
  } catch {
    // The fake CLI did not run.
  }
  return { ...result, recorded };
}

// Creates an ambient fixture that holds a recording fake `@rspress/core` and
// returns the value of a NODE_PATH that makes it visible to a child process.
function ambientNodePath(t) {
  const ambient = fixture(t);
  return join(ambient.root, "node_modules");
}

// Creates a package directory without any Rspress package.
function emptyFixture(t, prefix) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  writeFileSync(join(root, "package.json"), "{}");
  return { root, record: join(root, "record.json") };
}

// Runs resolveRspressBin for `root` in a child process and returns the failure
// reason, or null when it resolves. NODE_PATH is read when Node.js starts, so
// the child gets the NODE_PATH in `nodePath` (none by default) instead of the
// parent's.
function resolveInChild(root, nodePath = undefined) {
  const source = `
    const { resolveRspressBin } = await import(process.argv[1]);
    try {
      console.log(JSON.stringify({ reason: null, bin: resolveRspressBin(process.argv[2]) }));
    } catch (error) {
      console.log(JSON.stringify({ reason: error.reason ?? null, bin: null }));
    }
  `;
  const result = spawnSync(
    process.execPath,
    ["--input-type=module", "-e", source, pathToFileURL(launcher).href, root],
    {
      encoding: "utf8",
      env: { ...process.env, NODE_PATH: nodePath },
    },
  );
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout);
}

test("previewEnvironment removes PORT and HOST only", () => {
  const { env, removed } = previewEnvironment(
    {
      PORT: "5000",
      HOST: "0.0.0.0",
      KEEP: "1",
      PORTLESS_URL: "x",
      PATH: "/bin",
    },
    "linux",
  );
  assert.deepEqual(env, { KEEP: "1", PORTLESS_URL: "x", PATH: "/bin" });
  assert.deepEqual(removed.sort(), [...PreviewOverrideVariables].sort());
});

test("previewEnvironment keeps lower-case names on POSIX and removes them on Windows", () => {
  const input = { Port: "5000", host: "0.0.0.0" };
  assert.deepEqual(previewEnvironment(input, "linux").env, input);
  const windows = previewEnvironment(input, "win32");
  assert.deepEqual(windows.env, {});
  assert.deepEqual(windows.removed.sort(), ["HOST", "PORT"]);
});

test("previewEnvironment does not change its input and reports nothing to remove", () => {
  const input = { KEEP: "1" };
  const { env, removed } = previewEnvironment(input, "linux");
  assert.deepEqual(env, input);
  assert.notEqual(env, input);
  assert.deepEqual(removed, []);
});

test("resolveRspressBin reads the bin file from the package in the working directory", (t) => {
  const f = fixture(t);
  assert.equal(
    resolveRspressBin(f.root),
    join(f.root, "node_modules", "@rspress", "core", "bin", "rspress.cjs"),
  );
});

test("resolveRspressBin accepts a string bin and rejects a missing one", (t) => {
  const string = fixture(t, {
    name: "@rspress/core",
    bin: "./bin/rspress.cjs",
  });
  assert.ok(resolveRspressBin(string.root).endsWith("rspress.cjs"));
  const none = fixture(t, { name: "@rspress/core" });
  assert.throws(
    () => resolveRspressBin(none.root),
    (error) => error.reason === FailureReason.CliNotFound,
  );
});

test("resolveRspressBin rejects a bin path that names a directory", (t) => {
  const f = fixture(t, { name: "@rspress/core", bin: "./bin" });
  assert.throws(
    () => resolveRspressBin(f.root),
    (error) => error.reason === FailureReason.CliNotFound,
  );
});

test(
  "resolveRspressBin accepts a bin path that links to a readable file",
  {
    skip:
      process.platform === "win32" && "symlink creation requires privileges",
  },
  (t) => {
    const f = fixture(t, { name: "@rspress/core", bin: "./bin/linked.cjs" });
    const link = join(
      f.root,
      "node_modules",
      "@rspress",
      "core",
      "bin",
      "linked.cjs",
    );
    symlinkSync("rspress.cjs", link);
    assert.equal(resolveRspressBin(f.root), link);
  },
);

test("resolveRspressBin fails when the package is not installed", (t) => {
  const { root } = emptyFixture(t, "rspress-preview-empty-");
  assert.deepEqual(resolveInChild(root), {
    reason: FailureReason.CliNotFound,
    bin: null,
  });
});

test("resolveRspressBin ignores an ambient package that only NODE_PATH makes visible", (t) => {
  const { root } = emptyFixture(t, "rspress-preview-empty-");
  const nodePath = ambientNodePath(t);
  // Control: the same child resolves the package when it is the app's own.
  const own = fixture(t);
  assert.equal(
    resolveInChild(own.root, nodePath).bin,
    join(own.root, "node_modules", "@rspress", "core", "bin", "rspress.cjs"),
  );
  assert.deepEqual(resolveInChild(root, nodePath), {
    reason: FailureReason.CliNotFound,
    bin: null,
  });
});

test("resolveRspressBin ignores a package in an ancestor node_modules directory", (t) => {
  const parent = fixture(t);
  const app = join(parent.root, "apps", "docs");
  mkdirSync(app, { recursive: true });
  writeFileSync(join(app, "package.json"), "{}");
  assert.deepEqual(resolveInChild(app), {
    reason: FailureReason.CliNotFound,
    bin: null,
  });
});

test(
  "resolveRspressBin follows a pnpm-style symlinked dependency",
  {
    skip:
      process.platform === "win32" && "symlink creation requires privileges",
  },
  (t) => {
    const store = fixture(t);
    const app = emptyFixture(t, "rspress-preview-pnpm-");
    mkdirSync(join(app.root, "node_modules", "@rspress"), { recursive: true });
    symlinkSync(
      join(store.root, "node_modules", "@rspress", "core"),
      join(app.root, "node_modules", "@rspress", "core"),
      "dir",
    );
    assert.equal(
      resolveRspressBin(app.root),
      join(app.root, "node_modules", "@rspress", "core", "bin", "rspress.cjs"),
    );
  },
);

test("the launcher starts `rspress preview` without PORT and HOST", (t) => {
  const f = fixture(t);
  const result = run(f, [], { PORT: "5000", HOST: "0.0.0.0", KEEP: "kept" });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.recorded.args, ["preview"]);
  assert.equal(result.recorded.PORT, null);
  assert.equal(result.recorded.HOST, null);
  assert.equal(result.recorded.KEEP, "kept");
  assert.equal(result.recorded.cwd, f.root);
  const record = JSON.parse(result.stderr.trim());
  assert.equal(record.event, "rspress_preview_env");
  assert.deepEqual(record.removed.sort(), ["HOST", "PORT"]);
  assert.doesNotMatch(result.stderr, /5000|0\.0\.0\.0/);
});

test("a symlinked launcher path behaves like the real path", posixOnly, (t) => {
  // Node.js keeps the symlink spelling in process.argv[1] and resolves
  // import.meta.url to the real path, so a guard that compares the two would
  // skip the launcher silently with status 0.
  const f = fixture(t);
  const fileLink = join(f.root, "linked-file", "rspress-preview.mjs");
  mkdirSync(dirname(fileLink));
  symlinkSync(launcher, fileLink);
  const directoryLink = join(f.root, "linked-directory");
  symlinkSync(dirname(launcher), directoryLink, "dir");
  for (const script of [fileLink, join(directoryLink, "rspress-preview.mjs")]) {
    rmSync(f.record, { force: true });
    const result = run(f, ["--open"], { PORT: "5000", KEEP: "kept" }, script);
    assert.equal(result.status, 0, `${script}: ${result.stderr}`);
    assert.deepEqual(result.recorded?.args, ["preview", "--open"], script);
    assert.equal(result.recorded.PORT, null, script);
    assert.equal(result.recorded.KEEP, "kept", script);
    assert.equal(JSON.parse(result.stderr.trim()).event, "rspress_preview_env");
  }
});

test("the launcher logs nothing when PORT and HOST are unset", (t) => {
  const f = fixture(t);
  const result = run(f);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, "");
});

test("arguments after the launcher reach `rspress preview`", (t) => {
  const f = fixture(t);
  const result = run(f, ["--config", "other.ts", "--open"]);
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.recorded.args, [
    "preview",
    "--config",
    "other.ts",
    "--open",
  ]);
});

test("the launcher preserves the CLI arguments and nonzero exit status", (t) => {
  const f = fixture(t);
  const result = run(f, ["--open"], { FAKE_RSPRESS_EXIT: "23" });
  assert.equal(result.status, 23, result.stderr);
  assert.deepEqual(result.recorded?.args, ["preview", "--open"]);
  assert.equal(result.stderr, "");
});

test(
  "the launcher exits with 128 plus the signal number when a signal ends Rspress",
  posixOnly,
  (t) => {
    const f = fixture(t);
    const result = run(f, [], { FAKE_RSPRESS_SIGNAL: "SIGTERM" });
    assert.equal(result.status, 128 + 15);
  },
);

// A preload that sends SIGTERM to the process group of the launcher from inside
// the launcher, at the point in FAKE_SIGNAL_AT: during the CLI lookup, or
// immediately before the Rspress process is created.
const groupSignalPreload = `
const fs = require("node:fs");
const childProcess = require("node:child_process");
const { syncBuiltinESMExports } = require("node:module");
function signalBefore(module, name, matches) {
  const original = module[name];
  module[name] = (...args) => {
    if (matches(args[0])) process.kill(0, "SIGTERM");
    return original(...args);
  };
}
if (process.env.FAKE_SIGNAL_AT === "lookup") {
  signalBefore(fs, "statSync", (path) => String(path).endsWith("rspress.cjs"));
} else {
  signalBefore(childProcess, "spawn", () => true);
}
syncBuiltinESMExports();
`;

// Runs the launcher as the leader of its own process group, so that the group
// signal does not reach the test runner.
function runWithStartupSignal(f, point) {
  const preload = join(f.root, "group-signal.cjs");
  writeFileSync(preload, groupSignalPreload);
  const result = spawnSync(process.execPath, ["--require", preload, launcher], {
    cwd: f.root,
    detached: true,
    encoding: "utf8",
    env: {
      ...process.env,
      PORT: undefined,
      HOST: undefined,
      FAKE_RSPRESS_RECORD: f.record,
      FAKE_RSPRESS_LINGER: "1",
      FAKE_SIGNAL_AT: point,
    },
  });
  const events = result.stderr
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line).event);
  return { ...result, events };
}

test(
  "a group signal during the CLI lookup stops the launcher before Rspress starts",
  posixOnly,
  (t) => {
    const f = fixture(t);
    const result = runWithStartupSignal(f, "lookup");
    assert.equal(result.status, 128 + 15, result.stderr);
    assert.equal(existsSync(f.record), false);
    assert.deepEqual(result.events, [
      "rspress_preview_signal",
      "rspress_preview_cancelled",
    ]);
  },
);

test(
  "a group signal that Rspress misses during its creation still stops it",
  posixOnly,
  (t) => {
    // spawnSync returns only after Rspress, which inherits the standard
    // streams, also exited. A status of 143 shows that the signal ended it.
    const result = runWithStartupSignal(fixture(t), "spawn");
    assert.equal(result.status, 128 + 15, result.stderr);
    assert.deepEqual(result.events, [
      "rspress_preview_signal",
      "rspress_preview_signal_forwarded",
    ]);
  },
);

test(
  "a group signal after Rspress starts reaches it, and the launcher waits for its status",
  posixOnly,
  async (t) => {
    const f = fixture(t);
    const child = spawn(process.execPath, [launcher], {
      cwd: f.root,
      detached: true,
      stdio: ["ignore", "ignore", "pipe"],
      env: {
        ...process.env,
        PORT: undefined,
        HOST: undefined,
        FAKE_RSPRESS_RECORD: f.record,
        FAKE_RSPRESS_SERVE: "1",
      },
    });
    let stderr = "";
    child.stderr.setEncoding("utf8").on("data", (chunk) => {
      stderr += chunk;
    });
    const closed = once(child, "close");
    while (!existsSync(f.record)) {
      assert.equal(child.exitCode, null, stderr);
      await delay(20);
    }
    process.kill(-child.pid, "SIGTERM");
    const [code] = await closed;
    assert.equal(code, 7, stderr);
    assert.doesNotMatch(stderr, /rspress_preview_signal_forwarded/);
  },
);

test("the launcher reports the missing CLI file declared by Rspress", (t) => {
  const f = fixture(t, {
    name: "@rspress/core",
    bin: { rspress: "./bin/missing.cjs" },
  });
  const result = run(f);
  assert.equal(result.status, 1);
  assert.equal(result.recorded, null);
  const record = JSON.parse(result.stderr);
  assert.equal(record.event, "rspress_preview_failed");
  assert.equal(record.reason, FailureReason.CliNotFound);
  const binPath = join(
    f.root,
    "node_modules",
    "@rspress",
    "core",
    "bin",
    "missing.cjs",
  );
  assert.ok(record.error.includes(binPath), record.error);
});

function assertNotInstalled(result) {
  assert.equal(result.status, 1);
  assert.equal(result.recorded, null);
  const record = JSON.parse(result.stderr.trim().split("\n").at(-1));
  assert.equal(record.event, "rspress_preview_failed");
  assert.equal(record.reason, FailureReason.CliNotFound);
}

test("the launcher fails with a structured record when Rspress is not installed", (t) => {
  assertNotInstalled(run(emptyFixture(t, "rspress-preview-missing-")));
});

test("the launcher never starts an ambient Rspress that only NODE_PATH makes visible", (t) => {
  const f = emptyFixture(t, "rspress-preview-missing-");
  // The ambient fake CLI records to f.record when it starts; recorded === null
  // proves that the launcher did not start it.
  assertNotInstalled(run(f, [], { NODE_PATH: ambientNodePath(t) }));
});
