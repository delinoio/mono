// SPDX-License-Identifier: Apache-2.0
//
// Runs the CI validation that the current change selects, before a push.
// Usage:
//
//   pnpm check:changed [--base <ref>] [--dry-run] [--e2e] [--allow-untested]
//
// Why this command exists: the instruction files listed the commands of
// every domain (Go, Rust, workspace packages, CI scripts, workflows), and
// agents ran the wrong subset or skipped them. This command asks the CI
// planner (`scripts/ci/plan.mjs`) which validation the change selects and
// runs the same commands. It includes uncommitted and untracked files: it
// compares the merge base with `origin/main` against a snapshot commit of the
// working tree that no ref points to.
//
// For documentation-only changes, keep the CI selection in the plan but run
// only repository rules and formatting locally.
// Other differences from CI: Go vet, lint and tests run only for the
// changed Go packages when every changed Go input is a `.go` file of a package
// that still exists, and the e2e suites run only with `--e2e`. CI still runs
// the whole Go module and the selected e2e suites. A changed Go package that
// has no file in the build of this host (for example a Windows-only package on
// Linux) is skipped; CI covers it on the hosts that build it.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, posix, relative, sep } from "node:path";
import * as nodeUtil from "node:util";
import { splitBatches } from "../ci/format-changed.mjs";
import {
  isE2eInput,
  isGoDocumentInput,
  isGoInput,
  isWorkspaceInput,
  plan,
  workspacePackageDirs,
  workspaceRoots,
} from "../ci/plan.mjs";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";
import { isGatewaySource } from "../ci/workspace-packages.mjs";

// Stable identifiers of the validation steps.
export const Step = Object.freeze({
  RepositoryRules: "repository-rules",
  ChangeCoverage: "change-coverage",
  Format: "format",
  Tooling: "tooling",
  Changesets: "changesets",
  GoFormat: "go-format",
  GoVet: "go-vet",
  GoLint: "go-lint",
  GoTest: "go-test",
  Protos: "protos",
  RustFormat: "rust-format",
  RustClippy: "rust-clippy",
  RustTest: "rust-test",
  Workspace: "workspace",
  E2e: "e2e",
  Workflows: "workflows",
  DependencyLicenses: "dependency-licenses",
});

export const GolangciLint =
  "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0";
export const Actionlint = "github.com/rhysd/actionlint/cmd/actionlint@v1.7.12";

function git(root, args, env) {
  return execFileSync("git", args, {
    cwd: root,
    encoding: "utf8",
    env: env ?? process.env,
    maxBuffer: 64 * 1024 * 1024,
  });
}

// The merge base of HEAD with the first default branch ref that exists.
export function defaultBase(root) {
  for (const ref of ["origin/main", "main"]) {
    try {
      return git(root, ["merge-base", ref, "HEAD"]).trim();
    } catch {
      // Try the next ref.
    }
  }
  throw new Error("cannot find origin/main or main; pass --base <ref>");
}

// The identity of the snapshot commit. `git commit-tree` fails without one, and
// a checkout may have none that Git can use. No ref points to the commit, so the
// identity never reaches history.
const SnapshotIdentity = Object.freeze({
  GIT_AUTHOR_NAME: "check-changed",
  GIT_AUTHOR_EMAIL: "check-changed@example.invalid",
  GIT_COMMITTER_NAME: "check-changed",
  GIT_COMMITTER_EMAIL: "check-changed@example.invalid",
});

