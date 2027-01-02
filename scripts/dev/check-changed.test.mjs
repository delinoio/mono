// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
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
import { isolateGitEnvironment } from "../ci/git-fixture-env.mjs";
import { consoles } from "./e2e-api/issuer.ts";
import {
  changedGoPackages,
  changedPaths,
  checkGoFormat,
  hostGoPackages,
  main,
  selectSteps,
  snapshotCommit,
  snapshotGoFiles,
  spawnArguments,
  Step,
  workspaceFilter,
} from "./check-changed.mjs";

const none = {
  format: false,
  fixtures: false,
  fixtureTests: [],
  changesets: false,
  go: false,
  rust: false,
  e2e: false,
  workspace: false,
  workflows: false,
  licenses: false,
};

test("Gateway binding changes select protobuf validation", () => {
  const steps = selectSteps(
    { ...none, go: true },
    {
      paths: ["protos/delino/gateway/v1/management_pb.ts"],
      goPackages: ["./..."],
      platform: "linux",
    },
  );
  assert.ok(steps.some(({ step }) => step === Step.Protos));
});

test("native Windows skips the protobuf shell step", () => {
  const options = {
    base: "b",
    paths: ["protos/delino/ownsand/v1/x.proto"],
    goPackages: ["./..."],
  };
  const windows = selectSteps(
    { ...none, go: true },
    { ...options, platform: "win32" },
  );
  assert.ok(!windows.some(({ step }) => step === Step.Protos));
  assert.ok(windows.some(({ step }) => step === Step.GoVet));
  for (const platform of ["linux", "darwin"]) {
    const steps = selectSteps({ ...none, go: true }, { ...options, platform });
    assert.ok(
      steps.some(({ step }) => step === Step.Protos),
      platform,
    );
  }
});

test("native Windows reports the skipped protobuf check", (t) => {
  const { root, run } = fixtureRepository(t);
  writeFileSync(join(root, "README.md"), "a\n");
  run(["add", "-A"]);
  run(["commit", "-qm", "init"]);
  const base = run(["rev-parse", "HEAD"]).trim();
  mkdirSync(join(root, "protos/delino/ownsand/v1"), { recursive: true });
  writeFileSync(
    join(root, "protos/delino/ownsand/v1/x.proto"),
    'syntax = "proto3";\n',
  );
  const outputFor = (platform) => {
    let output = "";
    const code = main(["--base", base, "--dry-run"], {
      stdout: { write: (text) => (output += text) },
      platform,
      cwd: root,
    });
    assert.equal(code, 0);
    return output;
  };
  const windows = outputFor("win32");
  assert.match(
    windows,
    /check_changed_note native Windows skips scripts\/protos\.sh check/,
  );
  assert.doesNotMatch(windows, /step=protos\b/);
  assert.match(windows, /check_changed_step step=go-vet /);
  const linux = outputFor("linux");
  assert.doesNotMatch(linux, /check_changed_note .*protos/);
  assert.match(
    linux,
    /check_changed_step step=protos command="scripts\/protos\.sh check"/,
  );
});

test("documentation-only snapshots run local document checks even with --e2e", (t) => {
  const { root, run } = fixtureRepository(t);
  writeFileSync(join(root, "README.md"), "initial\n");
  run(["add", "-A"]);
  run(["commit", "-qm", "init"]);
  const base = run(["rev-parse", "HEAD"]).trim();
  const dryRun = () => {
    let output = "";
    assert.equal(
      main(["--base", base, "--dry-run", "--e2e"], {
        cwd: root,
        stdout: { write: (text) => (output += text) },
      }),
      0,
    );
    return output;
  };
  mkdirSync(join(root, "docs"));
  mkdirSync(join(root, "apps/console"), { recursive: true });
  for (const path of [
    "docs/protos-ownsand-api-contract.md",
    "docs/repository-workflow-contract.md",
    "apps/console/README.md",
    "AGENTS.md",
  ])
    writeFileSync(join(root, path), "text\n");
  const docs = dryRun();
  const { steps, selection } = JSON.parse(docs.split("\n")[0]);
  assert.equal(selection.go, true);
  assert.equal(selection.e2e, true);
  assert.deepEqual(steps, [Step.RepositoryRules, Step.Format]);
  assert.doesNotMatch(docs, /check_changed_note/);

  writeFileSync(join(root, "apps/console/app.ts"), "export {};\n");
  const mixed = JSON.parse(dryRun().split("\n")[0]);
  for (const step of [
    Step.ChangeCoverage,
    Step.Tooling,
    Step.GoTest,
    Step.Workspace,
    Step.E2e,
  ])
    assert.ok(mixed.steps.includes(step), step);
});

