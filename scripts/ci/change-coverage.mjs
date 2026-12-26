// SPDX-License-Identifier: Apache-2.0
//
// Checks that a change to the source of a deployed or released package comes
// with a changeset and a test change. Usage:
//
//   node scripts/ci/change-coverage.mjs --base <rev> --head <rev> [--allow-untested]
//
// Why this check exists: in a blinded evaluation of agents on real fixes in
// this repository, most runs shipped a source change without a test that
// fails on the old code, and every run without the changeset rule in view
// shipped no changeset. Instruction text did not fix either failure, so this
// check does. `pnpm check:changed` runs it.
//
// Rules, for each workspace package that declares a `deploy` field and has a
// changed source file (any file except Markdown, tests, test data, e2e suites
// and CHANGELOG.md):
//
// - a changeset added or changed in the comparison names the package, or an
//   empty changeset (no packages in its front matter) states that nothing is
//   released. Only a file that release validation reads as a changeset counts;
// - a test file of the package was added or changed; a deleted test file does
//   not count. `--allow-untested` skips this rule for a change that cannot
//   have a test, such as a rename; say why in the pull request.
import { execFileSync } from "node:child_process";
import { createRequire } from "node:module";
import { posix } from "node:path";
import { parseArgs } from "node:util";
import { isChangesetFile } from "./deploy-plan.mjs";
import {
  gatewaySourceDirs,
  readWorkspacePackages,
} from "./workspace-packages.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

export const CoverageProblem = Object.freeze({
  MissingChangeset: "missing-changeset",
  MissingTest: "missing-test",
});

const TestPathPattern =
  /(_test\.go|\.test\.[cm]?[jt]sx?|\.spec\.[cm]?[jt]sx?)$|(^|\/)(e2e(-api)?|testdata|__tests__|tests?)\//;

export function isTestPath(path) {
  return TestPathPattern.test(path);
}

export function isSourcePath(path) {
  return (
    !isTestPath(path) &&
    !path.endsWith(".md") &&
    posix.basename(path) !== "CHANGELOG.md"
  );
}

// Workaround: the check must read a changeset as the release does, so it loads
// the `@changesets/parse` that `@changesets/cli` brings instead of reading the
// YAML itself. pnpm does not hoist this transitive dependency, so it is resolved
// through the CLI and `@changesets/read`. Remove this when the root
// `package.json` declares `@changesets/parse`.
function releaseChangesetParser() {
  const cli = createRequire(import.meta.url).resolve(
    "@changesets/cli/package.json",
  );
  const read = createRequire(cli).resolve("@changesets/read/package.json");
  return createRequire(read)("@changesets/parse").parseChangesetFile;
}

const parseChangesetFile = releaseChangesetParser();

// Package names in the front matter of a changeset (`"name": patch`), or null
// when the release parser rejects the text.
export function changesetPackages(text) {
  try {
    return parseChangesetFile(text).releases.map((release) => release.name);
  } catch {
    return null;
  }
}

