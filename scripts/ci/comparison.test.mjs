// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import fs, {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";
import {
  BaseSource,
  ComparisonEvent,
  main,
  resolveComparison,
} from "./comparison.mjs";
import { EMPTY_TREE_COMMIT_SHA } from "./empty-comparison.mjs";
import { tryNamedEntry } from "./fixture-named-entry.mjs";
import { changedFormatFiles } from "./format-changed.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { plan } from "./plan.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const script = join(root, "scripts/ci/comparison.mjs");

// The resolver and the planner run git in this process; a developer's Git
// configuration and the GIT_* variables of an enclosing hook must not reach
// them.
isolateGitEnvironment(process.env);

// Environment for a spawned resolver CLI without inherited GITHUB_* variables.
function cliEnvironment(extra = {}) {
  return {
    ...isolateGitEnvironment(
      Object.fromEntries(
        Object.entries(process.env).filter(
          ([key]) => !key.startsWith("GITHUB_"),
        ),
      ),
    ),
    ...extra,
  };
}

// A repository with one commit on `main` and helpers to grow its history.
function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), "ci-comparison-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const git = (...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  git("init", "--quiet", "--initial-branch=main");
  git("config", "user.name", "CI fixture");
  git("config", "user.email", "fixture@example.invalid");
  git("config", "core.hooksPath", ".no-hooks");
  const commit = (path, content = `${path}\n`) => {
    mkdirSync(dirname(join(cwd, path)), { recursive: true });
    writeFileSync(join(cwd, path), content);
    git("add", ".");
    git("commit", "--quiet", "-m", `change ${path}`);
    return git("rev-parse", "HEAD");
  };
  const fork = commit("LICENSE");
  return { cwd, git, commit, fork };
}

// Builds the state of a documentation-only pull request whose base branch
// gained a Go change after the branch was created, as GitHub checks it out:
// the test merge commit of the pull request head into the newer base branch.
function staleBaseFixture(t) {
  const f = fixture(t);
  f.git("switch", "--quiet", "-c", "feature");
  const prHead = f.commit("docs/guide.md");
  f.git("switch", "--quiet", "main");
  const mainTip = f.commit("cmds/tool/main.go", "package main\n");
  f.git("merge", "--quiet", "--no-ff", "--no-edit", "feature");
  const merge = f.git("rev-parse", "HEAD");
  return { ...f, prHead, mainTip, merge };
}

const noChecks = {
  quality: false,
  format: false,
  fixtures: false,
  go: false,
  rust: false,
  e2e: false,
  workspace: false,
  workflows: false,
};