test("Markdown changesets, skills and test data retain their checks", () => {
  for (const [path, selection, step] of [
    ["packages/demo/README.md", { changesets: true }, Step.Changesets],
    [".changeset/fix.md", { changesets: true }, Step.Changesets],
    [".agents/skills/demo/SKILL.md", { fixtures: true }, Step.Tooling],
    ["cmds/x/testdata/README.md", { go: true }, Step.GoTest],
    ["cmds/x/testdata/input.md", { go: true }, Step.GoTest],
  ]) {
    const steps = selectSteps(
      { ...none, ...selection },
      { paths: [path], goPackages: ["./..."] },
    );
    assert.ok(
      steps.some((entry) => entry.step === step),
      path,
    );
  }
});

test("repository rules always run, other steps follow the planner", () => {
  assert.deepEqual(
    selectSteps(none, { base: "b", paths: [], goPackages: [] }).map(
      (s) => s.step,
    ),
    [Step.RepositoryRules, Step.ChangeCoverage],
  );
  const all = {
    format: true,
    fixtures: true,
    fixtureTests: [],
    changesets: true,
    go: true,
    rust: true,
    e2e: true,
    workspace: true,
    workflows: true,
    licenses: true,
  };
  const steps = selectSteps(all, {
    base: "b",
    head: "h",
    paths: [".changeset/x.md", "protos/delino/x/v1/x.proto"],
    goPackages: ["./cmds/x"],
    platform: "linux",
  });
  assert.deepEqual(
    steps.map((s) => s.step),
    [
      Step.RepositoryRules,
      Step.ChangeCoverage,
      Step.Format,
      Step.Tooling,
      Step.Changesets,
      Step.GoFormat,
      Step.GoVet,
      Step.GoLint,
      Step.GoTest,
      Step.Protos,
      Step.RustFormat,
      Step.RustClippy,
      Step.RustTest,
      Step.Workspace,
      Step.Workflows,
      Step.DependencyLicenses,
    ],
  );
  assert.deepEqual(steps.find((s) => s.step === Step.Format).command, [
    "pnpm",
    "format:check",
    "--base",
    "b",
    "--head",
    "h",
    "--include-untracked",
  ]);
  assert.deepEqual(steps.find((s) => s.step === Step.GoTest).command, [
    "go",
    "test",
    "-count=1",
    "./cmds/x",
  ]);
  assert.ok(
    steps
      .find((s) => s.step === Step.Workspace)
      .command.includes("--filter=...[b]"),
  );
  const browser = selectSteps(all, {
    base: "b",
    paths: [],
    goPackages: [],
    e2e: true,
  }).find((step) => step.step === Step.E2e);
  assert.deepEqual(browser.command.slice(4, 6), [
    "test:e2e:mock",
    "test:e2e:site",
  ]);
});

test("the UI checks run the integrated Console once and keep separate real API suites", () => {
  for (const app of ["accounts", "console", "delino-docs", "delino-site"]) {
    const manifest = new URL(`../../apps/${app}/package.json`, import.meta.url);
    const { scripts } = JSON.parse(readFileSync(manifest, "utf8"));
    if (app === "delino-docs" || app === "delino-site") {
      assert.equal(scripts["test:e2e"], "e2e run");
      assert.equal(scripts["test:e2e:site"], scripts["test:e2e"]);
    } else {
      assert.equal(scripts["test:e2e:mock"], "e2e run");
      assert.equal(
        scripts["test:e2e"],
        `node ../../scripts/dev/e2e-api/run.ts ${app}`,
      );
    }
  }
  for (const app of consoles) {
    const directory = app === "accounts" ? app : `console/products/${app}`;
    const config = new URL(
      `../../apps/${directory}/e2e-api.config.ts`,
      import.meta.url,
    );
    assert.ok(existsSync(config), directory);
  }
});

test("local checks use the planned tests and changeset selection", () => {
  const fixtureTests = ["scripts/ci/repository-rules.test.mjs"];
  const options = { paths: [], goPackages: [] };
  const targeted = selectSteps(
    { ...none, fixtures: true, fixtureTests },
    options,
  );
  assert.deepEqual(targeted.slice(2), [
    { step: Step.Tooling, command: ["node", "--test", ...fixtureTests] },
  ]);
  const release = selectSteps({ ...none, changesets: true }, options);
  assert.deepEqual(
    release.slice(2).map((s) => s.step),
    [Step.Changesets],
  );
});

