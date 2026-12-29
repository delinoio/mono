// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { test } from "node:test";

import {
  outputFiles,
  overlapFixture,
  packageDir,
  temporaryDirectory,
} from "./build.fixtures.mjs";
import { acquireBuildLock, buildPlan, parseArgs, targets } from "./build.mjs";

test("the build targets equal the pinned release targets", () => {
  const pins = JSON.parse(
    readFileSync(join(packageDir, "internal/pins/pins.json"), "utf8"),
  );
  const pinned = Object.keys(pins.runtimes.node.targets).sort();
  assert.deepEqual(targets.map((t) => `${t.goos}-${t.goarch}`).sort(), pinned);
});

test("the plan cross-compiles static binaries with the version", () => {
  const plan = buildPlan({ out: "/out", version: "1.2.3", commit: "abc" });
  assert.equal(plan.length, 5);
  const windows = plan.find((step) => step.target === "windows-arm64");
  assert.equal(
    windows.output,
    join("/out", "windows-arm64", "sandcrew-bridge.exe"),
  );
  assert.deepEqual(windows.env, {
    CGO_ENABLED: "0",
    GOOS: "windows",
    GOARCH: "arm64",
  });
  assert.ok(windows.args.includes("-trimpath"));
  const ldflags = windows.args[windows.args.indexOf("-ldflags") + 1];
  assert.match(ldflags, /internal\/version\.Version=1\.2\.3 /);
  assert.match(ldflags, /internal\/version\.Commit=abc$/);
});

test("arguments and environment set the version", () => {
  assert.equal(
    parseArgs([], { SANDCREW_BRIDGE_VERSION: "2.0.0" }).version,
    "2.0.0",
  );
  assert.equal(parseArgs(["--version", "3.0.0"], {}).version, "3.0.0");
  assert.throws(() => parseArgs(["--version", "1 -X x=y"], {}));
  assert.throws(() => parseArgs(["--unknown", "x"], {}));
  assert.throws(() => parseArgs(["--commit"], {}));
});

test("a value-taking option followed by another option has no value", () => {
  const cases = [
    [["--version", "--commit"], "--version"],
    [["--version", "--commit", "abc"], "--version"],
    [["--out", "--version", "x"], "--out"],
    [["--commit", "--out"], "--commit"],
    [["--commit", "--out", "dir"], "--commit"],
    [["--version"], "--version"],
    [["--version", ""], "--version"],
  ];
  for (const [argv, name] of cases) {
    assert.throws(() => parseArgs(argv, {}), {
      message: `build: missing value for ${name}`,
    });
  }
  assert.throws(() =>
    parseArgs(["--version", ""], { SANDCREW_BRIDGE_VERSION: "2.0.0" }),
  );
});

test("omitted or empty-commit arguments keep the environment defaults", () => {
  assert.equal(parseArgs([], {}).version, "0.0.0-dev");
  assert.equal(parseArgs(["--commit", ""], {}).commit, "");
  assert.equal(
    parseArgs([], { SANDCREW_BRIDGE_COMMIT: "abc123" }).commit,
    "abc123",
  );
  const options = parseArgs(["--version", "1.2.3", "--commit", "abc"], {});
  assert.equal(options.version, "1.2.3");
  assert.equal(options.commit, "abc");
});

test("the output option selects a custom directory or defaults to package dist", () => {
  const defaults = parseArgs([], {});
  assert.equal(defaults.out, join(packageDir, "dist"));
  assert.equal(defaults.customOut, false);

  const absolute = join(packageDir, "custom-output");
  for (const out of [absolute, "custom-output"]) {
    const options = parseArgs(["--out", out], {});
    assert.equal(options.out, resolve(out));
    assert.equal(options.customOut, true);
  }
});

test("the build rejects a nonempty custom output directory before building", (t) => {
  const out = mkdtempSync(join(tmpdir(), "sandcrew-bridge-build-"));
  t.after(() => rmSync(out, { recursive: true, force: true }));
  const sentinel = join(out, "unrelated.txt");
  writeFileSync(sentinel, "keep this file");

  const result = spawnSync(
    process.execPath,
    [join(packageDir, "scripts/build.mjs"), "--out", out, "--commit", "abc"],
    { encoding: "utf8", env: { ...process.env, PATH: out } },
  );

  assert.equal(result.status, 1);
  assert.ok(result.stderr.includes(`output directory is not empty: ${out}`));
  assert.equal(result.stdout, "");
  assert.equal(readFileSync(sentinel, "utf8"), "keep this file");
});

