// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdtempSync,
  mkdirSync,
  openSync,
  readFileSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { pathToFileURL } from "node:url";
import test from "node:test";
import {
  ASCII_CONTROL_NAME,
  tryNamedEntry,
  writeNamedEntry,
} from "./fixture-named-entry.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import {
  isDelidevBuildInput,
  isLinoBuildInput,
  isRustInput,
  main,
  plan,
} from "./plan.mjs";
import {
  root,
  plannerEnvironment,
  fixture,
  lastStderrRecord,
} from "./plan-fixtures.mjs";

test("planner skips a non-UTF-8 gitlink instead of failing", (t) => {
  const raw = Buffer.concat([
    Buffer.from([0x63, 0x61, 0x66, 0xe9]),
    Buffer.from(".md"),
  ]);
  const f = fixture(t);
  // A gitlink is a directory in the worktree and has no blob to format.
  if (!makeRawDirectory(f.cwd, raw)) return t.skip(unsupportedFileSystem);
  execFileSync("git", ["update-index", "-z", "--add", "--index-info"], {
    cwd: f.cwd,
    env: isolateGitEnvironment({ ...process.env }),
    input: Buffer.concat([
      Buffer.from(`160000 ${"1".repeat(40)}\t`),
      raw,
      Buffer.alloc(1),
    ]),
  });
  const listing = execFileSync("git", ["ls-files", "-z"], {
    cwd: f.cwd,
    encoding: "buffer",
  });
  if (!listing.includes(raw)) return t.skip(unsupportedFileSystem);
  f.git("commit", "--quiet", "-m", "add a non-UTF-8 gitlink");
  const head = f.git("rev-parse", "HEAD");
  assert.equal(plan(f.cwd, f.base, head).format, false);
  const output = join(f.cwd, "cli-output");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
      }),
    },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /"event":"ci_plan"/u);
});

// A path name that is not valid UTF-8 (the Latin-1 name `caf\xe9<suffix>`).
// Linux file systems hold any byte; APFS and Windows reject or normalize it,
// so the tests below attempt the write and skip when the exact bytes are not
// listed back by Git.
const latin1Name = (suffix, prefix = "") =>
  Buffer.concat([
    Buffer.from(prefix),
    Buffer.from([0x63, 0x61, 0x66, 0xe9]),
    Buffer.from(suffix),
  ]);
const unsupportedFileSystem = "file system cannot hold a non-UTF-8 name";

// A raw-name fixture skips only when the file system rejects the name
// (`tryNamedEntry` returns null for EILSEQ, or for EINVAL that an ASCII control
// entry does not share). Every other error, such as ENOSPC or EXDEV, is a real
// fault and propagates with its original diagnostic.

// Creates the directory `raw` (a Buffer) inside `directory`. Returns false
// when the file system cannot hold the name.
function makeRawDirectory(directory, raw, mkdir = mkdirSync) {
  return tryNamedEntry(directory, raw, (path) => mkdir(path)) !== null;
}

// Moves `from` to the entry `raw` (a Buffer) inside `parent`. Returns false
// when the file system cannot hold the name.
function moveToRawName(from, parent, raw, rename = renameSync) {
  return tryNamedEntry(parent, raw, (path) => rename(from, path)) !== null;
}

// Writes each raw name (a Buffer, possibly under a valid directory prefix) in
// the fixture. Returns false when the file system cannot hold them.
function writeRawNamesWith(f, operations, ...names) {
  const { mkdir = mkdirSync, exec = execFileSync } = operations;
  for (const raw of names) {
    const slash = raw.lastIndexOf(0x2f);
    const directory =
      slash === -1 ? f.cwd : join(f.cwd, raw.subarray(0, slash).toString());
    if (slash !== -1) mkdir(directory, { recursive: true });
    if (!writeNamedEntry(directory, raw.subarray(slash + 1), "x\n", operations))
      return false;
  }
  const listing = exec("git", ["ls-files", "--others", "-z"], {
    cwd: f.cwd,
    encoding: "buffer",
  });
  return names.every((raw) => listing.includes(raw));
}

