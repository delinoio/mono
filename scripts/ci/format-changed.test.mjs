// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { isUtf8 } from "node:buffer";
import { execFileSync, spawnSync } from "node:child_process";
import {
  chmodSync,
  closeSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readdirSync,
  statSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { createRequire } from "node:module";
import { basename, dirname, join, posix, win32 } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  allFormatFiles,
  assertInsideRepository,
  changedFormatFiles,
  ciEnabled,
  NonUtf8PathError,
  NonUtf8Policy,
  NonUtf8RootError,
  isThrowawayIndex,
  runFormatter,
  stagedFormatFiles,
  UnavailablePathPolicy,
} from "./format-changed.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { startProcessGroup } from "./fixture-process.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const require = createRequire(import.meta.url);
const lefthook = require("lefthook/get-exe.js").getExePath();

// The exported selectors run git without an explicit environment, so they
// inherit this process's environment; isolate it before any test runs.
isolateGitEnvironment(process.env);

function writeFormatterScripts(write) {
  for (const name of [
    "empty-comparison.mjs",
    "format-changed.mjs",
    "workspace-node.mjs",
  ]) {
    const path = `scripts/ci/${name}`;
    write(path, readFileSync(join(root, path), "utf8"));
  }
}

function formatterEnvironment(parentEnv, platform = process.platform) {
  // Isolation removes LEFTHOOK_BIN along with every other LEFTHOOK* variable.
  const env = isolateGitEnvironment({ ...parentEnv }, platform);
  env.LEFTHOOK_BIN = lefthook;
  // The copy preserves key spelling, but Windows children read these controls
  // case-insensitively. Delete every matching key before tests opt into a mode.
  const controls = ["CI", "TURBO_SCM_BASE", "TURBO_SCM_HEAD"];
  for (const name of Object.keys(env)) {
    const comparable = platform === "win32" ? name.toUpperCase() : name;
    if (controls.includes(comparable)) {
      delete env[name];
    }
  }
  let inheritedPath = env.PATH;
  if (platform === "win32") {
    // Node passes the first case-insensitive match in lexical order on Windows.
    const keys = Object.keys(env)
      .filter((name) => name.toUpperCase() === "PATH")
      .sort();
    inheritedPath = env[keys[0] ?? "PATH"];
    for (const key of keys) {
      delete env[key];
    }
  }
  const { delimiter } = platform === "win32" ? win32 : posix;
  env.PATH = [
    dirname(process.execPath),
    join(root, "node_modules/.bin"),
    inheritedPath,
  ].join(delimiter);
  return env;
}

function fixture(
  t,
  initialCommit = true,
  parentEnv = process.env,
  directoryName = null,
  beforeRemove,
  makeDirectory = (path) => {
    mkdirSync(path);
    return true;
  },
) {
  const parent = mkdtempSync(join(tmpdir(), "rstack-format-"));
  // Clean up the unique parent, not `cwd`: `cwd` is rebound to the child
  // directory below, and removing only the child would leak the parent.
  t.after(async () => {
    try {
      await beforeRemove?.();
    } finally {
      rmSync(parent, { recursive: true, force: true });
    }
  });
  let cwd = parent;
  if (directoryName !== null) {
    // Place the repository in a child directory with a chosen name; removing
    // the unique parent cleans it up.
    cwd = join(parent, directoryName);
    // `makeDirectory` reports whether the host keeps the exact name; an
    // unsupported name ends the fixture before any other setup runs.
    if (!makeDirectory(cwd)) return null;
  }
  const env = formatterEnvironment(parentEnv);
  const git = (...args) =>
    execFileSync("git", args, { cwd, env, encoding: "utf8" }).trim();
  git("init", "--quiet");
  git("config", "user.email", "fixture@example.invalid");
  git("config", "user.name", "Formatting fixture");
  git("config", "core.hooksPath", ".no-hooks");
  const write = (name, text) => {
    mkdirSync(dirname(join(cwd, name)), { recursive: true });
    writeFileSync(join(cwd, name), text);
  };
  write("package.json", '{"type":"module"}\n');
  copyFileSync(join(root, "rstack.config.ts"), join(cwd, "rstack.config.ts"));
  symlinkSync(
    join(root, "node_modules"),
    join(cwd, "node_modules"),
    process.platform === "win32" ? "junction" : "dir",
  );
  write(".gitignore", "node_modules\n");
  const commit = () => {
    git("add", ".");
    git("commit", "--quiet", "-m", "fixture");
    return git("rev-parse", "HEAD");
  };
  const installHook = () => {
    copyFileSync(join(root, "lefthook.yml"), join(cwd, "lefthook.yml"));
    writeFormatterScripts(write);
    git("config", "--unset", "core.hooksPath");
    execFileSync(lefthook, ["install"], { cwd, env, encoding: "utf8" });
  };
  return {
    cwd,
    parent,
    write,
    git,
    commit,
    installHook,
    env,
    base: initialCommit ? commit() : null,
  };
}

// Reads a committed or staged blob byte for byte. `fixture().git` trims its
// output, so it cannot tell a blob with its final newline from one without.
function readBlob(f, spec) {
  return execFileSync("git", ["show", spec], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
}

// An unformatted file in a fresh directory outside the repository, the target
// of a replaced parent. Rstack would rewrite it if a selector handed it over.
const outsideSource = "const   outside = 3;\n";
function outsideDirectory(t, fileName = "b.ts") {
  const outside = mkdtempSync(join(tmpdir(), "rstack-format-outside-"));
  t.after(() => rmSync(outside, { recursive: true, force: true }));
  writeFileSync(join(outside, fileName), outsideSource);
  return outside;
}

test("fixture preserves inherited search directories for Windows PATH spellings", () => {
  const inheritedPath = "C:\\first;D:\\second";
  const expectedPath = [
    dirname(process.execPath),
    join(root, "node_modules/.bin"),
    inheritedPath,
  ].join(";");
  for (const parentEnv of [
    { PATH: inheritedPath },
    { Path: inheritedPath },
    { pAtH: inheritedPath },
    { Path: "C:\\ignored", PATH: inheritedPath },
    { Path: "C:\\ignored", PaTh: inheritedPath },
  ]) {
    const env = formatterEnvironment(parentEnv, "win32");
    assert.deepEqual(
      Object.keys(env).filter((name) => name.toUpperCase() === "PATH"),
      ["PATH"],
    );
    assert.equal(env.PATH, expectedPath);
  }
});

test("fixture uses case-sensitive PATH handling on Unix", () => {
  const inheritedPath = "/first:/second";
  const env = formatterEnvironment(
    { Path: "/separate", PATH: inheritedPath },
    "linux",
  );
  assert.equal(env.Path, "/separate");
  assert.equal(
    env.PATH,
    [
      dirname(process.execPath),
      join(root, "node_modules/.bin"),
      inheritedPath,
    ].join(":"),
  );
});

test("fixture removes inherited formatter controls using platform-specific name matching", () => {
  const aliases = {
    Ci: "true",
    Turbo_Scm_Base: "base-sentinel",
    turbo_scm_head: "head-sentinel",
  };
  const parentEnv = {
    PATH: "/fixture/bin",
    CI_FIXTURE_SENTINEL: "keep",
    ...aliases,
    CI: "true",
    TURBO_SCM_BASE: "uppercase-base",
    TURBO_SCM_HEAD: "uppercase-head",
  };
  for (const platform of ["win32", "linux"]) {
    const env = formatterEnvironment(parentEnv, platform);
    for (const name of ["CI", "TURBO_SCM_BASE", "TURBO_SCM_HEAD"]) {
      assert.equal(Object.hasOwn(env, name), false, `${platform}: ${name}`);
    }
    for (const [name, value] of Object.entries(aliases)) {
      if (platform === "win32") {
        assert.equal(Object.hasOwn(env, name), false, `${platform}: ${name}`);
      } else {
        assert.equal(env[name], value, `${platform}: ${name}`);
      }
    }
    assert.equal(env.CI_FIXTURE_SENTINEL, "keep", platform);
  }
});

test("fixture ignores hostile global Git configuration and GIT_* variables", (t) => {
  const hostile = mkdtempSync(join(tmpdir(), "rstack-hostile-"));
  t.after(() => rmSync(hostile, { recursive: true, force: true }));
  const globalConfig = join(hostile, "gitconfig");
  writeFileSync(
    globalConfig,
    `[core]\n\thooksPath = ${join(hostile, "hooks")}\n[commit]\n\tgpgsign = true\n`,
  );
  const bare = join(hostile, "bare.git");
  execFileSync("git", ["init", "--quiet", "--bare", bare], {
    env: isolateGitEnvironment({ PATH: process.env.PATH }),
  });
  const f = fixture(t, true, {
    ...process.env,
    GIT_CONFIG_GLOBAL: globalConfig,
    GIT_DIR: bare,
    GIT_INDEX_FILE: join(hostile, "index"),
    GIT_WORK_TREE: hostile,
  });
  f.installHook();
  f.write("hostile.ts", "const value={answer:42}\n");
  f.git("add", "hostile.ts");
  f.git("commit", "--quiet", "-m", "hostile environment");
  assert.equal(
    f.git("show", "HEAD:hostile.ts"),
    "const value = { answer: 42 };",
  );
});

test("fixture ignores hostile LEFTHOOK* variables", (t) => {
  const f = fixture(t, true, {
    ...process.env,
    LEFTHOOK: "0",
    LEFTHOOK_EXCLUDE: "rstack-fmt",
    LEFTHOOK_OUTPUT: "summary",
    LEFTHOOK_QUIET: "meta,success,summary",
    LEFTHOOK_VERBOSE: "1",
  });
  assert.equal(f.env.LEFTHOOK_BIN, lefthook);
  assert.deepEqual(
    Object.keys(f.env)
      .filter((name) => name.startsWith("LEFTHOOK"))
      .sort(),
    ["LEFTHOOK_BIN"],
  );
  f.installHook();
  f.write("lefthook-env.ts", "const value={answer:42}\n");
  f.git("add", "lefthook-env.ts");
  f.git("commit", "--quiet", "-m", "hostile lefthook environment");
  assert.equal(
    f.git("show", "HEAD:lefthook-env.ts"),
    "const value = { answer: 42 };",
  );
});

test("pre-commit formats and stages initial-commit files with literal paths", (t) => {
  const f = fixture(t, false);
  f.installHook();
  const names = [
    "space name.tsx",
    "한글[1].ts",
    "-flag.ts",
    "!negation.ts",
    "apps/example/src/desktop.test.tsx",
  ];
  if (process.platform !== "win32") names.push("line\nname.ts", "star*.ts");
  for (const name of names) f.write(name, "const value={answer:42}\n");
  f.write("vendor/ignored.ts", "deliberately invalid {{{\n");
  f.write("untracked.ts", "const untracked={answer:42}\n");
  f.git("add", "--", ...names, "vendor/ignored.ts");
  assert.deepEqual(
    stagedFormatFiles(f.cwd),
    [...names, "vendor/ignored.ts"].sort(),
  );
  f.git("commit", "--quiet", "-m", "initial formatted sources");
  for (const name of names) {
    assert.equal(
      f.git("show", `HEAD:${name}`),
      "const value = { answer: 42 };",
    );
    assert.equal(
      readFileSync(join(f.cwd, name), "utf8"),
      "const value = { answer: 42 };\n",
    );
  }
  assert.equal(
    f.git("show", "HEAD:vendor/ignored.ts"),
    "deliberately invalid {{{",
  );
  assert.equal(
    readFileSync(join(f.cwd, "untracked.ts"), "utf8"),
    "const untracked={answer:42}\n",
  );
  assert.equal(f.git("diff", "--name-only"), "");
});

test("readBlob distinguishes blobs that differ only in the final newline", (t) => {
  const f = fixture(t);
  f.write("with-newline.ts", "const value = 1;\n");
  f.write("without-newline.ts", "const value = 1;");
  f.commit();
  assert.equal(readBlob(f, "HEAD:with-newline.ts"), "const value = 1;\n");
  assert.notEqual(
    readBlob(f, "HEAD:with-newline.ts"),
    readBlob(f, "HEAD:without-newline.ts"),
  );
  // The trimming helper cannot make this distinction.
  assert.equal(
    f.git("show", "HEAD:with-newline.ts"),
    f.git("show", "HEAD:without-newline.ts"),
  );
});

test("pre-commit preserves unstaged edits in a partially staged file", (t) => {
  const f = fixture(t);
  const padding = Array.from(
    { length: 15 },
    (_, index) => `// Separator ${index}\n`,
  ).join("");
  const original = `const value = { answer: 1 };\n${padding}const tail = 1;\n`;
  f.write("partial.ts", original);
  f.commit();
  f.installHook();
  const staged = `const value={answer:42}\n${padding}const tail = 1;\n`;
  f.write("partial.ts", staged);
  f.git("add", "partial.ts");
  f.write("partial.ts", staged.replace("const tail = 1;", "const tail = 2;"));
  f.git("commit", "--quiet", "-m", "format only staged content");
  const formatted = `const value = { answer: 42 };\n${padding}const tail = 1;\n`;
  assert.equal(readBlob(f, "HEAD:partial.ts"), formatted);
  assert.equal(
    readFileSync(join(f.cwd, "partial.ts"), "utf8"),
    formatted.replace("const tail = 1;", "const tail = 2;"),
  );
  assert.equal(f.git("diff", "--cached", "--name-only"), "");
  assert.equal(f.git("diff", "--name-only"), "partial.ts");
});

test("pre-commit rejects a conflicting unstaged edit and preserves both versions", (t) => {
  const f = fixture(t);
  f.write("conflict.ts", "const value = { answer: 1 };\n");
  const head = f.commit();
  f.installHook();
  const staged = "const value={answer:42}\n";
  const unstaged = "const value={answer:43}\n";
  f.write("conflict.ts", staged);
  f.git("add", "conflict.ts");
  f.write("conflict.ts", unstaged);
  const result = spawnSync(
    "git",
    ["commit", "--quiet", "-m", "format conflicting content"],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  assert.notEqual(result.status, 0, result.stdout + result.stderr);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.equal(readFileSync(join(f.cwd, "conflict.ts"), "utf8"), unstaged);
  assert.equal(readBlob(f, ":conflict.ts"), staged);
  assert.equal(f.git("stash", "list"), "");
  const info = join(f.cwd, f.git("rev-parse", "--git-path", "info"));
  assert.deepEqual(
    readdirSync(info).filter((name) => name.endsWith(".patch")),
    [],
  );
});

test("pre-commit formats initial commits when CI is explicitly false", (t) => {
  const f = fixture(t, false);
  f.env.CI = "false";
  f.installHook();
  f.write("initial.ts", "const value={answer:42}\n");
  f.git("add", "initial.ts");
  f.git("commit", "--quiet", "-m", "initial formatted source");
  assert.equal(
    readBlob(f, "HEAD:initial.ts"),
    "const value = { answer: 42 };\n",
  );
  assert.equal(
    readFileSync(join(f.cwd, "initial.ts"), "utf8"),
    "const value = { answer: 42 };\n",
  );
  assert.equal(f.git("diff", "--name-only"), "");
});

test("pre-commit preserves unstaged edits when CI is explicitly false", (t) => {
  const f = fixture(t);
  f.env.CI = "False";
  const padding = Array.from(
    { length: 15 },
    (_, index) => `// Separator ${index}\n`,
  ).join("");
  f.write(
    "partial.ts",
    `const value = { answer: 1 };\n${padding}const tail = 1;\n`,
  );
  f.commit();
  f.installHook();
  const staged = `const value={answer:42}\n${padding}const tail = 1;\n`;
  f.write("partial.ts", staged);
  f.git("add", "partial.ts");
  f.write("partial.ts", staged.replace("const tail = 1;", "const tail = 2;"));
  f.git("commit", "--quiet", "-m", "format only staged content");
  const formatted = `const value = { answer: 42 };\n${padding}const tail = 1;\n`;
  assert.equal(readBlob(f, "HEAD:partial.ts"), formatted);
  assert.equal(
    readFileSync(join(f.cwd, "partial.ts"), "utf8"),
    formatted.replace("const tail = 1;", "const tail = 2;"),
  );
  assert.equal(f.git("diff", "--name-only"), "partial.ts");
});

test("pre-commit skips deletion-only and unsupported-file commits", (t) => {
  const f = fixture(t);
  f.write("removed.ts", "const value = 1;\n");
  f.commit();
  f.installHook();
  f.git("rm", "removed.ts");
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
  f.git("commit", "--quiet", "-m", "delete source");
  f.write("notes.txt", "plain text\n");
  f.git("add", "notes.txt");
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
  f.git("commit", "--quiet", "-m", "unsupported source");
  assert.equal(f.git("show", "HEAD:notes.txt"), "plain text");
});

test("pre-commit rejects parser errors without creating a commit", (t) => {
  const f = fixture(t);
  f.installHook();
  f.write("broken.ts", "const broken = ;\n");
  f.git("add", "broken.ts");
  const result = spawnSync(
    "git",
    ["commit", "--quiet", "-m", "invalid source"],
    {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    },
  );
  assert.notEqual(result.status, 0);
  assert.equal(f.git("rev-parse", "HEAD"), f.base);
  assert.match(result.stdout + result.stderr, /ci_format_result/);
  assert.equal(f.git("show", ":broken.ts"), "const broken = ;");
});

test(
  "staged selection skips symlinks and fails for a staged file removed from the worktree",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("target.ts", "const value = 1;\n");
    symlinkSync("target.ts", join(f.cwd, "linked.ts"));
    f.git("add", "target.ts", "linked.ts");
    assert.deepEqual(stagedFormatFiles(f.cwd), ["target.ts"]);
    rmSync(join(f.cwd, "target.ts"));
    assert.throws(() => stagedFormatFiles(f.cwd), /ENOENT.*target\.ts/u);
  },
);

test(
  "staged symlinks stay exempt when their worktree entry is missing, and a staged type change is judged by its new mode",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("target.ts", "const value = 1;\n");
    f.write("retyped.ts", "const value = 2;\n");
    f.commit();
    symlinkSync("target.ts", join(f.cwd, "linked.ts"));
    // Replace a tracked regular file with a symlink: a staged type change.
    rmSync(join(f.cwd, "retyped.ts"));
    symlinkSync("target.ts", join(f.cwd, "retyped.ts"));
    f.git("add", "linked.ts", "retyped.ts");
    assert.deepEqual(stagedFormatFiles(f.cwd), []);
    // Remove the placeholders, as a sparse checkout or `rm` after `git add`
    // would: a staged symlink is never formatted, so it needs no worktree file.
    rmSync(join(f.cwd, "linked.ts"));
    rmSync(join(f.cwd, "retyped.ts"));
    assert.deepEqual(stagedFormatFiles(f.cwd), []);
    // A missing regular file is still reported next to the exempt symlinks.
    f.write("added.ts", "const   value = 3;\n");
    f.git("add", "added.ts");
    rmSync(join(f.cwd, "added.ts"));
    assert.throws(() => stagedFormatFiles(f.cwd), /added\.ts/u);
    // A staged type change from a symlink back to a regular file is formatted.
    f.git("rm", "--cached", "--quiet", "--", "added.ts");
    f.git("commit", "--quiet", "-m", "symlinks");
    f.write("retyped.ts", "const   value = 4;\n");
    f.git("add", "retyped.ts");
    assert.deepEqual(stagedFormatFiles(f.cwd), ["retyped.ts"]);
  },
);

test("staged selection fails naming each kind of staged path missing from the worktree", (t) => {
  const f = fixture(t);
  f.write("modified.ts", "const value = 1;\n");
  f.write("renamed.ts", "const value = 2;\n");
  f.commit();
  f.write("modified.ts", "const value = 3;\n");
  f.write("added.ts", "const   value = 4;\n");
  f.git("mv", "renamed.ts", "moved.ts");
  f.git("add", "modified.ts", "added.ts");
  assert.deepEqual(stagedFormatFiles(f.cwd), [
    "added.ts",
    "modified.ts",
    "moved.ts",
  ]);
  for (const name of ["added.ts", "modified.ts", "moved.ts"]) {
    rmSync(join(f.cwd, name));
    assert.throws(
      () => stagedFormatFiles(f.cwd),
      (error) => {
        assert.match(error.message, /missing from the working tree/u);
        assert.ok(error.message.includes(name), error.message);
        return true;
      },
    );
    // Restoring the file lets the selection succeed again.
    f.git("checkout-index", "--force", "--", name);
  }
  assert.equal(stagedFormatFiles(f.cwd).length, 3);
});

test("staged deletions and unsupported missing paths do not fail the selection", (t) => {
  const f = fixture(t);
  f.write("removed.ts", "const value = 1;\n");
  f.write("notes.txt", "plain text\n");
  f.write("kept.ts", "const value = 2;\n");
  f.commit();
  f.git("rm", "removed.ts");
  f.write("notes.txt", "changed text\n");
  f.write("new-notes.txt", "new text\n");
  f.git("add", "notes.txt", "new-notes.txt");
  rmSync(join(f.cwd, "new-notes.txt"));
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
  f.write("kept.ts", "const   value = 3;\n");
  f.git("add", "kept.ts");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.ts"]);
});

// Same list as `extensions` in format-changed.mjs; the exclusion probe must work
// for each of them, so a missing extension here would hide a broken probe.
const formatExtensions = [
  ".js",
  ".jsx",
  ".mjs",
  ".cjs",
  ".ts",
  ".tsx",
  ".mts",
  ".cts",
  ".css",
  ".json",
  ".jsonc",
  ".json5",
  ".yaml",
  ".yml",
  ".md",
  ".mdx",
];