// Read the workflow's block mapping and keep duplicate event keys.
function assertWorkflowEvents(workflow) {
  const lines = workflow
    .split(/\r?\n/u)
    .filter((line) => !/^\s*(?:#|$)/u.test(line));
  const onHeader = /^(["']?)on\1:(?=$|[ \t])/u;
  const headers = lines.filter((line) => onHeader.test(line));
  assert.equal(headers.length, 1, "Expected one top-level CI on block");
  const header = headers[0];
  assert.match(
    header.replace(onHeader, ""),
    /^(?:[ \t]+(?:#.*)?)?$/u,
    "Expected CI on to use a block mapping",
  );

  const blockStart = lines.indexOf(header) + 1;
  const indent = lines[blockStart]?.match(/^ +(?=\S)/u)?.[0].length;
  assert.ok(indent, "Expected an indented CI event key");

  // The first event sets the indentation of the direct children of on.
  const events = [];
  for (const line of lines.slice(blockStart)) {
    if (!/^\s/u.test(line)) break;
    const lineIndent = line.match(/^ */u)[0].length;
    assert.ok(lineIndent >= indent, `Invalid CI on block indentation: ${line}`);
    if (lineIndent > indent) continue;
    // YAML lets a block sequence sit at its key's indentation (`schedule:` then
    // `- cron: ...`). Such an item continues the previous event key; before the
    // first key it is a sequence directly under `on` and stays rejected.
    if (events.length > 0 && /^-(?:[ \t]|$)/u.test(line.slice(indent)))
      continue;

    const key = /^(["']?)([\w-]+)\1:(?=$|[ \t])/u.exec(line.slice(indent));
    assert.ok(key, `Cannot read CI event key: ${line}`);
    events.push(key[2]);
  }
  assert.deepEqual(events.sort(), Object.values(ComparisonEvent).sort());
}

test("the trigger check ignores event order, nested settings, and comments", () => {
  const workflow = `name: CI
on: # Workflow triggers
  schedule:
    - cron: "0 18 * * *"

  # merge_group:
  workflow_dispatch:
    inputs:
      base:
        type: string
  push:
    branches: [main]
  pull_request:
jobs:
  merge_group:
`;
  assertWorkflowEvents(workflow);
});

test("the trigger check reads indentless block sequences under an event", () => {
  const workflow = (schedule) => `on:
  pull_request:
  push:
  workflow_dispatch:
  schedule:
${schedule}
`;
  const indented = workflow(
    '    - cron: "0 18 * * *"\n    - cron: "0 6 * * *"',
  );
  const indentless = workflow('  - cron: "0 18 * * *"\n  - cron: "0 6 * * *"');
  assertWorkflowEvents(indented);
  assertWorkflowEvents(indentless);
  // A bare item and a comment between items belong to the same sequence.
  assertWorkflowEvents(workflow("  -\n  # note\n  - cron: x"));
  // The control still fails for extra, missing and repeated events.
  const pullRequest = "  pull_request:\n";
  assert.throws(
    () =>
      assertWorkflowEvents(
        indentless.replace(pullRequest, `${pullRequest}  merge_group:\n`),
      ),
    { operator: "deepStrictEqual", message: /merge_group/u },
  );
  assert.throws(
    () => assertWorkflowEvents(indentless.replace(pullRequest, "")),
    { operator: "deepStrictEqual" },
  );
  assert.throws(
    () =>
      assertWorkflowEvents(
        indentless.replace(pullRequest, pullRequest.repeat(2)),
      ),
    { operator: "deepStrictEqual" },
  );
});

test("the trigger check rejects extra, missing, and repeated events", () => {
  const workflow = `on:
  pull_request:
  push:
  workflow_dispatch:
  schedule:
`;
  const pullRequest = "  pull_request:\n";
  assert.throws(
    () =>
      assertWorkflowEvents(
        workflow.replace(pullRequest, `${pullRequest}  merge_group:\n`),
      ),
    { operator: "deepStrictEqual", message: /merge_group/u },
  );
  assert.throws(() => assertWorkflowEvents(workflow.replace(pullRequest, "")), {
    operator: "deepStrictEqual",
  });
  assert.throws(
    () =>
      assertWorkflowEvents(
        workflow.replace(pullRequest, pullRequest.repeat(2)),
      ),
    { operator: "deepStrictEqual" },
  );
});

test("the trigger check fails when it cannot read the on block", () => {
  assert.throws(
    () => assertWorkflowEvents("name: CI\n"),
    /Expected one top-level CI on block/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on: [pull_request, push]\n"),
    /Expected CI on to use a block mapping/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on:\n  - pull_request\n"),
    /Cannot read CI event key/u,
  );
  // An indentless sequence is only valid under an event key, not as the value
  // of `on` itself or before the first event.
  assert.throws(
    () => assertWorkflowEvents("on:\n- pull_request\n"),
    /Expected an indented CI event key/u,
  );
  assert.throws(
    () => assertWorkflowEvents("on:\n  - pull_request\n  push:\n"),
    /Cannot read CI event key/u,
  );
});

test("a pull request compares the first parent of its test merge commit", (t) => {
  const f = staleBaseFixture(t);
  assert.deepEqual(
    resolveComparison(
      { GITHUB_EVENT_NAME: ComparisonEvent.PullRequest, PR_HEAD: f.prHead },
      f.cwd,
    ),
    {
      base: f.mainTip,
      head: f.merge,
      requestedBase: f.mainTip,
      baseSource: BaseSource.MergeParent,
    },
  );
  // The resolved comparison selects only the pull request's documentation
  // change, not the Go change that only the base branch made.
  assert.deepEqual(plan(f.cwd, f.mainTip, f.merge), {
    ...noChecks,
    quality: true,
    format: true,
  });
});

test("the planner rejects a base branch revision that the pull request head does not contain", (t) => {
  const f = staleBaseFixture(t);
  // A two-dot diff from the base branch tip to the pull request head lists the
  // Go file that only the base branch changed, so it would select Go.
  assert.match(
    f.git("diff", "--name-only", f.mainTip, f.prHead),
    /cmds\/tool\/main\.go/u,
  );
  assert.throws(
    () => plan(f.cwd, f.mainTip, f.prHead),
    /is not an ancestor of head/u,
  );
  // The fork point stays a valid comparison.
  assert.deepEqual(plan(f.cwd, f.fork, f.prHead), {
    ...noChecks,
    quality: true,
    format: true,
  });
});

test("a pull request checkout must be the test merge commit of the event head", (t) => {
  const f = staleBaseFixture(t);
  const env = { GITHUB_EVENT_NAME: ComparisonEvent.PullRequest };
  // The checkout is a merge commit of another head.
  assert.throws(
    () => resolveComparison({ ...env, PR_HEAD: f.mainTip }, f.cwd),
    /is not the test merge commit of the pull request head/u,
  );
  // The checkout is the pull request head itself, not a merge commit.
  f.git("switch", "--quiet", "--detach", f.prHead);
  assert.throws(
    () => resolveComparison({ ...env, PR_HEAD: f.prHead }, f.cwd),
    /is not the test merge commit of the pull request head/u,
  );
  for (const prHead of [undefined, "", "0".repeat(40), "feature", "HEAD"]) {
    assert.throws(
      () => resolveComparison({ ...env, PR_HEAD: prHead }, f.cwd),
      /PR_HEAD must be a nonzero 40-character commit SHA/u,
    );
  }
});

test("a push compares the prior commit", (t) => {
  const f = fixture(t);
  const head = f.commit("docs/guide.md");
  assert.deepEqual(
    resolveComparison(
      { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: f.fork },
      f.cwd,
    ),
    {
      base: f.fork,
      head,
      requestedBase: f.fork,
      baseSource: BaseSource.MergeBase,
    },
  );
});

test("a push that rewrote history compares the merge base with the prior commit", (t) => {
  const f = fixture(t);
  const before = f.commit("cmds/tool/main.go", "package main\n");
  f.git("reset", "--quiet", "--hard", f.fork);
  const head = f.commit("docs/guide.md");
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: before },
    f.cwd,
  );
  assert.deepEqual(comparison, {
    base: f.fork,
    head,
    requestedBase: before,
    baseSource: BaseSource.MergeBase,
  });
  assert.equal(plan(f.cwd, comparison.base, comparison.head).go, false);
});

// A bare origin with a clone that lacks the old tip of a rewritten branch.
function rewrittenPushFixture(t, { keepOldTipInOrigin }) {
  const origin = mkdtempSync(join(tmpdir(), "ci-comparison-origin-"));
  const clones = mkdtempSync(join(tmpdir(), "ci-comparison-clone-"));
  t.after(() => {
    rmSync(origin, { recursive: true, force: true });
    rmSync(clones, { recursive: true, force: true });
  });
  const run = (cwd, ...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  run(origin, "init", "--quiet", "--bare", "--initial-branch=main");
  // Serve unreachable objects by SHA, like a host that retains the old tip.
  run(origin, "config", "uploadpack.allowAnySHA1InWant", "true");
  const work = join(clones, "work");
  run(clones, "clone", "--quiet", origin, "work");
  for (const [k, v] of [
    ["user.name", "CI fixture"],
    ["user.email", "fixture@example.invalid"],
    ["core.hooksPath", ".no-hooks"],
  ]) {
    run(work, "config", k, v);
  }
  const commit = (path, content) => {
    mkdirSync(dirname(join(work, path)), { recursive: true });
    writeFileSync(join(work, path), content);
    run(work, "add", ".");
    run(work, "commit", "--quiet", "-m", `change ${path}`);
    return run(work, "rev-parse", "HEAD");
  };
  const fork = commit("LICENSE", "license\n");
  const before = commit("cmds/tool/main.go", "package main\n");
  run(work, "push", "--quiet", "origin", "main");
  // The runner clone fetches the branch before the rewrite.
  run(clones, "clone", "--quiet", origin, "runner");
  const runner = join(clones, "runner");
  run(runner, "config", "user.name", "CI fixture");
  run(runner, "config", "user.email", "fixture@example.invalid");
  // Rewrite origin, then make a new head and drop the old tip locally.
  run(work, "reset", "--quiet", "--hard", fork);
  commit("docs/guide.md", "guide\n");
  run(work, "push", "--quiet", "--force", "origin", "main");
  run(origin, "reflog", "expire", "--expire=now", "--all");
  // Without the old tip in origin, the fetch cannot supply it.
  if (!keepOldTipInOrigin) run(origin, "gc", "--quiet", "--prune=now");
  run(runner, "fetch", "--quiet", "--prune", "origin");
  run(runner, "reset", "--quiet", "--hard", "origin/main");
  run(runner, "reflog", "expire", "--expire=now", "--all");
  run(runner, "gc", "--quiet", "--prune=now");
  return { runner, run, fork, before, origin };
}

test("a rewritten push whose prior tip is fetchable resolves the merge base", (t) => {
  const f = rewrittenPushFixture(t, { keepOldTipInOrigin: true });
  assert.throws(() =>
    f.run(f.runner, "cat-file", "-e", `${f.before}^{commit}`),
  );
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: f.before },
    f.runner,
  );
  assert.equal(comparison.base, f.fork);
  assert.equal(comparison.requestedBase, f.before);
  assert.equal(comparison.baseSource, BaseSource.MergeBase);
});

test("a rewritten push whose prior tip is unavailable compares the empty tree", (t) => {
  const f = rewrittenPushFixture(t, { keepOldTipInOrigin: false });
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: f.before },
    f.runner,
  );
  assert.equal(f.run(f.runner, "ls-tree", comparison.base), "");
  assert.equal(comparison.requestedBase, f.before);
  assert.equal(comparison.baseSource, BaseSource.UnavailablePrior);
  // Every path of the head counts as changed, so the planner validates all.
  assert.deepEqual(
    f
      .run(f.runner, "diff", "--name-only", comparison.base, comparison.head)
      .split("\n"),
    ["LICENSE", "docs/guide.md"],
  );
  assert.equal(plan(f.runner, comparison.base, comparison.head).quality, true);
});

test("a missing prior commit with no origin still falls back for a push", (t) => {
  const f = rewrittenPushFixture(t, { keepOldTipInOrigin: true });
  f.run(f.runner, "remote", "remove", "origin");
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: f.before },
    f.runner,
  );
  assert.equal(comparison.baseSource, BaseSource.UnavailablePrior);
});

test("a missing base on a manual dispatch keeps failing", (t) => {
  const f = fixture(t);
  f.commit("docs/guide.md");
  assert.throws(() =>
    resolveComparison(
      {
        GITHUB_EVENT_NAME: ComparisonEvent.WorkflowDispatch,
        MANUAL_BASE: "f".repeat(40),
      },
      f.cwd,
    ),
  );
});

test("a push without a prior commit compares a local empty-tree commit", (t) => {
  const f = fixture(t);
  const head = f.commit("cmds/tool/main.go", "package main\n");
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: "0".repeat(40) },
    f.cwd,
  );
  assert.equal(comparison.head, head);
  assert.equal(comparison.requestedBase, "0".repeat(40));
  assert.equal(comparison.baseSource, BaseSource.EmptyTree);
  assert.equal(
    f.git("rev-list", "--parents", "-n", "1", comparison.base),
    comparison.base,
  );
  assert.equal(f.git("ls-tree", comparison.base), "");
  // The planner accepts the empty-tree commit although it is not an ancestor.
  assert.equal(plan(f.cwd, comparison.base, comparison.head).go, true);
});