const writeRawNames = (f, ...names) => writeRawNamesWith(f, {}, ...names);

function failWith(code) {
  const error = Object.assign(new Error(`fixture failure: ${code}`), { code });
  const fail = () => {
    throw error;
  };
  return { error, fail };
}

// Opens an ASCII stand-in, so a later fault injection also runs on file
// systems that reject the raw name before the operation under test.
function openAsciiStandIn(path, flags) {
  return openSync(join(dirname(path.toString()), "opened.txt"), flags);
}

// Fails an operation with `code` for the raw name only. The ASCII control that
// `tryNamedEntry` creates to classify EINVAL goes to the real operation.
function rejectRawName(code, real) {
  const { fail } = failWith(code);
  return (...args) => {
    if (args.some((arg) => String(arg).endsWith(ASCII_CONTROL_NAME)))
      return real(...args);
    return fail();
  };
}

// Runs every raw-name setup with an injected operation. `asRename` and
// `asMkdir` adapt the failing operation to each setup's signature.
const rawNameSetups = [
  [
    "raw names",
    (f, inject) =>
      writeRawNamesWith(f, { open: inject.open }, latin1Name(".ts")),
  ],
  [
    "gitlink directory",
    (f, inject) => makeRawDirectory(f.cwd, latin1Name(".md"), inject.mkdir),
  ],
  [
    "checkout rename",
    (f, inject) => {
      const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
      try {
        return moveToRawName(f.cwd, parent, latin1Name(""), inject.rename);
      } finally {
        rmSync(parent, { recursive: true, force: true });
      }
    },
  ],
];

test("raw-name fixtures skip only when the file system rejects the name", (t) => {
  const real = {
    open: openSync,
    mkdir: mkdirSync,
    rename: renameSync,
  };
  for (const [label, setup] of rawNameSetups) {
    for (const code of ["EILSEQ", "EINVAL"]) {
      const f = fixture(t);
      const inject = {
        open: rejectRawName(code, real.open),
        mkdir: rejectRawName(code, real.mkdir),
        rename: rejectRawName(code, real.rename),
      };
      assert.equal(setup(f, inject), false, `${label}: ${code}`);
    }
  }
});

test("raw-name fixtures rethrow an EINVAL that the ASCII control shares", (t) => {
  for (const [label, setup] of rawNameSetups) {
    const f = fixture(t);
    const invalid = failWith("EINVAL");
    const inject = {
      open: invalid.fail,
      mkdir: invalid.fail,
      rename: invalid.fail,
    };
    assert.throws(
      () => setup(f, inject),
      (error) => error === invalid.error,
      label,
    );
  }
});

test("raw-name fixtures rethrow ENOSPC and EXDEV with the original diagnostic", (t) => {
  const f = fixture(t);
  const full = failWith("ENOSPC");
  const nested = Buffer.concat([Buffer.from("nested/"), latin1Name(".ts")]);
  for (const operation of ["mkdir", "open", "write"]) {
    assert.throws(
      () =>
        writeRawNamesWith(
          fixture(t),
          { open: openAsciiStandIn, [operation]: full.fail },
          nested,
        ),
      (error) => error === full.error,
      `ENOSPC ${operation}`,
    );
  }
  assert.throws(
    () => makeRawDirectory(f.cwd, latin1Name(".md"), full.fail),
    (error) => error === full.error,
    "ENOSPC mkdir of a gitlink directory",
  );
  const crossDevice = failWith("EXDEV");
  assert.throws(
    () => moveToRawName(f.cwd, tmpdir(), latin1Name(""), crossDevice.fail),
    (error) => error === crossDevice.error,
    "EXDEV rename",
  );
});

test("raw-name fixtures without a fault hold the name or skip", (t) => {
  // Linux holds any byte. APFS and Windows may reject the name, and a
  // fixture then reports that instead of failing.
  const f = fixture(t);
  const written = writeRawNames(f, latin1Name(".ts"));
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  const directory = makeRawDirectory(parent, latin1Name(".md"));
  const moved = moveToRawName(f.cwd, parent, latin1Name("-moved"));
  if (process.platform === "linux") {
    assert.deepEqual([written, directory, moved], [true, true, true]);
  }
});