test("Go steps without changed packages keep only the format check", () => {
  const steps = selectSteps(
    { ...none, go: true },
    { base: "b", paths: ["scripts/ci/x.mjs"], goPackages: [] },
  );
  assert.deepEqual(
    steps.map((s) => s.step),
    [Step.RepositoryRules, Step.ChangeCoverage, Step.GoFormat],
  );
  const untested = selectSteps(none, {
    base: "b",
    head: "h",
    paths: [],
    goPackages: [],
    allowUntested: true,
  });
  assert.deepEqual(
    untested.find((s) => s.step === Step.ChangeCoverage).command.at(-1),
    "--allow-untested",
  );
});

test("changed Go files select their packages", () => {
  const packages = changedGoPackages(
    ["cmds/a/main.go", "cmds/a/main_test.go", "main.go", "README.md"],
    () => true,
  );
  assert.deepEqual(packages, [".", "./cmds/a"]);
});

test("other Go inputs and deleted packages select the whole module", () => {
  for (const path of [
    "go.mod",
    "go/ownsand/relaybinding/testdata/request-digest-vectors.json",
    "servers/sandrun-api/internal/db/migrations/0001_init.sql",
    "docs/protos-ownsand-api-contract.md",
    "docs/cmds-ownsand-cli-foundation.md",
  ]) {
    assert.deepEqual(
      changedGoPackages(["cmds/a/main.go", path], () => true),
      ["./..."],
      path,
    );
  }
  assert.deepEqual(
    changedGoPackages(
      ["cmds/a/main.go", "cmds/gone/old.go"],
      (directory) => directory !== "cmds/gone",
    ),
    ["./..."],
  );
});

// A module with a package for every host, one with only a test file, one for
// Windows and one that cannot be parsed. `GOOS=linux` excludes the `_windows`
// files on every host that runs the test.
function goModule(t) {
  const root = realpathSync.native(
    mkdtempSync(join(tmpdir(), "check-changed-go-")),
  );
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const write = (path, content) => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  };
  write("go.mod", "module example.com/m\n\ngo 1.21\n");
  write("portable/portable.go", "package portable\n");
  write("tests/only_test.go", "package tests\n");
  write("win/acl_windows.go", "package win\n");
  write("win/acl_windows_test.go", "package win\n");
  write("broken/broken.go", "package\n");
  const env = { ...process.env, GOOS: "linux", GOWORK: "off", GOFLAGS: "" };
  return { root, write, env };
}

test("packages without a Go file for this host are skipped", (t) => {
  const { root, env } = goModule(t);
  const patterns = ["./broken", "./portable", "./tests", "./win"];
  assert.deepEqual(hostGoPackages(root, patterns, env), {
    packages: ["./broken", "./portable", "./tests"],
    skipped: ["./win"],
  });
  assert.deepEqual(hostGoPackages(root, ["./win"], env), {
    packages: [],
    skipped: ["./win"],
  });
  assert.deepEqual(
    hostGoPackages(root, patterns, { ...env, GOOS: "windows" }),
    { packages: patterns, skipped: [] },
  );
});

test("an excluded package that this host imports selects the module", (t) => {
  const { root, write, env } = goModule(t);
  write(
    "portable/portable_test.go",
    'package portable\n\nimport _ "example.com/m/win"\n',
  );
  assert.deepEqual(hostGoPackages(root, ["./win"], env), {
    packages: ["./..."],
    skipped: [],
  });
});

test("Gateway schema edits also test the console and the embedded build", () => {
  assert.deepEqual(
    workspaceFilter(["protos/delino/gateway/v1/management.proto"], "b"),
    [
      "--filter=...[b]",
      "--filter=@delino-gateway/gateway",
      "--filter=@apps/gateway",
    ],
  );
});

test("shared launcher rules run the tests of every server launcher", () => {
  assert.deepEqual(
    workspaceFilter(["servers/internal/devlauncher/env.mjs"], "b"),
    [
      "--filter=...[b]",
      "--filter=@servers/accounts-api",
      "--filter=@servers/ownsand-api",
      "--filter=@servers/sandcrew-api",
      "--filter=@servers/sandrun-api",
    ],
  );
});