test("the build rejects a mismatched Node.js pin before touching managed output", (t) => {
  const root = mkdtempSync(join(tmpdir(), "sandcrew-bridge-pins-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const fixture = join(root, "cmds/sandcrew-bridge");
  const script = join(fixture, "scripts/build.mjs");
  const pinsDir = join(fixture, "internal/pins");
  const out = join(fixture, "dist");
  for (const dir of [dirname(script), pinsDir, out, join(root, "scripts/ci")]) {
    mkdirSync(dir, { recursive: true });
  }
  copyFileSync(join(packageDir, "scripts/build.mjs"), script);
  copyFileSync(
    join(packageDir, "../../scripts/ci/workspace-node.mjs"),
    join(root, "scripts/ci/workspace-node.mjs"),
  );
  const pins = JSON.parse(
    readFileSync(join(packageDir, "internal/pins/pins.json"), "utf8"),
  );
  pins.runtimes.node.version = "24.22.2";
  writeFileSync(join(pinsDir, "pins.json"), JSON.stringify(pins));
  writeFileSync(join(root, ".nvmrc"), "24.22.3\n");
  const sentinel = join(out, "keep.txt");
  writeFileSync(sentinel, "keep this file");

  const result = spawnSync(process.execPath, [script, "--commit", "abc"], {
    encoding: "utf8",
    env: { ...process.env, PATH: out },
  });

  assert.equal(result.status, 1);
  assert.ok(
    result.stderr.includes(
      "embedded Node.js version 24.22.2 in pins.json does not match repository version 24.22.3 in .nvmrc",
    ),
  );
  assert.equal(result.stdout, "");
  assert.equal(readFileSync(sentinel, "utf8"), "keep this file");
});

test("the build rejects an unsupported Node.js version before taking its lock", (t) => {
  const root = mkdtempSync(join(tmpdir(), "sandcrew-bridge-node-version-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const fixture = join(root, "cmds/sandcrew-bridge");
  const scripts = join(fixture, "scripts");
  const pinsDir = join(fixture, "internal/pins");
  mkdirSync(scripts, { recursive: true });
  mkdirSync(pinsDir, { recursive: true });
  mkdirSync(join(root, "scripts/ci"), { recursive: true });
  copyFileSync(
    join(packageDir, "scripts/build.mjs"),
    join(scripts, "build.mjs"),
  );
  copyFileSync(
    join(packageDir, "../../scripts/ci/workspace-node.mjs"),
    join(root, "scripts/ci/workspace-node.mjs"),
  );
  copyFileSync(
    join(packageDir, "internal/pins/pins.json"),
    join(pinsDir, "pins.json"),
  );
  copyFileSync(join(packageDir, "../../.nvmrc"), join(root, ".nvmrc"));

  const preload = `Object.defineProperty(process.versions, "node", { value: "24.7.0" });`;
  const result = spawnSync(
    process.execPath,
    [
      "--import",
      `data:text/javascript,${encodeURIComponent(preload)}`,
      join(scripts, "build.mjs"),
    ],
    { encoding: "utf8", env: { ...process.env, PATH: "" } },
  );

  assert.equal(result.status, 1);
  assert.match(result.stderr, /^Node\.js 24\.7\.0 is unsupported\./);
  assert.match(result.stderr, /requires Node\.js 24\.8\.0 or newer/);
  assert.equal(result.stdout, "");
  assert.equal(existsSync(join(fixture, "dist")), false);
  assert.equal(existsSync(join(fixture, "dist.lock")), false);
});

test("the build runs through a symlink to the script and builds nothing on import", (t) => {
  const root = mkdtempSync(join(tmpdir(), "sandcrew-bridge-link-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const out = join(root, "out");
  mkdirSync(out);
  const sentinel = join(out, "unrelated.txt");
  writeFileSync(sentinel, "keep this file");
  const link = join(root, "build-link.mjs");
  symlinkSync(join(packageDir, "scripts/build.mjs"), link);

  // A nonempty custom output directory makes main() fail before any build, so
  // the diagnostic proves that the symlinked invocation ran main().
  const result = spawnSync(
    process.execPath,
    [link, "--out", out, "--commit", "abc"],
    { encoding: "utf8", env: { ...process.env, PATH: out } },
  );

  assert.equal(result.status, 1);
  assert.ok(result.stderr.includes(`output directory is not empty: ${out}`));
  assert.equal(result.stdout, "");
  assert.equal(readFileSync(sentinel, "utf8"), "keep this file");

  // Importing the module must not run main(): the test file itself imports it
  // and would otherwise have failed or built binaries.
  const imported = spawnSync(
    process.execPath,
    ["--input-type=module", "-e", `await import(${JSON.stringify(link)});`],
    { encoding: "utf8", env: { ...process.env, PATH: out } },
  );
  assert.equal(imported.status, 0);
  assert.equal(imported.stdout, "");
  assert.equal(imported.stderr, "");
});

test("a second lock of the same output directory is refused until release", (t) => {
  const root = temporaryDirectory(t, "sandcrew-bridge-lock-");
  const out = join(root, "dist");

  const release = acquireBuildLock(out);
  assert.ok(existsSync(`${out}.lock`));
  assert.throws(
    () => acquireBuildLock(out),
    (error) => {
      assert.ok(
        error.message.includes(`another build of ${out} is in progress`),
      );
      assert.ok(
        error.message.includes(`pid ${process.pid} and is still running`),
      );
      assert.ok(error.message.includes(`delete ${out}.lock`));
      return true;
    },
  );
  // A different output directory has its own lock.
  const releaseOther = acquireBuildLock(join(root, "other"));
  releaseOther();

  release();
  assert.equal(existsSync(`${out}.lock`), false);
  acquireBuildLock(out)();
});

test(
  "an overlapping default build is refused and leaves the output of the first",
  { skip: process.platform === "win32" },
  async (t) => {
    const { fixture, run, waitFor, release } = overlapFixture(t);
    const dist = join(fixture, "dist");

    const first = run("first", []);
    await waitFor("started-first");

    // The first build is inside its first target; the second must not delete
    // or write dist.
    const second = run("second", []);
    const refused = await second.exited;
    assert.equal(refused.status, 1);
    assert.ok(refused.stderr.includes("another build of"));
    assert.ok(refused.stderr.includes(`${dist}.lock`));
    assert.equal(existsSync(join(dist, "linux-amd64")), true);

    release("first");
    assert.equal((await first.exited).status, 0);
    for (const file of outputFiles(dist)) {
      assert.ok(readFileSync(file, "utf8").startsWith("first "), file);
    }
    assert.equal(existsSync(`${dist}.lock`), false);

    // The lock is released, so the next default build runs and replaces dist.
    release("third");
    assert.equal((await run("third", []).exited).status, 0);
    for (const file of outputFiles(dist)) {
      assert.ok(readFileSync(file, "utf8").startsWith("third "), file);
    }
    assert.deepEqual(readdirSync(fixture).sort(), [
      "dist",
      "internal",
      "scripts",
    ]);
  },
);

test(
  "builds of distinct output directories overlap and stay independent",
  { skip: process.platform === "win32" },
  async (t) => {
    const { fixture, run, waitFor, release } = overlapFixture(t);
    const outA = join(fixture, "out-a");
    const outB = join(fixture, "out-b");

    const a = run("a", ["--out", outA]);
    const b = run("b", ["--out", outB]);
    await waitFor("started-a");
    await waitFor("started-b");
    release("a");
    release("b");
    assert.equal((await a.exited).status, 0);
    assert.equal((await b.exited).status, 0);
    for (const file of outputFiles(outA)) {
      assert.ok(readFileSync(file, "utf8").startsWith("a "), file);
    }
    for (const file of outputFiles(outB)) {
      assert.ok(readFileSync(file, "utf8").startsWith("b "), file);
    }
    assert.equal(existsSync(`${outA}.lock`), false);
    assert.equal(existsSync(`${outB}.lock`), false);
  },
);

test(
  "a failed build releases its lock",
  { skip: process.platform === "win32" },
  async (t) => {
    const { fixture } = overlapFixture(t);
    const dist = join(fixture, "dist");
    // A PATH without go makes the first compilation fail.
    const result = spawnSync(
      process.execPath,
      [join(fixture, "scripts/build.mjs"), "--commit", "abc"],
      { encoding: "utf8", env: { ...process.env, PATH: fixture } },
    );
    assert.notEqual(result.status, 0);
    assert.equal(existsSync(`${dist}.lock`), false);
  },
);