test("planner defers the verdict for a non-UTF-8 path and skips unsupported ones", (t) => {
  const f = fixture(t);
  if (!writeRawNames(f, latin1Name(".txt"), latin1Name(".ts")))
    return t.skip(unsupportedFileSystem);
  // The unsupported extension alone selects nothing.
  rmSync(Buffer.concat([Buffer.from(`${f.cwd}/`), latin1Name(".ts")]));
  const unsupported = plan(f.cwd, f.base, f.commit());
  assert.equal(unsupported.format, false);
  // A formattable name selects formatting: the planner cannot evaluate the
  // shared exclusions without Rstack, so the `format` job's formatter gives
  // the verdict. It neither throws nor reports a missing path.
  assert.ok(writeRawNames(f, latin1Name(".ts")));
  const head = f.commit();
  assert.equal(plan(f.cwd, f.base, head).format, true);
});

test("planner selects formatting for non-UTF-8 names whether or not Rstack excludes them", (t) => {
  for (const raw of [latin1Name(".ts", "vendor/"), latin1Name(".ts", "src_")]) {
    const f = fixture(t);
    if (!writeRawNames(f, raw)) return t.skip(unsupportedFileSystem);
    assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
      format: true,
      fixtures: false,
      fixtureTests: [],
      changesets: false,
      go: false,
      rust: false,
      sandflowWorker: false,
      e2e: false,
      e2eApi: false,
      workspace: false,
      workflows: false,
      delidev: false,
      lino: false,
      licenses: false,
    });
  }
});

function dependencyFreePlannerArgs(t) {
  const bare = mkdtempSync(join(tmpdir(), "ci-plan-bare-"));
  t.after(() => rmSync(bare, { recursive: true, force: true }));
  for (const file of [
    "plan.mjs",
    "flaky-test.mjs",
    "comparison.mjs",
    "empty-comparison.mjs",
    "format-changed.mjs",
    "git-paths.mjs",
    "test-paths.mjs",
    "workspace-packages.mjs",
    "workspace-node.mjs",
  ]) {
    copyFileSync(join(root, "scripts/ci", file), join(bare, file));
  }

  // TMPDIR can sit under a checkout with installed dependencies. Deny only
  // the copied formatter's Rstack lookup, and verify the hook in each child.
  const preload = join(bare, "without-rstack.mjs");
  writeFileSync(
    preload,
    `import assert from "node:assert/strict";
import { createRequire, registerHooks } from "node:module";

const formatterUrl = new URL("./format-changed.mjs", import.meta.url);
const rstackManifest = "rstack/package.json";
const message = "Rstack is unavailable to the planner fixture";
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === rstackManifest && context.parentURL === formatterUrl.href) {
      throw Object.assign(new Error(message), { code: "MODULE_NOT_FOUND" });
    }
    return nextResolve(specifier, context);
  },
});
assert.throws(() => createRequire(formatterUrl).resolve(rstackManifest), {
  code: "MODULE_NOT_FOUND",
  message,
});
`,
  );
  return ["--import", pathToFileURL(preload).href, join(bare, "plan.mjs")];
}

test("planner without installed dependencies defers missing and non-regular entries", (t) => {
  // The planner cannot evaluate the shared exclusions, so it defers these
  // paths, excluded or not, to the `format` job's formatter.
  const plannerArgs = dependencyFreePlannerArgs(t);
  for (const name of ["vendor/lib.ts", "src/lib.ts"]) {
    for (const kind of ["missing", "directory", "symbolic link"]) {
      if (kind === "symbolic link" && process.platform === "win32") continue;
      const f = fixture(t);
      f.write(name, "const value = 1;\n");
      const base = f.commit();
      f.write(name, "const value = 2;\n");
      const head = f.commit();
      f.git("update-index", "--skip-worktree", name);
      const path = join(f.cwd, name);
      rmSync(path);
      if (kind === "directory") mkdirSync(path);
      if (kind === "symbolic link") {
        f.write("target.txt");
        symlinkSync(join(f.cwd, "target.txt"), path);
      }
      const output = join(f.cwd, "cli-output");
      const summary = join(f.cwd, "cli-summary");
      const result = spawnSync(process.execPath, plannerArgs, {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment({
          CI_BASE: base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: summary,
        }),
      });
      assert.equal(result.status, 0, result.stderr);
      const records = result.stdout.split("\n").filter(Boolean);
      assert.equal(records.length, 1, result.stdout);
      assert.equal(JSON.parse(records[0]).event, "ci_plan");
      assert.match(
        readFileSync(output, "utf8"),
        /^format=true$/mu,
        `${name}: ${kind}`,
      );
    }
  }
});