// Staged paths that the shared rstack.config.ts exclusions skip even when they
// are present. Their missing worktree file must not fail the selection.
const excludedStagedPaths = [
  "pnpm-lock.yaml",
  "apps/web/pnpm-lock.yaml",
  "package-lock.json",
  "vendor/lib.ts",
  "packages/a/third-party/lib.js",
  "src/schema.generated.ts",
  "protos/gen/api.json",
  ".agents/skills/example/SKILL.md",
];

test("staged selection skips paths excluded by the shared configuration when they are missing from the worktree", (t) => {
  const f = fixture(t);
  for (const name of excludedStagedPaths) f.write(name, "a:   1\n");
  f.write("kept.ts", "const value = 1;\n");
  f.commit();
  for (const name of excludedStagedPaths) f.write(name, "a:    2\n");
  f.write("kept.ts", "const   value = 2;\n");
  f.git("add", ".");
  // Present excluded paths are selected and left to Rstack, as before.
  assert.deepEqual(
    stagedFormatFiles(f.cwd),
    [...excludedStagedPaths, "kept.ts"].sort(),
  );
  for (const name of excludedStagedPaths) rmSync(join(f.cwd, name));
  assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.ts"]);
  // An excluded missing path never hides a missing path Rstack would format.
  rmSync(join(f.cwd, "kept.ts"));
  assert.throws(
    () => stagedFormatFiles(f.cwd),
    /missing from the working tree.*kept\.ts/u,
  );
  // A path excluded by its name is still excluded behind a replaced parent.
  f.git("checkout-index", "--force", "--", "kept.ts");
  rmSync(join(f.cwd, "vendor"), { recursive: true, force: true });
  f.write("vendor", "not a directory\n");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.ts"]);
  // ... and behind a parent replaced by a symlink to an outside directory.
  if (process.platform !== "win32") {
    rmSync(join(f.cwd, "vendor"));
    symlinkSync(outsideDirectory(t, "lib.ts"), join(f.cwd, "vendor"));
    assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.ts"]);
  }
});

test("the exclusion probe covers every supported extension", (t) => {
  const f = fixture(t);
  for (const extension of formatExtensions) {
    f.write(`vendor/probe${extension}`, "x\n");
    f.write(`probe${extension}`, "x\n");
  }
  f.git("add", ".");
  for (const extension of formatExtensions) {
    // The excluded path alone is missing: nothing fails, the present path stays.
    rmSync(join(f.cwd, `vendor/probe${extension}`));
    assert.ok(
      stagedFormatFiles(f.cwd).includes(`probe${extension}`),
      extension,
    );
    rmSync(join(f.cwd, `probe${extension}`));
    assert.throws(
      () => stagedFormatFiles(f.cwd),
      (error) => {
        // Only the formattable path fails; the excluded sibling is skipped.
        assert.ok(
          error.message.includes(`cannot be formatted: probe${extension}.`),
          error.message,
        );
        assert.ok(!error.message.includes("vendor/"), error.message);
        return true;
      },
      extension,
    );
    f.git("checkout-index", "--force", "--", `probe${extension}`);
  }
});

test(
  "staged selection applies every exemption before the missing-file failure, like the unstaged selectors",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("target.ts", "const value = 1;\n");
    f.write("renamed.ts", "const value = 2;\n");
    f.write("removed.ts", "const value = 3;\n");
    f.write("pnpm-lock.yaml", "a:   1\n");
    const head = f.commit();
    symlinkSync("target.ts", join(f.cwd, "linked.ts"));
    f.write("target.ts", "const   value = 5;\n");
    f.write("notes.txt", "plain\n");
    f.write("vendor/lib.ts", "const   value = 4;\n");
    f.write("pnpm-lock.yaml", "a:    2\n");
    f.git("mv", "renamed.ts", "vendor/renamed.ts");
    f.git("rm", "--quiet", "removed.ts");
    f.git("add", ".");
    for (const name of [
      "linked.ts",
      "notes.txt",
      "vendor/lib.ts",
      "vendor/renamed.ts",
      "pnpm-lock.yaml",
    ]) {
      rmSync(join(f.cwd, name), { force: true });
    }
    // Symlink, unsupported extension, shared exclusions, rename into an excluded
    // directory and a staged deletion are all exempt although nothing is on disk.
    assert.deepEqual(stagedFormatFiles(f.cwd), ["target.ts"]);
    // The unstaged selectors treat the same missing paths identically.
    assert.ok(!allFormatFiles(f.cwd).includes("vendor/lib.ts"));
    assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
      "target.ts",
    ]);
    // Only a missing path that Rstack would format fails.
    rmSync(join(f.cwd, "target.ts"));
    assert.throws(
      () => stagedFormatFiles(f.cwd),
      /missing from the working tree.*target\.ts/u,
    );
    assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), []);
  },
);

test("CLI --staged accepts a staged excluded file missing from the worktree", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  f.write("pnpm-lock.yaml", "a:   1\n");
  f.git("add", "pnpm-lock.yaml");
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  for (const args of [["--staged"], ["--staged", "--write"]]) {
    const result = spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
    const output = `${args.join(" ")}: ${result.stdout}${result.stderr}`;
    assert.equal(result.status, 0, output);
    assert.doesNotMatch(result.stderr, /ci_format_error/u, output);
    assert.match(result.stdout, /"candidates":0/u, output);
  }
});