// A commit encoding other than UTF-8. Git records a non-UTF-8 encoding in an
// `encoding` header of every commit object that it writes, which changes the
// SHA.
const LEGACY_COMMIT_ENCODING = "ISO-8859-1";

// Runs `callback` while the legacy commit encoding is configured through the
// command-scoped environment configuration (GIT_CONFIG_COUNT and its numbered
// keys), which every Git child of this process inherits, as a runner that sets
// `i18n.commitEncoding` for all of its jobs would. The previous environment is
// restored afterwards.
function withInheritedLegacyEncoding(callback) {
  const names = ["GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_2", "GIT_CONFIG_VALUE_2"];
  const saved = names.map((name) => [name, process.env[name]]);
  // `isolateGitEnvironment(process.env)` above sets the two fixture entries.
  assert.equal(process.env.GIT_CONFIG_COUNT, "2");
  process.env.GIT_CONFIG_COUNT = "3";
  process.env.GIT_CONFIG_KEY_2 = "i18n.commitEncoding";
  process.env.GIT_CONFIG_VALUE_2 = LEGACY_COMMIT_ENCODING;
  try {
    return callback();
  } finally {
    for (const [name, value] of saved) {
      if (value === undefined) {
        delete process.env[name];
      } else {
        process.env[name] = value;
      }
    }
  }
}