test("planner skips index-recorded symlinks and gitlinks even when replaced by directories", (t) => {
  const f = fixture(t);
  f.write("target.txt");
  const blob = f.git("hash-object", "-w", "target.txt");
  f.git("update-index", "--add", "--cacheinfo", `120000,${blob},link.ts`);
  f.git("update-index", "--add", "--cacheinfo", `160000,${f.base},sub.ts`);
  f.git("commit", "--quiet", "-m", "record symlink and gitlink");
  const head = f.git("rev-parse", "HEAD");
  mkdirSync(join(f.cwd, "link.ts"));
  mkdirSync(join(f.cwd, "sub.ts"));
  assert.equal(plan(f.cwd, f.base, head).format, false);
});

test("planner without installed dependencies publishes format=true for non-UTF-8 names", (t) => {
  const plannerArgs = dependencyFreePlannerArgs(t);
  for (const raw of [latin1Name(".ts", "vendor/"), latin1Name(".ts", "src_")]) {
    const f = fixture(t);
    if (!writeRawNames(f, raw)) return t.skip(unsupportedFileSystem);
    const head = f.commit();
    const output = join(f.cwd, "cli-output");
    const summary = join(f.cwd, "cli-summary");
    const result = spawnSync(process.execPath, plannerArgs, {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    const records = result.stdout.split("\n").filter(Boolean);
    assert.equal(records.length, 1, result.stdout);
    assert.equal(JSON.parse(records[0]).event, "ci_plan");
    assert.match(readFileSync(output, "utf8"), /^format=true$/mu);
    assert.match(readFileSync(summary, "utf8"), /^CI plan: /u);
  }
});

// Runs the planner CLI with `extra` as its comparison and output variables.
function runPlannerCli(f, extra) {
  const output = join(f.cwd, "cli-output");
  const summary = join(f.cwd, "cli-summary");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
        ...extra,
      }),
    },
  );
  return { result, output, summary };
}

test("planner CLI reports a missing comparison revision as a ci_format_error record", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Well-formed 40-hex SHA that names no object: `git cat-file -e` fails.
  const { result, output, summary } = runPlannerCli(f, {
    CI_BASE: "de".repeat(20),
    CI_HEAD: head,
  });
  assert.equal(result.status, 2, result.stderr);
  assert.equal(result.stdout, "", "no ci_plan record on failure");
  const record = lastStderrRecord(result);
  assert.equal(record.event, "ci_format_error");
  assert.equal(typeof record.message, "string");
  assert.doesNotMatch(result.stderr, /\n\s+at /u, "no stack trace");
  assert.equal(existsSync(output), false, "no outputs on failure");
  assert.equal(existsSync(summary), false, "no summary on failure");
});

test("planner CLI reports an unset or malformed comparison as a ci_format_error record", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  function assertInvalidComparison(comparison, label) {
    const { result, output, summary } = runPlannerCli(f, comparison);
    assert.equal(result.status, 2, `${label}: ${result.stderr}`);
    assert.equal(result.stdout, "", label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, `${label}: ${result.stderr}`);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /nonzero 40-character comparison SHA/u, label);
    assert.equal(existsSync(output), false, label);
    assert.equal(existsSync(summary), false, label);
  }

  assertInvalidComparison({ CI_HEAD: head }, "unset base");
  assertInvalidComparison(
    { CI_BASE: "not-a-sha", CI_HEAD: head },
    "malformed base",
  );
  assertInvalidComparison(
    { CI_BASE: "0".repeat(40), CI_HEAD: head },
    "zero base",
  );

  const originalBase = process.env.CI_BASE;
  t.after(() => {
    if (originalBase === undefined) {
      delete process.env.CI_BASE;
    } else {
      process.env.CI_BASE = originalBase;
    }
  });
  process.env.CI_BASE = "deadbeef".repeat(5);
  assertInvalidComparison({ CI_HEAD: head }, "unset base with inherited SHA");
});