test("CLI --staged exits 2 naming a staged file removed from the worktree", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  f.write("b.ts", "const   value = 1;\n");
  f.git("add", "b.ts");
  rmSync(join(f.cwd, "b.ts"));
  for (const args of [["--staged"], ["--staged", "--write"]]) {
    const result = spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
    const output = `${args.join(" ")}: ${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, output);
    assert.match(result.stderr, /ci_format_error/u, output);
    assert.match(result.stderr, /b\.ts/u, output);
  }
});

// Lefthook hides unstaged changes (including a plain `rm` after `git add`) by
// restoring the staged content before the hook runs, so the hook only sees a
// staged path missing from the worktree when Git itself omits it from the
// unstaged diff. A skip-worktree entry, as in a sparse checkout, does that.
test("pre-commit rejects a staged skip-worktree file missing from the worktree and keeps deletions working", (t) => {
  const f = fixture(t);
  f.write("tracked.ts", "const value = 1;\n");
  f.write("sparse.ts", "const value = 1;\n");
  const head = f.commit();
  f.installHook();
  const commit = () =>
    spawnSync("git", ["commit", "--quiet", "-m", "x"], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
  f.write("sparse.ts", "const   value = 2;\n");
  f.git("add", "sparse.ts");
  f.git("update-index", "--skip-worktree", "sparse.ts");
  rmSync(join(f.cwd, "sparse.ts"));
  const rejected = commit();
  const output = rejected.stdout + rejected.stderr;
  assert.notEqual(rejected.status, 0, output);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.match(output, /ci_format_error/u);
  assert.match(output, /sparse\.ts/u);
  assert.equal(f.git("show", ":sparse.ts"), "const   value = 2;");
  // Restoring the staged state of the path and deleting another file works.
  f.git("update-index", "--no-skip-worktree", "sparse.ts");
  f.git("reset", "--quiet", "--", "sparse.ts");
  f.git("checkout", "--quiet", "--", "sparse.ts");
  f.git("rm", "--quiet", "tracked.ts");
  const accepted = commit();
  assert.equal(accepted.status, 0, accepted.stdout + accepted.stderr);
  assert.notEqual(f.git("rev-parse", "HEAD"), head);
});

// A staged path that exists as a directory (a file replaced by a directory
// after `git add`) has a staged blob that `--write` would never format, so it
// must fail like a missing path instead of yielding zero candidates.
const runStagedCli = (f) =>
  spawnSync(
    process.execPath,
    [join(root, "scripts/ci/format-changed.mjs"), "--staged", "--write"],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );

test("staged selection fails for a staged file replaced by a directory", (t) => {
  const f = fixture(t);
  f.write("staged.ts", "const   value = 1;\n");
  f.write("other.ts", "const value = 2;\n");
  f.git("add", "staged.ts", "other.ts");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["other.ts", "staged.ts"]);
  rmSync(join(f.cwd, "staged.ts"));
  mkdirSync(join(f.cwd, "staged.ts"));
  assert.throws(
    () => stagedFormatFiles(f.cwd),
    (error) => {
      assert.match(error.message, /staged\.ts/u);
      assert.match(error.message, /directory/u);
      assert.match(error.message, /not a regular file/u);
      assert.doesNotMatch(error.message, /missing from the working tree/u);
      return true;
    },
  );
  const result = runStagedCli(f);
  const output = result.stdout + result.stderr;
  assert.equal(result.status, 2, output);
  assert.equal(output.match(/ci_format_error/gu)?.length, 1, output);
  assert.match(output, /staged\.ts/u);
  assert.doesNotMatch(output, /candidates":?\s*[1-9]/u);
});

test("staged selection keeps a regular file selected and skips an excluded path replaced by a directory", (t) => {
  const f = fixture(t);
  f.write("regular.ts", "const   value = 1;\n");
  f.write("vendor/lib.ts", "const   value = 1;\n");
  f.write("pnpm-lock.yaml", "lockfileVersion:   '9.0'\n");
  f.git("add", ".");
  rmSync(join(f.cwd, "vendor/lib.ts"));
  mkdirSync(join(f.cwd, "vendor/lib.ts"));
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  mkdirSync(join(f.cwd, "pnpm-lock.yaml"));
  // Paths that the shared exclusions skip stay exempt whatever their type.
  assert.deepEqual(stagedFormatFiles(f.cwd), ["regular.ts"]);
  const result = runStagedCli(f);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  // `--write` formats the worktree file; Lefthook `stage_fixed` stages it.
  assert.equal(
    readFileSync(join(f.cwd, "regular.ts"), "utf8"),
    "const value = 1;\n",
  );
});

test("staged selection fails for a staged path replaced by a directory behind a case-variant extension", (t) => {
  const f = fixture(t);
  f.write("Notes.MD", "# Title\n");
  f.git("add", "Notes.MD");
  rmSync(join(f.cwd, "Notes.MD"));
  mkdirSync(join(f.cwd, "Notes.MD"));
  assert.throws(() => stagedFormatFiles(f.cwd), /directory.*Notes\.MD/u);
});

test(
  "staged selection exempts an index-recorded symlink and a gitlink whose worktree entry is a directory",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("target.ts", "const value = 1;\n");
    f.git("add", "target.ts");
    // A symlink staged as a symlink, then replaced by a directory.
    symlinkSync("target.ts", join(f.cwd, "linked.ts"));
    f.git("add", "linked.ts");
    rmSync(join(f.cwd, "linked.ts"));
    mkdirSync(join(f.cwd, "linked.ts"));
    // A gitlink (mode 160000) is a directory in the worktree and has no blob.
    const commit = "1".repeat(40);
    f.git("update-index", "--add", "--cacheinfo", `160000,${commit},sub.md`);
    mkdirSync(join(f.cwd, "sub.md"));
    assert.deepEqual(stagedFormatFiles(f.cwd), ["target.ts"]);
    const result = runStagedCli(f);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    // A regular file replaced by a directory is still reported beside them.
    f.write("file.ts", "const value = 1;\n");
    f.git("add", "file.ts");
    rmSync(join(f.cwd, "file.ts"));
    mkdirSync(join(f.cwd, "file.ts"));
    assert.throws(() => stagedFormatFiles(f.cwd), /directory.*file\.ts/u);
  },
);

test(
  "staged selection reports a worktree symlink that replaces a staged regular file",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("target.ts", "const value = 1;\n");
    f.write("swapped.ts", "const   value = 2;\n");
    f.git("add", "target.ts", "swapped.ts");
    rmSync(join(f.cwd, "swapped.ts"));
    symlinkSync("target.ts", join(f.cwd, "swapped.ts"));
    assert.throws(
      () => stagedFormatFiles(f.cwd),
      /symbolic link.*swapped\.ts/u,
    );
  },
);

// Lefthook hides unstaged changes by restoring the staged content before the
// hook runs, so a plain directory swap is invisible to the hook. A
// skip-worktree entry, as in a sparse checkout, keeps the directory visible.
test("pre-commit refuses a staged skip-worktree file replaced by a directory", (t) => {
  const f = fixture(t);
  f.write("staged.ts", "const value = 1;\n");
  const head = f.commit();
  f.installHook();
  f.write("staged.ts", "const   value = 2;\n");
  f.git("add", "staged.ts");
  f.git("update-index", "--skip-worktree", "staged.ts");
  rmSync(join(f.cwd, "staged.ts"));
  mkdirSync(join(f.cwd, "staged.ts"));
  const rejected = spawnSync("git", ["commit", "--quiet", "-m", "x"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
  const output = rejected.stdout + rejected.stderr;
  assert.notEqual(rejected.status, 0, output);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.match(output, /ci_format_error/u);
  assert.match(output, /staged\.ts/u);
  assert.match(output, /directory/u);
  assert.equal(f.git("show", ":staged.ts"), "const   value = 2;");
});

test("pre-commit accepts a staged skip-worktree lockfile missing from the worktree", (t) => {
  const f = fixture(t);
  f.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\n");
  f.write("tracked.ts", "const value = 1;\n");
  const head = f.commit();
  f.installHook();
  f.write("pnpm-lock.yaml", "lockfileVersion:   '9.1'\n");
  f.git("add", "pnpm-lock.yaml");
  f.git("update-index", "--skip-worktree", "pnpm-lock.yaml");
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  const accepted = spawnSync("git", ["commit", "--quiet", "-m", "lockfile"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
  const output = accepted.stdout + accepted.stderr;
  assert.equal(accepted.status, 0, output);
  assert.doesNotMatch(output, /ci_format_error/u);
  assert.notEqual(f.git("rev-parse", "HEAD"), head);
  // Rstack never rewrites an excluded lockfile.
  assert.equal(
    f.git("show", "HEAD:pnpm-lock.yaml"),
    "lockfileVersion:   '9.1'",
  );
});

test("real Rstack checks whole changed files without rewriting, then fixes them", async (t) => {
  const f = fixture(t);
  const names = ["space name.ts", "한글[1].ts", "-flag.ts", "!negation.ts"];
  if (process.platform !== "win32") names.push("line\nname.ts", "star*.ts");
  for (const name of names) f.write(name, "const value={answer:42}\n");
  f.write("unrelated.go", "not Go\n");
  const head = f.commit();
  const paths = changedFormatFiles(f.cwd, f.base, head);
  assert.deepEqual(paths, names.sort());
  const before = paths.map((name) => readFileSync(join(f.cwd, name), "utf8"));
  assert.equal(await runFormatter(f.cwd, paths), 1);
  assert.deepEqual(
    paths.map((name) => readFileSync(join(f.cwd, name), "utf8")),
    before,
  );
  assert.equal(await runFormatter(f.cwd, paths, "write"), 0);
  assert.equal(await runFormatter(f.cwd, paths), 0);
  // Validation checks merge/worktree bytes, not the selected head blob.
  f.write(names[0], "const broken = ;\n");
  assert.equal(await runFormatter(f.cwd, paths), 2);
});

test("deletions, renames, empty ranges, local edits and invalid comparisons", async (t) => {
  const f = fixture(t);
  f.write("old.ts", "const old = 1;\n");
  f.write("deleted.ts", "const deleted = 1;\n");
  const base = f.commit();
  renameSync(join(f.cwd, "old.ts"), join(f.cwd, "new.ts"));
  rmSync(join(f.cwd, "deleted.ts"));
  const head = f.commit();
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), ["new.ts"]);
  assert.deepEqual(changedFormatFiles(f.cwd, head, head), []);
  assert.equal(await runFormatter(f.cwd, []), 0);
  f.write("local.md", "# Local\n");
  f.write("new.ts", "const changed=2\n");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
    "local.md",
    "new.ts",
  ]);
  assert.throws(() => changedFormatFiles(f.cwd, "", head), /comparison SHA/);
  assert.throws(() => changedFormatFiles(f.cwd, "a".repeat(40), head));
});

// A path staged with new content whose working tree was then restored to the
// HEAD bytes ("MM" in `git status`) differs from HEAD only in the index.
function stageThenRevert(f, name, committed, staged) {
  f.write(name, staged);
  f.git("add", name);
  f.write(name, committed);
}

test("default local selection includes a path that differs from HEAD only in the index", (t) => {
  const f = fixture(t);
  f.write("f.ts", "const value = 1;\n");
  f.write("kept.ts", "const kept = 1;\n");
  f.write("gone.ts", "const gone = 1;\n");
  const head = f.commit();
  stageThenRevert(f, "f.ts", "const value = 1;\n", "const   value = 2;\n");
  assert.equal(f.git("status", "--porcelain", "--", "f.ts"), "MM f.ts");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), ["f.ts"]);
  // Staged deletions, unsupported paths and unchanged files stay unselected.
  f.git("rm", "--quiet", "gone.ts");
  f.write("notes.txt", "plain\n");
  f.git("add", "notes.txt");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), ["f.ts"]);
});

test("default local selection still includes worktree edits and untracked paths", (t) => {
  const f = fixture(t);
  f.write("staged.ts", "const staged = 1;\n");
  f.write("edited.ts", "const edited = 1;\n");
  const head = f.commit();
  stageThenRevert(
    f,
    "staged.ts",
    "const staged = 1;\n",
    "const   staged = 2;\n",
  );
  f.write("edited.ts", "const edited = 2;\n");
  f.write("untracked.md", "# Untracked\n");
  f.write("added.ts", "const added = 1;\n");
  f.git("add", "added.ts");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
    "added.ts",
    "edited.ts",
    "staged.ts",
    "untracked.md",
  ]);
});

test("default local selection handles listings larger than the call argument limit", (t) => {
  const f = fixture(t);
  f.write("base.md", "# Base\n");
  const head = f.commit();
  // Stage 250000 unsupported entries straight into the index (no worktree
  // files), so the worktree diff, the staged diff and the index all list them.
  // `push(...entries)` throws a RangeError on a listing of this size.
  const empty = execFileSync("git", ["hash-object", "-w", "--stdin"], {
    cwd: f.cwd,
    input: "",
    encoding: "utf8",
  }).trim();
  const lines = [];
  for (let i = 0; i < 250000; i += 1) lines.push(`100644 ${empty}\tb/${i}.txt`);
  execFileSync("git", ["update-index", "--add", "--index-info"], {
    cwd: f.cwd,
    input: `${lines.join("\n")}\n`,
    maxBuffer: 64 * 1024 * 1024,
  });
  f.write("kept.md", "# Kept\n");
  f.write("kept.ts", "const kept = 1;\n");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
    "kept.md",
    "kept.ts",
  ]);
});

test("explicit comparisons exclude paths that differ from HEAD only in the index", (t) => {
  const f = fixture(t);
  f.write("f.ts", "const value = 1;\n");
  const head = f.commit();
  stageThenRevert(f, "f.ts", "const value = 1;\n", "const   value = 2;\n");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head), []);
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, false), []);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (args, env) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    });
  for (const [args, env] of [
    [["--base", head, "--head", head], f.env],
    [[], { ...f.env, CI: "true", TURBO_SCM_BASE: head, TURBO_SCM_HEAD: head }],
  ]) {
    const result = run(args, env);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /"candidates":0/u, result.stdout);
    assert.match(result.stdout, /"local":false/u, result.stdout);
  }
});

// Untracked files are working-tree state. The explicit comparison validates the
// index, so an untracked file whose name matches a path the range deleted must
// not make that path a candidate; only the local selection reads untracked files.
test("explicit comparison ignores an untracked file that re-creates a range-deleted path", (t) => {
  const f = fixture(t);
  f.write("deleted.ts", "const deleted = 1;\n");
  const base = f.commit();
  rmSync(join(f.cwd, "deleted.ts"));
  const head = f.commit();
  f.write("deleted.ts", "const   untracked = 2;\n");
  assert.ok(f.git("status", "--porcelain").includes("?? deleted.ts"));
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), []);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, false), []);
  // The local selection still reads the untracked file.
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), ["deleted.ts"]);
  const result = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      base,
      "--head",
      head,
    ],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  const output = result.stdout + result.stderr;
  assert.equal(result.status, 0, output);
  assert.match(result.stdout, /"candidates":0/u, output);
  assert.match(result.stdout, /"local":false/u, output);
  // The untracked file is left as it was.
  assert.equal(
    readFileSync(join(f.cwd, "deleted.ts"), "utf8"),
    "const   untracked = 2;\n",
  );
});

// A path that the shared Rstack exclusions skip never reaches the formatter, so
// its absence from the working tree (skip-worktree or sparse checkout) must not
// fail an explicit comparison. A formattable path that is not excluded still
// fails, because CI validates the full checkout.
function missingRangeFixture(t) {
  const f = fixture(t);
  const names = ["pnpm-lock.yaml", "vendor/lib.ts", "kept.ts", "c.ts"];
  const text = (name, version) =>
    name.endsWith(".yaml")
      ? `lockfileVersion: ${version}\n`
      : `const value = ${version};\n`;
  for (const name of names) f.write(name, text(name, 1));
  const base = f.commit();
  for (const name of names) f.write(name, text(name, 2));
  const head = f.commit();
  return { f, base, head };
}

const runExplicitCli = (f, base, head) => {
  const script = join(root, "scripts/ci/format-changed.mjs");
  return [
    [["--base", base, "--head", head], f.env],
    [[], { ...f.env, CI: "true", TURBO_SCM_BASE: base, TURBO_SCM_HEAD: head }],
  ].map(([args, env]) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    }),
  );
};

test("local and explicit selection skip an excluded path that is missing from the working tree", (t) => {
  const { f, base, head } = missingRangeFixture(t);
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  rmSync(join(f.cwd, "vendor"), { recursive: true });
  // Without an index flag, Git still reports both gone paths as unstaged
  // deletions, so only the local silent skip keeps them out of the result.
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), []);
  f.git("update-index", "--skip-worktree", "pnpm-lock.yaml", "vendor/lib.ts");
  // With skip-worktree set, Git reports no names for the gone paths, so this
  // covers the sparse-checkout state and not the skip itself.
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), []);
  const expected = ["c.ts", "kept.ts"];
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), expected);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, false), expected);
  for (const result of runExplicitCli(f, base, head)) {
    const output = result.stdout + result.stderr;
    assert.equal(result.status, 0, output);
    assert.match(result.stdout, /"candidates":2/u, output);
    assert.doesNotMatch(output, /ENOENT|ci_format_error/u);
  }
});

test("explicit comparison still fails for a non-excluded path that is missing from the working tree", (t) => {
  const { f, base, head } = missingRangeFixture(t);
  f.git("update-index", "--skip-worktree", "pnpm-lock.yaml", "vendor/lib.ts");
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  rmSync(join(f.cwd, "vendor"), { recursive: true });
  rmSync(join(f.cwd, "c.ts"));
  assert.throws(() => changedFormatFiles(f.cwd, base, head), /ENOENT.*c\.ts/u);
  for (const result of runExplicitCli(f, base, head)) {
    const output = result.stdout + result.stderr;
    assert.equal(result.status, 2, output);
    assert.match(result.stderr, /"event":"ci_format_error"/u, output);
    assert.match(result.stderr, /c\.ts/u, output);
  }
});

for (const kind of ["directory", "symbolic link"]) {
  test(
    `explicit comparison rejects a tracked file replaced by a ${kind} unless Rstack excludes it`,
    { skip: kind === "symbolic link" && process.platform === "win32" },
    (t) => {
      const f = fixture(t);
      const names = ["probe.ts", "vendor/probe.ts"];
      const source = "const value = 2;\n";
      for (const name of names) f.write(name, "const value = 1;\n");
      const base = f.commit();
      for (const name of names) f.write(name, source);
      const head = f.commit();
      const outside = outsideDirectory(t);
      for (const name of names) {
        assert.equal(indexMode(f, name), "100644");
        const path = join(f.cwd, name);
        rmSync(path);
        if (kind === "directory") mkdirSync(path);
        else symlinkSync(join(outside, "b.ts"), path);
      }
      for (const result of runExplicitCli(f, base, head)) {
        assert.equal(result.status, 2, result.stdout + result.stderr);
        assert.equal(result.stdout, "", "no formatter batches were started");
        const error = JSON.parse(result.stderr);
        assert.equal(error.event, "ci_format_error");
        assert.match(error.message, /probe\.ts/u);
        assert.ok(error.message.includes(kind), error.message);
      }
      assert.equal(readFileSync(join(outside, "b.ts"), "utf8"), outsideSource);

      rmSync(join(f.cwd, "probe.ts"), { recursive: true });
      f.write("probe.ts", source);
      assert.deepEqual(changedFormatFiles(f.cwd, base, head), ["probe.ts"]);
      for (const result of runExplicitCli(f, base, head)) {
        assert.equal(result.status, 0, result.stdout + result.stderr);
        assert.match(result.stdout, /"candidates":1/u);
      }
    },
  );
}

for (const { name, skip, breakParent } of [
  {
    name: "ENOTDIR",
    skip: false,
    breakParent: (f) => {
      rmSync(join(f.cwd, "vendor"), { recursive: true });
      f.write("vendor", "not a directory\n");
    },
  },
  {
    name: "SYMLINK",
    skip: process.platform === "win32",
    breakParent: (f, t) => {
      const outside = outsideDirectory(t, "lib.ts");
      rmSync(join(f.cwd, "vendor"), { recursive: true });
      symlinkSync(outside, join(f.cwd, "vendor"));
    },
  },
  {
    name: "ELOOP",
    skip: process.platform === "win32",
    breakParent: (f) => {
      rmSync(join(f.cwd, "vendor"), { recursive: true });
      symlinkSync("vendor", join(f.cwd, "vendor"));
    },
  },
]) {
  test(
    `explicit comparison skips an excluded path whose parent raises ${name}`,
    { skip },
    (t) => {
      const { f, base, head } = missingRangeFixture(t);
      breakParent(f, t);
      assert.deepEqual(changedFormatFiles(f.cwd, base, head), [
        "c.ts",
        "kept.ts",
        "pnpm-lock.yaml",
      ]);
    },
  );
}

test("explicit comparison keeps a range-deleted path skipped beside a missing excluded path", (t) => {
  const f = fixture(t, false);
  const changedTypeScript = ["c.ts", "kept.ts", "vendor/lib.ts"];
  for (const name of changedTypeScript) f.write(name, "const value = 1;\n");
  f.write("pnpm-lock.yaml", "lockfileVersion: 1\n");
  f.write("old.ts", "const old = 1;\n");
  const base = f.commit();

  for (const name of changedTypeScript) f.write(name, "const value = 2;\n");
  f.write("pnpm-lock.yaml", "lockfileVersion: 2\n");
  rmSync(join(f.cwd, "old.ts"));
  const head = f.commit();
  f.git("update-index", "--skip-worktree", "vendor/lib.ts");
  rmSync(join(f.cwd, "vendor/lib.ts"));

  assert.deepEqual(
    f
      .git("diff", "--name-status", "--no-renames", base, head, "--")
      .split("\n"),
    [
      "M\tc.ts",
      "M\tkept.ts",
      "D\told.ts",
      "M\tpnpm-lock.yaml",
      "M\tvendor/lib.ts",
    ],
  );
  assert.equal(
    f.git("ls-files", "-t", "--", "old.ts", "vendor/lib.ts"),
    "S vendor/lib.ts",
  );
  assert.equal(existsSync(join(f.cwd, "vendor/lib.ts")), false);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), [
    "c.ts",
    "kept.ts",
    "pnpm-lock.yaml",
  ]);
});

test("explicit comparison with the Defer policy selects a missing path without probing", (t) => {
  const { f, base, head } = missingRangeFixture(t);
  f.git("update-index", "--skip-worktree", "pnpm-lock.yaml", "vendor/lib.ts");
  rmSync(join(f.cwd, "pnpm-lock.yaml"));
  rmSync(join(f.cwd, "vendor"), { recursive: true });
  rmSync(join(f.cwd, "c.ts"));
  assert.deepEqual(
    changedFormatFiles(
      f.cwd,
      base,
      head,
      false,
      NonUtf8Policy.Fail,
      UnavailablePathPolicy.Defer,
    ),
    ["c.ts", "kept.ts", "pnpm-lock.yaml", "vendor/lib.ts"],
  );
});

test("explicit comparison selects a range-deleted path that the validation index still tracks", (t) => {
  const f = fixture(t);
  f.write("kept.ts", "const kept = 1;\n");
  const base = f.commit();
  rmSync(join(f.cwd, "kept.ts"));
  const head = f.commit();
  // A merge-commit checkout can differ from `head`: check out `base` so the
  // index and working tree still hold the path the range deleted.
  f.git("checkout", "--quiet", "--detach", base);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), ["kept.ts"]);
});

test("explicit comparison ignores an untracked file for a path the range added", (t) => {
  const f = fixture(t);
  const base = f.base;
  f.write("added.ts", "const added = 1;\n");
  const head = f.commit();
  // The validation tree is `base`: the index does not track `added.ts`.
  f.git("checkout", "--quiet", "--detach", base);
  f.write("added.ts", "const   untracked = 2;\n");
  assert.ok(f.git("status", "--porcelain").includes("?? added.ts"));
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), []);
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), ["added.ts"]);
});

test("explicit comparison silently skips a range-deleted non-UTF-8 path re-created untracked", (t) => {
  const raw = latin1Name(".ts");
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  f.git("commit", "--quiet", "-m", "add the path that is deleted later");
  const base = f.git("rev-parse", "HEAD");
  rmSync(rawPath(f, raw));
  f.git("add", "--all");
  f.git("commit", "--quiet", "-m", "delete the path");
  const head = f.git("rev-parse", "HEAD");
  if (!writeRaw(f, raw) || !listsRaw(f, raw))
    return t.skip(unsupportedFileSystem);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), []);
  const result = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      base,
      "--head",
      head,
    ],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  const output = result.stdout + result.stderr;
  assert.equal(result.status, 0, output);
  assert.match(result.stdout, /"candidates":0/u, output);
  assert.doesNotMatch(output, /ci_format_error|not valid UTF-8/u, output);
});

test("--staged selection keeps reporting an index-only path", (t) => {
  const f = fixture(t);
  f.write("f.ts", "const value = 1;\n");
  f.commit();
  stageThenRevert(f, "f.ts", "const value = 1;\n", "const   value = 2;\n");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["f.ts"]);
});

test("CLI default local run selects an index-only path and format:check fails on unformatted bytes", (t) => {
  const f = fixture(t);
  f.write("f.ts", "const value = 1;\n");
  const head = f.commit();
  // The default local comparison needs an origin/main ref to find the merge base.
  f.git("update-ref", "refs/remotes/origin/main", head);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = () =>
    spawnSync(process.execPath, [script], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
  stageThenRevert(f, "f.ts", "const value = 1;\n", "const   value = 2;\n");
  // The formatter checks working-tree bytes, not the staged blob, so formatted
  // working-tree bytes pass even though the path is now selected.
  const formatted = run();
  assert.equal(formatted.status, 0, formatted.stdout + formatted.stderr);
  assert.match(formatted.stdout, /"candidates":1/u, formatted.stdout);
  assert.match(formatted.stdout, /"local":true/u, formatted.stdout);
  // Unformatted working-tree bytes in the same MM-selected path fail the check.
  f.write("f.ts", "const   value = 3;\n");
  const unformatted = run();
  assert.equal(unformatted.status, 1, unformatted.stdout + unformatted.stderr);
  assert.match(unformatted.stdout, /"candidates":1/u, unformatted.stdout);
});

// A checkout without symlink support (Windows without privileges, or
// `core.symlinks=false`) materializes a symlink the index records with mode
// 120000 as a regular file holding the link target. Build exactly that state
// without a native symlink, so the fixtures also run where symlinks need
// privileges. The placeholder is a parse error as TypeScript, so a selector that
// let it reach Rstack would fail the check and the write flow.
const SymlinkPlaceholder = "../target.ts";

function recordSymlink(f, name, placeholder = SymlinkPlaceholder) {
  f.git("config", "core.symlinks", "false");
  const blob = execFileSync("git", ["hash-object", "-w", "--stdin"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
    input: placeholder,
  }).trim();
  f.git("update-index", "--add", "--cacheinfo", `120000,${blob},${name}`);
  f.write(name, placeholder);
}

const indexMode = (f, name) =>
  f.git("ls-files", "--stage", "--", name).split(" ")[0];

test("every selector skips an index-recorded symlink checked out as a regular file", (t) => {
  const f = fixture(t);
  f.write("regular.ts", "const regular = 1;\n");
  recordSymlink(f, "linked.ts");
  recordSymlink(f, "dir/linked.md", "../README.md");
  // Windows rejects control characters such as a tab in file names, so the
  // tab-named placeholder cannot be written there; other platforms keep it.
  if (process.platform !== "win32") {
    recordSymlink(f, "tab\tname.json", "../x.json");
  }
  const head = f.commit();
  assert.equal(indexMode(f, "linked.ts"), "120000");
  assert.equal(indexMode(f, "regular.ts"), "100644");
  // Local edits and an explicit range that both cover the placeholders.
  f.write("regular.ts", "const regular = 2;\n");
  f.write("untracked.ts", "const untracked = 1;\n");
  const all = allFormatFiles(f.cwd);
  assert.ok(all.includes("regular.ts"), all.join(","));
  assert.ok(
    !all.some((name) => /linked|tab/u.test(name)),
    `all selection kept a symlink: ${all.join(",")}`,
  );
  assert.deepEqual(changedFormatFiles(f.cwd, f.base, head), ["regular.ts"]);
  assert.deepEqual(changedFormatFiles(f.cwd, f.base, head, true), [
    "regular.ts",
    "untracked.ts",
  ]);
  // Git keeps the recorded symlink type when `core.symlinks=false` re-adds the
  // placeholder, so the selection stays correct after `git add`.
  f.write("linked.ts", "../other.ts");
  f.git("add", "linked.ts");
  assert.equal(indexMode(f, "linked.ts"), "120000");
  assert.ok(!allFormatFiles(f.cwd).includes("linked.ts"));
});

test("every selector skips an index-recorded gitlink, whatever its worktree entry is", (t) => {
  for (const asDirectory of [false, true]) {
    const f = fixture(t);
    f.write("regular.ts", "const regular = 1;\n");
    f.git("add", "regular.ts");
    f.git("update-index", "--add", "--cacheinfo", `160000,${f.base},sub.ts`);
    f.git("commit", "-m", "record gitlink");
    const head = f.git("rev-parse", "HEAD");
    assert.equal(indexMode(f, "sub.ts"), "160000");
    // Restage the gitlink with an object different from the one HEAD records
    // (HEAD holds f.base) so `git diff --cached` lists it and the staged
    // selector's gitlink exemption is exercised, not bypassed by an index that
    // equals HEAD.
    f.git("update-index", "--cacheinfo", `160000,${head},sub.ts`);
    assert.match(
      f.git("diff", "--cached", "--name-only", "--diff-filter=ACMRT"),
      /^sub\.ts$/mu,
    );
    // The worktree entry is a regular file (the defect case) or a directory.
    if (asDirectory) {
      f.write("sub.ts/inner.ts", "const inner = 1;\n");
    } else {
      f.write("sub.ts", "const broken = ;\n");
    }
    f.write("regular.ts", "const regular = 2;\n");
    f.git("add", "regular.ts");
    const label = asDirectory ? "directory" : "regular file";
    const skipsGitlink = (names) =>
      !names.some((name) => name === "sub.ts" || name.startsWith("sub.ts/"));
    const all = allFormatFiles(f.cwd);
    assert.ok(all.includes("regular.ts"), `${label}: ${all.join(",")}`);
    assert.ok(skipsGitlink(all), `${label} --all: ${all.join(",")}`);
    const staged = stagedFormatFiles(f.cwd);
    assert.ok(skipsGitlink(staged), `${label} --staged: ${staged.join(",")}`);
    const local = changedFormatFiles(f.cwd, f.base, head, true);
    assert.ok(skipsGitlink(local), `${label} local: ${local.join(",")}`);
    const explicit = changedFormatFiles(f.cwd, f.base, head);
    assert.ok(
      skipsGitlink(explicit),
      `${label} explicit: ${explicit.join(",")}`,
    );
  }
});

test("--staged selection skips a recorded symlink, including before the first commit", (t) => {
  const f = fixture(t, false);
  f.write("regular.ts", "const   regular = 1;\n");
  recordSymlink(f, "linked.ts");
  recordSymlink(f, "gone.ts");
  rmSync(join(f.cwd, "gone.ts"));
  f.git("add", "regular.ts");
  // HEAD is unborn, and the missing placeholder of a recorded symlink does not
  // fail the selection that rejects other missing staged paths.
  assert.deepEqual(stagedFormatFiles(f.cwd), ["regular.ts"]);
});

test("--staged selection skips a path whose type changed to a recorded symlink", (t) => {
  const f = fixture(t);
  f.write("changed.ts", "const changed = 1;\n");
  f.write("kept.ts", "const kept = 1;\n");
  f.commit();
  recordSymlink(f, "changed.ts");
  f.write("kept.ts", "const   kept = 2;\n");
  f.git("add", "kept.ts");
  assert.match(
    f.git("diff", "--cached", "--raw", "--", "changed.ts"),
    /\sT\tchanged\.ts$/u,
  );
  assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.ts"]);
});

test("explicit comparisons use the validation index, not the comparison head", (t) => {
  const f = fixture(t);
  f.write("was-link.ts", "const was = 1;\n");
  f.write("now-link.ts", "const now = 1;\n");
  f.write("other.ts", "const other = 1;\n");
  const base = f.commit();
  // The comparison head records `was-link.ts` as a symlink and `now-link.ts`
  // as a regular file; the checked-out validation tree records the reverse.
  recordSymlink(f, "was-link.ts");
  f.write("now-link.ts", "const now = 2;\n");
  f.write("other.ts", "const other = 2;\n");
  f.git("add", "-A", ".");
  f.git("commit", "--quiet", "-m", "head");
  const head = f.git("rev-parse", "HEAD");
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), [
    "now-link.ts",
    "other.ts",
  ]);
  // Validation tree: swap the recorded types in the index only.
  f.git("rm", "--cached", "--quiet", "was-link.ts");
  f.write("was-link.ts", "const was = 3;\n");
  f.git("add", "was-link.ts");
  recordSymlink(f, "now-link.ts");
  assert.equal(indexMode(f, "was-link.ts"), "100644");
  assert.equal(indexMode(f, "now-link.ts"), "120000");
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), [
    "other.ts",
    "was-link.ts",
  ]);
});

test("local selection keeps untracked regular files and skips native symlinks", (t) => {
  const f = fixture(t);
  f.write("tracked.ts", "const tracked = 1;\n");
  const head = f.commit();
  recordSymlink(f, "linked.ts");
  f.write("untracked.ts", "const untracked = 1;\n");
  assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
    "untracked.ts",
  ]);
  if (process.platform !== "win32") {
    symlinkSync("tracked.ts", join(f.cwd, "native.ts"));
    assert.deepEqual(changedFormatFiles(f.cwd, head, head, true), [
      "untracked.ts",
    ]);
    f.git("add", "native.ts");
    assert.equal(indexMode(f, "native.ts"), "120000");
    assert.deepEqual(stagedFormatFiles(f.cwd), []);
  }
});

test("CLI selectors never hand a recorded symlink to Rstack and keep its bytes and mode", async (t) => {
  const f = fixture(t);
  f.write("regular.ts", "const regular = 1;\n");
  const head = f.commit();
  f.git("update-ref", "refs/remotes/origin/main", head);
  recordSymlink(f, "linked.ts");
  f.write("regular.ts", "const   regular = 2;\n");
  f.git("add", "regular.ts");
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (args, env = f.env) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    });
  const stageBefore = f.git("ls-files", "--stage");
  // The placeholder would be a parse error (status 2) if Rstack received it.
  const candidates = {
    "": 1,
    "--all": allFormatFiles(f.cwd).length,
    "--staged": 1,
  };
  assert.ok(!allFormatFiles(f.cwd).includes("linked.ts"));
  for (const args of [[], ["--all"], ["--staged"]]) {
    const result = run(args);
    const output = `${args.join(" ")}: ${result.stdout}${result.stderr}`;
    assert.match(
      result.stdout,
      new RegExp(`"candidates":${candidates[args.join(" ")]}[,}]`, "u"),
      output,
    );
    assert.equal(result.status, 1, output);
  }
  for (const args of [[], ["--all"], ["--staged"]]) {
    const result = run([...args, "--write"]);
    assert.equal(
      result.status,
      0,
      `${args.join(" ")}: ${result.stdout}${result.stderr}`,
    );
  }
  assert.equal(
    readFileSync(join(f.cwd, "linked.ts"), "utf8"),
    SymlinkPlaceholder,
  );
  assert.equal(
    readFileSync(join(f.cwd, "regular.ts"), "utf8"),
    "const regular = 2;\n",
  );
  assert.equal(indexMode(f, "linked.ts"), "120000");
  assert.equal(
    f.git("ls-files", "--stage", "--", "linked.ts"),
    stageBefore.split("\n").find((line) => line.endsWith("\tlinked.ts")),
  );
});

test("pre-commit leaves a recorded symlink placeholder and its index mode untouched", (t) => {
  const f = fixture(t, false);
  f.installHook();
  f.write("regular.ts", "const   regular = {answer:42}\n");
  recordSymlink(f, "linked.ts");
  f.git("add", "regular.ts");
  const linkedEntry = f.git("ls-files", "--stage", "--", "linked.ts");
  const result = spawnSync("git", ["commit", "--quiet", "-m", "initial"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout + result.stderr, /"candidates":1/u);
  assert.equal(
    f.git("show", "HEAD:regular.ts"),
    "const regular = { answer: 42 };",
  );
  assert.equal(
    f.git("ls-tree", "HEAD", "--", "linked.ts").split(" ")[0],
    "120000",
  );
  assert.equal(f.git("ls-files", "--stage", "--", "linked.ts"), linkedEntry);
  assert.equal(
    readFileSync(join(f.cwd, "linked.ts"), "utf8"),
    SymlinkPlaceholder,
  );
});

test("all-file selection skips unstaged deletions and retains existing files", async (t) => {
  const f = fixture(t);
  f.write("deleted.ts", "const deleted = 1;\n");
  f.write("retained.ts", "const retained = 1;\n");
  f.commit();
  rmSync(join(f.cwd, "deleted.ts"));
  const paths = allFormatFiles(f.cwd);
  assert.ok(!paths.includes("deleted.ts"));
  assert.ok(paths.includes("retained.ts"));
  assert.equal(await runFormatter(f.cwd, paths, "write"), 0);
  assert.equal(await runFormatter(f.cwd, paths), 0);
  assert.ok(f.git("status", "--porcelain").includes("D deleted.ts"));
});

// Leaves `conflict.ts` unmerged (index stages 1, 2 and 3) by merging two
// branches that change the same line. The merge exits non-zero by design.
function conflictedMerge(f) {
  f.write("conflict.ts", "const value = 0;\n");
  f.commit();
  const main = f.git("branch", "--show-current");
  f.git("switch", "--quiet", "-c", "side");
  f.write("conflict.ts", "const value = 1;\n");
  f.git("commit", "--quiet", "-am", "side");
  f.git("switch", "--quiet", main);
  f.write("conflict.ts", "const value = 2;\n");
  f.git("commit", "--quiet", "-am", "main");
  assert.throws(() => f.git("merge", "--quiet", "side"));
  assert.equal(
    f.git("ls-files", "--unmerged", "--", "conflict.ts").split("\n").length,
    3,
  );
}

// Uppercase and mixed-case spellings of supported extensions, next to the
// lowercase spelling of the same stem, to prove the spellings behave alike.
const caseVariants = ["notes.MD", "Component.TSX", "data.JSON", "mixed.Yml"];

// Two spellings of one stem. They are distinct files only on a case-sensitive
// filesystem; on a case-insensitive one (default macOS/APFS and Windows/NTFS
// volumes) they are the same file and cannot be staged as separate paths.
const caseCollidingVariants = ["Lower.MD", "lower.md"];

// Reports whether `directory` distinguishes names that differ only by letter
// case. The probe writes two such files into a fresh child directory, so the
// answer reflects the filesystem that holds `directory`, not the platform.
function isCaseSensitiveDirectory(directory) {
  const probe = mkdtempSync(join(directory, "case-probe-"));
  try {
    writeFileSync(join(probe, "probe.txt"), "lower\n");
    writeFileSync(join(probe, "PROBE.TXT"), "upper\n");
    return readdirSync(probe).length === 2;
  } finally {
    rmSync(probe, { recursive: true, force: true });
  }
}

test("the case-sensitivity probe reports the filesystem behavior and cleans up", (t) => {
  const parent = mkdtempSync(join(tmpdir(), "rstack-case-probe-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  const sensitive = isCaseSensitiveDirectory(parent);
  assert.equal(typeof sensitive, "boolean");
  assert.deepEqual(readdirSync(parent), []);
  // Compare the probe with an independent observation of the same directory:
  // create one file, then look it up by a differently cased name. Asserting a
  // concrete value from the platform name would fail on a case-insensitive
  // volume (for example a casefolded or mounted directory on Linux).
  writeFileSync(join(parent, "observed.txt"), "lower\n");
  const resolvesByOtherCase = existsSync(join(parent, "OBSERVED.TXT"));
  assert.equal(sensitive, !resolvesByOtherCase);
});

test("every selector selects supported extensions in any letter case", (t) => {
  const f = fixture(t);
  const head = f.base;
  // Write the colliding pair only where both spellings are distinct files.
  const names = isCaseSensitiveDirectory(f.parent)
    ? [...caseVariants, ...caseCollidingVariants]
    : [...caseVariants];
  for (const name of names) f.write(name, "# Case\n");
  f.write("UPPER.TXT", "still unsupported\n");
  f.git("add", "--", ...names, "UPPER.TXT");
  assert.deepEqual(stagedFormatFiles(f.cwd), [...names].sort());
  assert.deepEqual(
    changedFormatFiles(f.cwd, head, head, true),
    [...names].sort(),
  );
  const committed = f.commit();
  assert.deepEqual(
    changedFormatFiles(f.cwd, head, committed),
    [...names].sort(),
  );
  assert.deepEqual(
    changedFormatFiles(f.cwd, head, committed, true),
    [...names].sort(),
  );
  assert.deepEqual(
    allFormatFiles(f.cwd),
    [...names, "package.json", "rstack.config.ts"].sort(),
  );
});

test("case-insensitive selection still skips deleted paths and unsupported names", (t) => {
  const f = fixture(t);
  f.write("gone.MD", "# Gone\n");
  const base = f.commit();
  f.git("rm", "--quiet", "gone.MD");
  f.write("kept.MD", "# Kept\n");
  f.write("UPPER.TXT", "unsupported\n");
  f.git("add", "--", "kept.MD", "UPPER.TXT");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["kept.MD"]);
  assert.deepEqual(changedFormatFiles(f.cwd, base, base, true), ["kept.MD"]);
});

test("CLI selectors format an uppercase-extension file and leave excluded paths alone", async (t) => {
  const f = fixture(t);
  f.write("Notes.MD", "# Title\n\n*  item\n");
  f.write("vendor/Ignored.TS", "deliberately invalid {{{\n");
  const base = f.base;
  const head = f.commit();
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (args) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
  const explicit = run(["--base", base, "--head", head]);
  assert.equal(explicit.status, 1, explicit.stdout + explicit.stderr);
  assert.match(explicit.stdout, /"candidates":2,/u, explicit.stdout);
  assert.match(explicit.stderr + explicit.stdout, /Notes\.MD/u);
  const all = run(["--all"]);
  assert.equal(all.status, 1, all.stdout + all.stderr);
  assert.match(all.stderr + all.stdout, /Notes\.MD/u);
  const written = run(["--base", base, "--head", head, "--write"]);
  assert.equal(written.status, 0, written.stdout + written.stderr);
  assert.equal(
    readFileSync(join(f.cwd, "Notes.MD"), "utf8"),
    "# Title\n\n- item\n",
  );
  assert.equal(
    readFileSync(join(f.cwd, "vendor/Ignored.TS"), "utf8"),
    "deliberately invalid {{{\n",
  );
});

test("pre-commit hook formats and stages a staged uppercase-extension file", (t) => {
  const f = fixture(t);
  f.installHook();
  f.write("Notes.MD", "# Title\n\n*  item\n");
  f.write("Component.TSX", "const   value={answer:42}\n");
  f.git("add", "--", "Notes.MD", "Component.TSX");
  f.git("commit", "--quiet", "-m", "uppercase extensions");
  assert.equal(f.git("show", "HEAD:Notes.MD"), "# Title\n\n- item");
  assert.equal(
    f.git("show", "HEAD:Component.TSX"),
    "const value = { answer: 42 };",
  );
  assert.equal(f.git("diff", "--name-only"), "");
});

test("all-file selection returns an unmerged path once, in sorted order", (t) => {
  const f = fixture(t);
  f.write("zeta.ts", "const zeta = 1;\n");
  f.write("alpha.ts", "const alpha = 1;\n");
  f.write("notes.txt", "not formattable\n");
  conflictedMerge(f);
  const paths = allFormatFiles(f.cwd);
  assert.deepEqual(paths, [
    "alpha.ts",
    "conflict.ts",
    "package.json",
    "rstack.config.ts",
    "zeta.ts",
  ]);
  assert.deepEqual(paths, [...paths].sort());
  assert.equal(new Set(paths).size, paths.length);
});

test("all-file selection of a conflict-free index is unique and sorted", (t) => {
  const f = fixture(t);
  f.write("zeta.ts", "const zeta = 1;\n");
  f.write("alpha.ts", "const alpha = 1;\n");
  f.write("notes.txt", "not formattable\n");
  f.commit();
  const paths = allFormatFiles(f.cwd);
  assert.deepEqual(paths, [
    "alpha.ts",
    "package.json",
    "rstack.config.ts",
    "zeta.ts",
  ]);
});

test("CLI --all reports one candidate per distinct path after a conflicted merge", (t) => {
  const f = fixture(t);
  f.write("zeta.ts", "const zeta = 1;\n");
  conflictedMerge(f);
  // `git ls-files` repeats the unmerged path once per stage; count it once.
  const distinct = new Set(f.git("ls-files").split("\n").filter(Boolean)).size;
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/format-changed.mjs"), "--all"],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  const output = `${result.stdout}${result.stderr}`;
  // `.gitignore` is tracked but not a supported extension, so subtract it.
  const candidates = allFormatFiles(f.cwd).length;
  assert.equal(candidates, distinct - 1, output);
  assert.match(
    result.stdout,
    new RegExp(`"event":"ci_format".*"candidates":${candidates},`, "u"),
    output,
  );
  // The conflict markers are a parse error, which the formatter reports with
  // exit status 2. The fixture's unformatted package.json alone would exit 1,
  // so a plain non-zero check could not tell the two apart. The error wording
  // belongs to Rstack, so match only that the path is named with an error.
  assert.equal(result.status, 2, output);
  assert.match(result.stderr, /conflict\.ts: \w*Error/u, output);
});

test("Rstack owns exclusions and retains Markdown prose and embedded code", async (t) => {
  const f = fixture(t);
  const ignored = [
    "protos/delino/example/v1/example_pb.ts",
    "protos/delino/accounts/v1/credit_pb.ts",
    "vendor/code.ts",
    "data/fixtures/input.json",
    "data/testdata/input.json",
    "pnpm-lock.yaml",
    "guidance.generated.json",
    "output/dist/code.ts",
  ];
  for (const name of ignored) f.write(name, "deliberately invalid {{{\n");
  f.commit();
  assert.equal(await runFormatter(f.cwd, ignored), 0);
  assert.ok(
    ignored.every(
      (name) =>
        readFileSync(join(f.cwd, name), "utf8") ===
        "deliberately invalid {{{\n",
    ),
  );
  // The prose line must be longer than the formatter print width (80 columns)
  // so that proseWrap "always" would rewrap it. A shorter line fits on one line
  // under either setting and could not tell "preserve" from "always".
  const prose =
    "A long prose line that stays on this single line without being wrapped by formatting, even though it is much longer than the formatter print width of eighty columns.";
  assert.ok(prose.length > 100, `prose line is ${prose.length} characters`);
  const md = `# Guide\n\n${prose}\n\n\`\`\`js\nconst x={a:1}\n\`\`\`\n`;
  f.write("guide.md", md);
  assert.equal(await runFormatter(f.cwd, ["guide.md"]), 0);
  assert.equal(readFileSync(join(f.cwd, "guide.md"), "utf8"), md);
});

