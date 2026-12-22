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
// Differences from CI, by design: Go vet, lint and tests run only for the
// changed Go packages when every changed Go input is a `.go` file of a package
// that still exists, and the e2e suites run only with `--e2e`. CI still runs
// the whole Go module and the selected e2e suites. A changed Go package that
// has no file in the build of this host (for example a Windows-only package on
// Linux) is skipped; CI covers it on the hosts that build it.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, posix, relative, sep } from "node:path";
import { parseArgs } from "node:util";
import {
  isE2eInput,
  isGoInput,
  isWorkspaceInput,
  plan,
  workspacePackageDirs,
  workspaceRoots,
} from "../ci/plan.mjs";
import { isWorkspaceCli } from "../ci/workspace-node.mjs";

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
      env,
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
// and untracked files, without gitlinks and symbolic links.
export function snapshotGoFiles(root, head, env = process.env) {
  return git(root, ["ls-tree", "-r", "-z", head], env)
    .split("\0")
    .filter(Boolean)
    .map((entry) => ({
      mode: entry.slice(0, entry.indexOf(" ")),
      path: entry.slice(entry.indexOf("\t") + 1),
    }))
    .filter(({ mode, path }) => mode.startsWith("100") && path.endsWith(".go"))
    .map(({ path }) => path);
}

// The Go package patterns to vet, lint and test. A changed `.go` file selects
// its package. Any other Go input (test data, migrations, embedded files,
// `go.mod`, protobuf schemas) and a package whose last Go file was deleted
// select the whole module (`./...`): no path rule maps them to the packages
// that read or import them.
export function changedGoPackages(paths, hasGoFiles) {
  const directories = new Set();
  for (const path of paths) {
    if (!isGoInput(path)) continue;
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

// A path inside one workspace package directory.
function isPackagePath(path) {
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
  if (paths.some((path) => path.startsWith("oss/gateway/"))) {
    filters.push(
      "--filter=@delino-gateway/gateway",
      "--filter=@apps/delino-gateway",
    );
  }
  return filters;
}

// The steps for a planner selection. `goPackages` are the changed Go
// packages; `goFiles` are the Go files of the snapshot; `paths` are the
// changed paths. A step with `input` receives it on standard input.
export function selectSteps(
  selection,
  {
    base,
    head,
    paths,
    goPackages,
    goFiles = [],
    e2e = false,
    allowUntested = false,
  },
) {
  const steps = [
    {
      step: Step.RepositoryRules,
      command: ["node", "scripts/ci/repository-rules.mjs", "--untracked"],
    },
    {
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
    },
  ];
  // Pass the comparison explicitly: without it the formatter resolves its own
  // base from `origin/main`, which a clone without that remote lacks.
  if (selection.format) {
    steps.push({
      step: Step.Format,
      command: ["pnpm", "format:check", "--base", base, "--head", head],
    });
  }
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
    // The file list comes from the snapshot, not from the index: an
    // unstaged deletion must not reach gofmt, and an untracked file must.
    steps.push({
      step: Step.GoFormat,
      command: [
        "sh",
        "-c",
        'out=$(xargs -0 --no-run-if-empty gofmt -l) && test -z "$out" || { echo "$out"; exit 1; }',
      ],
      input: goFiles.join("\0"),
    });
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
    if (
      paths.some(
        (path) =>
          path.startsWith("protos/") ||
          path.startsWith("oss/gateway/proto/") ||
          path === "scripts/protos.sh",
      )
    ) {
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
        "test:e2e",
        ...workspaceFilter(paths, base, true),
      ],
    });
  }
  if (selection.workflows)
    steps.push({ step: Step.Workflows, command: ["go", "run", Actionlint] });
  return steps;
}

export function main(argv, { stdout = process.stdout } = {}) {
  const { values } = parseArgs({
    args: argv,
    options: {
      base: { type: "string" },
      "dry-run": { type: "boolean" },
      e2e: { type: "boolean" },
      "allow-untested": { type: "boolean" },
    },
  });
  const root = git(process.cwd(), ["rev-parse", "--show-toplevel"]).trim();
  const base = values.base
    ? git(root, ["rev-parse", "--verify", `${values.base}^{commit}`]).trim()
    : defaultBase(root);
  const head = snapshotCommit(root);
  const paths = changedPaths(root, base, head);
  const selection = plan(root, base, head);
  const hasGoFiles = (directory) =>
    git(root, ["ls-tree", "--name-only", head, `${directory}/`])
      .split("\n")
      .some((name) => name.endsWith(".go"));
  const goPackages = hostGoPackages(root, changedGoPackages(paths, hasGoFiles));
  const steps = selectSteps(selection, {
    base,
    head,
    paths,
    goPackages: goPackages.packages,
    goFiles: snapshotGoFiles(root, head),
    e2e: values.e2e ?? false,
    allowUntested: values["allow-untested"] ?? false,
  });
  stdout.write(
    `${JSON.stringify({ event: "check_changed_plan", base, head, changed: paths.length, selection, steps: steps.map((s) => s.step) })}\n`,
  );
  if (goPackages.skipped.length > 0) {
    stdout.write(
      `check_changed_note reason=no-go-files-for-host skipped=${goPackages.skipped.join(",")}; CI checks them on the hosts that build them\n`,
    );
  }
  if (selection.e2e && !values.e2e) {
    stdout.write(
      "check_changed_note the change selects the e2e suites; CI runs them, or rerun with --e2e\n",
    );
  }
  const failed = [];
  for (const { step, command, input } of steps) {
    stdout.write(
      `check_changed_step step=${step} command=${JSON.stringify(command.join(" "))}\n`,
    );
    if (values["dry-run"]) continue;
    const result = spawnSync(command[0], command.slice(1), {
      cwd: root,
      input,
      stdio: [input === undefined ? "inherit" : "pipe", "inherit", "inherit"],
    });
    if (result.status !== 0) failed.push(step);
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