// A commit of the whole working tree (tracked changes and untracked files
// that .gitignore does not exclude) whose parent is HEAD. No ref points to it.
export function snapshotCommit(root, baseEnv = process.env) {
  const directory = mkdtempSync(join(tmpdir(), "check-changed-"));
  try {
    const env = { ...baseEnv, GIT_INDEX_FILE: join(directory, "index") };
    git(root, ["read-tree", "HEAD"], env);
    git(root, ["add", "-A"], env);
    const tree = git(root, ["write-tree"], env).trim();
    return git(
      root,
      ["commit-tree", tree, "-p", "HEAD", "-m", "check-changed snapshot"],
      { ...env, ...SnapshotIdentity },
    ).trim();
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

export function changedPaths(root, base, head, env = process.env) {
  return git(
    root,
    ["diff", "--name-only", "--no-renames", "-z", base, head, "--"],
    env,
  )
    .split("\0")
    .filter(Boolean);
}

// The Go source files of a snapshot commit: tracked files that still exist
// and untracked files, without gitlinks and symbolic links. Each has its path
// and the object ID of its content.
export function snapshotGoFiles(root, head, env = process.env) {
  return git(root, ["ls-tree", "-r", "-z", head], env)
    .split("\0")
    .filter(Boolean)
    .map((entry) => {
      // `<mode> <type> <object ID>\t<path>`
      const tab = entry.indexOf("\t");
      const [mode, , oid] = entry.slice(0, tab).split(" ");
      return { mode, oid, path: entry.slice(tab + 1) };
    })
    .filter(({ mode, path }) => mode.startsWith("100") && path.endsWith(".go"))
    .map(({ oid, path }) => ({ oid, path }));
}

const MaxOutputBytes = 1024 * 1024 * 1024;

// The contents of the blobs `oids`, in the same order.
function readBlobs(root, oids, env) {
  const output = execFileSync("git", ["cat-file", "--batch"], {
    cwd: root,
    env,
    input: oids.map((oid) => `${oid}\n`).join(""),
    maxBuffer: MaxOutputBytes,
  });
  let offset = 0;
  return oids.map((oid) => {
    const headerEnd = output.indexOf("\n", offset);
    const [, type, size] = output
      .toString("utf8", offset, headerEnd)
      .split(" ");
    if (type !== "blob") throw new Error(`cannot read the blob ${oid}`);
    const start = headerEnd + 1;
    const end = start + Number(size);
    offset = end + 1;
    return output.subarray(start, end);
  });
}

// Runs `gofmt -l` on the Go files of the snapshot commit `head`, prints the
// unformatted paths and returns whether every file is formatted.
//
// It checks a copy of the committed content, not the working tree: Git for
// Windows with `core.autocrlf=true` checks files out with CRLF line endings,
// which gofmt reports as unformatted, while the commit (and CI) has LF. It
// starts gofmt directly, so it needs no POSIX shell, in batches that fit the
// Windows command line limit.
export function checkGoFormat(
  root,
  head,
  { env = process.env, stdout = process.stdout } = {},
) {
  const files = snapshotGoFiles(root, head, env);
  if (files.length === 0) return true;
  const contents = readBlobs(
    root,
    files.map(({ oid }) => oid),
    env,
  );
  const directory = mkdtempSync(join(tmpdir(), "check-changed-gofmt-"));
  try {
    for (const [index, { path }] of files.entries()) {
      const target = join(directory, path);
      mkdirSync(dirname(target), { recursive: true });
      writeFileSync(target, contents[index]);
    }
    let formatted = true;
    // `--` keeps a path that starts with `-` from being read as a flag.
    const fixedArgs = ["-l", "--"];
    const batches = splitBatches(
      "gofmt",
      fixedArgs,
      files.map(({ path }) => path),
      { maxPaths: 1000 },
    );
    for (const batch of batches) {
      const result = spawnSync("gofmt", [...fixedArgs, ...batch], {
        cwd: directory,
        env,
        encoding: "utf8",
        maxBuffer: MaxOutputBytes,
        stdio: ["ignore", "pipe", "inherit"],
      });
      if (result.error) throw result.error;
      stdout.write(result.stdout);
      if (result.status !== 0 || result.stdout !== "") formatted = false;
    }
    return formatted;
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

// The `spawnSync` arguments that start a step command.
//
// Workaround: Windows installations have pnpm as a `pnpm.cmd` shim, and only
// cmd.exe can start it; without a shell, `spawnSync` fails with ENOENT. Scope:
// pnpm steps on Windows. The command line is not quoted, so an argument that
// cmd.exe could interpret is rejected. Remove this when Node.js can start a
// `.cmd` shim without a shell, or when every supported installation has
// `pnpm.exe`.
export function spawnArguments(command, platform = process.platform) {
  const [executable, ...args] = command;
  if (platform !== "win32" || executable !== "pnpm") {
    return [executable, args, {}];
  }
  const unsafe = command.find((part) => !/^[\w@./:=[\]-]+$/.test(part));
  if (unsafe !== undefined) {
    throw new Error(`cannot pass ${JSON.stringify(unsafe)} to cmd.exe`);
  }
  return [command.join(" "), [], { shell: true }];
}

// The Go package patterns to vet, lint and test. A changed `.go` file selects
// its package. Any other Go input (test data, migrations, embedded files,
// `go.mod`, protobuf schemas) and a package whose last Go file was deleted
// select the whole module (`./...`): no path rule maps them to the packages
// that read or import them.
export function changedGoPackages(paths, hasGoFiles) {
  const directories = new Set();
  for (const path of paths) {
    if (!isGoInput(path) && !isGoDocumentInput(path)) continue;
    if (!path.endsWith(".go")) return ["./..."];
    const directory = posix.dirname(path);
    if (!hasGoFiles(directory)) return ["./..."];
    directories.add(directory);
  }
  return [...directories]
    .sort()
    .map((directory) => (directory === "." ? "." : `./${directory}`));
}

// The output lines of `go list -e`, or `null` when the go command fails.
function goList(root, template, patterns, env) {
  const result = spawnSync("go", ["list", "-e", "-f", template, ...patterns], {
    cwd: root,
    encoding: "utf8",
    env,
    maxBuffer: 64 * 1024 * 1024,
    stdio: ["ignore", "pipe", "inherit"],
  });
  return result.status === 0 ? result.stdout.split("\n").filter(Boolean) : null;
}

// Prints a package whose Go files are all excluded from the build of this host
// (GOOS, GOARCH, cgo and build tags). A file that cannot be parsed is in
// InvalidGoFiles, so a broken package stays selected and fails in the Go steps.
const excludedPackage =
  "{{if and .IgnoredGoFiles (not .GoFiles) (not .CgoFiles) (not .TestGoFiles) (not .XTestGoFiles) (not .InvalidGoFiles)}}{{.ImportPath}}\t{{.Dir}}{{end}}";

const packageImports = ["Imports", "TestImports", "XTestImports"]
  .map((field) => `{{range .${field}}}{{println .}}{{end}}`)
  .join("");

// Splits the changed package patterns into the ones that this host can load
// and the skipped ones. An explicit argument for a package without a file in
// the build of this host (a Windows-only package on Linux) fails `go vet`,
// golangci-lint and `go test`. A package of this host that imports such a
// package no longer builds, for example after the change removed the last file
// for this host, and only the whole module reports that. When the go command
// fails, every pattern stays selected, so the Go steps report the failure.
export function hostGoPackages(root, patterns, env = process.env) {
  const all = { packages: patterns, skipped: [] };
  if (patterns.length === 0 || patterns.includes("./...")) return all;
  const excluded = goList(root, excludedPackage, patterns, env);
  if (!excluded?.length) return all;
  const imports = goList(root, packageImports, ["./..."], env);
  if (!imports) return all;
  const imported = new Set(imports);
  const skipped = [];
  for (const line of excluded) {
    const [importPath, directory] = line.split("\t");
    if (imported.has(importPath)) return { packages: ["./..."], skipped: [] };
    const path = relative(root, directory).split(sep).join("/");
    skipped.push(path ? `./${path}` : ".");
  }
  return {
    packages: patterns.filter((pattern) => !skipped.includes(pattern)),
    skipped,
  };
}

// The shared Go modules of the servers. `servers/internal` has no
// `package.json`, so it is not a workspace package although its path matches
// the `servers/<name>/` pattern. Only `devlauncher` is covered by the launcher
// filters of `workspaceFilter`; every other module is a shared input.
const sharedServerModules = "servers/internal/";
const launcherModules = "servers/internal/devlauncher/";

// A path inside one workspace package directory.
function isPackagePath(path) {
  if (path.startsWith(sharedServerModules) && !path.startsWith(launcherModules))
    return false;
  return (
    new RegExp(`^(${workspaceRoots.join("|")})/[^/]+/`).test(path) ||
    workspacePackageDirs.some((dir) => path.startsWith(`${dir}/`))
  );
}

// The Turbo filter for the package tasks: the changed packages and their
// dependents. A changed workspace input outside every package (for example
// `go.mod`, `pnpm-lock.yaml` or `turbo.json`) selects no package in a Git
// range filter, so it runs the tasks of every package, like the CI planner.
export function workspaceFilter(paths, base, e2e = false) {
  const sharedInput = paths.some(
    (path) =>
      (isWorkspaceInput(path) || (e2e && isE2eInput(path))) &&
      !isPackagePath(path),
  );
  if (sharedInput) return [];
  const filters = [`--filter=...[${base}]`];
  // The Gateway test builds the embedded console and checks CLI imports.
  // These inputs span packages without pnpm dependency edges.
  if (paths.some(isGatewaySource)) {
    filters.push("--filter=@delino-gateway/gateway", "--filter=@apps/gateway");
  }
  // The launcher tests of these servers cover the shared launcher rules. The
  // module is in no package, so a Git range filter selects none of them.
  if (paths.some((path) => path.startsWith(launcherModules))) {
    for (const server of ["accounts", "ownsand", "sandcrew", "sandrun"])
      filters.push(`--filter=@servers/${server}-api`);
  }
  return filters;
}

// Whether the changed paths select the protobuf check. The step runs
// `scripts/protos.sh`, which needs Bash, so native Windows cannot start it.
function selectsProtos(paths) {
  return paths.some(
    (path) => path.startsWith("protos/") || path === "scripts/protos.sh",
  );
}

// Markdown also carries release metadata, skill instructions and test data.
// Only recognized documentation paths can take the local shortcut.
function documentationOnly(paths, selection) {
  return (
    !selection.changesets &&
    paths.length > 0 &&
    paths.every(
      (path) =>
        path.endsWith(".md") &&
        (path.startsWith("docs/") ||
          path.startsWith("apps/delino-docs/docs/") ||
          path === "AGENTS.md" ||
          path === "oss-servers/gateway/CLOUD.md" ||
          path === "oss-servers/gateway/OPERATIONS.md" ||
          (!path.startsWith(".") &&
            !/(^|\/)(testdata|fixtures|skills)\//.test(path) &&
            ["README.md", "CHANGELOG.md"].includes(posix.basename(path)))),
    )
  );
}

// The steps for a planner selection. `goPackages` are the changed Go
// packages; `paths` are the changed paths.
export function selectSteps(
  selection,
  {
    base,
    head,
    paths,
    goPackages,
    e2e = false,
    allowUntested = false,
    platform = process.platform,
  },
) {
  const docsOnly = documentationOnly(paths, selection);
  const steps = [
    {
      step: Step.RepositoryRules,
      command: ["node", "scripts/ci/repository-rules.mjs", "--untracked"],
    },
  ];
  if (!docsOnly) {
    steps.push({
      // A deployed package's source change needs a changeset and a test.
      step: Step.ChangeCoverage,
      command: [
        "node",
        "scripts/ci/change-coverage.mjs",
        "--base",
        base,
        "--head",
        head,
        ...(allowUntested ? ["--allow-untested"] : []),
      ],
    });
  }
  // Pass the comparison explicitly: without it the formatter resolves its own
  // base from `origin/main`, which a clone without that remote lacks.
  if (selection.format) {
    steps.push({
      step: Step.Format,
      command: [
        "pnpm",
        "format:check",
        "--base",
        base,
        "--head",
        head,
        // The snapshot head holds the untracked files, which the index lacks.
        "--include-untracked",
      ],
    });
  }
  if (docsOnly) return steps;
  if (selection.fixtures) {
    steps.push({
      step: Step.Tooling,
      command: selection.fixtureTests.length
        ? ["node", "--test", ...selection.fixtureTests]
        : ["pnpm", "test:tooling"],
    });
  }
  if (selection.changesets) {
    steps.push({
      step: Step.Changesets,
      command: ["node", "scripts/ci/deploy-plan.mjs", "--check", "."],
    });
  }
  if (selection.go) {
    // `main` runs this step with `checkGoFormat`, which takes the file list
    // from the snapshot, not from the index: an unstaged deletion must not
    // reach gofmt, and an untracked file must.
    steps.push({ step: Step.GoFormat, command: ["gofmt", "-l"] });
    if (goPackages.length > 0) {
      steps.push({ step: Step.GoVet, command: ["go", "vet", ...goPackages] });
      steps.push({
        step: Step.GoLint,
        command: ["go", "run", GolangciLint, "run", ...goPackages],
      });
      steps.push({
        step: Step.GoTest,
        command: ["go", "test", "-count=1", ...goPackages],
      });
    }
    if (selection.go && selectsProtos(paths) && platform !== "win32") {
      steps.push({
        step: Step.Protos,
        command: ["scripts/protos.sh", "check"],
      });
    }
  }
  if (selection.rust) {
    steps.push({
      step: Step.RustFormat,
      command: ["cargo", "fmt", "--all", "--check"],
    });
    steps.push({
      step: Step.RustClippy,
      command: [
        "cargo",
        "clippy",
        "--workspace",
        "--all-targets",
        "--locked",
        "--",
        "-D",
        "warnings",
      ],
    });
    steps.push({
      step: Step.RustTest,
      command: ["cargo", "test", "--workspace", "--locked"],
    });
  }
  if (selection.workspace) {
    steps.push({
      step: Step.Workspace,
      command: [
        "pnpm",
        "exec",
        "turbo",
        "run",
        "build",
        "lint",
        "typecheck",
        "test",
        "--continue",
        ...workspaceFilter(paths, base),
      ],
    });
  }
  if (selection.e2e && e2e) {
    steps.push({
      step: Step.E2e,
      command: [
        "pnpm",
        "exec",
        "turbo",
        "run",
        "test:e2e:mock",
        "test:e2e:site",
        ...workspaceFilter(paths, base, true),
      ],
    });
  }
  if (selection.workflows)
    steps.push({ step: Step.Workflows, command: ["go", "run", Actionlint] });
  if (selection.licenses) {
    steps.push({
      step: Step.DependencyLicenses,
      command: ["node", "scripts/ci/dependency-licenses.mjs"],
    });
  }
  return steps;
}

// Runs one step and returns whether it passed.
function runStep(step, command, { root, head, stdout }) {
  try {
    if (step === Step.GoFormat) return checkGoFormat(root, head, { stdout });
    const [file, args, options] = spawnArguments(command);
    const result = spawnSync(file, args, {
      ...options,
      cwd: root,
      stdio: "inherit",
    });
    if (result.error) throw result.error;
    return result.status === 0;
  } catch (error) {
    stdout.write(
      `check_changed_step_error step=${step} error=${JSON.stringify(error.message)}\n`,
    );
    return false;
  }
}

export function main(
  argv,
  {
    stdout = process.stdout,
    platform = process.platform,
    cwd = process.cwd(),
  } = {},
) {
  const { values } = nodeUtil.parseArgs({
    args: argv,
    options: {
      base: { type: "string" },
      "dry-run": { type: "boolean" },
      e2e: { type: "boolean" },
      "allow-untested": { type: "boolean" },
    },
  });
  const root = git(cwd, ["rev-parse", "--show-toplevel"]).trim();
  const base = values.base
    ? git(root, ["rev-parse", "--verify", `${values.base}^{commit}`]).trim()
    : defaultBase(root);
  const head = snapshotCommit(root);
  const paths = changedPaths(root, base, head);
  const selection = plan(root, base, head, { includeUntracked: true });
  const hasGoFiles = (directory) =>
    git(root, ["ls-tree", "--name-only", head, `${directory}/`])
      .split("\n")
      .some((name) => name.endsWith(".go"));
  const docsOnly = documentationOnly(paths, selection);
  const goPackages = docsOnly
    ? { packages: [], skipped: [] }
    : hostGoPackages(root, changedGoPackages(paths, hasGoFiles));
  const steps = selectSteps(selection, {
    base,
    head,
    paths,
    goPackages: goPackages.packages,
    e2e: values.e2e ?? false,
    allowUntested: values["allow-untested"] ?? false,
    platform,
  });
  stdout.write(
    `${JSON.stringify({ event: "check_changed_plan", base, head, changed: paths.length, selection, steps: steps.map((s) => s.step) })}\n`,
  );
  if (goPackages.skipped.length > 0) {
    stdout.write(
      `check_changed_note reason=no-go-files-for-host skipped=${goPackages.skipped.join(",")}; CI checks them on the hosts that build them\n`,
    );
  }
  if (
    !docsOnly &&
    selection.go &&
    selectsProtos(paths) &&
    platform === "win32"
  ) {
    stdout.write(
      "check_changed_note native Windows skips scripts/protos.sh check because the script needs Bash; CI runs it\n",
    );
  }
  if (!docsOnly && selection.e2e && !values.e2e) {
    stdout.write(
      "check_changed_note the change selects the e2e suites; CI runs them, or rerun with --e2e\n",
    );
  }
  if (!docsOnly && selection.e2eApi) {
    stdout.write(
      "check_changed_note the change selects the real API browser suites; CI runs them, or run pnpm test:e2e:api (docs/repository-e2e-contract.md#real-api-suites)\n",
    );
  }
  const failed = [];
  for (const { step, command } of steps) {
    stdout.write(
      `check_changed_step step=${step} command=${JSON.stringify(command.join(" "))}\n`,
    );
    if (values["dry-run"]) continue;
    if (!runStep(step, command, { root, head, stdout })) failed.push(step);
  }
  if (failed.length > 0) {
    stdout.write(`check_changed_failed steps=${failed.join(",")}\n`);
    return 1;
  }
  stdout.write(
    values["dry-run"] ? "check_changed_dry_run\n" : "check_changed_ok\n",
  );
  return 0;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = main(process.argv.slice(2));
}