test("authored localization JSON remains eligible for formatting", async (t) => {
  const f = fixture(t);
  const name = "apps/example-chrome-extension/public/_locales/en/messages.json";
  const source = '{"title":{"message":"Browser context"}}\n';
  f.write(name, source);
  const head = f.commit();
  const paths = changedFormatFiles(f.cwd, f.base, head);
  assert.deepEqual(paths, [name]);
  assert.equal(await runFormatter(f.cwd, paths), 1);
  assert.equal(readFileSync(join(f.cwd, name), "utf8"), source);
  assert.equal(await runFormatter(f.cwd, paths, "write"), 0);
  assert.deepEqual(
    JSON.parse(readFileSync(join(f.cwd, name), "utf8")),
    JSON.parse(source),
  );
  assert.equal(await runFormatter(f.cwd, paths), 0);
});

test("CLI rejects incomplete comparisons and CI-wide formatting", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const env = { ...f.env, CI: "true" };
  for (const args of [
    [],
    ["--base", f.base],
    ["--all", "--base", f.base, "--head", f.base],
    ["--staged"],
  ]) {
    const result = spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    });
    assert.equal(result.status, 2);
    assert.match(result.stderr, /ci_format_error/);
  }
});

test("CLI rejects staged selection with other selection modes", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  for (const args of [["--all"], ["--base", f.base, "--head", f.base]]) {
    const result = spawnSync(process.execPath, [script, "--staged", ...args], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
    assert.equal(result.status, 2);
    assert.match(result.stderr, /Staged formatting requires local execution/);
  }
  const result = spawnSync(process.execPath, [script, "--staged"], {
    cwd: f.cwd,
    env: { ...f.env, TURBO_SCM_BASE: f.base, TURBO_SCM_HEAD: f.base },
    encoding: "utf8",
  });
  assert.equal(result.status, 2);
});

test("CLI rejects local --all combined with an explicit comparison", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const unformatted = "const value={answer:42}\n";
  f.write("unrelated.ts", unformatted);
  const head = f.commit();
  const run = (args, env) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    });
  const conflict =
    /All-file formatting requires local execution without a comparison/;
  const rejected = (result, label) => {
    assert.equal(
      result.status,
      2,
      `${label}: ${result.stdout}${result.stderr}`,
    );
    assert.match(result.stderr, /ci_format_error/, label);
    assert.match(result.stderr, conflict, label);
    assert.doesNotMatch(result.stdout, /"event":"ci_format"/, label);
  };
  for (const env of [f.env, { ...f.env, CI: "false" }]) {
    for (const args of [
      ["--all", "--base", f.base, "--head", head],
      ["--all", "--base", f.base],
      ["--all", "--head", f.base],
      ["--all", "--write", "--base", f.base, "--head", head],
    ])
      rejected(run(args, env), args.join(" "));
  }
  for (const [name, comparison] of [
    ["both", { TURBO_SCM_BASE: f.base, TURBO_SCM_HEAD: head }],
    ["base", { TURBO_SCM_BASE: f.base }],
    ["head", { TURBO_SCM_HEAD: head }],
  ])
    for (const args of [["--all"], ["--all", "--write"]])
      rejected(
        run(args, { ...f.env, ...comparison }),
        `${args.join(" ")} with TURBO_SCM_BASE/HEAD ${name}`,
      );
  assert.equal(
    readFileSync(join(f.cwd, "unrelated.ts"), "utf8"),
    unformatted,
    "a rejected --all --write run must not rewrite files",
  );
  // `--all` alone keeps the repository-wide selection.
  const all = run(["--all"], f.env);
  assert.equal(all.status, 1, `${all.stdout}${all.stderr}`);
  assert.match(all.stdout, /"base":null,"head":null/);
  assert.match(all.stdout, /"local":true/);
  assert.match(
    all.stdout,
    new RegExp(`"candidates":${allFormatFiles(f.cwd).length}[,}]`),
  );
});

test("CI is enabled unless unset, empty or an explicit false", () => {
  for (const value of [
    undefined,
    "",
    "  ",
    "false",
    "FALSE",
    "False",
    " false ",
  ])
    assert.equal(ciEnabled({ CI: value }), false, JSON.stringify(value));
  for (const value of ["true", "TRUE", "1", "0", "no", "falsey"])
    assert.equal(ciEnabled({ CI: value }), true, value);
  assert.equal(ciEnabled({}), false);
});

test("CLI treats an explicit false CI value as local staged execution", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  for (const ci of ["false", "FALSE", ""]) {
    const empty = spawnSync(process.execPath, [script, "--staged"], {
      cwd: f.cwd,
      env: { ...f.env, CI: ci },
      encoding: "utf8",
    });
    assert.equal(empty.status, 0, `${JSON.stringify(ci)}: ${empty.stderr}`);
    assert.match(empty.stdout, /"event":"ci_format_result"/);
    assert.doesNotMatch(empty.stderr, /ci_format_error/);
  }
  f.write("staged.ts", "const value={answer:42}\n");
  f.git("add", "staged.ts");
  const result = spawnSync(process.execPath, [script, "--staged", "--write"], {
    cwd: f.cwd,
    env: { ...f.env, CI: "false" },
    encoding: "utf8",
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /"candidates":1/);
  assert.equal(
    readFileSync(join(f.cwd, "staged.ts"), "utf8"),
    "const value = { answer: 42 };\n",
  );
});

test("CLI keeps staged rejections when CI is explicitly false", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const env = { ...f.env, CI: "false" };
  for (const args of [["--all"], ["--base", f.base, "--head", f.base]]) {
    const result = spawnSync(process.execPath, [script, "--staged", ...args], {
      cwd: f.cwd,
      env,
      encoding: "utf8",
    });
    assert.equal(result.status, 2);
    assert.match(result.stderr, /Staged formatting requires local execution/);
  }
  const result = spawnSync(process.execPath, [script, "--staged"], {
    cwd: f.cwd,
    env: { ...env, TURBO_SCM_BASE: f.base, TURBO_SCM_HEAD: f.base },
    encoding: "utf8",
  });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /Staged formatting requires local execution/);
});

test("CLI keeps CI restrictions for non-false CI values", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  for (const ci of ["true", "TRUE", "1", "0"]) {
    const env = { ...f.env, CI: ci };
    for (const [args, message] of [
      [["--staged"], /Staged formatting requires local execution/],
      [[], /CI formatting requires the planner comparison/],
      [["--all"], /CI formatting requires the planner comparison/],
      [
        ["--all", "--base", f.base, "--head", f.base],
        /CI formatting must use changed files/,
      ],
    ]) {
      const result = spawnSync(process.execPath, [script, ...args], {
        cwd: f.cwd,
        env,
        encoding: "utf8",
      });
      assert.equal(result.status, 2, `${ci} ${args.join(" ")}`);
      assert.match(result.stderr, message);
    }
  }
});

test("explicit false CI behaves exactly like unset CI for non-staged runs", (t) => {
  const f = fixture(t);
  const script = join(root, "scripts/ci/format-changed.mjs");
  // The default local run computes its base as the merge base of origin/main
  // and HEAD. Without an origin/main ref it fails identically with and without
  // CI=false, which makes the equality assertions vacuous. Commit a formatted
  // change ahead of the base and point origin/main at the base so the default
  // run reaches the real local selection.
  f.write("changed.ts", "const value = 1;\n");
  f.commit();
  f.git("update-ref", "refs/remotes/origin/main", f.base);
  for (const args of [["--all"], ["--base", f.base, "--head", f.base], []]) {
    const run = (env) =>
      spawnSync(process.execPath, [script, ...args], {
        cwd: f.cwd,
        env,
        encoding: "utf8",
      });
    const unset = run(f.env);
    const disabled = run({ ...f.env, CI: "false" });
    assert.equal(disabled.status, unset.status, args.join(" "));
    // Rstack reports wall-clock duration; separate runs need not take equal time.
    const normalizeTiming = (output) =>
      output.replace(/\b\d+(?:\.\d+)?(?:ms|s)\b/gu, "<duration>");
    assert.equal(
      normalizeTiming(disabled.stdout),
      normalizeTiming(unset.stdout),
      args.join(" "),
    );
    assert.equal(disabled.stderr, unset.stderr, args.join(" "));
    assert.doesNotMatch(disabled.stderr, /CI formatting/);
    if (args.length === 0) {
      // The default local run must succeed on the formatted file and select the
      // one file changed since the merge base, not fail on a missing base. The
      // reported base is the merge base, so it proves the base was computed.
      assert.equal(unset.status, 0, unset.stderr);
      const selection = JSON.parse(unset.stdout.split("\n")[0]);
      assert.equal(selection.event, "ci_format");
      assert.equal(selection.base, f.base);
      assert.equal(selection.local, true);
      assert.equal(selection.candidates, 1);
    }
  }
  const comparison = spawnSync(
    process.execPath,
    [script, "--base", f.base, "--head", f.base],
    { cwd: f.cwd, env: { ...f.env, CI: "false" }, encoding: "utf8" },
  );
  assert.equal(comparison.status, 0, comparison.stderr);
});

function assertNormalAllResult({ status, signal, error, stdout, stderr }) {
  const diagnostic = [
    `--all exited with status ${status}, signal ${signal}`,
    `Spawn error: ${error?.stack ?? error ?? "none"}`,
    `stdout:\n${stdout ?? ""}`,
    `stderr:\n${stderr ?? ""}`,
  ].join("\n");
  // Status 1 can report unrelated formatting differences in the fixture.
  assert.ok(status === 0 || status === 1, diagnostic);
  assert.doesNotMatch(
    `${stdout ?? ""}${stderr ?? ""}`,
    /ci_format_error/u,
    diagnostic,
  );
}

test("the --all result assertion rejects abnormal exits and formatter errors", () => {
  const result = { status: 0, signal: null, stdout: "", stderr: "" };
  assertNormalAllResult(result);
  assertNormalAllResult({ ...result, status: 1 });
  for (const status of [2, 143]) {
    assert.throws(() => assertNormalAllResult({ ...result, status }), {
      message: new RegExp(`status ${status}, signal null`, "u"),
    });
  }
  assert.throws(
    () => assertNormalAllResult({ ...result, status: null, signal: "SIGTERM" }),
    /status null, signal SIGTERM/u,
  );
  assert.throws(
    () =>
      assertNormalAllResult({
        ...result,
        status: null,
        error: new Error("spawn failed"),
        stdout: "captured stdout",
        stderr: "captured stderr",
      }),
    /Spawn error: Error: spawn failed[\s\S]*stdout:\ncaptured stdout\nstderr:\ncaptured stderr/u,
  );
  for (const stream of ["stdout", "stderr"]) {
    assert.throws(
      () => assertNormalAllResult({ ...result, [stream]: "ci_format_error" }),
      { message: new RegExp(`${stream}:\nci_format_error`, "u") },
    );
  }
});