test("planner CLI fails with one ci_format_error and publishes nothing when a publication target is unusable", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const comparison = { CI_BASE: f.base, CI_HEAD: head };
  const directory = join(f.cwd, "a-directory");
  mkdirSync(directory);
  const cases = [
    // `undefined` overrides the default and spawnSync leaves the variable out.
    { env: { GITHUB_OUTPUT: undefined }, message: /GITHUB_OUTPUT/u },
    {
      env: { GITHUB_STEP_SUMMARY: undefined },
      message: /GITHUB_STEP_SUMMARY/u,
    },
    { env: { GITHUB_OUTPUT: directory }, message: /EISDIR|directory/iu },
  ];
  for (const { env, message } of cases) {
    const label = JSON.stringify(Object.keys(env));
    const { result, output, summary } = runPlannerCli(f, {
      ...comparison,
      ...env,
    });
    assert.equal(result.status, 2, `${label}: ${result.stderr}`);
    assert.equal(result.stdout, "", `${label}: no ci_plan record`);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, `${label}: ${result.stderr}`);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, message, label);
    if (!("GITHUB_OUTPUT" in env && env.GITHUB_OUTPUT !== undefined)) {
      assert.equal(existsSync(output), false, `${label}: no outputs`);
    }
    assert.equal(existsSync(summary), false, `${label}: no summary`);
  }
});

