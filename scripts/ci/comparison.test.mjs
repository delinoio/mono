// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import fs, {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  BaseSource,
  ComparisonEvent,
  main,
  resolveComparison,
} from "./comparison.mjs";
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

  # pull_request_target:
  workflow_dispatch:
    inputs:
      base:
        type: string
  push:
    branches: [main]
  merge_group:
  pull_request:
jobs:
  pull_request_target:
`;
  assertWorkflowEvents(workflow);
});

test("the trigger check rejects extra, missing, and repeated events", () => {
  const workflow = `on:
  pull_request:
  merge_group:
  push:
  workflow_dispatch:
  schedule:
`;
  const pullRequest = "  pull_request:\n";
  assert.throws(
    () =>
      assertWorkflowEvents(
        workflow.replace(pullRequest, `${pullRequest}  pull_request_target:\n`),
      ),
    { operator: "deepStrictEqual", message: /pull_request_target/u },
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

// Builds a merge queue branch as GitHub creates it: the base branch revision
// followed by the squashed queued pull requests, the last of which is the
// entry that the run validates. `refs/remotes/origin/main` is the base branch
// tip that the checkout fetched.
function mergeGroupFixture(t) {
  const f = fixture(t);
  const ahead = f.commit("cmds/tool/main.go", "package main\n");
  const head = f.commit("docs/guide.md");
  f.git("update-ref", "refs/remotes/origin/main", f.fork);
  return { ...f, ahead, head };
}

const mergeGroupEnv = Object.freeze({
  GITHUB_EVENT_NAME: ComparisonEvent.MergeGroup,
  MERGE_GROUP_BASE_REF: "refs/heads/main",
});

test("a merge queue run compares every queued change that the base branch does not contain", (t) => {
  const f = mergeGroupFixture(t);
  const comparison = resolveComparison(mergeGroupEnv, f.cwd);
  assert.deepEqual(comparison, {
    base: f.fork,
    head: f.head,
    requestedBase: f.fork,
    baseSource: BaseSource.MergeBase,
  });
  // With HEADGREEN, a passing run also merges the entry ahead, so the
  // documentation-only entry selects the Go checks of the entry ahead.
  assert.equal(plan(f.cwd, comparison.base, comparison.head).go, true);
});

test("a merge queue run skips the entries that the base branch already contains", (t) => {
  const f = mergeGroupFixture(t);
  // GitHub merged the entry ahead while this run waited.
  f.git("update-ref", "refs/remotes/origin/main", f.ahead);
  const comparison = resolveComparison(mergeGroupEnv, f.cwd);
  assert.deepEqual(comparison, {
    base: f.ahead,
    head: f.head,
    requestedBase: f.ahead,
    baseSource: BaseSource.MergeBase,
  });
  assert.equal(plan(f.cwd, comparison.base, comparison.head).go, false);
});

test("a merge queue run compares the merge base with a base branch tip that the group does not contain", (t) => {
  const f = mergeGroupFixture(t);
  // The base branch gained a commit after GitHub created the group.
  f.git("switch", "--quiet", "-c", "newer-base", f.fork);
  const newerBase = f.commit("crates/tool/src/lib.rs");
  f.git("update-ref", "refs/remotes/origin/main", newerBase);
  f.git("switch", "--quiet", "--detach", f.head);
  const comparison = resolveComparison(mergeGroupEnv, f.cwd);
  assert.deepEqual(comparison, {
    base: f.fork,
    head: f.head,
    requestedBase: newerBase,
    baseSource: BaseSource.MergeBase,
  });
  assert.equal(plan(f.cwd, comparison.base, comparison.head).rust, false);
  assert.equal(plan(f.cwd, comparison.base, comparison.head).go, true);
});

test("a merge queue run rejects an invalid or unknown base branch", (t) => {
  const f = mergeGroupFixture(t);
  for (const baseRef of [
    undefined,
    "",
    "main",
    "refs/tags/main",
    "refs/heads/",
    "refs/heads/main/",
    "refs/heads/../main",
    "refs/heads/-main",
    "refs/heads/main..dev",
  ]) {
    assert.throws(
      () =>
        resolveComparison(
          { ...mergeGroupEnv, MERGE_GROUP_BASE_REF: baseRef },
          f.cwd,
        ),
      /MERGE_GROUP_BASE_REF must be a branch ref/u,
      String(baseRef),
    );
  }
  assert.throws(() =>
    resolveComparison(
      { ...mergeGroupEnv, MERGE_GROUP_BASE_REF: "refs/heads/missing" },
      f.cwd,
    ),
  );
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
  assert.throws(() =>
    resolveComparison({ ...env, PUSH_BASE: "a".repeat(40) }, f.cwd),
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
  for (const event of [undefined, "", "pull_request_target", "merge_queue"]) {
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
  const record = JSON.parse(result.stderr.trim().split("\n").at(-1));
  assert.equal(record.event, "ci_comparison_error");
  assert.match(record.message, /is not the test merge commit/u);
  assert.equal(existsSync(output), false);
  assert.equal(existsSync(summary), false);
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