// Parent-path breakage: a tracked `a/b.ts` whose parent `a` became a regular
// file (ENOTDIR), a self-referencing symlink (ELOOP) or a symlink to a
// directory outside the repository (SYMLINK). Git accepts all of them.
const brokenParents = [
  {
    name: "ENOTDIR",
    skip: false,
    // Node can report ENOENT when a Windows lookup encounters a file as a parent.
    stagedPattern:
      process.platform === "win32"
        ? /\((?:ENOENT|ENOTDIR)\).*a\/b\.ts\b/u
        : /\(ENOTDIR\).*a\/b\.ts\b/u,
    explicitPattern:
      process.platform === "win32"
        ? /^Error: (?:ENOENT|ENOTDIR):/u
        : /^Error: ENOTDIR:/u,
    breakParent: (f) => {
      rmSync(join(f.cwd, "a"), { recursive: true });
      f.write("a", "not a directory\n");
    },
  },
  {
    name: "ELOOP",
    skip: process.platform === "win32",
    stagedPattern: /ELOOP.*a\/b\.ts/u,
    explicitPattern: /ELOOP/u,
    breakParent: (f) => {
      rmSync(join(f.cwd, "a"), { recursive: true });
      symlinkSync("a", join(f.cwd, "a"));
    },
  },
  {
    name: "SYMLINK",
    skip: process.platform === "win32",
    stagedPattern:
      /a\/b\.ts.*parent directory resolves outside the repository through a symbolic link/u,
    explicitPattern:
      /parent directory of a\/b\.ts resolves outside the repository through a symbolic link/u,
    breakParent: (f, t) => {
      const outside = outsideDirectory(t);
      rmSync(join(f.cwd, "a"), { recursive: true });
      symlinkSync(outside, join(f.cwd, "a"));
      f.outsideFile = join(outside, "b.ts");
    },
  },
];

for (const {
  name,
  skip,
  stagedPattern,
  explicitPattern,
  breakParent,
} of brokenParents) {
  const setup = (t) => {
    const f = fixture(t);
    f.write("a/b.ts", "const value = 1;\n");
    const head = f.commit();
    f.write("a/b.ts", "const value = 2;\n");
    f.git("add", "a/b.ts");
    breakParent(f, t);
    return { f, head };
  };

  test(
    `unstaged selectors skip tracked paths whose parent raises ${name}; staged selection fails`,
    { skip },
    (t) => {
      const { f, head } = setup(t);
      assert.doesNotMatch(allFormatFiles(f.cwd).join("\n"), /^a\/b\.ts$/mu);
      assert.deepEqual(changedFormatFiles(f.cwd, f.base, head, true), []);
      // A staged blob that cannot be formatted must block the commit.
      assert.throws(() => stagedFormatFiles(f.cwd), stagedPattern);
    },
  );

  test(
    `non-local comparison still throws when a parent raises ${name}`,
    { skip },
    (t) => {
      const { f, head } = setup(t);
      assert.throws(
        () => changedFormatFiles(f.cwd, f.base, head),
        explicitPattern,
      );
    },
  );

  test(
    `--all does not crash and --staged --write exits 2 naming the path when a parent raises ${name}`,
    { skip },
    (t) => {
      const { f } = setup(t);
      const script = join(root, "scripts/ci/format-changed.mjs");
      const run = (args) =>
        spawnSync(process.execPath, [script, ...args], {
          cwd: f.cwd,
          env: f.env,
          encoding: "utf8",
        });
      assertNormalAllResult(run(["--all"]));
      const staged = run(["--staged", "--write"]);
      const stagedOutput = `--staged --write: ${staged.stdout}${staged.stderr}`;
      assert.equal(staged.status, 2, stagedOutput);
      assert.match(staged.stderr, /ci_format_error/u, stagedOutput);
      assert.match(staged.stderr, /a\/b\.ts/u, stagedOutput);
      assert.equal(
        staged.stderr.match(/"event":"ci_format_error"/gu).length,
        1,
        stagedOutput,
      );
      assert.match(staged.stderr, stagedPattern, stagedOutput);
      // A path behind a symlinked parent must never reach Rstack: the outside
      // file keeps its bytes through both the --all and the --staged runs.
      if (f.outsideFile) {
        assert.equal(readFileSync(f.outsideFile, "utf8"), outsideSource);
      }
    },
  );
}

// A parent directory replaced by a symlink is reported with a diagnostic that
// matches where the link points: a target inside the checkout names the
// symbolic-link parent, and a target outside the repository keeps the
// outside-repository wording (control). Neither strict mode writes through the
// link or touches the index.
for (const { name, pattern, forbidden, linkTarget } of [
  {
    name: "inside the checkout",
    pattern:
      /parent directory (?:of a\/b\.ts )?is a symbolic link to another path inside/u,
    forbidden: /outside the repository/u,
    linkTarget: (f) => {
      f.write("alias-target/b.ts", outsideSource);
      return { target: join(f.cwd, "alias-target"), file: "alias-target/b.ts" };
    },
  },
  {
    name: "outside the repository (control)",
    pattern:
      /parent directory (?:of a\/b\.ts )?resolves outside the repository/u,
    forbidden: /symbolic link to another path inside/u,
    linkTarget: (f, t) => {
      const outside = outsideDirectory(t);
      return { target: outside, file: join(outside, "b.ts"), absolute: true };
    },
  },
]) {
  test(
    `strict CLI modes name a symlinked parent that resolves ${name}`,
    { skip: process.platform === "win32" },
    (t) => {
      const f = fixture(t);
      f.write("a/b.ts", "const value = 1;\n");
      const head = f.commit();
      f.write("a/b.ts", "const value = 2;\n");
      f.git("add", "a/b.ts");
      const { target, file, absolute } = linkTarget(f, t);
      rmSync(join(f.cwd, "a"), { recursive: true });
      symlinkSync(target, join(f.cwd, "a"));
      const targetPath = absolute ? file : join(f.cwd, file);
      const targetBytes = readFileSync(targetPath, "utf8");
      const index = f.git("ls-files", "--stage");
      const script = join(root, "scripts/ci/format-changed.mjs");
      for (const args of [
        ["--staged", "--write"],
        ["--base", f.base, "--head", head],
      ]) {
        const result = spawnSync(process.execPath, [script, ...args], {
          cwd: f.cwd,
          env: f.env,
          encoding: "utf8",
        });
        const output = `${args.join(" ")}: ${result.stdout}${result.stderr}`;
        assert.equal(result.status, 2, output);
        assert.match(result.stderr, /ci_format_error/u, output);
        assert.match(result.stderr, /a\/b\.ts/u, output);
        assert.match(result.stderr, pattern, output);
        assert.doesNotMatch(result.stderr, forbidden, output);
        assert.equal(readFileSync(targetPath, "utf8"), targetBytes, output);
        assert.equal(f.git("ls-files", "--stage"), index, output);
      }
    },
  );
}

test(
  "assertInsideRepository reports a symlinked parent that resolves inside the checkout",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("alias-target/b.ts", "const value = 1;\n");
    symlinkSync(join(f.cwd, "alias-target"), join(f.cwd, "a"));
    assert.throws(() => assertInsideRepository(f.cwd, "a/b.ts"), {
      code: "ESYMLINKPARENT",
    });
  },
);

// A symlinked `start` argument is accepted because `git rev-parse
// --show-toplevel` returns the resolved root, so the selectors never hand the
// check a root with a symlink. The ancestor tolerance of the check itself is
// pinned by the two direct tests after this one.
test(
  "selectors keep a normal nested file when the repository is reached through a symlinked path",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("src/c.ts", "const value = 1;\n");
    const head = f.commit();
    f.write("src/c.ts", "const value = 2;\n");
    f.git("add", "src/c.ts");
    const links = mkdtempSync(join(tmpdir(), "rstack-format-rootlink-"));
    t.after(() => rmSync(links, { recursive: true, force: true }));
    const rootlink = join(links, "rootlink");
    symlinkSync(f.cwd, rootlink);
    assert.ok(allFormatFiles(rootlink).includes("src/c.ts"));
    assert.deepEqual(changedFormatFiles(rootlink, f.base, head), ["src/c.ts"]);
    assert.deepEqual(changedFormatFiles(rootlink, head, head, true), [
      "src/c.ts",
    ]);
    assert.deepEqual(stagedFormatFiles(rootlink), ["src/c.ts"]);
  },
);

test(
  "assertInsideRepository accepts a normal file when the root is a symlink",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("src/c.ts", "const value = 1;\n");
    f.commit();
    const links = mkdtempSync(join(tmpdir(), "rstack-format-rootlink-"));
    t.after(() => rmSync(links, { recursive: true, force: true }));
    const rootlink = join(links, "rootlink");
    symlinkSync(f.cwd, rootlink);
    assert.doesNotThrow(() => assertInsideRepository(rootlink, "src/c.ts"));
  },
);

test(
  "assertInsideRepository rejects a symlinked parent when the root is a symlink",
  { skip: process.platform === "win32" },
  (t) => {
    const f = fixture(t);
    f.write("src/c.ts", "const value = 1;\n");
    f.commit();
    const outside = outsideDirectory(t);
    symlinkSync(outside, join(f.cwd, "a"));
    const links = mkdtempSync(join(tmpdir(), "rstack-format-rootlink-"));
    t.after(() => rmSync(links, { recursive: true, force: true }));
    const rootlink = join(links, "rootlink");
    symlinkSync(f.cwd, rootlink);
    assert.throws(() => assertInsideRepository(rootlink, "a/b.ts"), {
      code: "EOUTSIDEREPO",
    });
  },
);

test(
  "selectors keep unrelated lstat errors fatal",
  { skip: process.platform === "win32" || process.getuid?.() === 0 },
  (t) => {
    const f = fixture(t);
    f.write("a/b.ts", "const value = 1;\n");
    const head = f.commit();
    f.git("add", "a/b.ts");
    chmodSync(join(f.cwd, "a"), 0o000);
    try {
      assert.throws(() => allFormatFiles(f.cwd), /EACCES/);
      assert.throws(
        () => changedFormatFiles(f.cwd, f.base, head, true),
        /EACCES/,
      );
    } finally {
      chmodSync(join(f.cwd, "a"), 0o755);
    }
  },
);

test("root package.json declares the ES module type used by rstack.config.ts", () => {
  // The fixtures write their own package.json, so they cannot show the Node
  // MODULE_TYPELESS_PACKAGE_JSON warning that a typeless root package causes.
  const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
  assert.equal(manifest.type, "module");
});

test("formatter CLI runs main through a symlinked script path", (t) => {
  const f = fixture(t);
  f.write("unformatted.ts", "const value={answer:42}\n");
  f.git("add", "unformatted.ts");
  const links = mkdtempSync(join(tmpdir(), "rstack-format-link-"));
  t.after(() => rmSync(links, { recursive: true, force: true }));
  symlinkSync(
    join(root, "scripts/ci"),
    join(links, "ci"),
    process.platform === "win32" ? "junction" : "dir",
  );
  for (const script of [
    join(root, "scripts/ci/format-changed.mjs"),
    join(links, "ci/format-changed.mjs"),
  ]) {
    const result = spawnSync(process.execPath, [script, "--staged"], {
      cwd: f.cwd,
      env: f.env,
      encoding: "utf8",
    });
    // The unformatted staged file makes check mode exit 1. A throw inside
    // main() exits 2 and prints an error record instead of the result record.
    assert.equal(
      result.status,
      1,
      `${script}\n${result.stdout}${result.stderr}`,
    );
    assert.match(result.stdout, /"event":"ci_format"/, script);
    assert.match(
      result.stdout,
      /"event":"ci_format_result","status":1/,
      script,
    );
    assert.doesNotMatch(result.stderr, /ci_format_error/, script);
  }
});

// Stand-in Rstack for process-boundary tests. Every invocation selects its
// behavior explicitly through STANDIN_MODE; an ambient STANDIN_EXIT (for
// example inherited from the developer's shell) never changes the behavior of a
// signal-mode run, and a missing or unknown mode fails loudly with status 97.
//   signal: record the batch, then stay alive until a termination signal is
//           forwarded or the test cleanup kills it. The only timer is a long
//           safety expiry that stops an orphaned stand-in; it records `marker`
//           so a test can tell that the child ran to the end.
//   exit:   record the batch and exit with STANDIN_EXIT.
// STANDIN_IGNORE_SIGNALS=1 makes signal mode record a signal but keep running,
// which models a child that never honors the forwarded signal.
// The signal handlers are installed before the batch is recorded: the test
// signals as soon as it sees batches.log, and a signal that arrived earlier
// would kill the stand-in by the default action without a signals.log entry.
const StandInMode = Object.freeze({ Exit: "exit", Signal: "signal" });
const StandInInvalidModeStatus = 97;
const StandInSafetyExpiryMs = 120_000;
const standIn = `// Test stand-in for the Rstack entry point.
const fs = require("node:fs");
const dir = process.env.STANDIN_DIR;
const mode = process.env.STANDIN_MODE;
if (mode !== ${JSON.stringify(StandInMode.Signal)} && mode !== ${JSON.stringify(StandInMode.Exit)}) {
  fs.appendFileSync(dir + "/errors.log", "invalid STANDIN_MODE: " + mode + "\\n");
  process.exit(${StandInInvalidModeStatus});
}
const ignoreSignals = process.env.STANDIN_IGNORE_SIGNALS === "1";
const probe = process.argv.indexOf("--stdin-filepath");
if (probe !== -1) {
  fs.appendFileSync(dir + "/probes.log", JSON.stringify({
    name: process.argv[probe + 1],
    input: fs.readFileSync(0, "utf8"),
  }) + "\\n");
}
for (const signal of ["SIGTERM", "SIGINT", "SIGHUP"])
  process.on(signal, () => {
    fs.appendFileSync(dir + "/signals.log", process.pid + " " + signal + "\\n");
    if (probe !== -1) {
      // Leave the child alive until the observer has checked the wrapper.
      setInterval(() => {
        if (fs.existsSync(dir + "/release-probe")) process.exit(17);
      }, 20);
      return;
    }
    if (!ignoreSignals) process.exit(0);
  });
fs.appendFileSync(dir + "/batches.log", process.pid + "\\n");
if (mode === ${JSON.stringify(StandInMode.Exit)})
  process.exit(Number(process.env.STANDIN_EXIT));
setTimeout(() => {
  fs.appendFileSync(dir + "/marker", process.pid + "\\n");
  process.exit(0);
}, ${StandInSafetyExpiryMs});
`;

// An isolated repository with its own copy of the script and a stand-in
// node_modules/rstack; the standard fixture symlinks the real node_modules.
function standInFixture(t, fileCount) {
  let reap;
  const f = fixture(t, false, process.env, null, () => reap?.());
  rmSync(join(f.cwd, "node_modules"), { recursive: true });
  f.write(
    "node_modules/rstack/package.json",
    '{"name":"rstack","version":"0.0.0","bin":{"rs":"./bin/rs.js"}}\n',
  );
  f.write("node_modules/rstack/bin/rs.js", standIn);
  writeFormatterScripts(f.write);
  for (let index = 0; index < fileCount; index += 1)
    f.write(`files/f${index}.ts`, `export const value${index} = 1;\n`);
  f.commit();
  const state = join(f.cwd, "state");
  mkdirSync(state);
  const lines = (name) => {
    try {
      return readFileSync(join(state, name), "utf8")
        .split("\n")
        .filter(Boolean);
    } catch {
      return [];
    }
  };
  return { f, state, lines, registerReaper: (cleanup) => (reap = cleanup) };
}

// Upper bounds for waits on a process the test started. A passing run never
// approaches them; they exist so a missing forwarded signal fails inside the
// test deadline instead of hanging.
const StandInDeadlineMs = Object.freeze({
  Poll: 20,
  Ready: 15_000,
  Reap: 15_000,
  Stop: 15_000,
});

// Rejects once `ms` has passed without `promise` settling.
function within(promise, ms, what) {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(
      () => reject(new Error(`Timed out waiting for ${what}`)),
      ms,
    );
  });
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer));
}

async function waitFor(predicate, what, ms = StandInDeadlineMs.Ready) {
  const deadline = Date.now() + ms;
  while (!predicate()) {
    if (Date.now() >= deadline) assert.fail(`Timed out waiting for ${what}`);
    await new Promise((done) => setTimeout(done, StandInDeadlineMs.Poll));
  }
}

// A zombie still answers `kill(pid, 0)`; Linux reports it as state Z, which
// counts as dead here because nothing can signal or reap it further. `readStat`
// replaces the /proc read for the fixture that covers its error codes.
function isAlive(pid, readStat = readFileSync) {
  try {
    process.kill(pid, 0);
  } catch (error) {
    return error.code !== "ESRCH";
  }
  try {
    const stat = readStat(`/proc/${pid}/stat`, "utf8");
    return (
      stat.slice(stat.lastIndexOf(")") + 2, stat.lastIndexOf(")") + 3) !== "Z"
    );
  } catch (error) {
    // The process can disappear between kill(pid, 0) and the /proc read: its
    // zombie is reaped by its new parent. The kernel reports that as ENOENT
    // when the open fails and as ESRCH when the task is gone by the read (about
    // half of the disappearances on a loaded host). Both mean it is dead.
    return (
      process.platform !== "linux" ||
      (error.code !== "ENOENT" && error.code !== "ESRCH")
    );
  }
}

test(
  "a process that disappears while its stat is read counts as dead",
  { skip: process.platform !== "linux" },
  () => {
    const failRead = (code) => () => {
      throw Object.assign(new Error(code), { code });
    };
    assert.equal(isAlive(process.pid, failRead("ENOENT")), false);
    assert.equal(isAlive(process.pid, failRead("ESRCH")), false);
    assert.equal(isAlive(process.pid, failRead("EACCES")), true);
    assert.equal(isAlive(process.pid), true);
  },
);

// The stand-in environment for one explicit mode. Every inherited STANDIN_*
// variable is dropped first, so only the variables a caller passes in `extra`
// reach the stand-in.
function standInEnv(f, state, mode, extra = {}) {
  const env = { ...f.env };
  for (const name of Object.keys(env))
    if (name.startsWith("STANDIN_")) delete env[name];
  return { ...env, ...extra, STANDIN_DIR: state, STANDIN_MODE: mode };
}

// Spawns the formatter against a stand-in fixture. The cleanup registered here
// kills the formatter and every stand-in pid recorded in batches.log, then
// waits (bounded) until all of them are gone; `reap()` runs the same cleanup on
// demand and is idempotent.
function startFormatter({ f, lines, registerReaper, args, env }) {
  const {
    child: parent,
    done: closed,
    reap: reapGroup,
  } = startProcessGroup(
    process.execPath,
    [join(f.cwd, "scripts/ci/format-changed.mjs"), ...args],
    { cwd: f.cwd, env },
  );
  parent.stdin.end();
  let reaped;
  const reap = () =>
    (reaped ??= (async () => {
      await within(
        reapGroup(),
        StandInDeadlineMs.Reap,
        "the formatter to be reaped",
      );
      for (const pid of lines("batches.log").map(Number))
        await waitFor(
          () => !isAlive(pid),
          `stand-in ${pid} to exit`,
          StandInDeadlineMs.Reap,
        );
    })());
  registerReaper(reap);
  return { parent, closed, reap };
}

// Starts a signal-mode run, waits for the first batch and returns the run plus
// the first stand-in pid. `extra` adds stand-in variables to the environment.
async function startReadyRun(t, kind, extra = {}) {
  // 120 tracked files plus the fixture files are more than two 50-path batches.
  const standInRun = standInFixture(t, 120);
  const { f, state, lines } = standInRun;
  let args = ["--all"];
  let env = standInEnv(f, state, StandInMode.Signal, extra);
  if (kind === RunKind.PathspecStaged) {
    // Stage a change for every file so the staged selection spans batches.
    for (let index = 0; index < 120; index += 1)
      f.write(`files/f${index}.ts`, `export const value${index} = 2;\n`);
    f.git("add", ".");
    const gitDir = join(f.cwd, f.git("rev-parse", "--git-dir"));
    const throwaway = join(gitDir, "next-index-1.lock");
    copyFileSync(join(gitDir, "index"), throwaway);
    args = ["--staged", "--write"];
    env = standInEnv(f, state, StandInMode.Signal, {
      ...extra,
      GIT_INDEX_FILE: throwaway,
    });
  }
  const run = startFormatter({ ...standInRun, args, env });
  await waitFor(() => lines("batches.log").length > 0, "the first batch");
  return { run, lines, child: Number(lines("batches.log")[0]) };
}

const RunKind = Object.freeze({
  Forwarded: "forwarded",
  PathspecStaged: "pathspec-staged",
});

const signalCases = [
  { signal: "SIGTERM", exitCode: 143 },
  { signal: "SIGINT", exitCode: 130 },
  { signal: "SIGHUP", exitCode: 129 },
];

// Signals the formatter and waits (bounded) for it to exit by itself.
async function stopWithSignal(run, signal) {
  run.parent.kill(signal);
  const result = await within(
    run.closed,
    StandInDeadlineMs.Stop,
    `the formatter to stop after ${signal}`,
  );
  assert.equal(run.parent.signalCode, null, "the parent must exit by itself");
  return result;
}

for (const { signal, exitCode } of signalCases) {
  test(
    `${signal} to the formatter is forwarded to the Rstack child and stops further batches`,
    { skip: process.platform === "win32" },
    async (t) => {
      const { run, lines, child } = await startReadyRun(t, RunKind.Forwarded);
      const { status, stderr } = await stopWithSignal(run, signal);
      assert.equal(status, exitCode);
      assert.deepEqual(lines("signals.log"), [`${child} ${signal}`]);
      assert.equal(isAlive(child), false, "the child must be dead");
      assert.equal(lines("batches.log").length, 1, "no further batch starts");
      assert.deepEqual(
        lines("marker"),
        [],
        "the child must not run to the end",
      );
      assert.match(
        stderr,
        new RegExp(`"event":"ci_format_signal","signal":"${signal}"`),
      );
    },
  );
}