// What a Git child that inherits this process environment reads for the
// commit encoding in `cwd`.
const inheritedCommitEncoding = (cwd) =>
  execFileSync("git", ["config", "--get", "i18n.commitEncoding"], {
    cwd,
    encoding: "utf8",
    env: process.env,
  }).trim();

test("the empty-tree comparison commit has a fixed SHA in every checkout", (t) => {
  const first = fixture(t);
  first.commit("docs/guide.md");
  // A different identity, signing default and clock must not change the SHA.
  const second = fixture(t);
  second.git("config", "user.name", "Someone else");
  second.git("config", "commit.gpgsign", "true");
  // A legacy commit encoding in the repository configuration must not either.
  const third = fixture(t);
  third.git("config", "i18n.commitEncoding", LEGACY_COMMIT_ENCODING);
  assert.equal(inheritedCommitEncoding(third.cwd), LEGACY_COMMIT_ENCODING);
  for (const f of [first, second, third]) {
    const comparison = resolveComparison(
      { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: "0".repeat(40) },
      f.cwd,
    );
    assert.equal(comparison.base, EMPTY_TREE_COMMIT_SHA);
  }
});

test("the empty-tree comparison commit ignores an inherited legacy commit encoding", (t) => {
  const f = fixture(t);
  f.commit("docs/guide.md");
  const comparison = withInheritedLegacyEncoding(() => {
    // The check only means something when the setting reaches the Git child.
    assert.equal(inheritedCommitEncoding(f.cwd), LEGACY_COMMIT_ENCODING);
    return resolveComparison(
      { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: "0".repeat(40) },
      f.cwd,
    );
  });
  assert.equal(comparison.base, EMPTY_TREE_COMMIT_SHA);
  assert.doesNotMatch(f.git("cat-file", "-p", comparison.base), /^encoding /mu);
});