// `packages` is [{ dir, name }] of the deployed packages; `deleted` holds the
// changed paths that the head no longer has; `changesets` maps a changed
// changeset path to its text (null when deleted).
export function coverageProblems({
  paths,
  deleted = [],
  packages,
  changesets,
  allowUntested = false,
}) {
  const roots = packages.flatMap((pkg) => {
    // The Gateway command releases the entire self-hosted project.
    if (pkg.dir === "oss/gateway/cmd/delino-gateway")
      return gatewaySourceDirs.map((dir) => ({ ...pkg, dir }));
    // The BYOA command releases the Go code of its project. The npm packages
    // and the Rust crate in the same directory are not part of it.
    if (pkg.dir === "oss/byoa/cmd/byoa")
      return [pkg, { ...pkg, dir: "oss/byoa", extension: ".go" }];
    return [pkg];
  });
  const owner = (path) =>
    roots
      .filter(
        (pkg) =>
          path.startsWith(`${pkg.dir}/`) && path.endsWith(pkg.extension ?? ""),
      )
      .sort((a, b) => b.dir.length - a.dir.length)[0];
  const named = new Set();
  let empty = false;
  for (const text of Object.values(changesets)) {
    if (text === null) continue;
    const names = changesetPackages(text);
    if (names === null) continue;
    if (names.length === 0) empty = true;
    for (const name of names) named.add(name);
  }
  const removed = new Set(deleted);
  const touched = new Map();
  for (const path of paths) {
    const pkg = owner(path);
    if (!pkg) continue;
    const entry = touched.get(pkg.name) ?? { pkg, source: [], tests: [] };
    if (isTestPath(path)) {
      // A deleted test cannot fail without the source change.
      if (!removed.has(path)) entry.tests.push(path);
    } else if (isSourcePath(path)) entry.source.push(path);
    touched.set(pkg.name, entry);
  }
  const problems = [];
  for (const { pkg, source, tests } of touched.values()) {
    if (source.length === 0) continue;
    if (!named.has(pkg.name) && !empty) {
      problems.push({
        kind: CoverageProblem.MissingChangeset,
        name: pkg.name,
        message: `${source[0]} changes the deployed package ${pkg.name}; add .changeset/<kebab-case-summary>.md with "${pkg.name}": patch|minor|major in its front matter, or an empty changeset when nothing should be released`,
      });
    }
    if (tests.length === 0 && !allowUntested) {
      problems.push({
        kind: CoverageProblem.MissingTest,
        name: pkg.name,
        message: `${source[0]} changes ${pkg.name} without an added or changed test; add a test that fails without the change, or pass --allow-untested when no test is possible and say why in the pull request`,
      });
    }
  }
  return problems;
}

export function main(
  argv,
  { stdout = process.stdout, stderr = process.stderr } = {},
) {
  const { values } = parseArgs({
    args: argv,
    options: {
      base: { type: "string" },
      head: { type: "string" },
      "allow-untested": { type: "boolean" },
    },
  });
  if (!values.base || !values.head)
    throw new Error("--base and --head are required");
  const git = (args) =>
    execFileSync("git", args, {
      encoding: "utf8",
      maxBuffer: 64 * 1024 * 1024,
    });
  const root = git(["rev-parse", "--show-toplevel"]).trim();
  const changedPaths = (...filters) =>
    git([
      "diff",
      "--name-only",
      "--no-renames",
      ...filters,
      "-z",
      values.base,
      values.head,
      "--",
    ])
      .split("\0")
      .filter(Boolean);
  const paths = changedPaths();
  const deleted = changedPaths("--diff-filter=D");
  const packages = readWorkspacePackages(root, {
    skipUnreadableManifests: true,
  })
    .filter(
      ({ manifest }) => manifest.deploy && typeof manifest.name === "string",
    )
    .map(({ dir, manifest }) => ({ dir, name: manifest.name }));
  const changesets = {};
  for (const path of paths) {
    const file = /^\.changeset\/([^/]+)$/.exec(path)?.[1];
    if (file === undefined || !isChangesetFile(file)) continue;
    try {
      changesets[path] = git(["show", `${values.head}:${path}`]);
    } catch {
      changesets[path] = null;
    }
    // Such a file neither names a package nor exempts one.
    if (
      changesets[path] !== null &&
      changesetPackages(changesets[path]) === null
    )
      stderr.write(`change_coverage_unreadable_changeset path=${path}\n`);
  }
  const problems = coverageProblems({
    paths,
    deleted,
    packages,
    changesets,
    allowUntested: values["allow-untested"] ?? false,
  });
  for (const problem of problems) {
    stderr.write(
      `change_coverage_problem kind=${problem.kind} package=${problem.name} ${problem.message}\n`,
    );
  }
  if (problems.length > 0) return 1;
  stdout.write("change_coverage_ok\n");
  return 0;
}

if (isWorkspaceCli(import.meta)) {
  process.exitCode = main(process.argv.slice(2));
}