// A pathspec commit (throwaway `next-index-*.lock` index) turns a failed check
// into the `ci_format_error` guidance and exit 2. A signal stop is no check
// verdict, so it must keep the 128+signal exit code and report no such error.
for (const { signal, exitCode } of signalCases) {
  test(
    `${signal} during a pathspec-commit staged run exits ${exitCode} without ci_format_error`,
    { skip: process.platform === "win32" },
    async (t) => {
      const { run, lines } = await startReadyRun(t, RunKind.PathspecStaged);
      const { status, stderr } = await stopWithSignal(run, signal);
      assert.equal(status, exitCode, stderr);
      assert.equal(lines("batches.log").length, 1, "no further batch starts");
      assert.match(
        stderr,
        new RegExp(`"event":"ci_format_signal","signal":"${signal}"`),
      );
      assert.doesNotMatch(stderr, /ci_format_error/u);
    },
  );
}

for (const selection of ["staged", "pathspec", "explicit"]) {
  for (const { signal, exitCode } of signalCases) {
    test(
      `${signal} cancels an exclusion probe during ${selection} selection`,
      { skip: process.platform === "win32" },
      async (t) => {
        const standInRun = standInFixture(t, 0);
        const { f, state, lines } = standInRun;
        const names = ["a-missing.ts", "b-missing.ts", "c-regular.ts"];
        const source = "const   value = 1;\n";
        for (const name of names) f.write(name, source);
        const base = f.git("rev-parse", "HEAD");
        let args = ["--staged", "--write"];
        if (selection === "explicit") {
          const head = f.commit();
          args = ["--base", base, "--head", head];
        } else {
          f.git("add", "--", ...names);
        }
        for (const name of names.slice(0, 2)) rmSync(join(f.cwd, name));

        const env = standInEnv(f, state, StandInMode.Signal);
        const index = join(f.cwd, ".git", "index");
        const throwaway = join(f.cwd, ".git", "next-index-1.lock");
        if (selection === "pathspec") {
          copyFileSync(index, throwaway);
          env.GIT_INDEX_FILE = throwaway;
        }
        const indexes = selection === "pathspec" ? [index, throwaway] : [index];
        const before = indexes.map((path) => readFileSync(path));
        const run = startFormatter({ ...standInRun, args, env });
        await waitFor(() => lines("batches.log").length > 0, "the probe");
        assert.deepEqual(lines("probes.log").map(JSON.parse), [
          { name: "./a-missing.ts", input: "\n\n\n" },
        ]);
        const child = Number(lines("batches.log")[0]);
        run.parent.kill(signal);
        await waitFor(() => lines("signals.log").length > 0, "signal receipt");
        assert.deepEqual(lines("signals.log"), [`${child} ${signal}`]);

        // A later signal must neither replace the first exit status nor emit
        // a second cancellation event while the first probe is still open.
        run.parent.kill(signal === "SIGTERM" ? "SIGINT" : "SIGTERM");
        await assert.rejects(
          within(run.closed, 150, "the formatter to stop"),
          /Timed out waiting for the formatter to stop/u,
        );
        assert.equal(isAlive(child), true);
        writeFileSync(join(state, "release-probe"), "");
        const { status, stdout, stderr } = await within(
          run.closed,
          StandInDeadlineMs.Stop,
          "the formatter to stop after the probe closes",
        );
        assert.equal(run.parent.signalCode, null);
        assert.equal(status, exitCode, stderr);
        assert.equal(stdout, "");
        assert.deepEqual(stderr.trim().split("\n").map(JSON.parse), [
          { event: "ci_format_signal", signal },
        ]);
        assert.equal(isAlive(child), false);
        assert.deepEqual(lines("batches.log"), [String(child)]);
        assert.deepEqual(
          indexes.map((path) => readFileSync(path)),
          before,
        );
        for (const name of names.slice(0, 2)) {
          assert.equal(existsSync(join(f.cwd, name)), false);
        }
        assert.equal(readFileSync(join(f.cwd, names[2]), "utf8"), source);
      },
    );
  }
}

// The stand-in used to exit on a fixed 5 s timer, so an observer that was slower
// than that found no live child, and an inherited STANDIN_EXIT ended the child
// at once. Signal mode must ignore both: the child stays alive past the old
// timer and is stopped only by the forwarded signal. One shared delay covers
// both signal test groups.
const ObserverDelayMs = 5500;
test(
  "signal-mode stand-ins outlive a slow observer and an inherited STANDIN_EXIT",
  { skip: process.platform === "win32" },
  async (t) => {
    const inherited = { STANDIN_EXIT: "1" };
    const runs = await Promise.all(
      Object.values(RunKind).map((kind) => startReadyRun(t, kind, inherited)),
    );
    await new Promise((done) => setTimeout(done, ObserverDelayMs));
    for (const { run, lines, child } of runs) {
      assert.equal(isAlive(child), true, "the child must still be alive");
      assert.equal(run.parent.exitCode, null, "the formatter must still run");
      assert.deepEqual(lines("marker"), []);
      assert.deepEqual(lines("signals.log"), []);
      assert.equal(lines("batches.log").length, 1);
      const { status } = await stopWithSignal(run, "SIGTERM");
      assert.equal(status, 143);
      assert.deepEqual(lines("signals.log"), [`${child} SIGTERM`]);
      assert.equal(isAlive(child), false, "the child must be dead");
    }
  },
);

test(
  "a child that ignores the forwarded signal fails the bounded wait and is reaped",
  { skip: process.platform === "win32" },
  async (t) => {
    const standInRun = standInFixture(t, 120);
    const { f, state, lines } = standInRun;
    const run = startFormatter({
      ...standInRun,
      args: ["--all"],
      env: standInEnv(f, state, StandInMode.Signal, {
        STANDIN_IGNORE_SIGNALS: "1",
      }),
    });
    await waitFor(() => lines("batches.log").length > 0, "the first batch");
    const child = Number(lines("batches.log")[0]);
    run.parent.kill("SIGTERM");
    await waitFor(
      () => lines("signals.log").length > 0,
      "the child to record the forwarded signal",
    );
    // The child never exits, so the formatter keeps waiting for it; a short
    // bound is enough because no outcome other than the timeout is possible.
    await assert.rejects(
      within(run.closed, 250, "the formatter to stop"),
      /Timed out waiting for the formatter to stop/u,
    );
    assert.equal(isAlive(child), true);
    assert.equal(run.parent.exitCode, null);
    await run.reap();
    assert.equal(isAlive(child), false, "the child must be reaped");
    assert.equal(run.parent.signalCode, "SIGKILL");
  },
);

test("a stand-in without an explicit mode fails instead of guessing one", async (t) => {
  const { f, state, lines } = standInFixture(t, 3);
  const env = standInEnv(f, state, StandInMode.Exit, { STANDIN_EXIT: "0" });
  delete env.STANDIN_MODE;
  const result = spawnSync(
    process.execPath,
    [join(f.cwd, "scripts/ci/format-changed.mjs"), "--all"],
    { cwd: f.cwd, env, encoding: "utf8" },
  );
  assert.equal(result.status, StandInInvalidModeStatus, result.stderr);
  assert.deepEqual(lines("batches.log"), []);
  assert.match(lines("errors.log").join("\n"), /invalid STANDIN_MODE/u);
});

test("a pathspec-commit staged run still exits 2 with guidance when a check fails", async (t) => {
  const { f, state } = standInFixture(t, 3);
  for (let index = 0; index < 3; index += 1)
    f.write(`files/f${index}.ts`, `export const value${index} = 2;\n`);
  f.git("add", ".");
  const gitDir = join(f.cwd, f.git("rev-parse", "--git-dir"));
  const throwaway = join(gitDir, "next-index-1.lock");
  copyFileSync(join(gitDir, "index"), throwaway);
  const result = spawnSync(
    process.execPath,
    [join(f.cwd, "scripts/ci/format-changed.mjs"), "--staged", "--write"],
    {
      cwd: f.cwd,
      env: standInEnv(f, state, StandInMode.Exit, {
        GIT_INDEX_FILE: throwaway,
        STANDIN_EXIT: "1",
      }),
      encoding: "utf8",
    },
  );
  assert.equal(result.status, 2, result.stderr);
  assert.match(result.stderr, /"event":"ci_format_error"/u);
  assert.match(result.stderr, /git commit <path> cannot be formatted/u);
  assert.doesNotMatch(result.stderr, /ci_format_signal/u);
});

for (const status of [0, 1, 2]) {
  test(`formatter exits ${status} when every Rstack batch exits ${status}`, async (t) => {
    const { f, state, lines } = standInFixture(t, 60);
    const result = spawnSync(
      process.execPath,
      [join(f.cwd, "scripts/ci/format-changed.mjs"), "--all"],
      {
        cwd: f.cwd,
        env: standInEnv(f, state, StandInMode.Exit, {
          STANDIN_EXIT: String(status),
        }),
        encoding: "utf8",
      },
    );
    assert.equal(result.status, status, result.stderr);
    assert.ok(lines("batches.log").length > 1, "every batch runs");
    assert.match(result.stdout, new RegExp(`"status":${status}`));
  });
}

// Pathspec commits run the hook against Git's throwaway `next-index-*.lock`
// index, so the hook must refuse to format there instead of staging a fix that
// Git then discards. These fixtures drive the real Lefthook hook.
const Unformatted = "const a={x:2}\n";
const Formatted = "const a = { x: 2 };";

// A fixture whose hook files are committed, so status output only lists the
// files a scenario creates.
function hookedFixture(t) {
  const f = fixture(t);
  f.installHook();
  f.git("add", ".");
  f.git("commit", "--quiet", "-m", "hook files");
  return f;
}

function runCommit(f, ...args) {
  return spawnSync("git", ["commit", "--quiet", ...args], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
}

function runCommitIn(cwd, env, ...args) {
  return spawnSync("git", ["commit", "--quiet", ...args], {
    cwd,
    env,
    encoding: "utf8",
  });
}

function assertNoHookLeftovers(f) {
  assert.equal(f.git("stash", "list"), "");
  const info = join(f.cwd, f.git("rev-parse", "--git-path", "info"));
  assert.deepEqual(
    readdirSync(info).filter((name) => name.endsWith(".patch")),
    [],
  );
}

test("isThrowawayIndex matches only Git's pathspec-commit temporary index", () => {
  for (const GIT_INDEX_FILE of [
    undefined,
    "",
    ".git/index",
    "/x/.git/index",
    "/x/.git/index.lock",
    ".git/index.lock",
    "/x/.git/worktrees/w/index",
    "/x/.git/worktrees/w/index.lock",
    "C:\\x\\.git\\index",
  ])
    assert.equal(isThrowawayIndex({ GIT_INDEX_FILE }), false, GIT_INDEX_FILE);
  for (const GIT_INDEX_FILE of [
    "/x/.git/next-index-91305.lock",
    ".git/next-index-1263.lock",
    "/x/.git/worktrees/w/next-index-7.lock",
    "C:\\x\\.git\\next-index-7.lock",
  ])
    assert.equal(isThrowawayIndex({ GIT_INDEX_FILE }), true, GIT_INDEX_FILE);
});

test("pre-commit refuses a pathspec commit that needs formatting and recovers through add plus commit", (t) => {
  const f = hookedFixture(t);
  f.write("a.ts", Unformatted);
  f.write("b.ts", "const b={y:1}\n");
  f.git("add", "a.ts", "b.ts");
  const head = f.git("rev-parse", "HEAD");
  const result = runCommit(f, "-m", "pathspec", "--", "a.ts");
  const output = result.stdout + result.stderr;
  assert.notEqual(result.status, 0, output);
  assert.match(output, /ci_format_error/);
  assert.match(output, /git commit <path> cannot be formatted/);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.equal(readBlob(f, ":a.ts"), Unformatted);
  assert.equal(readFileSync(join(f.cwd, "a.ts"), "utf8"), Unformatted);
  assert.equal(f.git("status", "--porcelain"), "A  a.ts\nA  b.ts");
  assertNoHookLeftovers(f);
  f.git("add", "--", "a.ts", "b.ts");
  f.git("commit", "--quiet", "-m", "recovered");
  assert.equal(f.git("show", "HEAD:a.ts"), Formatted);
  assert.equal(f.git("show", "HEAD:b.ts"), "const b = { y: 1 };");
  assert.equal(f.git("status", "--porcelain"), "");
});

test("pre-commit refuses a pathspec commit with a parser error", (t) => {
  const f = hookedFixture(t);
  f.write("broken.ts", "const broken = ;\n");
  f.git("add", "broken.ts");
  const head = f.git("rev-parse", "HEAD");
  const result = runCommit(f, "-m", "pathspec", "--", "broken.ts");
  const output = result.stdout + result.stderr;
  assert.notEqual(result.status, 0, output);
  assert.equal(f.git("rev-parse", "--verify", "HEAD"), head);
  assert.equal(f.git("status", "--porcelain"), "A  broken.ts");
  assert.match(output, /"event":"ci_format_error"/u);
  assert.match(output, /a staged file cannot be parsed/u);
  assert.match(
    output,
    /run `git add` on them and run a plain `git commit` without a path/u,
  );
});

test("pre-commit lets a pathspec commit of formatted content through", (t) => {
  const f = hookedFixture(t);
  f.write("c.ts", "const c = { x: 1 };\n");
  f.git("add", "c.ts");
  const result = runCommit(f, "-m", "pathspec formatted", "--", "c.ts");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(f.git("show", "HEAD:c.ts"), "const c = { x: 1 };");
  assert.equal(f.git("status", "--porcelain"), "");
});

test("pre-commit still formats git commit -a and keeps the index clean", (t) => {
  const f = hookedFixture(t);
  f.write("a.ts", "const a = { x: 1 };\n");
  f.git("add", "a.ts");
  f.git("commit", "--quiet", "-m", "formatted base");
  f.write("a.ts", Unformatted);
  const result = runCommit(f, "-a", "-m", "all");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(f.git("show", "HEAD:a.ts"), Formatted);
  assert.equal(f.git("show", ":a.ts"), Formatted);
  assert.equal(f.git("status", "--porcelain"), "");
});

test("pre-commit still formats git commit -i and keeps the index clean", (t) => {
  const f = hookedFixture(t);
  f.write("a.ts", "const a = { x: 1 };\n");
  f.git("add", "a.ts");
  f.git("commit", "--quiet", "-m", "formatted base");
  f.write("a.ts", Unformatted);
  f.git("add", "a.ts");
  const result = runCommit(f, "-i", "-m", "include", "--", "a.ts");
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(f.git("show", "HEAD:a.ts"), Formatted);
  assert.equal(f.git("show", ":a.ts"), Formatted);
  assert.equal(f.git("status", "--porcelain"), "");
});

test("pre-commit refuses git commit --only and leaves the staged state untouched", (t) => {
  const f = hookedFixture(t);
  f.write("a.ts", "const a = { x: 1 };\n");
  f.git("add", "a.ts");
  f.git("commit", "--quiet", "-m", "formatted base");
  f.write("a.ts", Unformatted);
  const head = f.git("rev-parse", "HEAD");
  const result = runCommit(f, "--only", "-m", "only", "a.ts");
  assert.notEqual(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout + result.stderr, /ci_format_error/);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.equal(readFileSync(join(f.cwd, "a.ts"), "utf8"), Unformatted);
  assert.equal(f.git("status", "--porcelain"), "M a.ts");
  assertNoHookLeftovers(f);
});

test("pre-commit refuses git commit --amend with a path and keeps the amended commit", (t) => {
  const f = hookedFixture(t);
  f.write("a.ts", "const a = { x: 1 };\n");
  f.git("add", "a.ts");
  f.git("commit", "--quiet", "-m", "formatted");
  const head = f.git("rev-parse", "HEAD");
  f.write("a.ts", Unformatted);
  const result = runCommit(f, "--amend", "--no-edit", "--", "a.ts");
  assert.notEqual(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout + result.stderr, /ci_format_error/);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.equal(f.git("show", "HEAD:a.ts"), "const a = { x: 1 };");
  assert.equal(readFileSync(join(f.cwd, "a.ts"), "utf8"), Unformatted);
  assert.equal(f.git("status", "--porcelain"), "M a.ts");
  assertNoHookLeftovers(f);
});

test("pre-commit formats plain commits from a linked worktree", (t) => {
  const f = hookedFixture(t);
  const linked = join(f.cwd, "..", `${f.cwd.split(/[\\/]/u).pop()}-linked`);
  t.after(() => rmSync(linked, { recursive: true, force: true }));
  f.git("worktree", "add", "--quiet", "-b", "linked", linked);
  symlinkSync(
    join(root, "node_modules"),
    join(linked, "node_modules"),
    process.platform === "win32" ? "junction" : "dir",
  );
  writeFileSync(join(linked, "a.ts"), Unformatted);
  const git = (...args) =>
    execFileSync("git", args, {
      cwd: linked,
      env: f.env,
      encoding: "utf8",
    }).trim();
  git("add", "a.ts");
  const plain = runCommitIn(linked, f.env, "-m", "linked");
  assert.equal(plain.status, 0, plain.stdout + plain.stderr);
  assert.equal(git("show", "HEAD:a.ts"), Formatted);
  assert.equal(git("show", ":a.ts"), Formatted);
  assert.equal(git("status", "--porcelain"), "");
  // A pathspec commit in the linked worktree is refused the same way.
  writeFileSync(join(linked, "d.ts"), "const d={z:3}\n");
  git("add", "d.ts");
  const head = git("rev-parse", "HEAD");
  const refused = runCommitIn(linked, f.env, "-m", "linked path", "--", "d.ts");
  assert.notEqual(refused.status, 0, refused.stdout + refused.stderr);
  assert.equal(git("rev-parse", "HEAD"), head);
  assert.equal(git("status", "--porcelain"), "A  d.ts");
});

// Selection must depend on the repository, never on the directory the script
// is started from. `git diff` prints repository-root-relative paths while
// `git ls-files` prints paths relative to, and limited to, its working
// directory; a selector that mixed the two returned an empty or partial list
// from a subdirectory.
const subdirectoryFiles = {
  "apps/web/page.ts": "const   page = 1;\n",
  "docs/guide.md": "# Guide\n\n*  item\n",
  "scripts/tool.ts": "const   tool = 1;\n",
  "packages/ui/data.JSON": '{"a":1}\n',
};
const subdirectories = ["scripts", "apps/web", "docs"];

function subdirectoryFixture(t) {
  const f = fixture(t);
  for (const [name, text] of Object.entries(subdirectoryFiles)) {
    f.write(name, text);
  }
  return f;
}

test("every selector returns the same repository-wide files from a subdirectory", (t) => {
  const f = subdirectoryFixture(t);
  const names = Object.keys(subdirectoryFiles).sort();
  f.git("add", "--", ...names);
  const staged = stagedFormatFiles(f.cwd);
  assert.deepEqual(staged, names);
  const base = f.base;
  const head = f.commit();
  f.write("docs/guide.md", "# Guide\n\n*  changed\n");
  f.write("untracked/new.ts", "const   fresh = 1;\n");
  const all = allFormatFiles(f.cwd);
  assert.ok(all.includes("apps/web/page.ts"), all.join(","));
  const explicit = changedFormatFiles(f.cwd, base, head);
  assert.deepEqual(explicit, names);
  const local = changedFormatFiles(f.cwd, head, head, true);
  assert.deepEqual(local, ["docs/guide.md", "untracked/new.ts"]);
  for (const sub of subdirectories) {
    const dir = join(f.cwd, sub);
    assert.deepEqual(allFormatFiles(dir), all, `--all from ${sub}`);
    assert.deepEqual(
      changedFormatFiles(dir, base, head),
      explicit,
      `explicit comparison from ${sub}`,
    );
    assert.deepEqual(
      changedFormatFiles(dir, head, head, true),
      local,
      `local selection from ${sub}`,
    );
  }
});

test("staged selection from a subdirectory matches the root, including the missing-path failure", (t) => {
  const f = subdirectoryFixture(t);
  const names = Object.keys(subdirectoryFiles).sort();
  f.git("add", "--", ...names);
  for (const sub of subdirectories) {
    assert.deepEqual(stagedFormatFiles(join(f.cwd, sub)), names, sub);
  }
  // The missing-path check resolves against the root, so a path that is really
  // absent still fails and a path that exists no longer fails from a subdirectory.
  rmSync(join(f.cwd, "docs/guide.md"));
  for (const dir of [f.cwd, join(f.cwd, "scripts")]) {
    assert.throws(
      () => stagedFormatFiles(dir),
      /missing from the working tree.*docs\/guide\.md/u,
    );
  }
});

test("symlink and exclusion handling is unchanged when run from a subdirectory", (t) => {
  const f = fixture(t);
  f.write("scripts/regular.ts", "const regular = 1;\n");
  f.write("vendor/code.ts", "const   vendored = 1;\n");
  recordSymlink(f, "apps/linked.ts");
  recordSymlink(f, "scripts/linked.md", "../README.md");
  const head = f.commit();
  const dir = join(f.cwd, "scripts");
  assert.ok(!allFormatFiles(dir).some((name) => /linked/u.test(name)));
  assert.deepEqual(
    changedFormatFiles(dir, f.base, head),
    changedFormatFiles(f.cwd, f.base, head),
  );
  assert.ok(
    !changedFormatFiles(dir, f.base, head).some((n) => /linked/u.test(n)),
  );
  // A staged excluded path missing from the worktree is skipped by the
  // exclusion probe, which must also run at the repository root.
  f.write("vendor/code.ts", "const   vendored = 2;\n");
  f.git("add", "--", "vendor/code.ts");
  rmSync(join(f.cwd, "vendor/code.ts"));
  assert.deepEqual(stagedFormatFiles(dir), []);
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
});

test("runFormatter started in a subdirectory formats repository-root-relative paths", async (t) => {
  const f = subdirectoryFixture(t);
  const dir = join(f.cwd, "scripts");
  const paths = ["apps/web/page.ts", "docs/guide.md"];
  assert.equal(await runFormatter(dir, paths), 1);
  assert.equal(await runFormatter(dir, paths, "write"), 0);
  assert.equal(
    readFileSync(join(f.cwd, "apps/web/page.ts"), "utf8"),
    "const page = 1;\n",
  );
  assert.equal(
    readFileSync(join(f.cwd, "docs/guide.md"), "utf8"),
    "# Guide\n\n- item\n",
  );
  assert.equal(await runFormatter(dir, paths), 0);
});

test("CLI selects the same files and exit status from a subdirectory as from the root", (t) => {
  const f = subdirectoryFixture(t);
  const names = Object.keys(subdirectoryFiles).sort();
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (cwd, args) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd,
      env: f.env,
      encoding: "utf8",
    });
  // Reduces a run to what must not depend on the invoking directory.
  const outcome = (result) => {
    const record = JSON.parse(
      result.stdout.split("\n").find((line) => line.includes('"ci_format"')),
    );
    return {
      status: result.status,
      candidates: record.candidates,
      base: record.base,
      head: record.head,
      staged: record.staged,
      local: record.local,
    };
  };
  const base = f.base;
  f.git("add", "--", ...names);
  const modes = [["--staged"]];
  const head = f.commit();
  modes.push(["--base", base, "--head", head], ["--all"], []);
  f.write("untracked/new.ts", "const   fresh = 1;\n");
  for (const args of modes) {
    // The default local run needs origin/main; point it at the base commit.
    if (args.length === 0)
      f.git("update-ref", "refs/remotes/origin/main", base);
    if (args[0] === "--staged") {
      f.write("staged/one.ts", "const   one = 1;\n");
      f.git("add", "--", "staged/one.ts");
    }
    const expected = outcome(run(f.cwd, args));
    assert.ok(expected.candidates > 0, JSON.stringify([args, expected]));
    assert.equal(expected.status, 1, JSON.stringify([args, expected]));
    for (const sub of subdirectories) {
      const result = run(join(f.cwd, sub), args);
      assert.deepEqual(
        outcome(result),
        expected,
        `${args.join(" ")} from ${sub}\n${result.stdout}${result.stderr}`,
      );
    }
    if (args[0] === "--staged")
      f.git("reset", "--quiet", "--", "staged/one.ts");
  }
});