test("shared server modules outside packages run the tasks of every package", () => {
  assert.deepEqual(
    workspaceFilter(["servers/internal/weborigin/weborigin.go"], "b"),
    [],
  );
  assert.deepEqual(
    workspaceFilter(
      ["servers/internal/weborigin/weborigin.go", "apps/x/src/a.ts"],
      "b",
    ),
    [],
  );
  assert.deepEqual(
    workspaceFilter(["servers/internal/dbfixture/dbfixture.go"], "b", true),
    [],
  );
  assert.deepEqual(workspaceFilter(["servers/accounts-api/main.go"], "b"), [
    "--filter=...[b]",
  ]);
});

test("shared workspace inputs run the tasks of every package", () => {
  assert.deepEqual(workspaceFilter(["apps/x/src/a.ts", "README.md"], "b"), [
    "--filter=...[b]",
  ]);
  assert.deepEqual(workspaceFilter(["cmds/delino/package.json"], "b"), [
    "--filter=...[b]",
  ]);
  assert.deepEqual(
    workspaceFilter([".github/workflows/ci-e2e.yml"], "b", true),
    [],
  );
  for (const path of [
    "go.mod",
    "pnpm-lock.yaml",
    "turbo.json",
    ".github/workflows/ci-workspace.yml",
  ]) {
    assert.deepEqual(workspaceFilter(["apps/x/src/a.ts", path], "b"), [], path);
  }
  const steps = selectSteps(
    { ...none, workspace: true, e2e: true },
    { base: "b", paths: ["go.mod"], goPackages: [], e2e: true },
  );
  for (const step of [Step.Workspace, Step.E2e]) {
    assert.ok(
      !steps
        .find((s) => s.step === step)
        .command.some((part) => part.startsWith("--filter")),
      step,
    );
  }
});

test("pnpm steps start through cmd.exe only on Windows", () => {
  const command = ["pnpm", "exec", "turbo", "run", "--filter=...[0a1b]"];
  assert.deepEqual(spawnArguments(command, "win32"), [
    "pnpm exec turbo run --filter=...[0a1b]",
    [],
    { shell: true },
  ]);
  assert.deepEqual(spawnArguments(command, "linux"), [
    "pnpm",
    command.slice(1),
    {},
  ]);
  assert.deepEqual(spawnArguments(["go", "vet", "./..."], "win32"), [
    "go",
    ["vet", "./..."],
    {},
  ]);
  for (const unsafe of ["a b", "a&b", "%PATH%", "a^b", 'a"b', ""]) {
    assert.throws(() => spawnArguments(["pnpm", unsafe], "win32"), /cmd\.exe/);
  }
});

test(
  "a pnpm.cmd shim starts and returns its exit status",
  { skip: process.platform !== "win32" && "Windows command shims only" },
  (t) => {
    const directory = mkdtempSync(join(tmpdir(), "check-changed-"));
    t.after(() => rmSync(directory, { recursive: true, force: true }));
    writeFileSync(join(directory, "pnpm.cmd"), "@exit /b 3\r\n");
    const env = Object.fromEntries(
      Object.entries(process.env).filter(
        ([name]) => name.toUpperCase() !== "PATH",
      ),
    );
    env.PATH = directory;
    const [file, args, options] = spawnArguments(["pnpm", "format:check"]);
    const result = spawnSync(file, args, { ...options, cwd: directory, env });
    assert.equal(result.status, 3);
  },
);