test("planner CLI still exits 0 with one ci_plan record and no error record on success", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const { result, output } = runPlannerCli(f, {
    CI_BASE: f.base,
    CI_HEAD: head,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, "");
  assert.equal(result.stdout.split("\n").filter(Boolean).length, 1);
  assert.match(result.stdout, /"event":"ci_plan"/u);
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("planner CLI reports a non-UTF-8 checkout path accurately", (t) => {
  if (process.platform === "win32") return t.skip(unsupportedFileSystem);
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Move the checkout to `<parent>/caf\xe9`; the test process cannot address
  // it with a string, so the planner is started through `/bin/sh` with a glob.
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  if (!moveToRawName(f.cwd, parent, latin1Name("")))
    return t.skip(unsupportedFileSystem);
  const env = plannerEnvironment({
    CI_BASE: f.base,
    CI_HEAD: head,
    GITHUB_OUTPUT: join(parent, "output"),
    GITHUB_STEP_SUMMARY: join(parent, "summary"),
  });
  const result = spawnSync(
    "/bin/sh",
    [
      "-c",
      'cd -- caf* && exec "$@"',
      "sh",
      process.execPath,
      join(root, "scripts/ci/plan.mjs"),
    ],
    { cwd: parent, env, encoding: "utf8" },
  );
  assert.equal(result.status, 2, result.stderr);
  assert.equal(result.stdout, "");
  const lines = result.stderr.split("\n").filter(Boolean);
  assert.equal(lines.length, 1, result.stderr);
  const record = JSON.parse(lines[0]);
  assert.equal(record.event, "ci_format_error");
  assert.match(record.message, /checkout path is not valid UTF-8/u);
  assert.match(record.message, /caf\\xe9/u);
  assert.match(record.message, /Move or rename the checkout/u);
  assert.doesNotMatch(record.message, /ENOENT/u);
  assert.equal(existsSync(join(parent, "output")), false);
  assert.equal(existsSync(join(parent, "summary")), false);
});

test("planner CLI rejects a non-UTF-8 checkout path even when its decoded sibling exists", (t) => {
  if (process.platform === "win32") return t.skip(unsupportedFileSystem);
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  if (!moveToRawName(f.cwd, parent, latin1Name("")))
    return t.skip(unsupportedFileSystem);
  const env = plannerEnvironment({
    CI_BASE: f.base,
    CI_HEAD: head,
    GITHUB_OUTPUT: join(parent, "output"),
    GITHUB_STEP_SUMMARY: join(parent, "summary"),
  });
  // `process.cwd()` of a process in the raw checkout names this directory, so
  // a planner that reopens that string would run Git in the sibling. The
  // sibling holds the same history plus one commit, so its HEAD differs.
  const sibling = join(parent, "caf\ufffd");
  // Enter the exact directory through its octal-escaped name.
  const inRawCheckout = (subdirectory, command, args) =>
    spawnSync(
      "/bin/sh",
      [
        "-c",
        'cd -- "$(printf \'caf\\351\')" && cd -- "$1" && shift && exec "$@"',
        "sh",
        subdirectory,
        command,
        ...args,
      ],
      { cwd: parent, env, encoding: "utf8" },
    );
  const clone = inRawCheckout(".", "git", ["clone", "--quiet", ".", sibling]);
  assert.equal(clone.status, 0, clone.stderr);
  const siblingGit = (...args) =>
    execFileSync("git", args, {
      cwd: sibling,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  siblingGit("config", "user.name", "CI fixture");
  siblingGit("config", "user.email", "fixture@example.invalid");
  siblingGit("config", "core.hooksPath", ".no-hooks");
  writeFileSync(join(sibling, "sibling.md"), "sibling\n");
  siblingGit("add", ".");
  siblingGit("commit", "--quiet", "-m", "sibling");

  const script = join(root, "scripts/ci/plan.mjs");
  for (const subdirectory of [".", "docs"]) {
    const result = inRawCheckout(subdirectory, process.execPath, [script]);
    const label = `${subdirectory}\n${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, label);
    assert.equal(result.stdout, "", label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, label);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /checkout path is not valid UTF-8/u, label);
    assert.match(record.message, /caf\\xe9/u, label);
    assert.equal(existsSync(join(parent, "output")), false, label);
    assert.equal(existsSync(join(parent, "summary")), false, label);
  }

  // The decoded sibling is a valid checkout that the planner still accepts.
  const ok = spawnSync(process.execPath, [script], {
    cwd: sibling,
    env,
    encoding: "utf8",
  });
  assert.equal(ok.status, 0, ok.stderr);
  assert.match(ok.stdout, /"event":"ci_plan"/u);
});

// Fixture for the subdirectory tests: the base commit holds a file in every
// start directory, so each directory exists in the working tree and in the
// base. `diff.relative` is set by the repository-local configuration, which
// `isolateGitEnvironment` does not disable.
function subdirectoryFixture(t, relative) {
  const f = fixture(t);
  f.write("servers/x/main.go", "package main\n");
  f.write("crates/foo/src/lib.rs", "// base\n");
  f.write("cmds/tool/main.go", "package main\n");
  f.write(".nvmrc", "20\n");
  f.base = f.commit();
  if (relative) f.git("config", "diff.relative", "true");
  return f;
}

const startDirectories = ["servers", "crates", "cmds/tool"];

for (const relative of [true, false]) {
  const mode = relative ? "with" : "without";

  test(`planner selects the same paths from a subdirectory ${mode} diff.relative`, (t) => {
    const f = subdirectoryFixture(t, relative);
    const comparisons = [
      {
        name: "go file under servers",
        change: () => f.write("servers/x/main.go", "package main\n// change\n"),
        expected: { go: true, fixtures: false, e2e: false, changesets: false },
      },
      {
        name: "shared runtime file at the root",
        change: () => f.write(".nvmrc", "22\n"),
        expected: { go: true, fixtures: true, e2e: true, changesets: true },
      },
      {
        name: "rust and go files in sibling directories",
        change: () => {
          f.write("crates/foo/src/lib.rs", "// change\n");
          f.write("cmds/tool/main.go", "package main\n// change\n");
        },
        expected: { go: true, rust: true },
      },
    ];
    for (const { name, change, expected } of comparisons) {
      const previous = f.git("rev-parse", "HEAD");
      change();
      const head = f.commit();
      const fromRoot = plan(f.cwd, previous, head);
      for (const [key, value] of Object.entries(expected)) {
        assert.equal(fromRoot[key], value, `${name}: root ${key}`);
      }
      for (const directory of startDirectories) {
        assert.deepEqual(
          plan(join(f.cwd, directory), previous, head),
          fromRoot,
          `${name}: from ${directory}`,
        );
      }
    }
  });

  test(`planner CLI publishes the same outputs from a subdirectory ${mode} diff.relative`, (t) => {
    const f = subdirectoryFixture(t, relative);
    f.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\n");
    f.write("servers/x/main.go", "package main\n// change\n");
    const head = f.commit();
    const run = (directory, name) => {
      const output = join(f.cwd, `${name}-output`);
      const summary = join(f.cwd, `${name}-summary`);
      const result = spawnSync(
        process.execPath,
        [join(root, "scripts/ci/plan.mjs")],
        {
          cwd: directory,
          env: plannerEnvironment({
            CI_BASE: f.base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: summary,
          }),
          encoding: "utf8",
        },
      );
      assert.equal(result.status, 0, result.stderr);
      return {
        output: readFileSync(output, "utf8"),
        record: JSON.parse(result.stdout),
      };
    };
    const fromRoot = run(f.cwd, "root");
    assert.equal(
      fromRoot.output,
      "format=true\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=false\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=false\ndelidev=true\nlino=true\nlicenses=true\ngoPlatforms=true\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
    );
    for (const directory of startDirectories) {
      assert.deepEqual(
        run(join(f.cwd, directory), directory.replaceAll("/", "-")),
        fromRoot,
        `from ${directory}`,
      );
    }
  });
}

test("planner main() publishes the same outputs from a subdirectory with diff.relative", (t) => {
  const f = subdirectoryFixture(t, true);
  f.write(".nvmrc", "22\n");
  const head = f.commit();
  const publish = (directory, name) => {
    const output = join(f.cwd, `${name}-output`);
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, `${name}-summary`),
      },
      directory,
    );
    return readFileSync(output, "utf8");
  };
  assert.equal(
    publish(join(f.cwd, "servers"), "subdirectory"),
    publish(f.cwd, "root"),
  );
});

test("Lino builds follow the app, shared packaging and shared Rust crates", () => {
  for (const path of [
    "apps/lino/src/App.tsx",
    "apps/lino/src-tauri/gen/android/app/build.gradle.kts",
    "apps/lino/src-tauri/gen/apple/project.yml",
    "apps/delidev/cef-notices.mjs",
    "apps/delidev/license-texts/Apache-2.0.txt",
    "apps/delidev/appimage-licenses.mjs",
    "apps/delidev/tauri-arguments.mjs",
    "crates/native-session/src/lib.rs",
    "crates/rustls-provider/src/lib.rs",
    "Cargo.lock",
    ".github/workflows/ci-lino.yml",
  ])
    assert.equal(isLinoBuildInput(path), true, path);
  for (const path of [
    "apps/delidev/src/App.tsx",
    "apps/lino/src/App.test.tsx",
    "apps/lino/README.md",
    "apps/lino/src-tauri/src/desktop/tests/service.rs",
    "apps/lino/src-tauri/src/desktop/tests/windows.rs",
    "apps/lino/src-tauri/src/main_window/tests/mod.rs",
    "apps/lino/src-tauri/src/share/tests/mod.rs",
    "apps/lino/src-tauri/gen/android/buildSrc/src/test/kotlin/io/delino/lino/kotlin/BuildTaskTest.kt",
    "crates/native-session/src/login/tests.rs",
    "servers/sandflow-api/worker/src/tests.rs",
    "servers/lino-api/main.go",
  ]) {
    assert.equal(isLinoBuildInput(path), false, path);
  }
  for (const path of [
    "crates/native-session/src/login/tests.rs",
    "servers/sandflow-api/worker/src/tests.rs",
  ]) {
    assert.equal(isDelidevBuildInput(path), false, path);
    assert.equal(isRustInput(path), true, path);
  }
});