test("CLI --write from a subdirectory formats files outside that subdirectory", (t) => {
  const f = subdirectoryFixture(t);
  const base = f.base;
  const head = f.commit();
  const result = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      base,
      "--head",
      head,
      "--write",
    ],
    { cwd: join(f.cwd, "scripts"), env: f.env, encoding: "utf8" },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /"candidates":4,/u, result.stdout);
  assert.equal(
    readFileSync(join(f.cwd, "apps/web/page.ts"), "utf8"),
    "const page = 1;\n",
  );
  assert.equal(
    readFileSync(join(f.cwd, "docs/guide.md"), "utf8"),
    "# Guide\n\n- item\n",
  );
});

// Lefthook runs `node scripts/ci/format-changed.mjs --staged --write` from the
// repository root, so the script never starts in the directory where
// `git commit` was invoked. This test therefore verifies hook routing for a
// commit started in a subdirectory, not the script's own independence from its
// invoking directory. That independence is covered by the subdirectory tests
// above that call the selectors, runFormatter and the CLI directly from a
// subdirectory.
test("pre-commit hook formats staged files when git commit starts in a subdirectory", (t) => {
  const f = subdirectoryFixture(t);
  f.installHook();
  f.git("add", "--", "apps/web/page.ts", "docs/guide.md", "scripts/tool.ts");
  execFileSync("git", ["commit", "--quiet", "-m", "from subdirectory"], {
    cwd: join(f.cwd, "scripts"),
    env: f.env,
    encoding: "utf8",
  });
  assert.equal(f.git("show", "HEAD:apps/web/page.ts"), "const page = 1;");
  assert.equal(f.git("show", "HEAD:docs/guide.md"), "# Guide\n\n- item");
  assert.equal(f.git("show", "HEAD:scripts/tool.ts"), "const tool = 1;");
});

// `git rev-parse --show-toplevel` ends its output with one newline that is not
// part of the path. A checkout directory whose own name ends in whitespace must
// survive that newline removal; trimming all whitespace pointed every selector
// at a nonexistent directory (`spawnSync git ENOENT`).
const trailingSpaceDirectory = "checkout ";

// Creates `path` and reports whether the host kept its exact name. Windows
// strips or rejects a trailing space; only this capability result may skip the
// tests, so any other setup error still fails them.
function createExactDirectory(
  path,
  {
    mkdir = mkdirSync,
    readdir = readdirSync,
    stat = statSync,
    spawn = spawnSync,
  } = {},
) {
  try {
    mkdir(path);
  } catch (error) {
    if (process.platform === "win32") return false;
    throw error;
  }
  if (!readdir(dirname(path)).includes(basename(path))) return false;
  try {
    stat(path);
  } catch {
    return false;
  }
  // Windows can create and list `checkout ` (Node uses extended-length paths),
  // but CreateProcess normalizes a working directory and strips the trailing
  // space, so no child process can start there; probe with a real spawn (a
  // realpath check would not catch it).
  return spawn(process.execPath, ["-e", ""], { cwd: path }).error === undefined;
}

function trailingSpaceFixture(
  t,
  { directory = {}, parentEnv = process.env } = {},
) {
  const f = fixture(
    t,
    true,
    parentEnv,
    trailingSpaceDirectory,
    undefined,
    (path) => createExactDirectory(path, directory),
  );
  if (f === null) return null;
  for (const [name, text] of Object.entries(subdirectoryFiles)) {
    f.write(name, text);
  }
  return f;
}

test("an unsupported exact directory result skips the trailing-space fixture", (t) => {
  const stripped = trailingSpaceFixture(t, {
    directory: { mkdir() {}, readdir: () => ["checkout"] },
  });
  assert.equal(stripped, null);
  const unreadable = trailingSpaceFixture(t, {
    directory: {
      mkdir() {},
      readdir: () => [trailingSpaceDirectory],
      stat() {
        throw new Error("ENOENT");
      },
    },
  });
  assert.equal(unreadable, null);
  const unspawnable = trailingSpaceFixture(t, {
    directory: {
      mkdir() {},
      readdir: () => [trailingSpaceDirectory],
      stat() {},
      spawn: () => ({ error: new Error("spawn ENOENT") }),
    },
  });
  assert.equal(unspawnable, null);
});

test("a setup failure after a supported exact directory propagates", (t) => {
  // The probe reports support but never creates the directory, so the first
  // git step fails with ENOENT. That later error must not be skipped.
  assert.throws(
    () =>
      trailingSpaceFixture(t, {
        directory: {
          mkdir() {},
          readdir: () => [trailingSpaceDirectory],
          stat() {},
          spawn: () => ({ status: 0 }),
        },
      }),
    /ENOENT/u,
  );
});

test("selectors work in a repository directory whose name ends in whitespace", (t) => {
  const f = trailingSpaceFixture(t);
  if (f === null)
    return t.skip("trailing-space directory names are unsupported");
  const names = Object.keys(subdirectoryFiles).sort();
  f.git("add", "--", ...names);
  const base = f.base;
  for (const dir of [f.cwd, join(f.cwd, "scripts")]) {
    assert.deepEqual(stagedFormatFiles(dir), names, `--staged from ${dir}`);
  }
  const head = f.commit();
  for (const dir of [f.cwd, join(f.cwd, "scripts"), join(f.cwd, "apps/web")]) {
    assert.deepEqual(
      changedFormatFiles(dir, base, head),
      names,
      `explicit comparison from ${dir}`,
    );
    assert.deepEqual(changedFormatFiles(dir, head, head, true), []);
    assert.ok(
      allFormatFiles(dir).includes("apps/web/page.ts"),
      `--all from ${dir}`,
    );
  }
});

test("CLI runs from the root and a subdirectory of a whitespace-terminated repository path", (t) => {
  const f = trailingSpaceFixture(t);
  if (f === null)
    return t.skip("trailing-space directory names are unsupported");
  const names = Object.keys(subdirectoryFiles).sort();
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (cwd, args) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd,
      env: f.env,
      encoding: "utf8",
    });
  f.git("add", "--", ...names);
  for (const args of [["--staged"], ["--all"]]) {
    for (const dir of [f.cwd, join(f.cwd, "scripts")]) {
      const result = run(dir, args);
      const detail = `${args.join(" ")} from ${dir}\n${result.stdout}${result.stderr}`;
      assert.doesNotMatch(result.stderr, /ENOENT/u, detail);
      assert.match(result.stdout, /"ci_format"/u, detail);
      // The unformatted fixture files fail the check; an unusable root would
      // have thrown before any candidate was selected.
      assert.equal(result.status, 1, detail);
      assert.match(result.stdout, /"candidates":[1-9]/u, detail);
    }
  }
});

// A checkout whose own path is not valid UTF-8 (`<parent>/caf\xe9`). The test
// process cannot address it with a string, so the directory is renamed through
// raw `Buffer` paths and the CLI is started by `/bin/sh`, which changes into it
// with a glob (the parent holds nothing else). Returns null when the file
// system cannot hold the name or Git does not report the raw root.
function nonUtf8CheckoutFixture(
  t,
  { rename = renameSync, exec = execFileSync } = {},
) {
  if (process.platform === "win32") return null;
  const f = fixture(t, true, process.env, "checkout");
  // An unformatted staged file: a formatter run in write mode would change it.
  f.write("staged.ts", "const   value = 1;\n");
  f.git("add", "--", "staged.ts");
  const directory = realpathSync(f.parent);
  const raw = latin1Name("");
  const rawCwd = entryPath(directory, raw);
  if (tryNamedEntry(directory, raw, (path) => rename(f.cwd, path)) === null)
    return null;
  const checkoutArgs = (command, args) => [
    "-c",
    'cd -- caf* && exec "$@"',
    "sh",
    command,
    ...args,
  ];
  const reported = exec(
    "/bin/sh",
    checkoutArgs("git", ["rev-parse", "--show-toplevel"]),
    { cwd: f.parent, env: f.env },
  );
  const expected = Buffer.concat([rawCwd, Buffer.from("\n")]);
  if (!reported.equals(expected)) return null;
  const inCheckout = (command, args, extraEnv = {}) =>
    spawnSync("/bin/sh", checkoutArgs(command, args), {
      cwd: f.parent,
      env: { ...f.env, ...extraEnv },
      encoding: "utf8",
    });
  return { ...f, rawCwd, inCheckout };
}

test("every CLI mode reports a non-UTF-8 checkout path accurately", (t) => {
  const f = nonUtf8CheckoutFixture(t);
  if (f === null) return t.skip(unsupportedFileSystem);
  const script = join(root, "scripts/ci/format-changed.mjs");
  const before = f.inCheckout("git", ["status", "--porcelain"]).stdout;
  assert.match(before, /^A  staged\.ts$/mu);
  for (const args of [
    ["--all"],
    ["--staged"],
    ["--staged", "--write"],
    ["--base", f.base, "--head", f.base],
  ]) {
    const result = f.inCheckout(process.execPath, [script, ...args]);
    const label = `${args.join(" ")}\n${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, label);
    assert.doesNotMatch(result.stdout, /"ci_format"/u, label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, label);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /checkout path is not valid UTF-8/u, label);
    assert.match(record.message, /caf\\xe9/u, label);
    assert.match(record.message, /Move or rename the checkout/u, label);
    assert.doesNotMatch(result.stderr, /ENOENT/u, label);
  }
  assert.equal(
    f.inCheckout("git", ["status", "--porcelain"]).stdout,
    before,
    "no file was changed",
  );
});

test("the CLI rejects a non-UTF-8 checkout path even when its decoded sibling exists", (t) => {
  const f = nonUtf8CheckoutFixture(t);
  if (f === null) return t.skip(unsupportedFileSystem);
  // The symlink lets Node enter the exact directory through a valid cwd string.
  const rawCwdAlias = join(f.parent, "raw-checkout");
  symlinkSync(f.rawCwd, rawCwdAlias, "dir");
  const sibling = join(f.parent, "caf\ufffd");
  execFileSync("git", ["clone", "--quiet", ".", sibling], {
    cwd: rawCwdAlias,
    env: f.env,
  });
  symlinkSync(join(root, "node_modules"), join(sibling, "node_modules"), "dir");
  const siblingFile = join(sibling, "other.ts");
  writeFileSync(siblingFile, "const   other = 2;\n");
  execFileSync("git", ["add", "--", "other.ts"], { cwd: sibling, env: f.env });

  const files = [
    Buffer.concat([f.rawCwd, Buffer.from("/staged.ts")]),
    Buffer.concat([f.rawCwd, Buffer.from("/.git/index")]),
    siblingFile,
    join(sibling, ".git/index"),
  ];
  const snapshot = () => files.map((path) => readFileSync(path));
  const before = snapshot();
  const script = join(root, "scripts/ci/format-changed.mjs");
  const run = (cwd, args) =>
    spawnSync(process.execPath, [script, ...args], {
      cwd,
      env: f.env,
      encoding: "utf8",
    });
  for (const args of [
    ["--staged"],
    ["--staged", "--write"],
    ["--all"],
    ["--all", "--write"],
  ]) {
    const result = run(rawCwdAlias, args);
    const label = `${args.join(" ")}\n${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, label);
    assert.equal(result.stdout, "", label);
    const record = JSON.parse(result.stderr);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /caf\\xe9/u, label);
    assert.match(record.message, /Move or rename the checkout/u, label);
    assert.deepEqual(snapshot(), before, label);
  }

  const result = run(sibling, ["--staged"]);
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /"candidates":1/u);
  assert.match(result.stderr, /other\.ts/u);
  assert.deepEqual(snapshot(), before);
});

test("a non-UTF-8 checkout path raises NonUtf8RootError from the selectors", (t) => {
  const f = nonUtf8CheckoutFixture(t);
  if (f === null) return t.skip(unsupportedFileSystem);
  // The selector module runs in the checkout so its `process.cwd()` is the
  // lossy form of the raw path. Test the explicit start path API.
  const probe = `
    import { allFormatFiles } from ${JSON.stringify(
      new URL("./format-changed.mjs", import.meta.url).href,
    )};
    try { allFormatFiles(process.cwd()); } catch (error) {
      console.log(JSON.stringify({ name: error.name, path: error.path }));
    }
  `;
  const result = f.inCheckout(process.execPath, [
    "--input-type=module",
    "--eval",
    probe,
  ]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const { name, path } = JSON.parse(result.stdout);
  assert.equal(name, NonUtf8RootError.name);
  assert.match(path, /caf\\xe9$/u);
});

test("a checkout path with a valid replacement character still works", (t) => {
  const f = fixture(t, true, process.env, "caf\ufffd");
  const result = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      f.base,
      "--head",
      f.base,
    ],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /"candidates":0/u);
  assert.match(result.stdout, /ci_format_result/u);
  assert.equal(result.stderr, "");
});

test("a missing Git executable keeps its own message", (t) => {
  const f = fixture(t);
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/format-changed.mjs"), "--all"],
    { cwd: f.cwd, env: { ...f.env, PATH: "/nonexistent" }, encoding: "utf8" },
  );
  assert.equal(result.status, 2, result.stdout + result.stderr);
  assert.match(result.stderr, /spawnSync git ENOENT/u);
  assert.doesNotMatch(result.stderr, /not valid UTF-8/u);
});

test("fixture removes the unique parent of a named child directory", (t) => {
  const f = fixture(t, true, process.env, "named-child");
  assert.equal(dirname(f.cwd), f.parent, "the repository is the named child");
  assert.ok(existsSync(f.cwd), "the child directory exists during the test");
  // Registered after the fixture's own cleanup hook, so it runs after it.
  t.after(() => {
    assert.equal(existsSync(f.parent), false, "unique parent must be removed");
  });
});

test("fixture without a directory name removes its unique directory", (t) => {
  const f = fixture(t);
  assert.equal(f.cwd, f.parent, "the repository is the unique directory");
  t.after(() => {
    assert.equal(
      existsSync(f.parent),
      false,
      "unique directory must be removed",
    );
  });
});

// A path name that is not valid UTF-8 (the Latin-1 name `caf\xe9.ts`). Linux
// file systems store arbitrary bytes, but APFS and Windows reject or normalize
// such a name, so every fixture below attempts the write and skips when the
// file system cannot hold the exact bytes. `fixture().git()` accepts only
// strings, so the files are written and staged through raw `Buffer` paths.
const latin1Name = (suffix = ".ts") =>
  Buffer.concat([Buffer.from([0x63, 0x61, 0x66, 0xe9]), Buffer.from(suffix)]);
const entryPath = (directory, name) =>
  Buffer.concat([Buffer.from(`${directory}/`), Buffer.from(name)]);
const rawPath = (f, raw) => entryPath(f.cwd, raw);

// EINVAL can describe the operation itself. Try the same operation with an
// ASCII name in the same directory before treating it as a name rejection.
// The fixture's parent cleanup also removes any control entry.
function tryNamedEntry(directory, name, create, closeControl = () => {}) {
  const pathFor = typeof name === "string" ? join : entryPath;
  try {
    return create(pathFor(directory, name));
  } catch (error) {
    if (error.code === "EILSEQ") return null;
    if (error.code !== "EINVAL") throw error;
    let control;
    try {
      control = create(pathFor(directory, "ascii-name-control"));
    } catch {
      throw error;
    }
    closeControl(control);
    return null;
  }
}

function writeNamedEntry(
  directory,
  name,
  text,
  { open = openSync, write = writeFileSync, close = closeSync } = {},
) {
  const fd = tryNamedEntry(directory, name, (path) => open(path, "w"), close);
  if (fd === null) return false;
  try {
    write(fd, text);
  } catch (error) {
    // Keep the write error if closing the descriptor also fails.
    try {
      close(fd);
    } catch {}
    throw error;
  }
  close(fd);
  return true;
}

function writeRaw(f, raw, text = "const   value = 1;\n", operations) {
  const { mkdir = mkdirSync, write = writeFileSync } = operations ?? {};
  const separator = raw.lastIndexOf(0x2f);
  const directory =
    separator === -1
      ? f.cwd
      : join(f.cwd, raw.subarray(0, separator).toString());
  if (separator !== -1) mkdir(directory, { recursive: true });
  if (isUtf8(raw)) {
    write(join(f.cwd, raw.toString()), text);
    return true;
  }
  return writeNamedEntry(
    directory,
    raw.subarray(separator + 1),
    text,
    operations,
  );
}

// Whether `git ls-files -z` lists `raw` byte for byte.
function listsRaw(f, raw, exec = execFileSync) {
  const listing = exec("git", ["ls-files", "--others", "-z"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "buffer",
  });
  return listing
    .toString("latin1")
    .split("\0")
    .includes(Buffer.from(raw).toString("latin1"));
}

function stageRaw(f, ...names) {
  execFileSync(
    "git",
    ["add", "--pathspec-from-file=-", "--pathspec-file-nul"],
    {
      cwd: f.cwd,
      env: f.env,
      input: Buffer.concat(
        names.flatMap((raw) => [Buffer.from(raw), Buffer.alloc(1)]),
      ),
    },
  );
}

// Creates the fixture and writes each raw-named file. Returns null when the
// file system cannot hold the names.
function rawNameFixture(t, files, operations) {
  const f = fixture(t);
  for (const [raw, text] of files) {
    if (!writeRaw(f, raw, text, operations)) return null;
  }
  if (!files.every(([raw]) => listsRaw(f, raw, operations?.exec))) return null;
  return f;
}

function rawSymlinkFixture(t, raw, lookalike, operations) {
  const f = fixture(t);
  const symlink = operations?.symlink ?? symlinkSync;
  if (tryNamedEntry(f.cwd, raw, (path) => symlink("target", path)) === null)
    return null;
  if (lookalike) writeRaw(f, lookalike, undefined, operations);
  if (!listsRaw(f, raw) || (lookalike && !listsRaw(f, lookalike))) return null;
  return f;
}

const unsupportedFileSystem = "file system cannot hold a non-UTF-8 name";

function failWith(code) {
  const error = Object.assign(new Error(`fixture failure: ${code}`), { code });
  const fail = () => {
    throw error;
  };
  return { error, fail };
}

// Open an ASCII stand-in so later failure injections also run on file systems
// that reject the raw name before the operation under test.
function openAsciiStandIn(path, flags) {
  return openSync(join(dirname(path.toString()), "opened.ts"), flags);
}

test("raw-name fixture propagates parent, open, write, close and Git errors", (t) => {
  const nested = Buffer.concat([Buffer.from("nested/"), latin1Name()]);
  for (const [operation, code] of [
    ["mkdir", "EIO"],
    ["open", "ENOSPC"],
    ["write", "ENOSPC"],
    ["close", "EINVAL"],
    ["exec", "EIO"],
  ]) {
    const { error, fail } = failWith(code);
    assert.throws(
      () =>
        rawNameFixture(t, [[nested]], {
          open: openAsciiStandIn,
          [operation]:
            operation === "close"
              ? (fd) => {
                  closeSync(fd);
                  fail();
                }
              : fail,
        }),
      (actual) => actual === error,
      operation,
    );
  }
});