test("the formatter recreates the empty-tree comparison commit that a second checkout lacks", (t) => {
  const f = fixture(t);
  // The planner side writes the commit under a legacy commit encoding.
  f.git("config", "i18n.commitEncoding", LEGACY_COMMIT_ENCODING);
  f.commit("docs/guide.md", "# Guide\n");
  const head = f.commit("src/app.ts", "export const app = 1;\n");
  const comparison = resolveComparison(
    { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: "0".repeat(40) },
    f.cwd,
  );
  // The quality job runs in another checkout of the same commit; the local
  // comparison commit of the changes job was never pushed there.
  const clone = mkdtempSync(join(tmpdir(), "ci-comparison-clone-"));
  t.after(() => rmSync(clone, { recursive: true, force: true }));
  // A `file://` URL uses the transport, which copies only reachable objects; a
  // plain local path would hardlink the unreachable comparison commit too.
  execFileSync("git", ["clone", "--quiet", pathToFileURL(f.cwd).href, clone], {
    env: isolateGitEnvironment({ ...process.env }),
  });
  const cloneGit = (...args) =>
    execFileSync("git", args, {
      cwd: clone,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  assert.throws(() =>
    cloneGit("cat-file", "-e", `${comparison.base}^{commit}`),
  );
  // The formatter side recreates the commit under an inherited legacy commit
  // encoding too, and still produces the fixed SHA.
  const formatted = withInheritedLegacyEncoding(() => {
    assert.equal(inheritedCommitEncoding(clone), LEGACY_COMMIT_ENCODING);
    // Every formattable path of the head is checked, not only the last commit.
    return changedFormatFiles(clone, comparison.base, head);
  });
  assert.deepEqual(formatted, ["docs/guide.md", "src/app.ts"]);
  assert.equal(cloneGit("cat-file", "-t", comparison.base), "commit");
  assert.equal(cloneGit("rev-parse", comparison.base), EMPTY_TREE_COMMIT_SHA);
  // A regular ancestor comparison keeps its range.
  assert.deepEqual(changedFormatFiles(clone, f.fork, head), [
    "docs/guide.md",
    "src/app.ts",
  ]);
  assert.deepEqual(changedFormatFiles(clone, head, head), []);
});

test("the formatter still fails for any other missing base", (t) => {
  const f = fixture(t);
  const head = f.commit("docs/guide.md");
  // A SHA that is not the fixed empty-tree comparison commit is not recreated.
  assert.throws(() => changedFormatFiles(f.cwd, "a".repeat(40), head));
  assert.throws(() => changedFormatFiles(f.cwd, "0".repeat(40), head));
  // A tree SHA is not a commit.
  assert.throws(() =>
    changedFormatFiles(f.cwd, f.git("rev-parse", `${head}^{tree}`), head),
  );
});

test("the planner accepts no other unrelated base", (t) => {
  const f = fixture(t);
  const head = f.commit("docs/guide.md");
  // A parentless commit of a nonempty tree.
  const tree = f.git("rev-parse", `${head}^{tree}`);
  const unrelated = f.git("commit-tree", tree, "-m", "unrelated");
  assert.throws(
    () => plan(f.cwd, unrelated, head),
    /is not an ancestor of head/u,
  );
});

test("a push rejects an invalid or unknown prior commit", (t) => {
  const f = fixture(t);
  f.commit("docs/guide.md");
  const env = { GITHUB_EVENT_NAME: ComparisonEvent.Push };
  for (const before of [
    undefined,
    "",
    "main",
    "HEAD~1",
    "0",
    "0".repeat(39),
    "0".repeat(41),
  ]) {
    assert.throws(
      () => resolveComparison({ ...env, PUSH_BASE: before }, f.cwd),
      /PUSH_BASE must be a nonzero 40-character commit SHA/u,
    );
  }
  // A well-formed SHA that the checkout lacks and origin cannot supply falls
  // back to the conservative comparison instead of failing.
  assert.equal(
    resolveComparison({ ...env, PUSH_BASE: "a".repeat(40) }, f.cwd).baseSource,
    BaseSource.UnavailablePrior,
  );
});

test("a manual dispatch compares the merge base with origin/main by default", (t) => {
  const f = staleBaseFixture(t);
  f.git("update-ref", "refs/remotes/origin/main", f.mainTip);
  f.git("switch", "--quiet", "--detach", f.prHead);
  assert.deepEqual(
    resolveComparison(
      { GITHUB_EVENT_NAME: ComparisonEvent.WorkflowDispatch, MANUAL_BASE: "" },
      f.cwd,
    ),
    {
      base: f.fork,
      head: f.prHead,
      requestedBase: f.mainTip,
      baseSource: BaseSource.MergeBase,
    },
  );
});

test("a scheduled run compares the checkout with itself", (t) => {
  const f = staleBaseFixture(t);
  f.git("switch", "--quiet", "--detach", f.mainTip);
  assert.deepEqual(
    resolveComparison({ GITHUB_EVENT_NAME: ComparisonEvent.Schedule }, f.cwd),
    {
      base: f.mainTip,
      head: f.mainTip,
      requestedBase: f.mainTip,
      baseSource: BaseSource.Checkout,
    },
  );
});

test("a manual base input compares its merge base with the checkout", (t) => {
  const f = staleBaseFixture(t);
  f.git("branch", "base-branch", f.mainTip);
  f.git("switch", "--quiet", "--detach", f.prHead);
  const env = { GITHUB_EVENT_NAME: ComparisonEvent.WorkflowDispatch };
  // A base input that moved past the fork point, given as a branch or a SHA.
  for (const input of ["base-branch", f.mainTip]) {
    assert.deepEqual(
      resolveComparison({ ...env, MANUAL_BASE: input }, f.cwd),
      {
        base: f.fork,
        head: f.prHead,
        requestedBase: f.mainTip,
        baseSource: BaseSource.MergeBase,
      },
      input,
    );
  }
  // An ancestor input is its own merge base.
  assert.equal(
    resolveComparison({ ...env, MANUAL_BASE: f.fork }, f.cwd).base,
    f.fork,
  );
  // Option-like and unknown inputs are rejected, not passed as Git options.
  const marker = join(f.cwd, "option-output");
  for (const input of [
    `--output=${marker}`,
    "missing-branch",
    "a".repeat(40),
  ]) {
    assert.throws(() =>
      resolveComparison({ ...env, MANUAL_BASE: input }, f.cwd),
    );
  }
  assert.equal(existsSync(marker), false);
});

test("a revision without a common ancestor fails", (t) => {
  const f = fixture(t);
  const head = f.commit("docs/guide.md");
  const tree = f.git("rev-parse", `${head}^{tree}`);
  const unrelated = f.git("commit-tree", tree, "-m", "unrelated");
  assert.throws(
    () =>
      resolveComparison(
        { GITHUB_EVENT_NAME: ComparisonEvent.Push, PUSH_BASE: unrelated },
        f.cwd,
      ),
    /have no common ancestor/u,
  );
});

test("an unsupported event fails", (t) => {
  const f = fixture(t);
  for (const event of [undefined, "", "pull_request_target", "merge_group"]) {
    assert.throws(
      () => resolveComparison({ GITHUB_EVENT_NAME: event }, f.cwd),
      /Unsupported comparison event/u,
    );
  }
});

test("the resolver gives the same comparison from a subdirectory", (t) => {
  const f = staleBaseFixture(t);
  const env = {
    GITHUB_EVENT_NAME: ComparisonEvent.PullRequest,
    PR_HEAD: f.prHead,
  };
  assert.deepEqual(
    resolveComparison(env, join(f.cwd, "docs")),
    resolveComparison(env, f.cwd),
  );
});

test("main() appends to both destinations and logs one record", (t) => {
  const f = staleBaseFixture(t);
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  writeFileSync(output, "prior=kept\n");
  writeFileSync(summary, "Prior summary\n");
  const result = spawnSync(process.execPath, [script], {
    cwd: f.cwd,
    encoding: "utf8",
    env: cliEnvironment({
      GITHUB_EVENT_NAME: ComparisonEvent.PullRequest,
      PR_HEAD: f.prHead,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
    }),
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    readFileSync(output, "utf8"),
    `prior=kept\nbase=${f.mainTip}\nhead=${f.merge}\n`,
  );
  assert.equal(
    readFileSync(summary, "utf8"),
    `Prior summary\nValidation revision: ${f.merge}\nComparison: ${f.mainTip}..${f.merge}\n`,
  );
  assert.deepEqual(JSON.parse(result.stdout), {
    event: "ci_comparison",
    eventName: ComparisonEvent.PullRequest,
    base: f.mainTip,
    head: f.merge,
    requestedBase: f.mainTip,
    baseSource: BaseSource.MergeParent,
  });
  assert.equal(result.stderr, "");
});

test("an unusable publication destination leaves the other untouched", (t) => {
  const f = fixture(t);
  const directory = join(f.cwd, "directory");
  const existing = join(f.cwd, "existing");
  const missing = join(f.cwd, "missing");
  const prior = Buffer.from([0xff, 0x00, 0x0a]);
  mkdirSync(directory);
  writeFileSync(existing, prior);

  for (const [output, summary] of [
    [existing, directory],
    [missing, directory],
    [directory, existing],
  ]) {
    const result = spawnSync(process.execPath, [script], {
      cwd: f.cwd,
      encoding: "utf8",
      env: cliEnvironment({
        GITHUB_EVENT_NAME: ComparisonEvent.Schedule,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
      }),
    });
    assert.equal(result.status, 2);
    assert.equal(result.stdout, "");
    const record = JSON.parse(result.stderr);
    assert.equal(record.event, "ci_comparison_error");
    assert.ok(record.message.includes(directory));
    assert.deepEqual(readFileSync(existing), prior);
    assert.equal(existsSync(missing), false);
  }
});

test("a partial summary write restores both publication destinations", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  const priorOutput = Buffer.from([0xff, 0x00, 0x0a]);
  const priorSummary = Buffer.from("Prior summary\n");
  const env = {
    GITHUB_EVENT_NAME: ComparisonEvent.Schedule,
    GITHUB_OUTPUT: output,
    GITHUB_STEP_SUMMARY: summary,
  };

  for (const existing of [false, true]) {
    if (existing) {
      writeFileSync(output, priorOutput);
      writeFileSync(summary, priorSummary);
    }
    const append = fs.appendFileSync;
    const mock = t.mock.method(fs, "appendFileSync", (fd, contents) => {
      if (!contents.startsWith("Validation revision:")) {
        append(fd, contents);
        return;
      }
      append(fd, contents.slice(0, 8));
      throw new Error("Simulated summary write failure");
    });
    syncBuiltinESMExports();
    try {
      assert.throws(() => main(env, f.cwd), /Simulated summary write failure/u);
    } finally {
      mock.mock.restore();
      syncBuiltinESMExports();
    }
    if (existing) {
      assert.deepEqual(readFileSync(output), priorOutput);
      assert.deepEqual(readFileSync(summary), priorSummary);
    } else {
      assert.equal(existsSync(output), false);
      assert.equal(existsSync(summary), false);
    }
  }
});

test("a failed resolution prints one error record and writes nothing", (t) => {
  const f = staleBaseFixture(t);
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  const result = spawnSync(process.execPath, [script], {
    cwd: f.cwd,
    encoding: "utf8",
    env: cliEnvironment({
      GITHUB_EVENT_NAME: ComparisonEvent.PullRequest,
      PR_HEAD: f.mainTip,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
    }),
  });
  assert.equal(result.status, 2);
  assert.equal(result.stdout, "");
  // The whole stderr is the one record: a Git child must not add its own text.
  const record = JSON.parse(result.stderr);
  assert.equal(record.event, "ci_comparison_error");
  assert.match(record.message, /is not the test merge commit/u);
  assert.equal(existsSync(output), false);
  assert.equal(existsSync(summary), false);
});

test("a failed Git call prints one error record that keeps the Git diagnostic", (t) => {
  const f = staleBaseFixture(t);
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  const result = spawnSync(process.execPath, [script], {
    cwd: f.cwd,
    encoding: "utf8",
    env: cliEnvironment({
      GITHUB_EVENT_NAME: ComparisonEvent.WorkflowDispatch,
      MANUAL_BASE: "missing-branch",
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
    }),
  });
  assert.equal(result.status, 2);
  assert.equal(result.stdout, "");
  // Git's own `fatal:` line must reach the record, not the process stderr.
  const record = JSON.parse(result.stderr);
  assert.equal(record.event, "ci_comparison_error");
  assert.match(record.message, /fatal:/u);
  assert.equal(existsSync(output), false);
  assert.equal(existsSync(summary), false);
});

test("the CLI rejects a non-UTF-8 checkout path even when its decoded sibling exists", (t) => {
  if (process.platform === "win32") {
    return t.skip("file system cannot hold a non-UTF-8 name");
  }
  const f = staleBaseFixture(t);
  const parent = mkdtempSync(join(tmpdir(), "ci-comparison-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  // Move the checkout to `<parent>/caf\xe9`; the test process cannot address
  // it with a string, so the CLI is started through `/bin/sh`.
  const raw = Buffer.from([0x63, 0x61, 0x66, 0xe9]);
  if (tryNamedEntry(parent, raw, (path) => renameSync(f.cwd, path)) === null) {
    return t.skip("file system cannot hold a non-UTF-8 name");
  }
  const output = join(parent, "output");
  const summary = join(parent, "summary");
  const env = cliEnvironment({
    GITHUB_EVENT_NAME: ComparisonEvent.Schedule,
    GITHUB_OUTPUT: output,
    GITHUB_STEP_SUMMARY: summary,
  });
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
  // `process.cwd()` of a process in the raw checkout names this directory, so
  // a resolver that reopens that string would run Git in the sibling. The
  // sibling holds the same history plus one commit, so its HEAD differs.
  const sibling = join(parent, "caf\ufffd");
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

  for (const subdirectory of [".", "docs"]) {
    const result = inRawCheckout(subdirectory, process.execPath, [script]);
    const label = `${subdirectory}\n${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, label);
    assert.equal(result.stdout, "", label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, label);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_comparison_error", label);
    assert.match(record.message, /checkout path is not valid UTF-8/u, label);
    assert.match(record.message, /caf\\xe9/u, label);
    assert.equal(existsSync(output), false, label);
    assert.equal(existsSync(summary), false, label);
  }

  // The decoded sibling is a valid checkout that the resolver still accepts,
  // with its own HEAD.
  const ok = spawnSync(process.execPath, [script], {
    cwd: sibling,
    encoding: "utf8",
    env,
  });
  assert.equal(ok.status, 0, ok.stderr);
  assert.equal(JSON.parse(ok.stdout).head, siblingGit("rev-parse", "HEAD"));
});

test("main() fails before resolving when a publication target is unset", (t) => {
  const f = fixture(t);
  f.commit("docs/guide.md");
  for (const missing of ["GITHUB_OUTPUT", "GITHUB_STEP_SUMMARY"]) {
    const env = {
      GITHUB_EVENT_NAME: ComparisonEvent.Push,
      PUSH_BASE: f.fork,
      GITHUB_OUTPUT: join(f.cwd, "output"),
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
    };
    delete env[missing];
    assert.throws(
      () => main(env, f.cwd),
      new RegExp(`${missing} is not set`, "u"),
    );
    assert.equal(existsSync(join(f.cwd, "output")), false);
    assert.equal(existsSync(join(f.cwd, "summary")), false);
  }
});

function assertWorkflowComparisonStep(workflow) {
  const text = workflow.replaceAll("\r\n", "\n");
  const start = text.indexOf("      - name: Resolve affected comparison\n");
  assert.ok(start >= 0, "Expected CI to resolve the affected comparison");
  const end = text.indexOf("      - name: Select affected validation\n", start);
  assert.ok(
    end > start,
    "Expected CI to select validation after the comparison",
  );

  const step = text.slice(start, end);
  assert.match(
    step,
    /^        id: comparison$/mu,
    "Expected the comparison ID",
  );
  assert.match(
    step,
    /^        run: node scripts\/ci\/comparison\.mjs$/mu,
    "Expected the comparison command",
  );
  assert.doesNotMatch(text, /github\.event\.pull_request\.base\b/u);
}

const ciWorkflow = readFileSync(
  join(root, ".github/workflows/CI.yml"),
  "utf8",
).replaceAll("\r\n", "\n");
for (const [name, lineEnding] of [
  ["LF", "\n"],
  ["CRLF", "\r\n"],
]) {
  const workflow = ciWorkflow.replaceAll("\n", lineEnding);

  test(`comparison events are the CI.yml triggers (${name})`, () => {
    assertWorkflowEvents(workflow);
    const missingEvent = workflow.replace(`  pull_request:${lineEnding}`, "");
    assert.throws(() => assertWorkflowEvents(missingEvent), {
      operator: "deepStrictEqual",
      message: /pull_request/u,
    });
  });

  test(`CI resolves the comparison with this script and never reads the payload base (${name})`, () => {
    assertWorkflowComparisonStep(workflow);
    for (const [line, error] of [
      ["        id: comparison", /Expected the comparison ID/u],
      [
        "        run: node scripts/ci/comparison.mjs",
        /Expected the comparison command/u,
      ],
    ]) {
      const missingLine = workflow.replace(`${line}${lineEnding}`, "");
      assert.throws(() => assertWorkflowComparisonStep(missingLine), error);
    }
  });
}