// A repository with an isolated Git configuration.
function fixtureRepository(t) {
  const root = mkdtempSync(join(tmpdir(), "check-changed-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  // The isolation removes every GIT_* variable, so set the identity after it.
  const env = {
    ...isolateGitEnvironment({ ...process.env }),
    GIT_AUTHOR_NAME: "t",
    GIT_AUTHOR_EMAIL: "t@example.com",
    GIT_COMMITTER_NAME: "t",
    GIT_COMMITTER_EMAIL: "t@example.com",
  };
  const run = (args) =>
    execFileSync("git", args, { cwd: root, env, encoding: "utf8" });
  run(["init", "-q"]);
  return { root, env, run };
}

const skipWithoutGofmt =
  spawnSync("gofmt", ["-h"]).error !== undefined && "gofmt is not on PATH";

function goFormatResult(root, env) {
  let output = "";
  const formatted = checkGoFormat(root, snapshotCommit(root, env), {
    env,
    stdout: { write: (text) => (output += text) },
  });
  return { formatted, output };
}

test(
  "the Go format check reads the snapshot, not CRLF working tree files",
  { skip: skipWithoutGofmt },
  (t) => {
    const { root, env, run } = fixtureRepository(t);
    run(["config", "core.autocrlf", "true"]);
    const formatted = "package a\r\n\r\nfunc A() {}\r\n";
    writeFileSync(join(root, "gone.go"), formatted);
    writeFileSync(join(root, "a.go"), formatted);
    run(["add", "-A"]);
    run(["commit", "-qm", "init"]);
    rmSync(join(root, "gone.go"));
    mkdirSync(join(root, "b"));
    writeFileSync(join(root, "b", "new.go"), formatted);
    assert.deepEqual(goFormatResult(root, env), {
      formatted: true,
      output: "",
    });
    // An untracked unformatted file fails the check and is named.
    writeFileSync(join(root, "b", "bad.go"), "package b\r\nfunc  B() {}\r\n");
    assert.deepEqual(goFormatResult(root, env), {
      formatted: false,
      output: "b/bad.go\n",
    });
  },
);

test(
  "the Go format check covers paths beyond one Windows command line",
  { skip: skipWithoutGofmt },
  (t) => {
    const { root, env, run } = fixtureRepository(t);
    writeFileSync(join(root, "README.md"), "a\n");
    run(["add", "-A"]);
    run(["commit", "-qm", "init"]);
    const directory = "d".repeat(100);
    mkdirSync(join(root, directory));
    const names = Array.from(
      { length: 400 },
      (_, index) => `${directory}/f${String(index).padStart(3, "0")}.go`,
    );
    assert.ok(names.join(" ").length > 32767);
    for (const name of names) writeFileSync(join(root, name), "package d\n");
    const last = names.at(-1);
    writeFileSync(join(root, last), "package d\nfunc  F() {}\n");
    assert.deepEqual(goFormatResult(root, env), {
      formatted: false,
      output: `${last}\n`,
    });
  },
);

test("the snapshot commit includes uncommitted and untracked files", (t) => {
  const root = mkdtempSync(join(tmpdir(), "check-changed-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  // The isolation removes every GIT_* variable and configuration file, so the
  // snapshot gets no identity.
  const env = isolateGitEnvironment({ ...process.env });
  delete env.EMAIL;
  const run = (args) =>
    execFileSync("git", args, { cwd: root, env, encoding: "utf8" });
  writeFileSync(join(root, "a.txt"), "a\n");
  writeFileSync(join(root, "gone.go"), "package a\n");
  writeFileSync(join(root, ".gitignore"), "ignored.txt\nignored.go\n");
  run(["init", "-q"]);
  // Git must not infer an identity from the host.
  run(["config", "user.useConfigOnly", "true"]);
  run(["add", "-A"]);
  run([
    "-c",
    "user.name=t",
    "-c",
    "user.email=t@example.com",
    "commit",
    "-qm",
    "init",
  ]);
  const base = run(["rev-parse", "HEAD"]).trim();
  writeFileSync(join(root, "a.txt"), "changed\n");
  writeFileSync(join(root, "new.txt"), "new\n");
  writeFileSync(join(root, "ignored.txt"), "x\n");
  writeFileSync(join(root, "ignored.go"), "package a\n");
  rmSync(join(root, "gone.go"));
  mkdirSync(join(root, "b"));
  writeFileSync(join(root, "b", "new.go"), "package b\n");
  const head = snapshotCommit(root, env);
  assert.deepEqual(changedPaths(root, base, head, env).sort(), [
    "a.txt",
    "b/new.go",
    "gone.go",
    "new.txt",
  ]);
  // An identity in the environment does not change the selected files.
  const identified = {
    ...env,
    GIT_AUTHOR_NAME: "t",
    GIT_AUTHOR_EMAIL: "t@example.com",
    GIT_COMMITTER_NAME: "t",
    GIT_COMMITTER_EMAIL: "t@example.com",
  };
  assert.equal(
    run(["rev-parse", `${snapshotCommit(root, identified)}^{tree}`]),
    run(["rev-parse", `${head}^{tree}`]),
  );
  // gofmt gets the untracked Go file and not the unstaged deletion.
  assert.deepEqual(
    snapshotGoFiles(root, head, env).map(({ path }) => path),
    ["b/new.go"],
  );
  // The real index stays untouched: nothing is staged and new.txt stays untracked.
  assert.equal(run(["diff", "--cached", "--name-only"]), "");
  assert.equal(
    run(["ls-files", "--others", "--exclude-standard"]),
    "b/new.go\nnew.txt\n",
  );
});