test("raw-name fixture returns null for EILSEQ or a Git listing with different bytes", (t) => {
  const raw = latin1Name();
  assert.equal(
    rawNameFixture(t, [[raw]], { open: failWith("EILSEQ").fail }),
    null,
  );
  assert.equal(rawNameFixture(t, [[raw]], { open: openAsciiStandIn }), null);
});

test("raw-name fixture requires a successful ASCII control for EINVAL", (t) => {
  const raw = latin1Name();
  const nested = Buffer.concat([Buffer.from("nested/"), raw]);
  const invalid = failWith("EINVAL");
  for (const control of [openSync, failWith("EACCES").fail]) {
    const paths = [];
    const setup = () =>
      rawNameFixture(t, [[nested]], {
        open(path, flags) {
          paths.push(path);
          if (path.subarray(-raw.length).equals(raw)) invalid.fail();
          return control(path, flags);
        },
      });
    if (control === openSync) {
      assert.equal(setup(), null);
    } else {
      assert.throws(setup, (error) => error === invalid.error);
    }
    assert.equal(paths.length, 2);
    assert.equal(dirname(paths[0].toString()), dirname(paths[1].toString()));
    assert.ok(paths[1].toString().endsWith("/ascii-name-control"));
  }
});

test(
  "raw checkout fixture propagates rename and Git failures",
  { skip: process.platform === "win32" },
  (t) => {
    const denied = failWith("EACCES");
    assert.throws(
      () => nonUtf8CheckoutFixture(t, { rename: denied.fail }),
      (error) => error === denied.error,
    );
    const gitFailure = failWith("EIO");
    const normalizedRename = (from, to) => renameSync(from, to.toString());
    assert.throws(
      () =>
        nonUtf8CheckoutFixture(t, {
          rename: normalizedRename,
          exec: gitFailure.fail,
        }),
      (error) => error === gitFailure.error,
    );
    assert.equal(nonUtf8CheckoutFixture(t, { rename: normalizedRename }), null);
  },
);

test(
  "raw symlink fixture propagates symlink and valid lookalike write failures",
  { skip: process.platform === "win32" },
  (t) => {
    const raw = latin1Name();
    const denied = failWith("EACCES");
    assert.throws(
      () => rawSymlinkFixture(t, raw, undefined, { symlink: denied.fail }),
      (error) => error === denied.error,
    );
    const full = failWith("ENOSPC");
    assert.throws(
      () =>
        rawSymlinkFixture(t, raw, replacementBytes, {
          symlink: (target, path) => symlinkSync(target, path.toString()),
          write: full.fail,
        }),
      (error) => error === full.error,
    );
  },
);

test("staged selection fails accurately for a staged non-UTF-8 formattable path", (t) => {
  const raw = latin1Name();
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  assert.throws(
    () => stagedFormatFiles(f.cwd),
    (error) => {
      assert.ok(error instanceof NonUtf8PathError, error.message);
      assert.equal(error.path, "caf\\xe9.ts");
      assert.match(error.message, /caf\\xe9\.ts/u);
      assert.match(error.message, /not valid UTF-8/u);
      assert.match(error.message, /Rename the file/u);
      assert.doesNotMatch(error.message, /missing from the working tree/u);
      assert.doesNotMatch(error.message, /ENOENT/u);
      return true;
    },
  );
  const result = runStagedCli(f);
  const output = result.stdout + result.stderr;
  assert.equal(result.status, 2, output);
  const errors = result.stderr
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
  assert.equal(errors.length, 1, output);
  assert.equal(errors[0].event, "ci_format_error");
  assert.match(errors[0].message, /caf\\xe9\.ts/u);
  assert.match(errors[0].message, /not valid UTF-8/u);
  assert.doesNotMatch(errors[0].message, /missing from the working tree/u);
  assert.doesNotMatch(
    result.stdout,
    /ci_format"/u,
    "no candidate was selected",
  );
});

test("non-UTF-8 display escapes only the bytes that are not valid UTF-8", (t) => {
  // Valid multibyte text stays readable; an invalid lead and a stray
  // continuation byte are each escaped.
  const raw = Buffer.concat([
    Buffer.from("한"),
    Buffer.from([0xed, 0x95]),
    Buffer.from(".ts"),
  ]);
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  assert.throws(
    () => stagedFormatFiles(f.cwd),
    (error) => {
      assert.ok(error instanceof NonUtf8PathError, error.message);
      assert.equal(error.path, "한\\xed\\x95.ts");
      return true;
    },
  );
});

test("staged selection keeps non-UTF-8 paths that the exemptions skip silent", (t) => {
  const excluded = Buffer.concat([Buffer.from("vendor/"), latin1Name()]);
  const unsupported = latin1Name(".txt");
  const f = rawNameFixture(t, [[excluded], [unsupported]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, excluded, unsupported);
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
  for (const args of [["--staged"], ["--staged", "--write"]]) {
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts/ci/format-changed.mjs"), ...args],
      { cwd: f.cwd, env: f.env, encoding: "utf8" },
    );
    const output = `${args.join(" ")}: ${result.stdout}${result.stderr}`;
    assert.equal(result.status, 0, output);
    assert.match(result.stdout, /"candidates":0/u, output);
    assert.doesNotMatch(result.stderr, /ci_format_error/u, output);
  }
});

test("staged selection skips a non-UTF-8 path that the index records as a symlink", (t) => {
  if (process.platform === "win32") return t.skip("symlinks need privileges");
  const raw = latin1Name();
  const f = rawSymlinkFixture(t, raw);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
});

test("staged selection still reports a valid UTF-8 path as missing and formats non-ASCII names", (t) => {
  const f = fixture(t);
  f.write("한국어.md", "# Title\n");
  f.write("also.ts", "const   value = 1;\n");
  f.git("add", "한국어.md", "also.ts");
  assert.deepEqual(stagedFormatFiles(f.cwd), ["also.ts", "한국어.md"]);
  rmSync(join(f.cwd, "한국어.md"));
  assert.throws(
    () => stagedFormatFiles(f.cwd),
    (error) => {
      assert.ok(!(error instanceof NonUtf8PathError), error.message);
      assert.match(error.message, /missing from the working tree/u);
      assert.ok(error.message.includes("한국어.md"), error.message);
      return true;
    },
  );
});

test("selectors keep a valid UTF-8 name that starts with a byte order mark", (t) => {
  // A fatal TextDecoder strips a leading U+FEFF, which would rename a valid
  // path to one that does not exist; the validity check must not.
  const name = "﻿bom.ts";
  const f = fixture(t);
  if (
    !writeNamedEntry(f.cwd, name, "const   value = 1;\n") ||
    !listsRaw(f, name)
  ) {
    return t.skip(
      "file system cannot hold the exact name that starts with U+FEFF",
    );
  }
  const base = f.base;
  f.git("add", "--", name);
  assert.deepEqual(stagedFormatFiles(f.cwd), [name]);
  const head = f.commit();
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), [name]);
  assert.ok(allFormatFiles(f.cwd).includes(name));
});

test("explicit comparison fails accurately for a non-UTF-8 path and local selection skips it", (t) => {
  const raw = latin1Name();
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  const base = f.base;
  stageRaw(f, raw);
  f.git("commit", "--quiet", "-m", "add non-UTF-8 path");
  const head = f.git("rev-parse", "HEAD");
  assert.throws(
    () => changedFormatFiles(f.cwd, base, head),
    (error) => {
      assert.ok(error instanceof NonUtf8PathError, error.message);
      assert.match(error.message, /caf\\xe9\.ts/u);
      assert.match(error.message, /not valid UTF-8/u);
      assert.doesNotMatch(error.message, /ENOENT/u);
      return true;
    },
  );
  // Local selection and --all keep the silent skip (documented limitation).
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, true), []);
  assert.deepEqual(allFormatFiles(f.cwd), ["package.json", "rstack.config.ts"]);
  const cli = (args) =>
    spawnSync(
      process.execPath,
      [join(root, "scripts/ci/format-changed.mjs"), ...args],
      { cwd: f.cwd, env: f.env, encoding: "utf8" },
    );
  const comparison = cli(["--base", base, "--head", head]);
  assert.equal(comparison.status, 2, comparison.stdout + comparison.stderr);
  assert.match(comparison.stderr, /not valid UTF-8/u);
  assert.doesNotMatch(comparison.stderr, /ENOENT/u);
  const all = cli(["--all"]);
  const allOutput = all.stdout + all.stderr;
  // The fixture's own unformatted package.json makes the check exit 1; the
  // skipped path adds no failure, no error record and no candidate. Match the
  // escaped display form of the path name (one backslash in plain text, two
  // in JSON): the output also carries the validationRevision, a lowercase hex
  // SHA that can contain the bare text "caf".
  assert.equal(all.status, 1, allOutput);
  assert.match(all.stdout, /"candidates":2,/u, allOutput);
  assert.doesNotMatch(
    allOutput,
    /ci_format_error|ENOENT|caf\\{1,2}xe9/u,
    allOutput,
  );
});

test("explicit comparison keeps excluded, unsupported and deleted non-UTF-8 paths silent", (t) => {
  const excluded = Buffer.concat([Buffer.from("vendor/"), latin1Name()]);
  const unsupported = latin1Name(".txt");
  const deleted = latin1Name(".md");
  const f = rawNameFixture(t, [[excluded], [unsupported], [deleted]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, deleted);
  f.git("commit", "--quiet", "-m", "add the path that is deleted later");
  const base = f.git("rev-parse", "HEAD");
  stageRaw(f, excluded, unsupported);
  rmSync(rawPath(f, deleted));
  f.git("add", "--all");
  f.git("commit", "--quiet", "-m", "exempt and deleted paths");
  const head = f.git("rev-parse", "HEAD");
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), []);
});

// Records `raw` in the index with a git mode (for example a gitlink) through
// `git update-index --index-info`, which accepts the raw name bytes. The
// worktree entry is the caller's to create.
function recordRaw(f, mode, raw, object = "1".repeat(40)) {
  execFileSync("git", ["update-index", "-z", "--add", "--index-info"], {
    cwd: f.cwd,
    env: f.env,
    input: Buffer.concat([
      Buffer.from(`${mode} ${object}\t`),
      Buffer.from(raw),
      Buffer.alloc(1),
    ]),
  });
}

const gitlinkMode = "160000";

test("explicit comparison skips a non-UTF-8 gitlink and still rejects a non-UTF-8 regular file", (t) => {
  const gitlink = latin1Name(".md");
  const f = rawNameFixture(t, [[latin1Name(".ts")]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  const base = f.base;
  // A gitlink is a directory in the worktree and has no blob to format.
  recordRaw(f, gitlinkMode, gitlink);
  mkdirSync(rawPath(f, gitlink));
  if (!listsRaw(f, latin1Name(".ts"))) return t.skip(unsupportedFileSystem);
  f.git("commit", "--quiet", "-m", "add a non-UTF-8 gitlink");
  const head = f.git("rev-parse", "HEAD");
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), []);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, true), []);
  // Restage the gitlink with an object different from the one HEAD records
  // ("1" x 40) so `git diff --cached` lists it and the staged selector's
  // gitlink exemption is exercised, not bypassed by an index that equals HEAD.
  recordRaw(f, gitlinkMode, gitlink, "2".repeat(40));
  const stagedNames = execFileSync(
    "git",
    ["diff", "--cached", "--name-only", "--no-renames", "-z"],
    { cwd: f.cwd, env: f.env },
  );
  assert.ok(
    stagedNames.includes(gitlink),
    "the restaged non-UTF-8 gitlink is listed by the staged diff",
  );
  assert.deepEqual(stagedFormatFiles(f.cwd), []);
  const comparison = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      base,
      "--head",
      head,
    ],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  const output = comparison.stdout + comparison.stderr;
  assert.equal(comparison.status, 0, output);
  assert.match(comparison.stdout, /"candidates":0/u, output);
  assert.doesNotMatch(output, /ci_format_error/u, output);
  // Positive control: a non-UTF-8 regular file in the next range still fails.
  const regular = latin1Name(".ts");
  stageRaw(f, regular);
  f.git("commit", "--quiet", "-m", "add a non-UTF-8 regular file");
  const next = f.git("rev-parse", "HEAD");
  assert.throws(
    () => changedFormatFiles(f.cwd, head, next),
    (error) => {
      assert.ok(error instanceof NonUtf8PathError, error.message);
      assert.equal(error.path, "caf\\xe9.ts");
      return true;
    },
  );
});

test("explicit comparison still skips a valid UTF-8 gitlink and a non-UTF-8 symlink", (t) => {
  if (process.platform === "win32") return t.skip("symlinks need privileges");
  const raw = latin1Name(".md");
  const f = rawSymlinkFixture(t, raw);
  if (f === null) return t.skip(unsupportedFileSystem);
  recordRaw(f, gitlinkMode, Buffer.from("submod.md"));
  mkdirSync(join(f.cwd, "submod.md"));
  stageRaw(f, raw);
  f.git("commit", "--quiet", "-m", "add a symlink and a gitlink");
  const head = f.git("rev-parse", "HEAD");
  assert.deepEqual(changedFormatFiles(f.cwd, f.base, head), []);
});

test("explicit comparison with the Defer policy selects every present formattable non-UTF-8 name", (t) => {
  const excluded = Buffer.concat([Buffer.from("vendor/"), latin1Name()]);
  const plain = Buffer.concat([Buffer.from("src_"), latin1Name()]);
  const unsupported = latin1Name(".txt");
  const deleted = latin1Name(".md");
  const f = rawNameFixture(t, [[excluded], [plain], [unsupported], [deleted]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, deleted);
  f.git("commit", "--quiet", "-m", "add the path that is deleted later");
  const base = f.git("rev-parse", "HEAD");
  stageRaw(f, excluded, plain, unsupported);
  rmSync(rawPath(f, deleted));
  f.git("add", "--all");
  f.git("commit", "--quiet", "-m", "add the non-UTF-8 paths");
  const head = f.git("rev-parse", "HEAD");
  // `Defer` returns one entry per present formattable name and none for the
  // unsupported extension or the deleted path.
  assert.deepEqual(
    changedFormatFiles(f.cwd, base, head, false, NonUtf8Policy.Defer),
    [`src_caf${"\udce9"}.ts`, `vendor/caf${"\udce9"}.ts`],
  );
  // The default policy keeps the formatter behavior: the non-excluded name
  // fails and the excluded name alone is skipped.
  assert.throws(
    () => changedFormatFiles(f.cwd, base, head),
    (error) =>
      error instanceof NonUtf8PathError && error.path === "src_caf\\xe9.ts",
  );
  stageRaw(f, excluded);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, true), []);
  // Local selection stays a silent skip under either policy.
  assert.deepEqual(
    changedFormatFiles(f.cwd, base, head, true, NonUtf8Policy.Defer),
    [],
  );
});

test("formatter CLI keeps skipping an excluded non-UTF-8 name and rejecting a non-excluded one", (t) => {
  const excluded = Buffer.concat([Buffer.from("vendor/"), latin1Name()]);
  const plain = Buffer.concat([Buffer.from("src_"), latin1Name()]);
  const f = rawNameFixture(t, [[excluded], [plain]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  const base = f.base;
  stageRaw(f, excluded);
  f.git("commit", "--quiet", "-m", "add the excluded path");
  const excludedHead = f.git("rev-parse", "HEAD");
  stageRaw(f, plain);
  f.git("commit", "--quiet", "-m", "add the non-excluded path");
  const head = f.git("rev-parse", "HEAD");
  const cli = (from, to) =>
    spawnSync(
      process.execPath,
      [
        join(root, "scripts/ci/format-changed.mjs"),
        "--base",
        from,
        "--head",
        to,
      ],
      { cwd: f.cwd, env: f.env, encoding: "utf8" },
    );
  const skipped = cli(base, excludedHead);
  assert.equal(skipped.status, 0, skipped.stdout + skipped.stderr);
  assert.match(skipped.stdout, /"candidates":0/u);
  const rejected = cli(excludedHead, head);
  assert.equal(rejected.status, 2, rejected.stdout + rejected.stderr);
  assert.match(rejected.stderr, /ci_format_error/u);
  assert.match(rejected.stderr, /src_caf\\\\xe9\.ts/u);
});

test("pre-commit refuses a staged non-UTF-8 path with an accurate error and keeps HEAD", (t) => {
  const raw = latin1Name();
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  const head = f.base;
  f.installHook();
  stageRaw(f, raw);
  const rejected = spawnSync("git", ["commit", "--quiet", "-m", "x"], {
    cwd: f.cwd,
    env: f.env,
    encoding: "utf8",
  });
  const output = rejected.stdout + rejected.stderr;
  assert.notEqual(rejected.status, 0, output);
  assert.equal(f.git("rev-parse", "HEAD"), head);
  assert.match(output, /ci_format_error/u);
  assert.match(output, /caf\\\\xe9\.ts/u);
  assert.match(output, /not valid UTF-8/u);
  assert.doesNotMatch(output, /missing from the working tree/u);
});

// A name that is not valid UTF-8 decodes to the same text as a valid name that
// contains U+FFFD if each invalid byte is replaced by U+FFFD. Paths must keep
// their byte-level identity, so the raw `caf\xe9.ts` and the valid
// `caf�.ts` stay two different paths in every selector.
const replacementName = "caf�.ts";
const replacementBytes = Buffer.from(replacementName);

test("explicit comparison selects the valid replacement of a renamed non-UTF-8 path", (t) => {
  const raw = latin1Name();
  const f = rawNameFixture(t, [[raw]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  f.git("commit", "--quiet", "-m", "add the non-UTF-8 path");
  const base = f.git("rev-parse", "HEAD");
  // Rename the raw name to the valid UTF-8 name that is its lossy decoding.
  rmSync(rawPath(f, raw));
  writeRaw(f, replacementBytes);
  f.git("add", "--all");
  f.git("commit", "--quiet", "-m", "rename to the valid replacement name");
  const head = f.git("rev-parse", "HEAD");
  assert.deepEqual(changedFormatFiles(f.cwd, base, head), [replacementName]);
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, true), [
    replacementName,
  ]);
  const comparison = spawnSync(
    process.execPath,
    [
      join(root, "scripts/ci/format-changed.mjs"),
      "--base",
      base,
      "--head",
      head,
    ],
    { cwd: f.cwd, env: f.env, encoding: "utf8" },
  );
  const output = comparison.stdout + comparison.stderr;
  // The unformatted replacement fails the check (status 1); it is selected
  // and is never rejected as a non-UTF-8 name (status 2).
  assert.equal(comparison.status, 1, output);
  assert.match(comparison.stdout, /"candidates":1,/u, output);
  assert.doesNotMatch(output, /ci_format_error|not valid UTF-8/u, output);
});

test("explicit comparison still rejects a non-UTF-8 path that is added beside its valid lookalike", (t) => {
  const f = rawNameFixture(t, [[replacementBytes]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, replacementBytes);
  f.git("commit", "--quiet", "-m", "add the valid name");
  const base = f.git("rev-parse", "HEAD");
  const raw = latin1Name();
  if (!writeRaw(f, raw) || !listsRaw(f, raw))
    return t.skip(unsupportedFileSystem);
  stageRaw(f, raw);
  f.git("commit", "--quiet", "-m", "add the non-UTF-8 name");
  const head = f.git("rev-parse", "HEAD");
  assert.throws(
    () => changedFormatFiles(f.cwd, base, head),
    (error) => {
      assert.ok(error instanceof NonUtf8PathError, error.message);
      assert.equal(error.path, "caf\\xe9.ts");
      return true;
    },
  );
  // The unchanged valid name is not in the range and the raw name is skipped
  // locally, so nothing is selected.
  assert.deepEqual(changedFormatFiles(f.cwd, base, head, true), []);
});

test("staged selection keeps a valid name whose lossy form equals a recorded symlink or a staged rename", (t) => {
  if (process.platform === "win32") return t.skip("symlinks need privileges");
  const raw = latin1Name();
  const f = rawSymlinkFixture(t, raw, replacementBytes);
  if (f === null) return t.skip(unsupportedFileSystem);
  // The index records the raw name as a symlink, which is exempt. The valid
  // name is a different path and must stay selected.
  stageRaw(f, raw, replacementBytes);
  assert.deepEqual(stagedFormatFiles(f.cwd), [replacementName]);
  f.git("commit", "--quiet", "-m", "symlink and valid name");
  // Rename the symlink away: the staged deletion of the raw name must not mark
  // the staged valid replacement as invalid.
  rmSync(rawPath(f, raw));
  writeRaw(f, replacementBytes, "const   other = 2;\n");
  f.git("add", "--all");
  assert.deepEqual(stagedFormatFiles(f.cwd), [replacementName]);
});

test("--all selects the valid lookalike once and skips the non-UTF-8 path", (t) => {
  const raw = latin1Name();
  const f = rawNameFixture(t, [[raw], [replacementBytes]]);
  if (f === null) return t.skip(unsupportedFileSystem);
  stageRaw(f, raw, replacementBytes);
  assert.deepEqual(allFormatFiles(f.cwd), [
    replacementName,
    "package.json",
    "rstack.config.ts",
  ]);
});
