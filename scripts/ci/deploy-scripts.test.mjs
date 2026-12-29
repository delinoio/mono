// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the shell steps of `.github/workflows/deploy.yml`:
// `check-pending-changesets.sh` (against a stubbed `gh`),
// `select-deploy-artifacts.sh` (against paginated Actions responses),
// `deploy-provider.sh` and `deploy-targets.sh` (against stubbed CLIs), and
// `deploy-release.sh` and `release-recovery.sh`
// (against a local bare remote). `vps-host-scripts.test.mjs` covers the
// scripts that run on the VPS host.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { delimiter, dirname, join } from "node:path";
import test from "node:test";
import { baseEnv, root, scratch, shellStub, skip } from "./deploy-fixtures.mjs";
import { main as deployPlan } from "./deploy-plan.mjs";
import { deadlineSkipReason } from "./fixture-deadline.mjs";
import { workflowJob } from "./workflow-job.mjs";

const guard = join(root, "scripts/ci/check-pending-changesets.sh");
const release = join(root, "scripts/ci/deploy-release.sh");
const recovery = join(root, "scripts/ci/release-recovery.sh");
const targetsEnv = { ...baseEnv };
delete targetsEnv.BUILD_VARIABLES;
delete targetsEnv.SITES_ROOT;
// `check-pending-changesets.sh` exits early when the host exports
// `RUNS_ONLY=true`, and `deploy-targets.sh` runs the program in `VPS_DEPLOY`
// over SSH instead of its default `vps-deploy.sh`. Drop both so the fixtures
// that spread `targetsEnv` see the documented defaults. Per-test `env`
// overrides are spread after `targetsEnv` and still reach the scripts.
delete targetsEnv.RUNS_ONLY;
delete targetsEnv.VPS_DEPLOY;
const provider = join(root, "scripts/ci/deploy-provider.sh");

// Stale-plan diagnostics name the Changesets paths literally, so the expected
// patterns escape every period. An unescaped period would also accept
// diagnostics that name a different path.
const staleChangedA = /plan is stale: \.changeset\/a\.md changed on main/;
const staleReleasedA = /plan is stale: \.changeset\/a\.md is no longer on main/;
const staleMissingDirectory =
  /plan is stale: the \.changeset directory is no longer on main/;

function readYamlFixture(path) {
  return readFileSync(join(root, path), "utf8").replaceAll("\r\n", "\n");
}

// A `gh` stub that answers `gh api <path> [--jq <filter>]` from a JSON map of
// path prefix to a list of responses. Each response is used once, and the
// last one repeats. A response is {body, stderr?} for JSON, {raw} for raw
// stdout or {error} for failure.
function stubGh(dir, responses) {
  const bin = join(dir, "bin");
  mkdirSync(bin);
  // The stub uses require(); keep it CommonJS even when the scratch directory
  // sits inside a package with "type": "module".
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  writeFileSync(join(dir, "responses.json"), JSON.stringify(responses));
  writeFileSync(join(dir, "calls.json"), "{}");
  const stub = join(bin, "gh");
  writeFileSync(
    stub,
    `#!/usr/bin/env node
const fs = require("node:fs");
const { execFileSync } = require("node:child_process");
const dir = ${JSON.stringify(dir)};
const args = process.argv.slice(2);
const path = args[1];
if (process.env.GH_STUB_ARGS_LOG) fs.appendFileSync(process.env.GH_STUB_ARGS_LOG, path + "\\n");
const jq = args.includes("--jq") ? args[args.indexOf("--jq") + 1] : null;
const responses = JSON.parse(fs.readFileSync(dir + "/responses.json", "utf8"));
const calls = JSON.parse(fs.readFileSync(dir + "/calls.json", "utf8"));
const key = Object.keys(responses).find((prefix) => path.startsWith(prefix));
if (!key) { process.stderr.write("gh: Not Found (HTTP 404)\\n"); process.exit(1); }
const count = calls[key] ?? 0;
calls[key] = count + 1;
fs.writeFileSync(dir + "/calls.json", JSON.stringify(calls));
const list = responses[key];
const response = list[Math.min(count, list.length - 1)];
if (response.args && JSON.stringify(args.slice(2)) !== JSON.stringify(response.args)) {
  process.stderr.write("gh: unexpected arguments\\n"); process.exit(1);
}
if (response.error) { process.stderr.write(response.error + "\\n"); process.exit(1); }
if (response.stderr) process.stderr.write(response.stderr + "\\n");
const body = response.raw ?? JSON.stringify(response.body);
process.stdout.write(jq === null ? body : execFileSync("jq", ["-r", jq], { input: body }));
`,
  );
  chmodSync(stub, 0o755);
  return bin;
}

const plannedSha = "c".repeat(40);
const blobA = "a".repeat(40);
const blobNew = "b".repeat(40);

function writeChangesetPlan(dir, sha, blobs, consumedBlobs = blobs) {
  const file = join(dir, "changeset-plan.json");
  writeFileSync(file, JSON.stringify({ sha, blobs, consumedBlobs }));
  return file;
}

function guardFixture(
  t,
  responses,
  blobs,
  { runsOnly = false, planFile, sha = plannedSha } = {},
) {
  const dir = scratch(t);
  const bin = stubGh(dir, {
    [mainBranch]: [mainBranchResponse()],
    [comparePath(sha)]: [compareResponse()],
    ...responses,
  });
  const env = {
    ...baseEnv,
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
    CHANGESET_PLAN_FILE: planFile ?? writeChangesetPlan(dir, sha, blobs),
    REPOSITORY: "owner/repo",
    WORKFLOW: "deploy.yml",
    GITHUB_RUN_NUMBER: "7",
    RUNS_ONLY: String(runsOnly),
    SHA: sha,
    GH_TOKEN: "token",
    CHECK_RETRY_DELAY: "0",
    GH_STUB_ARGS_LOG: join(dir, "args.log"),
  };
  writeFileSync(env.GH_STUB_ARGS_LOG, "");
  return () => ({
    ...spawnSync("bash", [guard], { encoding: "utf8", env }),
    calls: JSON.parse(readFileSync(join(dir, "calls.json"), "utf8")),
    args: readFileSync(env.GH_STUB_ARGS_LOG, "utf8"),
  });
}

function runGuard(t, responses, blobs, options) {
  return guardFixture(t, responses, blobs, options)();
}

function requestedPages(args, endpoint) {
  return args
    .split("\n")
    .map((path) => new URL(path, "https://api.github.com/"))
    .filter((url) => url.pathname === endpoint)
    .map((url) => url.searchParams.get("page"));
}

const runPage = (entries) => ({
  body: {
    workflow_runs: entries.map(
      ([run_number, status, conclusion = null, run_attempt = 1]) => ({
        id: 1000 + run_number,
        run_number,
        status,
        conclusion,
        run_attempt,
      }),
    ),
  },
});
// Each argument is one page of runs, newest first. An empty page follows.
const runPages = (...pages) => ({
  "repos/owner/repo/actions/workflows/deploy.yml/runs": [
    ...pages.map(runPage),
    runPage([]),
  ],
});
const runs = (...entries) => runPages(entries);
// One page of jobs, then an empty page. More pages: pass arrays.
// The guard must list the jobs of every attempt with `filter=all`. The stub
// matches path prefixes, so a request with another filter finds no response.
const jobPages = (runNumber, ...pages) => ({
  [`repos/owner/repo/actions/runs/${1000 + runNumber}/jobs?filter=all&per_page=100`]:
    [
      ...pages.map((startedAt) => ({
        body: { jobs: startedAt.map((started_at) => ({ started_at })) },
      })),
      { body: { jobs: [] } },
    ],
});
const jobs = (runNumber, ...startedAt) => jobPages(runNumber, startedAt);
function runHistoryAtLimit(lastRun = [8, "queued", null, 2]) {
  const pages = Array.from({ length: 10 }, (_, page) =>
    Array.from({ length: 100 }, (_, row) => [
      1007 - page * 100 - row,
      "pending",
    ]),
  );
  pages[9][98] = [9, "completed", "cancelled"];
  pages[9][99] = lastRun;
  return { ...runPages(...pages), ...jobs(9), ...jobs(8) };
}

const runHistoryLimitError =
  /Could not verify the plan: GitHub's workflow run history limit of 1,000 results .* Start a new deployment/;

const trees = "repos/owner/repo/git/trees";
const mainBranch = "repos/owner/repo/branches/main";
const mainSha = "1".repeat(40);
const rootSha = "e".repeat(40);
const rootTree = `${trees}/${rootSha}`;
const treeSha = "d".repeat(40);
const changesetTree = `${trees}/${treeSha}`;
const mainBranchResponse = (sha = mainSha, tree = rootSha) => ({
  body: { commit: { sha, commit: { tree: { sha: tree } } } },
});
const comparePath = (base = plannedSha, head = mainSha) =>
  `repos/owner/repo/compare/${base}...${head}`;
// `baseTree` is the root tree of the planned revision. By default, it is the
// tree of `main`, so the guard does not need to read it.
const compareResponse = (status = "ahead", baseTree = rootSha) => ({
  body: { status, base_commit: { commit: { tree: { sha: baseTree } } } },
});
const treeEntry = (path, sha, type = "blob") => ({ path, sha, type });
const treeResponse = (sha, tree) => ({ body: { sha, tree, truncated: false } });
const mainTreeResponse = (subtree = treeSha, root = rootSha) =>
  treeResponse(root, [treeEntry(".changeset", subtree, "tree")]);
const changesetTrees = (entries) => ({
  [rootTree]: [mainTreeResponse()],
  [changesetTree]: [treeResponse(treeSha, entries)],
});
const changeset = (id, sha) => changesetTrees([treeEntry(`${id}.md`, sha)]);
// The guard must not compare the planned commit with main or read the root
// tree or the `.changeset` subtree before it knows that the run history is
// complete. Returns the requests of the args log that do so.
const forbiddenPlanLookups = (args) =>
  args
    .split("\n")
    .filter(
      (line) =>
        line.startsWith("repos/owner/repo/compare/") ||
        line.startsWith(`${trees}/`),
    );

test("deploy.yml keeps pending runs in the concurrency queue", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const block = workflow.match(/^concurrency:\n((?:  .*\n|\n)+)/m);
  assert.ok(block, "deploy.yml has a workflow-level concurrency block");
  const keys = block[1]
    .split("\n")
    .filter((line) => /^  [a-z-]+:/.test(line))
    .map((line) => line.trim());
  assert.ok(keys.includes("queue: max"));
  assert.ok(keys.includes("cancel-in-progress: false"));
  assert.deepEqual(
    keys.filter((key) => key.startsWith("group:")),
    [
      "group: ${{ github.ref == 'refs/heads/main' && 'deploy' || format('deploy-rejected-{0}', github.run_id) }}",
    ],
    "Main dispatches share the deploy group and each non-main dispatch has its own group",
  );
  // actionlint v1.7.12 rejects `queue`; the exception must name only that
  // diagnostic and only this workflow.
  const lint = readYamlFixture(".github/actionlint.yaml");
  assert.match(
    lint,
    /^paths:\n {2}\.github\/workflows\/deploy\.yml:\n {4}ignore:\n {6}- 'unexpected key "queue" for "concurrency" section\.\*'\n$/m,
  );
  assert.equal(lint.match(/^ {2}\.github\/workflows\//gm)?.length, 1);
});

test("Deploy always plans pending changesets and leaves Linux images to OwnSand", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  assert.match(workflow, /^on:\n  workflow_dispatch:\n\S/m);
  assert.doesNotMatch(workflow, /linux-image|images\/linux\//);
  for (const name of [
    "Read pending changesets",
    "Select and order deployables",
  ]) {
    assert.doesNotMatch(workflowStep(workflow, "plan", name), /^ +if:/m);
  }
});

test("OwnSand publishes Linux images from main after both native builds", () => {
  const workflow = readYamlFixture(".github/workflows/ownsand-linux-image.yml");
  assert.match(workflow, /^on:\n  workflow_dispatch:\n\S/m);
  assert.ok(workflow.includes("group: ownsand-linux-image-${{ github.ref }}"));
  assert.doesNotMatch(workflow, /changeset|deploy-plan/);

  const build = deployJob(workflow, "build");
  const publish = deployJob(workflow, "publish");
  assert.match(build, /^    if: github\.ref == 'refs\/heads\/main'$/m);
  assert.match(build, /- arch: amd64\n +runner: ubuntu-24\.04$/m);
  assert.match(build, /- arch: arm64\n +runner: ubuntu-24\.04-arm$/m);
  assert.doesNotMatch(build, /environment:|secrets\./);
  assert.match(publish, /^    needs: build$/m);
  assert.match(publish, /^ +arch: \[amd64, arm64\]$/m);
  assert.match(publish, /^    environment: releases$/m);
  for (const job of [build, publish]) {
    assert.ok(
      job.includes("name: linux-image-${{ matrix.arch }}-${{ github.run_id }}"),
    );
  }
});

test("guard passes a current plan", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"], [6, "completed"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /The plan is current/);
});

test(
  "guard parses successful API responses that also have diagnostics",
  { skip },
  (t) => {
    const stderr = "GitHub CLI notice on stderr";
    const result = runGuard(
      t,
      {
        "repos/owner/repo/actions/workflows/deploy.yml/runs": [
          { ...runPage([[8, "completed", "cancelled"]]), stderr },
          { ...runPage([[7, "in_progress"]]), stderr },
        ],
        "repos/owner/repo/actions/runs/1008/jobs": [
          { body: { jobs: [{ started_at: null }] }, stderr },
          { body: { jobs: [] }, stderr },
        ],
        [mainBranch]: [{ ...mainBranchResponse(), stderr }],
        [comparePath()]: [{ ...compareResponse(), stderr }],
        [rootTree]: [{ ...mainTreeResponse(), stderr }],
        [changesetTree]: [
          { ...treeResponse(treeSha, [treeEntry("a.md", blobA)]), stderr },
        ],
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.args, /branch=main&per_page=100&page=2/);
    assert.match(result.args, /filter=all&per_page=100&page=2/);
    assert.match(
      result.stdout,
      /Ignoring run #8: no job of any attempt started/,
    );
    assert.match(result.stdout, /The plan is current/);
  },
);

test("guard ignores a newer run that waits in the queue", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "pending"], [7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
});

test("guard stops a rerun after a newer run started", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([9, "completed"], [8, "pending"], [7, "completed"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1);
  assert.match(
    result.stdout,
    /plan is stale: run #9 .* started after this run #7/,
  );
});

test("guard stops a rerun after a newer run is in progress", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "in_progress"], [7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    result.stdout,
    /plan is stale: run #8 .* started after this run #7/,
  );
});

test("guard ignores a newer run cancelled in the queue", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs(
        [9, "pending"],
        [8, "completed", "cancelled"],
        [7, "in_progress"],
      ),
      ...jobs(8),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /Ignoring run #8/);
});

test(
  "guard stops a rerun after a newer run was cancelled mid-deploy",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "completed", "cancelled"], [7, "completed", "failure"]),
        // The started job is not the first job on the page, so a selector that
        // reads only the first job would miss it.
        ...jobs(8, null, "2026-11-18T00:00:00Z"),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
    // The jobs of every attempt count, not only the latest attempt.
    assert.match(result.args, /actions\/runs\/1008\/jobs\?filter=all&/);
  },
);

test("guard reads further pages until it reaches this run", { skip }, (t) => {
  const cancelled = Array.from({ length: 100 }, (_, i) => [
    110 - i,
    "completed",
    "cancelled",
  ]);
  const jobsOfCancelled = Object.assign({}, ...cancelled.map(([n]) => jobs(n)));
  const result = runGuard(
    t,
    {
      ...runPages(cancelled, [
        [8, "completed", "failure"],
        [7, "in_progress"],
      ]),
      ...jobsOfCancelled,
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(
    result.stdout,
    /plan is stale: run #8 .* started after this run #7/,
  );
  assert.deepEqual(
    requestedPages(
      result.args,
      "/repos/owner/repo/actions/workflows/deploy.yml/runs",
    ),
    ["1", "2"],
  );
});

test(
  "guard rejects incomplete workflow run history in both modes",
  { skip },
  (t) => {
    for (const runsOnly of [false, true]) {
      const result = runGuard(
        t,
        {
          ...runHistoryAtLimit(),
          ...changeset("a", blobA),
        },
        { a: blobA },
        { runsOnly },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, runHistoryLimitError);
      assert.match(result.stdout, /Ignoring run #9/);
      assert.match(result.stdout, /Ignoring run #8/);
      assert.deepEqual(forbiddenPlanLookups(result.args), []);
    }
  },
);

test(
  "guard accepts a boundary at the workflow run history limit",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runHistoryAtLimit([6, "completed", "success"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is current/);
  },
);

test(
  "guard accepts shorter workflow run history without a boundary",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "pending"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is current/);
  },
);

test(
  "guard reports a stale plan when jobs confirm a newer run at the history limit",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runHistoryAtLimit(),
        ...jobs(8, "2026-11-18T00:00:00Z"),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
    assert.doesNotMatch(result.stdout, runHistoryLimitError);
  },
);

test("guard lists only runs on main", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.args, /runs\?branch=main&/);
});

test(
  "guard stops a rerun while a newer deployed run waits to rerun",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "queued", null, 2], [7, "in_progress"]),
        ...jobs(8, "2026-11-18T00:00:00Z"),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /plan is stale: run #8 .* started after this run #7/,
    );
  },
);

test(
  "guard ignores a queued rerun in which no job ever started",
  { skip },
  (t) => {
    const result = runGuard(
      t,
      {
        ...runs([8, "pending", null, 2], [7, "in_progress"]),
        ...jobs(8),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /Ignoring run #8/);
  },
);

test("guard reports a rewound main as stale", { skip }, (t) => {
  for (const compare of ["behind", "diverged"]) {
    const result = runGuard(
      t,
      {
        [comparePath()]: [compareResponse(compare)],
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, compare);
    assert.match(result.stdout, /main no longer contains the planned revision/);
  }
});

test("guard reads every jobs page of a cancelled newer run", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([8, "completed", "cancelled"], [7, "in_progress"]),
      ...jobPages(8, Array(100).fill(null), ["2026-11-18T00:00:00Z"]),
      ...changeset("a", blobA),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /plan is stale: run #8/);
  assert.deepEqual(
    requestedPages(result.args, "/repos/owner/repo/actions/runs/1008/jobs"),
    ["1", "2"],
  );
});

// Include valid JSON with invalid IDs, SHAs, revisions, and subsets.
function invalidChangesetPlans(sha, blobs, id) {
  const valid = { sha, blobs, consumedBlobs: blobs };
  return [
    undefined,
    "",
    "{",
    `${JSON.stringify(valid)}\nnull`,
    JSON.stringify({ ...valid, sha: "0".repeat(40) }),
    JSON.stringify({ ...valid, blobs: {} }),
    JSON.stringify({ ...valid, blobs: { [id]: "short" } }),
    JSON.stringify({ ...valid, blobs: { [id]: `${blobA}\n` } }),
    JSON.stringify({ ...valid, blobs: { "../bad": blobA } }),
    JSON.stringify({ ...valid, consumedBlobs: null }),
    JSON.stringify({ ...valid, consumedBlobs: { missing: blobA } }),
    JSON.stringify({ ...valid, consumedBlobs: { [id]: "f".repeat(40) } }),
  ];
}

function invalidPlanFile(t, contents) {
  const file = join(scratch(t), "changeset-plan.json");
  if (contents !== undefined) writeFileSync(file, contents);
  return file;
}

test(
  "guard rejects missing or invalid plan metadata in both modes",
  { skip },
  (t) => {
    for (const contents of invalidChangesetPlans(
      plannedSha,
      { a: blobA },
      "a",
    )) {
      const planFile = invalidPlanFile(t, contents);
      for (const runsOnly of [false, true]) {
        const result = runGuard(t, {}, null, { runsOnly, planFile });
        assert.equal(result.status, 1, String(contents));
        assert.match(
          result.stdout,
          /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
        );
        assert.deepEqual(result.calls, {});
      }
    }
  },
);

test("guard annotates an unset or malformed run number", { skip }, (t) => {
  for (const runNumber of [undefined, "", "abc"]) {
    const dir = scratch(t);
    const bin = stubGh(dir, {});
    const env = {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      CHANGESET_PLAN_FILE: writeChangesetPlan(dir, plannedSha, { a: blobA }),
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      SHA: plannedSha,
      GH_TOKEN: "token",
      CHECK_RETRY_DELAY: "0",
    };
    // baseEnv spreads process.env, so remove an inherited run number.
    delete env.GITHUB_RUN_NUMBER;
    if (runNumber !== undefined) env.GITHUB_RUN_NUMBER = runNumber;
    const result = spawnSync("bash", [guard], { encoding: "utf8", env });
    const label = `run number ${JSON.stringify(runNumber) ?? "unset"}`;
    assert.equal(result.status, 1, label);
    assert.equal(
      result.stdout,
      `::error::GITHUB_RUN_NUMBER is not a number: ${runNumber ?? ""}\n`,
      label,
    );
    assert.doesNotMatch(result.stderr, /unbound variable/, label);
  }
});

test(
  "guard bounds repeated reads with more than 1,000 changesets",
  { skip },
  (t) => {
    const ids = Array.from({ length: 1086 }, (_, i) => `c${i}`);
    const blobs = Object.fromEntries(ids.map((id) => [id, blobA]));
    const run = guardFixture(
      t,
      {
        ...runs([7, "in_progress"]),
        ...changesetTrees([
          treeEntry("README.md", blobNew),
          treeEntry("nested", blobNew, "tree"),
          ...ids.map((id) => treeEntry(`${id}.md`, blobA)),
        ]),
      },
      blobs,
    );
    const requests = [
      "repos/owner/repo/actions/workflows/deploy.yml/runs?branch=main&per_page=100&page=1",
      mainBranch,
      `${comparePath()}?per_page=100`,
      rootTree,
      changesetTree,
      mainBranch,
    ];
    for (let count = 1; count <= 11; count++) {
      const result = run();
      assert.equal(result.status, 0, result.stdout + result.stderr);
      assert.match(result.stdout, /all 1086 planned changesets are unchanged/);
      assert.deepEqual(
        result.args.trim().split("\n"),
        Array.from({ length: count }, () => requests).flat(),
      );
    }
  },
);

test("guard resolves main again on the next check", { skip }, (t) => {
  const nextSha = "2".repeat(40);
  const nextRootSha = "f".repeat(40);
  const nextRootTree = `${trees}/${nextRootSha}`;
  const otherTree = `${trees}/${blobNew}`;
  const run = guardFixture(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [mainBranch]: [
        mainBranchResponse(),
        mainBranchResponse(),
        mainBranchResponse(nextSha, nextRootSha),
      ],
      [comparePath(plannedSha, nextSha)]: [
        compareResponse("ahead", nextRootSha),
      ],
      [nextRootTree]: [mainTreeResponse(blobNew, nextRootSha)],
      [otherTree]: [treeResponse(blobNew, [treeEntry("a.md", blobNew)])],
    },
    { a: blobA },
  );
  const current = run();
  assert.equal(current.status, 0, current.stdout + current.stderr);
  const stale = run();
  assert.equal(stale.status, 1, stale.stdout + stale.stderr);
  assert.match(stale.stdout, staleChangedA);
  assert.deepEqual(
    stale.args
      .trim()
      .split("\n")
      .filter((path) => path.startsWith(trees)),
    [rootTree, changesetTree, nextRootTree, otherTree],
  );
  // Each run compares the planned revision with the head of main it resolved
  // for that run. The second compare must use the refreshed head, not repeat
  // the first one (the stub repeats the last response per path, so the
  // responses alone cannot tell the two heads apart).
  assert.deepEqual(
    stale.args
      .trim()
      .split("\n")
      .filter((path) => path.includes("/compare/")),
    [
      `${comparePath()}?per_page=100`,
      `${comparePath(plannedSha, nextSha)}?per_page=100`,
    ],
  );
});

test(
  "guard checks the new tip when main moves during verification",
  { skip },
  (t) => {
    const nextSha = "2".repeat(40);
    const nextRootSha = "3".repeat(40);
    const nextRootTree = `${trees}/${nextRootSha}`;
    const otherTree = `${trees}/${blobNew}`;
    for (const [compare, blob, message] of [
      ["ahead", blobA, /The plan is current/],
      ["ahead", blobNew, staleChangedA],
      // A rewrite of main during the verification.
      ["diverged", blobA, /main no longer contains the planned revision/],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changeset("a", blobA),
          [mainBranch]: [
            mainBranchResponse(),
            mainBranchResponse(nextSha, nextRootSha),
          ],
          [comparePath(plannedSha, nextSha)]: [
            compareResponse(compare, nextRootSha),
          ],
          [nextRootTree]: [mainTreeResponse(blobNew, nextRootSha)],
          [otherTree]: [treeResponse(blobNew, [treeEntry("a.md", blob)])],
        },
        { a: blobA },
      );
      const isCurrent = compare === "ahead" && blob === blobA;
      assert.equal(
        result.status,
        isCurrent ? 0 : 1,
        result.stdout + result.stderr,
      );
      assert.match(result.stdout, /main moved during verification/);
      assert.match(result.stdout, message);
      if (isCurrent) {
        // The second round reads everything from the new tip.
        assert.deepEqual(result.args.trim().split("\n").slice(1), [
          mainBranch,
          `${comparePath()}?per_page=100`,
          rootTree,
          changesetTree,
          mainBranch,
          `${comparePath(plannedSha, nextSha)}?per_page=100`,
          nextRootTree,
          otherTree,
          mainBranch,
        ]);
      } else {
        assert.doesNotMatch(result.stdout, /The plan is current/);
      }
    }
  },
);

test("guard stops when main moves during every check", { skip }, (t) => {
  const tips = Array.from({ length: 11 }, (_, i) =>
    (i + 16).toString(16).repeat(20),
  );
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [mainBranch]: tips.map((tip) => mainBranchResponse(tip)),
      ...Object.fromEntries(
        tips.map((tip) => [comparePath(plannedSha, tip), [compareResponse()]]),
      ),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /main moved during each of 10 checks/);
  assert.doesNotMatch(result.stdout, /The plan is (current|stale)/);
  assert.equal(result.calls[mainBranch], 11);
});

test("guard requires valid main branch responses", { skip }, (t) => {
  for (const [responses, expectedCalls] of [
    [[mainBranchResponse("main")], 1],
    [[mainBranchResponse(mainSha, "invalid")], 1],
    [[{ raw: "{} {}" }], 1],
    [[mainBranchResponse(), { body: {} }], 2],
    [[mainBranchResponse(), { error: "gh: Not Found (HTTP 404)" }], 2],
  ]) {
    const result = runGuard(
      t,
      {
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
        [mainBranch]: responses,
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /Could not read the main branch/);
    assert.doesNotMatch(result.stdout, /The plan is current/);
    assert.equal(result.calls[mainBranch], expectedCalls);
    if (expectedCalls === 1)
      assert.equal(result.calls[comparePath()], undefined);
  }
});

test("guard skips revision verification in runs-only mode", { skip }, (t) => {
  const result = runGuard(
    t,
    { ...runs([7, "in_progress"]) },
    { a: blobA },
    { runsOnly: true },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /No newer run/);
  assert.deepEqual(result.args.trim().split("\n"), [
    "repos/owner/repo/actions/workflows/deploy.yml/runs?branch=main&per_page=100&page=1",
  ]);
});

test(
  "guard rejects invalid responses from either tree lookup",
  { skip },
  (t) => {
    for (const [path, sha, lookup] of [
      [rootTree, rootSha, /root tree on main/],
      [changesetTree, treeSha, /\.changeset tree on main/],
    ]) {
      const entry = treeEntry(".changeset", treeSha, "tree");
      for (const [response, message] of [
        [{ raw: "invalid JSON" }, /parse error/],
        [{ raw: "{} {}" }, /expected one Git tree object/],
        [{ body: [] }, /expected one Git tree object/],
        [{ body: { sha, tree: [] } }, /invalid Git tree response/],
        [
          { body: { sha, tree: {}, truncated: false } },
          /invalid Git tree response/,
        ],
        [{ body: { sha, tree: [], truncated: true } }, /Git tree is truncated/],
        [treeResponse("invalid", []), /invalid Git tree response/],
        [treeResponse(blobNew, []), /Git tree SHA does not match/],
        [
          treeResponse(sha, [treeEntry("nested/file.md", blobA)]),
          /invalid Git tree entry/,
        ],
        [
          treeResponse(sha, [{ ...entry, sha: null }]),
          /invalid Git tree entry/,
        ],
        [
          treeResponse(sha, [{ ...entry, type: null }]),
          /invalid Git tree entry/,
        ],
        [treeResponse(sha, [entry, entry]), /duplicate Git tree paths/],
      ]) {
        const result = runGuard(
          t,
          {
            ...runs([7, "in_progress"]),
            ...changeset("a", blobA),
            [path]: [response],
          },
          { a: blobA },
        );
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(result.stdout, /Could not read/);
        assert.match(result.stdout, lookup);
        assert.match(result.stdout, message);
        assert.doesNotMatch(result.stdout, /plan is stale/);
        assert.equal(result.calls[path], 1);
      }
    }
  },
);

test("guard reports a missing changeset directory as stale", { skip }, (t) => {
  for (const entries of [[], [treeEntry(".changeset", blobA)]]) {
    const result = runGuard(
      t,
      {
        ...runs([7, "in_progress"]),
        [rootTree]: [treeResponse(rootSha, entries)],
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, staleMissingDirectory);
    assert.equal(result.calls[rootTree], 1);
    // The stub answers an unconfigured path with 404 before it counts the
    // call, so `result.calls` cannot show a request for the missing directory.
    // The request log lists every tree request the guard made.
    assert.deepEqual(
      result.args.split("\n").filter((path) => path.startsWith(`${trees}/`)),
      [rootTree],
    );
  }
});

test(
  "guard stops an upload after main changed the Changesets settings",
  { skip },
  (t) => {
    const baseRootSha = "9".repeat(40);
    const baseTreeSha = "8".repeat(40);
    const config = (sha) => treeEntry("config.json", sha);
    const pre = (sha) => treeEntry("pre.json", sha);
    for (const [planned, current, message] of [
      [
        [config(blobA)],
        [config(blobNew)],
        /settings since the plan \(\.changeset\/config\.json\)/,
      ],
      [[], [pre(blobA)], /settings since the plan \(\.changeset\/pre\.json\)/],
      [[pre(blobA)], [], /settings since the plan \(\.changeset\/pre\.json\)/],
      [
        [config(blobA), pre(blobA)],
        [config(blobNew), pre(blobNew)],
        /\(\.changeset\/config\.json, \.changeset\/pre\.json\)/,
      ],
      // Another changed file, such as a later changeset, is allowed.
      [[config(blobA)], [config(blobA), treeEntry("later.md", blobNew)], null],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changesetTrees([treeEntry("a.md", blobA), ...current]),
          [comparePath()]: [compareResponse("ahead", baseRootSha)],
          [`${trees}/${baseRootSha}`]: [
            mainTreeResponse(baseTreeSha, baseRootSha),
          ],
          [`${trees}/${baseTreeSha}`]: [
            treeResponse(baseTreeSha, [treeEntry("a.md", blobA), ...planned]),
          ],
        },
        { a: blobA },
      );
      assert.equal(
        result.status,
        message ? 1 : 0,
        result.stdout + result.stderr,
      );
      assert.match(result.stdout, message ?? /The plan is current/);
    }
  },
);

test("guard rejects a comparison without the planned tree", { skip }, (t) => {
  for (const body of [
    { status: "ahead" },
    { status: "ahead", base_commit: { commit: { tree: { sha: "main" } } } },
  ]) {
    const result = runGuard(
      t,
      {
        [comparePath()]: [{ body }],
        ...runs([7, "in_progress"]),
        ...changeset("a", blobA),
      },
      { a: blobA },
    );
    assert.equal(result.status, 1, JSON.stringify(body));
    assert.match(
      result.stdout,
      /Could not compare the planned revision with main: .*invalid tree SHA/,
    );
    assert.equal(result.calls[rootTree], undefined, JSON.stringify(body));
  }
});

test("guard allows other changes on main", { skip }, (t) => {
  // The trees differ, for example in a package manifest or the lockfile, but
  // both have the same `.changeset` tree.
  const baseRootSha = "9".repeat(40);
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [comparePath()]: [compareResponse("ahead", baseRootSha)],
      [`${trees}/${baseRootSha}`]: [mainTreeResponse(treeSha, baseRootSha)],
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(result.calls[changesetTree], 1);
});

test("guard reports a released changeset as stale", { skip }, (t) => {
  for (const entries of [[], [treeEntry("a.md", blobA, "tree")]]) {
    const result = runGuard(
      t,
      { ...runs([7, "in_progress"]), ...changesetTrees(entries) },
      { a: blobA },
    );
    assert.equal(result.status, 1);
    assert.match(result.stdout, staleReleasedA);
    assert.equal(result.calls[changesetTree], 1);
  }
});

test("guard reports an edited changeset as stale", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobNew),
    },
    { a: blobA },
  );
  assert.equal(result.status, 1);
  assert.match(result.stdout, staleChangedA);
});

// The guard prints retry warnings that carry the API detail before its
// terminal `::error::Could not read <label>: <detail>` line. Check the
// terminal line itself so a warning cannot supply the detail that the
// terminal error lacks.
function assertTerminalLookupError(stdout, label, error) {
  const terminal = stdout
    .split("\n")
    .filter((line) => line.startsWith("::error::Could not read"));
  assert.deepEqual(terminal, [`::error::Could not read ${label}: ${error}`]);
}

test("guard reports lookup errors from either tree", { skip }, (t) => {
  for (const [path, label] of [
    [rootTree, "the root tree on main"],
    [changesetTree, `the .changeset tree on main (${treeSha})`],
  ]) {
    for (const [error, attempts] of [
      ["gh: Forbidden (HTTP 403)", 3],
      ["gh: Not Found (HTTP 404)", 1],
    ]) {
      const result = runGuard(
        t,
        {
          ...runs([7, "in_progress"]),
          ...changeset("a", blobA),
          [path]: [{ error }],
        },
        { a: blobA },
      );
      assert.equal(result.status, 1);
      assert.doesNotMatch(result.stdout, /plan is stale/);
      assertTerminalLookupError(result.stdout, label, error);
      assert.equal(result.calls[path], attempts);
    }
  }
});

test("guard retries a transient API error", { skip }, (t) => {
  const result = runGuard(
    t,
    {
      ...runs([7, "in_progress"]),
      ...changeset("a", blobA),
      [changesetTree]: [
        { error: "gh: Server Error (HTTP 502)" },
        treeResponse(treeSha, [treeEntry("a.md", blobA)]),
      ],
    },
    { a: blobA },
  );
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(result.calls[changesetTree], 2);
  // The failed attempt is a warning. Only a final failure may emit an error
  // annotation, and the guard writes annotations to stdout.
  assert.match(result.stdout, /^::warning::gh api .* \(attempt 1 of 3\)/m);
  assert.doesNotMatch(result.stdout + result.stderr, /^::error::/m);
});

// --- deploy-release.sh -----------------------------------------------------

function git(cwd, ...args) {
  return execFileSync("git", args, {
    cwd,
    env: baseEnv,
    encoding: "utf8",
  }).trim();
}

function commitAll(cwd, message) {
  git(cwd, "add", "-A");
  git(
    cwd,
    "-c",
    "user.name=t",
    "-c",
    "user.email=t@example.invalid",
    "commit",
    "--quiet",
    "--no-verify",
    "-m",
    message,
  );
}

// The repository Changesets config, with `@apps/delidev` ignored. The fixture
// sets `ignore` itself, so these tests cover ignored packages also while the
// repository ignores none.
const changesetConfig = JSON.stringify({
  ...JSON.parse(readFileSync(join(root, ".changeset/config.json"), "utf8")),
  ignore: ["@apps/delidev"],
});

// A workspace with packages `a`, `b` and `@apps/delidev`, the Changesets
// config above, a pushed `main` and the repository `node_modules` for the
// Changesets CLI.
function releaseFixture(t, { sandrun = false, pages = false } = {}) {
  const dir = scratch(t);
  const remote = join(dir, "remote.git");
  const work = join(dir, "work");
  git(dir, "init", "--quiet", "--bare", "--initial-branch=main", remote);
  mkdirSync(work);
  git(work, "init", "--quiet", "--initial-branch=main");
  git(work, "remote", "add", "origin", remote);
  writeFileSync(
    join(work, "package.json"),
    JSON.stringify({ name: "fixture", private: true }),
  );
  const packageRoot = sandrun ? "packages" : "pkgs";
  const workspace = ["packages:", `  - ${packageRoot}/*`];
  if (sandrun) {
    workspace.push("  - cmds/delino");
    mkdirSync(join(work, "cmds/delino"), { recursive: true });
    writeFileSync(
      join(work, "cmds/delino/package.json"),
      readFileSync(join(root, "cmds/delino/package.json")),
    );
  }
  workspace.push("  - apps/*");
  mkdirSync(join(work, "apps/delidev"), { recursive: true });
  writeFileSync(
    join(work, "apps/delidev/package.json"),
    JSON.stringify({ name: "@apps/delidev", version: "0.0.0", private: true }),
  );
  if (pages) {
    mkdirSync(join(work, "apps/docs"), { recursive: true });
    writeFileSync(
      join(work, "apps/docs/package.json"),
      JSON.stringify({
        name: "@apps/docs",
        version: "0.0.0",
        private: true,
        deploy: { target: "cloudflare-pages", project: "docs" },
      }),
    );
  }
  writeFileSync(join(work, "pnpm-workspace.yaml"), workspace.join("\n") + "\n");
  writeFileSync(join(work, ".gitignore"), "node_modules\n");
  for (const name of ["a", "b"]) {
    mkdirSync(join(work, packageRoot, name), { recursive: true });
    writeFileSync(
      join(work, packageRoot, name, "package.json"),
      `${JSON.stringify({ name, version: "0.0.0", private: true }, null, 2)}\n`,
    );
  }
  mkdirSync(join(work, ".changeset"));
  // The large Pages fixture exercises transport and release proofs. Skip the
  // changelog generator, which spawns one Git process per changeset.
  const config = pages
    ? JSON.stringify({ ...JSON.parse(changesetConfig), changelog: false })
    : changesetConfig;
  writeFileSync(join(work, ".changeset/config.json"), config);
  symlinkSync(join(root, "node_modules"), join(work, "node_modules"), "dir");
  execFileSync(
    "pnpm",
    ["install", "--lockfile-only", "--no-frozen-lockfile", "--ignore-scripts"],
    {
      cwd: work,
      env: baseEnv,
      stdio: "ignore",
    },
  );
  commitAll(work, "base");
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return { dir, remote, work };
}

function writeChangeset(work, id, releases) {
  const header = Object.entries(releases)
    .map(([name, type]) => `"${name}": ${type}`)
    .join("\n");
  writeFileSync(
    join(work, ".changeset", `${id}.md`),
    `---\n${header}\n---\n\nChange ${id}.\n`,
  );
}

function addChangeset(work, id, releases) {
  writeChangeset(work, id, releases);
  commitAll(work, `changeset ${id}`);
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return git(work, "rev-parse", "HEAD");
}

// Pushes a commit to `main` from a second clone, as if a PR merged during the
// deployment.
function moveMain(dir, remote, file, content) {
  const other = join(dir, `other-${Math.random().toString(36).slice(2)}`);
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  writeFileSync(join(other, file), content);
  commitAll(other, `move main: ${file}`);
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return other;
}

// Blob SHAs of the changesets at `sha`, as the plan job records them.
function changesetBlobs(work, sha) {
  const blobs = {};
  for (const line of git(work, "ls-tree", sha, ".changeset/").split("\n")) {
    const match = /^\S+ blob (\S+)\t\.changeset\/(.+)\.md$/.exec(line);
    if (match && match[2] !== "README") blobs[match[2]] = match[1];
  }
  return blobs;
}

function readOutputs(file) {
  return Object.fromEntries(
    readFileSync(file, "utf8")
      .trim()
      .split("\n")
      .map((line) => [
        line.slice(0, line.indexOf("=")),
        line.slice(line.indexOf("=") + 1),
      ]),
  );
}

// Run the planner and the workflow's blob-recording step on real Changesets
// status output. Keep the artifact outside the checkout, as on the runner.
function planRelease(work) {
  const dir = join(work, "..");
  const status = join(dir, "status.json");
  const planOutput = join(dir, "plan-output");
  const ids = join(dir, "changeset-ids.json");
  execFileSync("pnpm", ["exec", "changeset", "status", "--output", status], {
    cwd: work,
    env: baseEnv,
  });
  deployPlan({
    argv: [status, ids],
    env: { GITHUB_OUTPUT: planOutput },
    repoRoot: work,
  });
  const outputs = readOutputs(planOutput);
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const script = workflowStepRunScript(workflow, "plan", recordingStepName);
  const file = join(dir, "changeset-plan.json");
  if (outputs.has_changesets === "true") {
    execFileSync("bash", ["-c", script], {
      cwd: work,
      env: {
        ...baseEnv,
        RUNNER_TEMP: dir,
        SHA: git(work, "rev-parse", "HEAD"),
      },
    });
  }
  return {
    outputs,
    ids: JSON.parse(readFileSync(ids, "utf8")),
    releases: JSON.parse(outputs.releases),
    hasBinaries: outputs.has_binaries,
    file,
    ...(existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : {}),
  };
}

function runRelease(
  work,
  sha,
  releases,
  { CHANGESET_PLAN_FILE, ...extraEnv } = {},
) {
  const summary = join(work, "..", "summary.md");
  writeFileSync(summary, "");
  const planFile =
    CHANGESET_PLAN_FILE ??
    writeChangesetPlan(
      dirname(work),
      sha,
      changesetBlobs(work, git(work, "rev-parse", "HEAD")),
    );
  const result = spawnSync("bash", [release], {
    cwd: work,
    encoding: "utf8",
    env: {
      ...baseEnv,
      GIT_AUTHOR_NAME: "t",
      GIT_AUTHOR_EMAIL: "t@example.invalid",
      GIT_COMMITTER_NAME: "t",
      GIT_COMMITTER_EMAIL: "t@example.invalid",
      RELEASES: JSON.stringify(releases),
      CHANGESET_PLAN_FILE: planFile,
      SHA: sha,
      GITHUB_STEP_SUMMARY: summary,
      ...extraEnv,
    },
  });
  return { ...result, summary: readFileSync(summary, "utf8") };
}

const remoteGit = (remote, ...args) => git(remote, ...args);

const remoteRefs = (remote) =>
  remoteGit(remote, "for-each-ref", "--format=%(refname) %(objectname)");

test("an empty plan publishes no changeset file artifact", { skip }, (t) => {
  const { work } = releaseFixture(t);
  const plan = planRelease(work);
  assert.equal(plan.outputs.has_changesets, "false");
  assert.equal(plan.outputs.has_servers, "false");
  assert.equal(plan.outputs.has_static_sites, "false");
  assert.equal(plan.outputs.has_binaries, "false");
  assert.deepEqual(plan.ids, { changesets: [], consumedChangesets: [] });
  assert.ok(!existsSync(plan.file));
});

test(
  "release rejects missing or invalid metadata before changing anything",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    const before = remoteRefs(remote);
    const blobs = changesetBlobs(work, sha);
    for (const contents of invalidChangesetPlans(sha, blobs, "one")) {
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        CHANGESET_PLAN_FILE: invalidPlanFile(t, contents),
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(
        result.stdout,
        /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
      );
      assert.equal(remoteRefs(remote), before);
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "status", "--porcelain"), "");
    }
  },
);

test("release pushes the version commit and tags atomically", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
  const result = runRelease(work, sha, [
    { name: "a", version: "0.0.1" },
    { name: "b", version: "0.0.1" },
  ]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(remoteGit(remote, "tag"), "a@0.0.1\nb@0.0.1");
  for (const tag of ["a@0.0.1", "b@0.0.1"]) {
    assert.equal(remoteGit(remote, "rev-parse", `${tag}^{commit}^`), sha);
    assert.equal(
      remoteGit(remote, "rev-parse", `${tag}^{commit}`),
      remoteGit(remote, "rev-parse", "main"),
    );
  }
  assert.match(
    remoteGit(remote, "show", "main:pkgs/a/package.json"),
    /"version": "0.0.1"/,
  );
  assert.equal(
    remoteGit(remote, "ls-tree", "--name-only", "main", ".changeset/one.md"),
    "",
  );
  assert.match(result.summary, /`a@0.0.1`/);
  assert.match(result.summary, /`b@0.0.1`/);
});

test(
  "release wraps each tag in backticks in the version commit message",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t, { pages: true });
    const sha = addChangeset(work, "one", {
      "@apps/docs": "patch",
      a: "patch",
    });
    const result = runRelease(work, sha, [
      { name: "@apps/docs", version: "0.0.1" },
      { name: "a", version: "0.0.1" },
    ]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const message = remoteGit(remote, "log", "-1", "--format=%B", "main");
    assert.match(message, /^- `@apps\/docs@0\.0\.1`$/m);
    assert.match(message, /^- `a@0\.0\.1`$/m);
    // No tag line may hold text outside the backticks, such as a bare scope.
    assert.doesNotMatch(message, /^- [^`]/m);
    // The message formatting does not change the Git tag names.
    assert.equal(remoteGit(remote, "tag"), "@apps/docs@0.0.1\na@0.0.1");
  },
);

test("release formats the changelogs that it writes", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  writeFileSync(
    join(work, ".changeset/one.md"),
    '---\n"a": patch\n---\n\nChange one:\n\n- first\n- second\n',
  );
  commitAll(work, "changeset one");
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const sha = git(work, "rev-parse", "HEAD");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const changelog = remoteGit(remote, "show", "main:pkgs/a/CHANGELOG.md");
  assert.match(changelog, /- first/);
  assert.doesNotMatch(changelog, /^[ \t]+$/m);
});

// The `jq` stub fails only the tag extraction; every other call reaches the
// real `jq`.
for (const [name, extraction, error] of [
  ["fails before the first tag", "exit 17", /Could not extract/],
  ["fails after one of two tags", "echo a@0.0.1; exit 17", /Could not extract/],
  [
    "succeeds with one of two tags",
    "echo a@0.0.1; exit 0",
    /Extracted 1 release tags from RELEASES, expected 2/,
  ],
]) {
  test(
    `release stops before versioning when the tag extraction ${name}`,
    { skip },
    (t) => {
      const { dir, remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
      const before = remoteRefs(remote);
      const realJq = execFileSync("sh", ["-c", "command -v jq"], {
        encoding: "utf8",
      }).trim();
      const bin = join(dir, "bin");
      mkdirSync(bin);
      writeFileSync(
        join(bin, "jq"),
        `#!/bin/sh
case "$*" in
  *'@\\(.version)'*) ${extraction} ;;
esac
exec '${realJq}' "$@"
`,
        { mode: 0o755 },
      );

      const result = runRelease(
        work,
        sha,
        [
          { name: "a", version: "0.0.1" },
          { name: "b", version: "0.0.1" },
        ],
        { PATH: `${bin}${delimiter}${baseEnv.PATH}` },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, error);
      // `changeset version` did not run and nothing was pushed.
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "status", "--porcelain"), "");
      assert.equal(git(work, "tag"), "");
      assert.equal(remoteRefs(remote), before);
    },
  );
}

test(
  "release leaves all refs unchanged when the remote rejects a tag",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
    const before = remoteRefs(remote);
    writeFileSync(
      join(remote, "hooks/update"),
      `#!/bin/sh
if [ "$1" = "refs/tags/a@0.0.1" ]; then
  echo "Fixture rejected refs/tags/a@0.0.1" >&2
  exit 1
fi
exit 0
`,
      { mode: 0o755 },
    );

    const result = runRelease(work, sha, [
      { name: "a", version: "0.0.1" },
      { name: "b", version: "0.0.1" },
    ]);
    assert.match(result.stderr, /Fixture rejected refs\/tags\/a@0\.0\.1/);
    assert.equal(
      remoteRefs(remote),
      before,
      "the remote refs must match the snapshot",
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /The push was rejected although main did not move\./,
    );
  },
);

test("release consumes none-only changesets without tags", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "none", { a: "none" });
  const result = runRelease(work, sha, []);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(remoteGit(remote, "tag"), "");
  assert.equal(
    remoteGit(remote, "ls-tree", "--name-only", "main", ".changeset/none.md"),
    "",
  );
  assert.match(result.summary, /No tags/);
});

test(
  "release fails when changeset version creates its own commit",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    // The repository config sets `commit: false`. Switch it on to make
    // Changesets commit the versions itself, as a misconfiguration would.
    writeFileSync(
      join(work, ".changeset/config.json"),
      JSON.stringify({ ...JSON.parse(changesetConfig), commit: true }),
    );
    commitAll(work, "enable the Changesets commit setting");
    git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
    const sha = addChangeset(work, "one", { a: "patch" });
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /::error::changeset version created a commit/);
    assert.match(result.stdout, /`commit` setting.*must be false/);
    assert.notEqual(git(work, "rev-parse", "HEAD"), sha);
    assert.equal(remoteRefs(remote), before);
    assert.equal(remoteGit(remote, "tag"), "");
  },
);

test(
  "release skips the commit when only ignored packages changed",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "native", { "@apps/delidev": "patch" });
    const plan = planRelease(work);
    assert.deepEqual(plan.blobs, changesetBlobs(work, sha));
    assert.deepEqual(plan.consumedBlobs, {});
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: plan.file,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /changed nothing/);
    assert.equal(remoteRefs(remote), before);
  },
);

test(
  "release writes the version of a native app to its Cargo and Tauri files",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    // The fixture ignores the app. Select it, as the repository config does.
    writeFileSync(
      join(work, ".changeset/config.json"),
      JSON.stringify({ ...JSON.parse(changesetConfig), ignore: [] }),
    );
    const native = join(work, "apps/delidev/src-tauri");
    mkdirSync(native);
    writeFileSync(
      join(work, "apps/delidev/package.json"),
      '{\n  "name": "@apps/delidev",\n  "version": "0.0.1",\n  "private": true\n}\n',
    );
    const crate = 'name = "delidev"\nversion = "0.0.1"\n';
    writeFileSync(join(native, "Cargo.toml"), `[package]\n${crate}`);
    writeFileSync(join(work, "Cargo.lock"), `[[package]]\n${crate}`);
    writeFileSync(
      join(native, "tauri.conf.json"),
      '{\n  "productName": "DeliDev",\n  "version": "0.0.1"\n}\n',
    );
    commitAll(work, "native app");
    const sha = addChangeset(work, "native", { "@apps/delidev": "minor" });
    const result = runRelease(work, sha, [
      { name: "@apps/delidev", version: "0.1.0" },
    ]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    for (const file of [
      "apps/delidev/package.json",
      "apps/delidev/src-tauri/Cargo.toml",
      "apps/delidev/src-tauri/tauri.conf.json",
      "Cargo.lock",
    ]) {
      assert.match(
        remoteGit(remote, "show", `@apps/delidev@0.1.0:${file}`),
        /"?version"?(?:: | = )"0\.1\.0"/,
        file,
      );
    }
  },
);

test(
  "release keeps tags on the deployed tree when main moved",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(dir, remote, "pkgs/b/later.txt", "not deployed\n");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /main moved during the deployment/);
    // The tag holds the deployed tree; main has the later commit and the bump.
    assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
    assert.throws(() =>
      remoteGit(remote, "cat-file", "-e", "a@0.0.1:pkgs/b/later.txt"),
    );
    assert.equal(
      remoteGit(remote, "show", "main:pkgs/b/later.txt"),
      "not deployed",
    );
    assert.match(
      remoteGit(remote, "show", "main:pkgs/a/package.json"),
      /"version": "0.0.1"/,
    );
  },
);

test(
  "release keeps changesets merged during the deployment pending",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(
      dir,
      remote,
      ".changeset/later.md",
      '---\n"b": patch\n---\n\nLater.\n',
    );
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(
      remoteGit(
        remote,
        "ls-tree",
        "--name-only",
        "main",
        ".changeset/later.md",
      ),
      ".changeset/later.md",
    );
    assert.match(
      remoteGit(remote, "show", "main:pkgs/b/package.json"),
      /"version": "0.0.0"/,
    );
  },
);

test("release fails at once when a tag already exists", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "none" });
  git(work, "tag", "a@0.0.0");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.0" }]);
  assert.equal(result.status, 1);
  assert.match(result.stdout, /Tag a@0.0.0 already exists/);
  assert.equal(remoteGit(remote, "rev-parse", "main"), sha);
});

test("release stops when main withdrew a planned changeset", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  // Another clone deletes the planned changeset while the run deploys.
  const other = join(dir, "withdraw");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  git(other, "rm", "--quiet", ".changeset/one.md");
  commitAll(other, "withdraw changeset");
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const withdrawn = remoteGit(remote, "rev-parse", "main");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 1);
  assert.match(
    result.stdout,
    /\.changeset\/one\.md changed or was removed on main/,
  );
  assert.equal(remoteGit(remote, "rev-parse", "main"), withdrawn);
  assert.equal(remoteGit(remote, "tag"), "");
});

test("release does not restore a rewound main", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const before = git(work, "rev-parse", "HEAD");
  const sha = addChangeset(work, "one", { a: "patch" });
  // A maintainer rewinds main to the commit before the deployed revision.
  const other = join(dir, "rewind");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  git(
    other,
    "push",
    "--quiet",
    "--force",
    "origin",
    `${before}:refs/heads/main`,
  );
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 1);
  assert.ok(
    result.stdout.includes(
      `main was rewound or rewritten from expected tip ${sha} to fetched tip ${before}.`,
    ),
    result.stdout + result.stderr,
  );
  assert.equal(remoteGit(remote, "rev-parse", "main"), before);
  assert.equal(remoteGit(remote, "tag"), "");
});

for (const movement of ["rewind", "rewrite", "fast-forward"]) {
  test(
    `release handles a ${movement} of main before the second push`,
    { skip },
    (t) => {
      const { dir, remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch" });
      const other = moveMain(dir, remote, "pkgs/b/later.txt", "not deployed\n");
      const firstTip = git(other, "rev-parse", "HEAD");
      let secondTip = sha;
      if (movement !== "rewind") {
        if (movement === "rewrite") git(other, "reset", "--hard", sha);
        writeFileSync(join(other, "pkgs/b/newer.txt"), "new main change\n");
        commitAll(other, "change main before the second push");
        secondTip = git(other, "rev-parse", "HEAD");
      }

      const bin = join(dir, "bin");
      const pushLog = join(dir, "atomic-pushes");
      mkdirSync(bin);
      writeFileSync(
        join(bin, "git"),
        `#!/usr/bin/env bash
set -euo pipefail
export PATH="$RELEASE_TEST_PATH"
if [[ "\${1:-}" == push && "\${2:-}" == --atomic ]]; then
  printf '%s\\n' "$3" >> "$RELEASE_TEST_PUSH_LOG"
  if [[ "$(wc -l < "$RELEASE_TEST_PUSH_LOG")" -eq 2 ]]; then
    git -C "$RELEASE_TEST_OTHER" push --quiet --force-with-lease="refs/heads/main:$RELEASE_TEST_FIRST_TIP" origin "$RELEASE_TEST_SECOND_TIP:refs/heads/main"
  fi
fi
exec git "$@"
`,
        { mode: 0o755 },
      );
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        PATH: `${bin}${delimiter}${baseEnv.PATH}`,
        DEPLOY_RELEASE_MAX_ATTEMPTS: "3",
        RELEASE_TEST_PATH: baseEnv.PATH,
        RELEASE_TEST_PUSH_LOG: pushLog,
        RELEASE_TEST_OTHER: other,
        RELEASE_TEST_FIRST_TIP: firstTip,
        RELEASE_TEST_SECOND_TIP: secondTip,
      });

      const advances = movement === "fast-forward";
      assert.equal(
        result.status,
        advances ? 0 : 1,
        result.stdout + result.stderr,
      );
      assert.deepEqual(
        readFileSync(pushLog, "utf8").trimEnd().split("\n"),
        [sha, firstTip, ...(advances ? [secondTip] : [])].map(
          (tip) => `--force-with-lease=refs/heads/main:${tip}`,
        ),
      );
      if (advances) {
        assert.equal(remoteGit(remote, "rev-parse", "main^"), secondTip);
        assert.equal(remoteGit(remote, "cat-file", "-t", "a@0.0.1"), "tag");
        assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
      } else {
        assert.ok(
          result.stdout.includes(
            `main was rewound or rewritten from expected tip ${firstTip} to fetched tip ${secondTip}.`,
          ),
          result.stdout + result.stderr,
        );
        assert.equal(remoteGit(remote, "rev-parse", "main"), secondTip);
        assert.equal(remoteGit(remote, "tag"), "");
      }
    },
  );
}

// Runs the release after `change` edited `main` in another clone, and returns
// the tip that the change made.
function runReleaseAfterChange(t, change) {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const other = join(dir, "manifests");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  change(other);
  commitAll(other, "change manifests");
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const tip = remoteGit(remote, "rev-parse", "main");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  return { remote, result, sha, tip };
}
const writeManifest = (dir, path, manifest) =>
  writeFileSync(join(dir, path), `${JSON.stringify(manifest, null, 2)}\n`);
const updateLockfile = (dir) =>
  execFileSync(
    "pnpm",
    ["install", "--lockfile-only", "--no-frozen-lockfile", "--ignore-scripts"],
    { cwd: dir, env: baseEnv, stdio: "ignore" },
  );

test("release accepts changed package manifests on main", { skip }, (t) => {
  for (const [name, change] of [
    [
      "a new workspace dependency and lockfile",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:*" },
        });
        updateLockfile(other);
      },
    ],
    [
      "a dependency by relative path",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:../a" },
        });
        updateLockfile(other);
      },
    ],
    [
      "a removed package",
      (other) => {
        git(other, "mv", "pkgs/b/package.json", "pkgs/b/package.disabled");
        updateLockfile(other);
      },
    ],
  ]) {
    const { remote, result, sha, tip } = runReleaseAfterChange(t, change);
    assert.equal(result.status, 0, name + result.stdout + result.stderr);
    assert.match(result.stdout, /main changed package manifests/, name);
    assert.equal(remoteGit(remote, "rev-parse", "main^"), tip, name);
    assert.match(
      remoteGit(remote, "show", "main:pkgs/a/package.json"),
      /"version": "0\.0\.1"/,
    );
    // The tag keeps the deployed revision and not the changes of `main`.
    assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
    assert.equal(
      remoteGit(remote, "show", "main:pnpm-lock.yaml"),
      remoteGit(remote, "show", `${tip}:pnpm-lock.yaml`),
      name,
    );
  }
});

test("release updates a stale lockfile of main", { skip }, (t) => {
  // The new manifest is on `main` without its lockfile entry. The replay adds
  // it, as the version commit does for a changed workspace range.
  const { remote, result } = runReleaseAfterChange(t, (other) => {
    mkdirSync(join(other, "pkgs/c"));
    writeManifest(other, "pkgs/c/package.json", {
      name: "c",
      version: "0.0.0",
      private: true,
      dependencies: { a: "workspace:*" },
    });
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(
    remoteGit(remote, "show", "main:pnpm-lock.yaml"),
    /^ {2}pkgs\/c:$/m,
  );
  assert.match(
    remoteGit(remote, "log", "-1", "--format=%B", "main"),
    /^Deployed revision: /m,
  );
});

test("release stops when the versions do not fit main", { skip }, (t) => {
  for (const [name, change, message] of [
    [
      "an exact range on the old version",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:0.0.0" },
        });
        updateLockfile(other);
      },
      /pkgs\/b\/package\.json on main has the range a@workspace:0\.0\.0, .* Start a new deployment/,
    ],
    [
      "an exact range of an alias on the old version",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { alias: "workspace:a@0.0.0" },
        });
        updateLockfile(other);
      },
      /pkgs\/b\/package\.json on main has the range a@workspace:0\.0\.0, /,
    ],
    [
      // Git applies the version to the renamed file.
      "a released package that main removed",
      (other) =>
        git(other, "mv", "pkgs/a/package.json", "pkgs/a/package.disabled"),
      /main has no package manifest for a@0\.0\.1 after the replay|conflicts with main/,
    ],
    [
      "another version of the released package",
      (other) =>
        writeManifest(other, "pkgs/a/package.json", {
          name: "a",
          version: "0.5.0",
          private: true,
        }),
      /The version commit conflicts with main \(pkgs\/a\/package\.json\)/,
    ],
  ]) {
    const { remote, result, tip } = runReleaseAfterChange(t, change);
    assert.equal(result.status, 1, name + result.stdout + result.stderr);
    assert.match(result.stdout, message, name);
    assert.equal(remoteGit(remote, "rev-parse", "main"), tip, name);
    assert.equal(remoteGit(remote, "tag"), "", name);
  }
});

test(
  "release rejects a missing release list before changing anything",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    for (const releases of ["", "null", "{}"]) {
      const result = spawnSync("bash", [release], {
        cwd: work,
        encoding: "utf8",
        env: {
          ...baseEnv,
          RELEASES: releases,
          CHANGESET_PLAN_FILE: writeChangesetPlan(
            dirname(work),
            sha,
            changesetBlobs(work, sha),
          ),
          SHA: sha,
        },
      });
      assert.equal(result.status, 1, JSON.stringify(releases));
      assert.match(result.stdout, /RELEASES is not a JSON list/);
    }
    assert.equal(remoteGit(remote, "rev-parse", "main"), sha);
    assert.equal(git(work, "status", "--porcelain"), "");
  },
);

test("release stops when main changed the prerelease state", { skip }, (t) => {
  // Add, edit, remove and rename `.changeset/pre.json` between the deployed
  // revision and the fetched tip. Each case needs its own checkout.
  const pre = `${JSON.stringify({ mode: "exit", tag: "beta", initialVersions: { a: "0.0.0", b: "0.0.0" }, changesets: [] }, null, 2)}\n`;
  for (const [name, prepare, change] of [
    [
      "add",
      () => {},
      (other) => writeFileSync(join(other, ".changeset/pre.json"), pre),
    ],
    [
      "edit",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) =>
        writeFileSync(
          join(other, ".changeset/pre.json"),
          pre.replace("beta", "rc"),
        ),
    ],
    [
      "remove",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) => rmSync(join(other, ".changeset/pre.json")),
    ],
    [
      "rename",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) =>
        renameSync(
          join(other, ".changeset/pre.json"),
          join(other, ".changeset/pre.disabled"),
        ),
    ],
  ]) {
    const { dir, remote, work } = releaseFixture(t);
    prepare(work);
    const sha = addChangeset(work, "one", { a: "patch" });
    const other = join(dir, `pre-${name}`);
    git(dir, "clone", "--quiet", "--branch", "main", remote, other);
    change(other);
    commitAll(other, `pre ${name}`);
    git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 1, name + result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /main changed the Changesets settings during the deployment \(\.changeset\/pre\.json\)/,
      name,
    );
    assert.equal(remoteGit(remote, "tag"), "", name);
  }
});

test(
  "release replays the version commit after unrelated changes",
  { skip },
  (t) => {
    // Control for the prerelease state check: a `.changeset` file that is not
    // `config.json` or `pre.json` does not stop the retry.
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(dir, remote, "moved.txt", "moved\n");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(remoteGit(remote, "cat-file", "-t", "a@0.0.1"), "tag");
  },
);

test("release stops when main keeps moving", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  moveMain(dir, remote, "moved.txt", "moved\n");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    DEPLOY_RELEASE_MAX_ATTEMPTS: "1",
  });
  assert.equal(result.status, 1);
  assert.match(result.stdout, /main kept moving/);
  assert.equal(remoteGit(remote, "tag"), "");
});

// Runs the release with a `git` stub that moves `main` on the remote before
// each atomic push, so that every push is rejected and the retry limit decides
// when the release stops. Returns the result and the number of push attempts.
function runReleaseWithMovingMain(t, extraEnv) {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const other = moveMain(dir, remote, "moved-0.txt", "moved\n");
  const bin = join(dir, "bin");
  const pushLog = join(dir, "atomic-pushes");
  mkdirSync(bin);
  writeFileSync(
    join(bin, "git"),
    `#!/usr/bin/env bash
set -euo pipefail
export PATH="$RELEASE_TEST_PATH"
if [[ "\${1:-}" == push && "\${2:-}" == --atomic ]]; then
  printf '%s\\n' "$3" >> "$RELEASE_TEST_PUSH_LOG"
  count="$(wc -l < "$RELEASE_TEST_PUSH_LOG")"
  git -C "$RELEASE_TEST_OTHER" fetch --quiet origin main
  git -C "$RELEASE_TEST_OTHER" reset --quiet --hard origin/main
  printf 'moved\\n' > "$RELEASE_TEST_OTHER/moved-$count.txt"
  git -C "$RELEASE_TEST_OTHER" add -A
  git -C "$RELEASE_TEST_OTHER" -c user.name=t -c user.email=t@example.invalid commit --quiet --message "move main $count"
  git -C "$RELEASE_TEST_OTHER" push --quiet origin HEAD:refs/heads/main
fi
exec git "$@"
`,
    { mode: 0o755 },
  );
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
    RELEASE_TEST_PATH: baseEnv.PATH,
    RELEASE_TEST_PUSH_LOG: pushLog,
    RELEASE_TEST_OTHER: other,
    ...extraEnv,
  });
  const pushes = existsSync(pushLog)
    ? readFileSync(pushLog, "utf8").trimEnd().split("\n").length
    : 0;
  return { result, pushes, remote };
}

for (const [limit, attempts] of [
  [undefined, 5],
  ["7", 7],
  ["010", 10],
  ["08", 8],
  ["09", 9],
]) {
  test(
    `release stops after ${attempts} push attempts for limit ${limit ?? "<unset>"}`,
    { skip },
    (t) => {
      const { result, pushes, remote } = runReleaseWithMovingMain(
        t,
        limit === undefined ? {} : { DEPLOY_RELEASE_MAX_ATTEMPTS: limit },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.equal(pushes, attempts);
      assert.ok(
        result.stdout.includes(
          `the version commit and tags were not pushed after ${attempts} attempts.`,
        ),
        result.stdout + result.stderr,
      );
      assert.ok(
        result.stdout.includes(`(attempt ${attempts - 1} of ${attempts}).`),
        result.stdout + result.stderr,
      );
      assert.equal(remoteGit(remote, "tag"), "");
    },
  );
}

for (const limit of [
  "",
  "abc",
  "0",
  "000",
  "-1",
  "+1",
  "1.5",
  "0x10",
  " 3",
  "3 ",
  "99999999999999999999",
]) {
  test(
    `release rejects the attempt limit ${JSON.stringify(limit)} before any release step`,
    { skip },
    (t) => {
      const { remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch" });
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        DEPLOY_RELEASE_MAX_ATTEMPTS: limit,
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.ok(
        result.stdout.includes(
          "::error::DEPLOY_RELEASE_MAX_ATTEMPTS must be a positive decimal integer in range.",
        ),
        result.stdout + result.stderr,
      );
      // No version commit, tag or push happened.
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "tag"), "");
      assert.equal(remoteGit(remote, "tag"), "");
    },
  );
}

// --- release-recovery.sh ---------------------------------------------------

const recoveryRunId = "555";

// The state of a rerun after the atomic push landed although the job failed:
// the remote holds the version commit and the tags, and the rerun checks out
// the planned revision again. `moved` moves `main` during the deployment, so
// that the release pushes a cherry-picked copy of the tagged commit.
function landedRelease(
  t,
  {
    moved = false,
    land = true,
    mixed = false,
    emptyChangelog = false,
    multi = false,
    noRelease = false,
    movedPackage = false,
  } = {},
) {
  const fixture = releaseFixture(t, { sandrun: mixed });
  const { dir, remote, work } = fixture;
  if (movedPackage) {
    // An earlier release wrote the changelogs. Git reports a conflict for a
    // new file in a moved directory.
    for (const pkg of ["a", "b"]) {
      writeFileSync(
        join(work, `pkgs/${pkg}/CHANGELOG.md`),
        `# ${pkg}\n\n## 0.0.0\n\n### Patch Changes\n\n- An earlier change.\n`,
      );
    }
  }
  const name = mixed ? "delino-cli" : "a";
  if (mixed) {
    addChangeset(work, "native", { "@apps/delidev": "patch" });
    addChangeset(work, "empty", {});
    addChangeset(work, "none", { a: "none" });
  }
  const sha = addChangeset(
    work,
    "one",
    noRelease
      ? { a: "none" }
      : multi
        ? { a: "patch", b: "patch" }
        : { [name]: "patch" },
  );
  const blobs = changesetBlobs(work, sha);
  const plan = mixed
    ? planRelease(work)
    : {
        releases: noRelease
          ? []
          : multi
            ? [
                { name: "a", version: "0.0.1" },
                { name: "b", version: "0.0.1" },
              ]
            : [{ name, version: "0.0.1" }],
        blobs,
        consumedBlobs: blobs,
        file: writeChangesetPlan(dir, sha, blobs),
      };
  // The real SandRun version moves with every release, so derive the tag from
  // the planned release instead of hardcoding a version.
  const release = plan.releases.find((candidate) => candidate.name === name);
  assert.ok(noRelease || release, `the plan releases ${name}`);
  const tag = noRelease ? null : `${name}@${release.version}`;
  if (moved) moveMain(dir, remote, "moved.txt", "moved\n");
  if (movedPackage) {
    const other = join(dir, "move-packages");
    git(dir, "clone", "--quiet", "--branch", "main", remote, other);
    git(other, "mv", "pkgs/a", "pkgs/new-a");
    git(other, "mv", "pkgs/b", "pkgs/new-b");
    updateLockfile(other);
    commitAll(other, "move the packages");
    git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  }
  // `main` adds an empty changelog of the released package during the
  // deployment. The version commit adds the same path, so the tagged commit
  // has status `A` and the cherry-picked copy on `main` has status `M`.
  if (emptyChangelog) moveMain(dir, remote, `pkgs/${name}/CHANGELOG.md`, "");
  if (land) {
    const result = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: plan.file,
      GITHUB_RUN_ID: recoveryRunId,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    // The rerun starts from a fresh checkout of the planned revision.
    git(work, "reset", "--quiet", "--hard", sha);
    if (tag) git(work, "tag", "--delete", tag);
  }
  return { ...fixture, ...plan, sha, tag };
}

function runRecovery(t, state, { env = {}, responses } = {}) {
  const dir = scratch(t);
  const bin = stubGh(
    dir,
    responses ??
      runs([7, "completed", "success", 2], [6, "completed", "success"]),
  );
  const output = join(dir, "output");
  const summary = join(dir, "summary.md");
  writeFileSync(output, "");
  writeFileSync(summary, "");
  const before = remoteRefs(state.remote);
  const result = spawnSync("bash", [recovery], {
    cwd: state.work,
    encoding: "utf8",
    env: {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      RELEASES: JSON.stringify(state.releases),
      CHANGESET_PLAN_FILE: state.file,
      SHA: state.sha,
      GITHUB_RUN_ID: recoveryRunId,
      GITHUB_RUN_ATTEMPT: "2",
      GITHUB_RUN_NUMBER: "7",
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      GH_TOKEN: "token",
      CHECK_RETRY_DELAY: "0",
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
      ...env,
    },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  return {
    ...result,
    recovered: readFileSync(output, "utf8").trim(),
    summary: readFileSync(summary, "utf8"),
    refsUnchanged: remoteRefs(state.remote) === before,
  };
}

const identity = ["-c", "user.name=t", "-c", "user.email=t@example.invalid"];

test("release records the run of the deployment", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    GITHUB_RUN_ID: "42",
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const message = remoteGit(remote, "log", "-1", "--format=%B", "main");
  assert.match(message, /^Deployed revision: [0-9a-f]{40}$/m);
  assert.match(message, /^Deployment run: 42$/m);
});

test("recovery accepts a release that already landed", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true");
  assert.ok(result.refsUnchanged);
  assert.match(result.summary, /Recovered/);
  assert.match(result.summary, /`a@0.0.1`/);
  // The planned revision stays checked out and nothing was committed.
  assert.equal(git(state.work, "rev-parse", "HEAD"), state.sha);
});

test("recovery accepts a cherry-picked version commit", { skip }, (t) => {
  const state = landedRelease(t, { moved: true });
  const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
  assert.notEqual(tagged, remoteGit(state.remote, "rev-parse", "main"));
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true");
  assert.ok(result.refsUnchanged);
});

test("recovery accepts packages that main moved", { skip }, (t) => {
  const state = landedRelease(t, { movedPackage: true, multi: true });
  assert.match(
    remoteGit(state.remote, "show", "main:pkgs/new-a/package.json"),
    /"version": "0\.0\.1"/,
  );
  const result = runRecovery(t, state);
  assert.equal(
    result.recovered,
    "recovered=true",
    result.stdout + result.stderr,
  );
  assert.ok(result.refsUnchanged);
});

test(
  "recovery accepts a changelog that main added during the deployment",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    const path = "pkgs/a/CHANGELOG.md";
    const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
    const main = remoteGit(state.remote, "rev-parse", "main");
    assert.notEqual(tagged, main);
    // The tagged commit adds the changelog, the copy on `main` modifies it.
    const status = (commit) =>
      remoteGit(
        state.remote,
        "diff-tree",
        "-r",
        "--no-renames",
        "--no-commit-id",
        "--name-status",
        `${commit}~1`,
        commit,
      )
        .split("\n")
        .find((line) => line.endsWith(`\t${path}`))
        ?.split("\t")[0];
    assert.equal(status(tagged), "A");
    assert.equal(status(main), "M");
    const result = runRecovery(t, state);
    assert.equal(
      result.recovered,
      "recovered=true",
      result.stdout + result.stderr,
    );
    assert.ok(result.refsUnchanged);
    assert.equal(git(state.work, "rev-parse", "HEAD"), state.sha);
  },
);

for (const moved of [false, true]) {
  const mode = moved ? "cherry-picked" : "direct";
  test(
    `recovery accepts a ${mode} SandRun release with an ignored changeset`,
    { skip },
    (t) => {
      const state = landedRelease(t, { mixed: true, moved });
      const { remote, sha, tag, blobs, consumedBlobs } = state;
      const planned = changesetBlobs(state.work, sha);
      const { native, ...consumed } = planned;
      assert.ok(native);
      assert.deepEqual(Object.keys(consumed), ["empty", "none", "one"]);
      assert.deepEqual(blobs, planned);
      assert.deepEqual(consumedBlobs, consumed);
      assert.equal(state.hasBinaries, "true");
      // The patch changeset advances the current CLI version by one patch.
      const current = JSON.parse(
        readFileSync(join(state.work, "cmds/delino/package.json"), "utf8"),
      ).version;
      const [major, minor, patch] = current.split(".").map(Number);
      assert.deepEqual(state.releases, [
        { name: "delino-cli", version: `${major}.${minor}.${patch + 1}` },
      ]);
      for (const id of Object.keys(consumed)) {
        assert.equal(
          remoteGit(remote, "ls-tree", "main", `.changeset/${id}.md`),
          "",
        );
      }
      assert.equal(
        remoteGit(remote, "rev-parse", "main:.changeset/native.md"),
        native,
      );
      assert.equal(remoteGit(remote, "cat-file", "-t", tag), "tag");
      assert.equal(
        remoteGit(remote, "rev-parse", `${tag}^{commit}`) ===
          remoteGit(remote, "rev-parse", "main"),
        !moved,
      );

      const result = runRecovery(t, state);
      assert.equal(
        result.recovered,
        "recovered=true",
        result.stdout + result.stderr,
      );
      assert.ok(result.refsUnchanged);
    },
  );
}

test(
  "release rejects a changed ignored changeset when main moves",
  { skip },
  (t) => {
    const { dir, remote, work, sha, releases, file } = landedRelease(t, {
      mixed: true,
      land: false,
    });
    moveMain(
      dir,
      remote,
      ".changeset/native.md",
      '---\n"@apps/delidev": patch\n---\n\nChanged.\n',
    );
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, releases, {
      CHANGESET_PLAN_FILE: file,
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /\.changeset\/native\.md changed or was removed on main/,
    );
    assert.equal(remoteRefs(remote), before);
  },
);

test(
  "recovery rejects a release that leaves an expected changeset pending",
  { skip },
  (t) => {
    const state = landedRelease(t, { mixed: true });
    const { work, sha } = state;
    git(work, "fetch", "--quiet", "origin", "main");
    git(work, "checkout", "--quiet", "--detach", "FETCH_HEAD");
    git(
      work,
      "restore",
      "--source",
      sha,
      "--staged",
      "--worktree",
      ".changeset/one.md",
    );
    git(work, ...identity, "commit", "--quiet", "--amend", "--no-edit");
    git(work, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    git(work, "checkout", "--quiet", "--detach", sha);

    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /\.changeset\/one\.md is not consumed by the version commit/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test(
  "recovery requires valid metadata with consumed entries",
  { skip },
  (t) => {
    const state = landedRelease(t);
    for (const contents of invalidChangesetPlans(
      state.sha,
      state.blobs,
      "one",
    )) {
      const result = runRecovery(t, state, {
        env: { CHANGESET_PLAN_FILE: invalidPlanFile(t, contents) },
      });
      assert.equal(result.recovered, "recovered=false");
      assert.match(result.stdout, /changeset plan is missing or invalid/);
      assert.ok(result.refsUnchanged);
    }
    const emptyConsumed = writeChangesetPlan(
      scratch(t),
      state.sha,
      state.blobs,
      {},
    );
    const result = runRecovery(t, state, {
      env: { CHANGESET_PLAN_FILE: emptyConsumed },
    });
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /changeset plan has no readable consumed entries/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test("recovery proves nothing when the push never landed", { skip }, (t) => {
  const state = landedRelease(t, { land: false });
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not exactly one|missing on the remote/);
  assert.ok(result.refsUnchanged);
});

test("recovery needs a rerun", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { env: { GITHUB_RUN_ATTEMPT: "1" } });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not a rerun/);
});

test("recovery rejects a version commit of another run", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { env: { GITHUB_RUN_ID: "556" } });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not exactly one/);
});

test("recovery rejects a missing tag", { skip }, (t) => {
  const state = landedRelease(t);
  remoteGit(state.remote, "tag", "--delete", "a@0.0.1");
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /tag a@0\.0\.1 is missing/);
});

// The `jq` stub fails only one listing of the planned releases; every other
// call reaches the real `jq`. The tag listing prints `name@version` and the
// version listing prints tab-separated rows. A failed listing must never count as a
// proof, even when it printed some of the rows before it failed.
for (const [name, listing, extraction, error] of [
  [
    "fails before the first tag",
    "@\\(.version)",
    "exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "fails after one of two tags",
    "@\\(.version)",
    "echo a@0.0.1; exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "omits a tag without failing",
    "@\\(.version)",
    "echo a@0.0.1; exit 0",
    /listed 1 tags and 2 versions from RELEASES, expected 2/,
  ],
  [
    "fails before the first version",
    "[.name, .version] | @tsv",
    "exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "fails after one of two versions",
    "[.name, .version] | @tsv",
    "printf 'a\\t0.0.1\\n'; exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "omits a version without failing",
    "[.name, .version] | @tsv",
    "printf 'a\\t0.0.1\\n'; exit 0",
    /listed 2 tags and 1 versions from RELEASES, expected 2/,
  ],
]) {
  test(
    `recovery rejects a plan when the ${listing === "[.name, .version] | @tsv" ? "version" : "tag"} listing ${name}`,
    { skip },
    (t) => {
      const state = landedRelease(t, { multi: true });
      const dir = scratch(t);
      const realJq = execFileSync("sh", ["-c", "command -v jq"], {
        encoding: "utf8",
      }).trim();
      const bin = join(dir, "bin");
      mkdirSync(bin);
      writeFileSync(
        join(bin, "jq"),
        `#!/bin/sh
case "$*" in
  *'${listing}'*) ${extraction} ;;
esac
exec '${realJq}' "$@"
`,
        { mode: 0o755 },
      );
      const result = runRecovery(t, state, {
        env: { PATH: `${bin}${delimiter}${baseEnv.PATH}` },
      });
      assert.equal(result.recovered, "recovered=false", result.stdout);
      assert.match(result.stdout, error);
      assert.ok(result.refsUnchanged);
    },
  );
}

test(
  "recovery keeps accepting a landed plan that advances no version",
  { skip },
  (t) => {
    const state = landedRelease(t, { noRelease: true });
    assert.deepEqual(state.releases, []);
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=true", result.stdout);
    assert.match(result.summary, /No tags/);
    assert.ok(result.refsUnchanged);
  },
);

test("recovery accepts a landed release with several tags", { skip }, (t) => {
  const state = landedRelease(t, { multi: true });
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true", result.stdout);
  assert.match(result.summary, /`a@0.0.1`/);
  assert.match(result.summary, /`b@0.0.1`/);
  assert.ok(result.refsUnchanged);
});

test("recovery rejects a tag on the wrong commit", { skip }, (t) => {
  const state = landedRelease(t);
  // The tag keeps its message but moved to the deployed revision.
  git(
    state.remote,
    ...identity,
    "tag",
    "--force",
    "--annotate",
    "a@0.0.1",
    "--message",
    `a@0.0.1 deployed from ${state.sha}`,
    state.sha,
  );
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /does not have the deployed revision/);
});

test("recovery rejects a tag of another deployment", { skip }, (t) => {
  const state = landedRelease(t);
  const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
  git(
    state.remote,
    ...identity,
    "tag",
    "--force",
    "--annotate",
    "a@0.0.1",
    "--message",
    `a@0.0.1 deployed from ${"d".repeat(40)}`,
    tagged,
  );
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not an annotated tag of the deployment/);
});

test("recovery rejects changesets that differ from the plan", { skip }, (t) => {
  const state = landedRelease(t);
  const file = writeChangesetPlan(state.dir, state.sha, {
    one: "e".repeat(40),
  });
  const result = runRecovery(t, { ...state, file });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not consumed by the version commit/);
});

test("recovery rejects a changeset that exists again", { skip }, (t) => {
  const state = landedRelease(t, { mixed: true });
  // The same file content returns to main, so its blob equals the plan.
  git(state.work, "fetch", "--quiet", "origin", "main");
  git(state.work, "checkout", "--quiet", "--detach", "FETCH_HEAD");
  git(
    state.work,
    "restore",
    "--source",
    state.sha,
    "--worktree",
    ".changeset/one.md",
  );
  commitAll(state.work, "restore changeset");
  git(state.work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  git(state.work, "checkout", "--quiet", "--detach", state.sha);
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /exists again on the tip of main/);
});

test(
  "recovery rejects a version commit that changes other files",
  { skip },
  (t) => {
    const state = landedRelease(t, { moved: true });
    // The commit on `main` is a copy of the tagged commit with an extra file.
    const other = join(state.dir, "forge");
    git(state.dir, "clone", "--quiet", "--branch", "main", state.remote, other);
    const version = git(other, "rev-parse", "HEAD");
    git(other, "reset", "--quiet", "--hard", `${version}~1`);
    git(other, "cherry-pick", "--no-commit", version);
    writeFileSync(join(other, "extra.txt"), "extra\n");
    git(other, "add", "-A");
    git(other, ...identity, "commit", "--quiet", "--no-verify", "-C", version);
    git(other, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(result.stdout, /change different files/);
  },
);

test(
  "recovery rejects a changelog copy with another path after a status change",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    // Replace the commit on `main` with a copy that changes another path than
    // the tagged commit, although it keeps the version of the package.
    const other = join(state.dir, "forge");
    git(state.dir, "clone", "--quiet", "--branch", "main", state.remote, other);
    const version = git(other, "rev-parse", "HEAD");
    git(other, "reset", "--quiet", "--hard", `${version}~1`);
    git(other, "cherry-pick", "--no-commit", version);
    git(other, "rm", "--quiet", "--cached", "pkgs/a/CHANGELOG.md");
    writeFileSync(join(other, "pkgs/a/OTHER.md"), "other\n");
    git(other, "add", "-A");
    git(other, ...identity, "commit", "--quiet", "--no-verify", "-C", version);
    git(other, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(result.stdout, /change different files/);
    assert.ok(result.refsUnchanged);
  },
);

test(
  "recovery rejects the wrong version after a status change",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    // Give the planned tag of the wrong version a valid annotation on the
    // tagged commit, so that only the package manifests can refuse the proof.
    git(
      state.remote,
      ...identity,
      "tag",
      "--annotate",
      "a@0.0.2",
      "--message",
      `a@0.0.2 deployed from ${state.sha}`,
      remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}"),
    );
    const result = runRecovery(t, {
      ...state,
      releases: [{ name: "a", version: "0.0.2" }],
    });
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /a@0\.0\.2 is not the version of a changed package\.json on both the tagged commit and main/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test("recovery rejects a superseding deployment", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, {
    responses: runs(
      [8, "completed", "success"],
      [7, "completed", "success", 2],
    ),
  });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /run #8 of deploy\.yml started after this run/);
  assert.match(result.stdout, /newer deployment run exists/);
  assert.ok(result.refsUnchanged);
});

test("recovery rejects incomplete workflow run history", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { responses: runHistoryAtLimit() });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, runHistoryLimitError);
  assert.ok(result.refsUnchanged);
});

function deployJob(workflow, job) {
  return workflowJob(workflow, job) ?? "";
}

const recordingStepName = "Record the planned changeset files";

// The text of the step named `name` in `job`, without its leading `- `. Only
// the step's own lines are returned, so a later step cannot satisfy a check on
// this one. Fails with a diagnostic that names the step when it is absent.
function workflowStep(workflow, job, name) {
  const step = deployJob(workflow, job)
    .split(/^ {6}- /m)
    .slice(1)
    .find((candidate) => candidate.startsWith(`name: ${name}\n`));
  assert.ok(step, `job ${job} has no step named "${name}"`);
  return step;
}

// The shell script of the `run: |` block that belongs to the step named
// `name` in `job`.
function workflowStepRunScript(workflow, job, name) {
  const script = workflowStep(workflow, job, name).match(
    /^ {8}run: \|\n((?: {10}.*\n)+)/m,
  )?.[1];
  assert.ok(script, `step "${name}" in job ${job} has no \`run: |\` block`);
  return script;
}

const artifactsEndpoint =
  "repos/owner/repo/actions/runs/42/artifacts?per_page=100";
const artifactSelector = join(root, "scripts/ci/select-deploy-artifacts.sh");

function artifactPages(entries, count) {
  // Some required artifacts are available only on the second page.
  const pages =
    entries.length > 1 ? [entries.slice(0, 1), entries.slice(1)] : [entries];
  return [
    {
      args: ["--paginate", "--slurp"],
      body: pages.map((rows) => ({ total_count: count, artifacts: rows })),
    },
  ];
}

function buildArtifact(
  id,
  name,
  { attempt = 1, plan = 20, expired = false } = {},
) {
  return {
    id,
    name:
      name === "static-sites"
        ? `${name}-${plan}-${attempt}`
        : `server-${plan}-${attempt}-${name}`,
    expired,
  };
}

function selectArtifacts(
  t,
  target,
  {
    artifacts,
    artifactCount = artifacts.length,
    attempt = 2,
    plan = 20,
    siteId = "",
    hasSites = Boolean(siteId),
    serverIds = { "accounts-api": "101", "ownsand-api": "102" },
  },
) {
  const dir = scratch(t);
  const bin = stubGh(dir, {
    [artifactsEndpoint]: artifactPages(artifacts, artifactCount),
  });
  const output = join(dir, "output");
  writeFileSync(output, "");
  const result = spawnSync(artifactSelector, [target], {
    encoding: "utf8",
    env: {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      CHANGESET_PLAN_ARTIFACT_ID: String(plan),
      GITHUB_REPOSITORY: "owner/repo",
      GITHUB_RUN_ID: "42",
      GITHUB_RUN_ATTEMPT: String(attempt),
      GITHUB_OUTPUT: output,
      SERVER_ARTIFACT_IDS: JSON.stringify(serverIds),
      SERVERS: JSON.stringify([
        { name: "@servers/accounts-api", imageName: "accounts-api" },
        { name: "@servers/ownsand-api", imageName: "ownsand-api" },
      ]),
      HAS_STATIC_SITES: String(hasSites),
      SITE_ARTIFACT_ID: String(siteId),
    },
  });
  return { ...result, output: readFileSync(output, "utf8") };
}

test(
  "deploy selects artifacts for full, downstream-only and mixed reruns",
  { skip },
  async (t) => {
    const oldArtifacts = [
      buildArtifact(101, "accounts-api"),
      buildArtifact(102, "ownsand-api"),
      buildArtifact(103, "static-sites"),
    ];
    for (const scenario of [
      {
        title: "first attempt uses outputs from both builds",
        attempt: 1,
        builds: [],
        servers: "101,102",
        siteId: 103,
      },
      {
        title: "full rerun replaces the plan and all builds",
        plan: 30,
        builds: [
          buildArtifact(201, "accounts-api", { attempt: 2, plan: 30 }),
          buildArtifact(202, "ownsand-api", { attempt: 2, plan: 30 }),
          buildArtifact(203, "static-sites", { attempt: 2, plan: 30 }),
        ],
        serverIds: { "accounts-api": "201", "ownsand-api": "202" },
        servers: "201,202",
        siteId: 203,
      },
      {
        title: "downstream-only rerun reuses both servers and the site",
        builds: [],
        servers: "101,102",
        siteId: 103,
      },
      {
        title: "failed-jobs rerun combines outputs from different attempts",
        builds: [buildArtifact(201, "accounts-api", { attempt: 2 })],
        serverIds: { "accounts-api": "201", "ownsand-api": "102" },
        servers: "201,102",
        siteId: 103,
      },
      {
        title: "a later rerun accepts two earlier producer IDs",
        attempt: 3,
        builds: [buildArtifact(201, "accounts-api", { attempt: 2 })],
        serverIds: { "accounts-api": "201", "ownsand-api": "102" },
        servers: "201,102",
        siteId: 103,
      },
    ]) {
      await t.test(scenario.title, (t) => {
        const data = {
          plan: scenario.plan,
          attempt: scenario.attempt,
          serverIds: scenario.serverIds,
          artifacts: [...oldArtifacts, ...scenario.builds],
          siteId: scenario.siteId,
        };
        for (const [target, ids] of [
          ["servers", scenario.servers],
          ["static-sites", scenario.siteId],
        ]) {
          const result = selectArtifacts(t, target, data);
          assert.equal(result.status, 0, result.stderr);
          assert.equal(result.output, `ids=${ids}\n`);
        }
      });
    }
  },
);

test(
  "deploy fails closed when a build artifact or its producer is invalid",
  { skip },
  async (t) => {
    const accounts = buildArtifact(101, "accounts-api");
    const ownsand = buildArtifact(102, "ownsand-api");
    const sites = buildArtifact(103, "static-sites");
    for (const [label, target, data, error] of [
      [
        "same-name replacement of a producer artifact",
        "servers",
        { artifacts: [{ ...accounts, id: 201 }, ownsand] },
        /server artifact for accounts-api with ID 101, found 0/,
      ],
      [
        "missing",
        "servers",
        { artifacts: [ownsand] },
        /server artifact for accounts-api with ID 101, found 0/,
      ],
      [
        "wrong plan",
        "servers",
        {
          artifacts: [
            ownsand,
            buildArtifact(101, "accounts-api", { plan: 30 }),
          ],
        },
        /Server artifact 101 for accounts-api does not belong to plan 20/,
      ],
      [
        "wrong server",
        "servers",
        { artifacts: [buildArtifact(101, "lino-api"), ownsand] },
        /Server artifact 101 for accounts-api .* invalid name or attempt/,
      ],
      [
        "future attempt",
        "servers",
        {
          artifacts: [
            buildArtifact(101, "accounts-api", { attempt: 3 }),
            ownsand,
          ],
        },
        /Server artifact 101 for accounts-api .* invalid name or attempt/,
      ],
      [
        "expired",
        "servers",
        { artifacts: [ownsand, { ...accounts, expired: true }] },
        /Unusable server artifact 101 for accounts-api/,
      ],
      [
        "ambiguous",
        "servers",
        { artifacts: [ownsand, accounts, accounts] },
        /server artifact for accounts-api with ID 101, found 2/,
      ],
      [
        "missing producer output",
        "servers",
        { serverIds: { "ownsand-api": "102" } },
        /No valid build artifact ID for accounts-api/,
      ],
      [
        "empty producer output",
        "servers",
        { serverIds: { "accounts-api": "", "ownsand-api": "102" } },
        /No valid build artifact ID for accounts-api/,
      ],
      [
        "malformed producer output",
        "servers",
        { serverIds: { "accounts-api": "101,102", "ownsand-api": "102" } },
        /No valid build artifact ID for accounts-api/,
      ],
      [
        "incomplete artifact pagination",
        "servers",
        { artifactCount: 4 },
        /Incomplete artifacts list/,
      ],
      [
        "expired site before server deployment",
        "servers",
        {
          artifacts: [accounts, ownsand, { ...sites, expired: true }],
          siteId: 103,
        },
        /Unusable artifact static-sites-20-1/,
      ],
      [
        "empty site ID",
        "static-sites",
        { hasSites: true },
        /No valid static-site build artifact ID/,
      ],
      [
        "missing site artifact",
        "static-sites",
        { artifacts: [accounts, ownsand], siteId: 103 },
        /static-site artifact with ID 103, found 0/,
      ],
      [
        "wrong site plan",
        "static-sites",
        {
          artifacts: [buildArtifact(103, "static-sites", { plan: 30 })],
          siteId: 103,
        },
        /does not belong to plan 20/,
      ],
    ]) {
      await t.test(label, (t) => {
        const result = selectArtifacts(t, target, {
          artifacts: [accounts, ownsand, sites],
          ...data,
        });
        assert.ok(result.status > 0, result.stderr);
        assert.match(result.stderr, error);
        assert.equal(result.output, "");
      });
    }
  },
);

const preflightRun = "run: scripts/ci/check-pending-changesets.sh";

// Asserts that the deploy job text runs the stale-plan preflight and the
// artifact selector for `target`, and that the preflight comes first. Both
// indices are checked for presence first, because an absent step makes
// `indexOf` return -1 and an order comparison with -1 does not prove presence.
function assertPreflightPrecedesSelection(deploy, target) {
  const preflight = deploy.indexOf(preflightRun);
  const select = deploy.indexOf(
    `run: scripts/ci/select-deploy-artifacts.sh ${target}`,
  );
  assert.ok(
    preflight >= 0,
    `deploy-${target} has no stale-plan preflight step (${preflightRun})`,
  );
  assert.ok(
    select >= 0,
    `deploy-${target} has no artifact selection step for ${target}`,
  );
  assert.ok(
    preflight < select,
    `deploy-${target} must run the preflight before artifact selection`,
  );
}

test("deploy.yml connects immutable build artifacts to each consumer", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const builds = deployJob(workflow, "build-servers");
  assert.ok(builds.includes("NAME: ${{ matrix.server.name }}"));
  assert.match(
    builds,
    /id: server-artifact\n +uses: actions\/upload-artifact@/,
  );
  assert.ok(
    builds.includes(
      "name: server-${{ needs.plan.outputs.changeset_plan_artifact_id }}-${{ github.run_attempt }}-${{ matrix.server.imageName }}",
    ),
  );
  const sites = deployJob(workflow, "build-static-sites");
  assert.ok(
    sites.includes(
      "name: static-sites-${{ needs.plan.outputs.changeset_plan_artifact_id }}-${{ github.run_attempt }}",
    ),
  );
  assert.ok(
    sites.includes(
      "artifact_id: ${{ steps.site-artifact.outputs.artifact-id }}",
    ),
  );
  assert.match(sites, /id: site-artifact\n +uses: actions\/upload-artifact@/);
  assert.ok(
    deployJob(workflow, "deploy-servers").includes(
      "SERVER_ARTIFACT_IDS: ${{ toJSON(needs.build-servers.outputs) }}",
    ),
  );
  for (const target of ["servers", "static-sites"]) {
    const deploy = deployJob(workflow, `deploy-${target}`);
    assert.ok(
      deploy.includes(
        "SITE_ARTIFACT_ID: ${{ needs.build-static-sites.outputs.artifact_id }}",
      ),
    );
    const select = deploy.indexOf(
      `run: scripts/ci/select-deploy-artifacts.sh ${target}`,
    );
    assertPreflightPrecedesSelection(deploy, target);
    const consume = deploy.indexOf(
      "artifact-ids: ${{ steps.build-artifacts.outputs.ids }}",
    );
    const mutate = deploy.indexOf(`scripts/ci/deploy-targets.sh ${target}`);
    assert.ok(consume > select && mutate > consume);
    assert.match(
      deploy,
      /if: \$\{\{ steps\.build-artifacts\.outputs\.ids != '' \}\}\n +uses: actions\/download-artifact@/,
    );
    assert.doesNotMatch(deploy, /pattern: server-|name: static-sites\n/);
  }
});

test(
  "deploy.yml stops before registry login when a server download is partial",
  { skip },
  (t) => {
    const workflow = readYamlFixture(".github/workflows/deploy.yml");
    const job = deployJob(workflow, "deploy-servers");
    const check = job.indexOf(
      "- name: Check that every server archive was downloaded",
    );
    const login = job.indexOf("- name: Log in to the registry");
    assert.ok(check > 0 && check < login);
    const gate = job.slice(check, login).split("run: |\n")[1];
    assert.ok(gate);
    const dir = scratch(t);
    const servers = join(dir, "servers");
    mkdirSync(servers);
    writeFileSync(join(servers, "accounts-api.tar.gz"), "fixture image");
    const env = {
      ...baseEnv,
      RUNNER_TEMP: dir,
      SERVERS: JSON.stringify([
        { name: "@servers/accounts-api", imageName: "accounts-api" },
        { name: "@servers/ownsand-api", imageName: "ownsand-api" },
      ]),
    };
    const partial = spawnSync("bash", ["-eo", "pipefail", "-c", gate], {
      encoding: "utf8",
      env,
    });
    assert.equal(partial.status, 1);
    assert.match(partial.stderr, /Missing server archive for ownsand-api/);
    writeFileSync(join(servers, "ownsand-api.tar.gz"), "fixture image");
    const complete = spawnSync("bash", ["-eo", "pipefail", "-c", gate], {
      encoding: "utf8",
      env,
    });
    assert.equal(complete.status, 0, complete.stderr);
  },
);

test("deploy.yml records the changeset plan only when the plan has changesets", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const guard = "if: ${{ steps.plan.outputs.has_changesets == 'true' }}";
  const recordingGuard = (text) =>
    workflowStep(text, "plan", recordingStepName).match(/^ {8}if: .*$/m)?.[0];
  assert.equal(recordingGuard(workflow)?.trim(), guard);
  // The upload step keeps its own, correct guard, so only the recording
  // step's condition can fail these cases.
  const upload = workflowStep(workflow, "plan", "Upload the changeset plan");
  assert.ok(upload.includes(guard));
  const recording = workflowStep(workflow, "plan", recordingStepName);
  const guardLine = `        ${guard}\n`;
  assert.ok(recording.includes(guardLine));
  for (const [label, replacement] of [
    ["removed", ""],
    [
      "inverted",
      "        if: ${{ steps.plan.outputs.has_changesets != 'true' }}\n",
    ],
    [
      "negated",
      "        if: ${{ !(steps.plan.outputs.has_changesets == 'true') }}\n",
    ],
    ["always true", "        if: ${{ always() }}\n"],
  ]) {
    const mutated = workflow.replace(
      recording,
      recording.replace(guardLine, replacement),
    );
    assert.notEqual(mutated, workflow, label);
    assert.ok(
      workflowStep(mutated, "plan", "Upload the changeset plan").includes(
        guard,
      ),
      label,
    );
    assert.notEqual(recordingGuard(mutated)?.trim(), guard, label);
  }
});

test("deploy.yml passes the immutable artifact ID to every plan consumer", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const plan = deployJob(workflow, "plan");
  assert.ok(
    plan.includes(
      "changeset_plan_artifact_id: ${{ steps.changeset-plan.outputs.artifact-id }}",
    ),
  );
  const upload = plan
    .split(/^ {6}- /m)
    .find((step) => step.startsWith("name: Upload the changeset plan"));
  assert.ok(upload);
  assert.ok(
    upload.includes("if: ${{ steps.plan.outputs.has_changesets == 'true' }}"),
  );
  assert.ok(
    upload.includes(
      "uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9",
    ),
  );
  assert.ok(upload.includes("name: changeset-plan-${{ github.run_attempt }}"));
  assert.ok(upload.includes("path: ${{ runner.temp }}/changeset-plan.json"));
  assert.match(upload, /if-no-files-found: error/);
  assert.doesNotMatch(upload, /overwrite:/);
  assert.doesNotMatch(
    workflow,
    /CHANGESET_BLOBS|outputs\.(?:changesets|consumed_changesets|changeset_blobs|consumed_changeset_blobs)\b/,
  );
  for (const [name, scripts] of Object.entries({
    "deploy-servers": [
      "check-pending-changesets.sh",
      "deploy-targets.sh servers",
    ],
    "deploy-static-sites": [
      "check-pending-changesets.sh",
      "deploy-targets.sh static-sites",
    ],
    release: [
      "check-pending-changesets.sh",
      "release-recovery.sh",
      "deploy-release.sh",
    ],
  })) {
    const steps = deployJob(workflow, name)
      .split(/^ {6}- /m)
      .slice(1);
    const download = steps.findIndex((step) =>
      step.startsWith("name: Download the changeset plan"),
    );
    assert.ok(download >= 0, name);
    for (const input of [
      "if: ${{ needs.plan.outputs.changeset_plan_artifact_id != '' }}",
      "uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333",
      "artifact-ids: ${{ needs.plan.outputs.changeset_plan_artifact_id }}",
      "github-token: ${{ github.token }}",
      "run-id: ${{ github.run_id }}",
      "path: ${{ runner.temp }}/changeset-plan",
    ]) {
      assert.ok(steps[download].includes(input), `${name}: ${input}`);
    }
    for (const script of scripts) {
      const index = steps.findIndex(
        (step) =>
          step.includes(`scripts/ci/${script}`) && step.includes("run:"),
      );
      assert.ok(index > download, `${name}: ${script}`);
      assert.ok(
        steps[index].includes(
          "CHANGESET_PLAN_FILE: ${{ runner.temp }}/changeset-plan/changeset-plan.json",
        ),
        `${name}: ${script}`,
      );
    }
  }
});

test("deploy.yml tries the recovery before the stale-plan check", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const job = deployJob(workflow, "release");
  const steps = job.split(/^ {6}- /m).slice(1);
  const index = (needle) => steps.findIndex((step) => step.includes(needle));
  const recover = index("scripts/ci/release-recovery.sh");
  assert.ok(recover >= 0);
  assert.ok(recover < index("scripts/ci/check-pending-changesets.sh"));
  assert.match(steps[recover], /id: recover/);
  assert.match(steps[recover], /github\.run_attempt > 1/);
  const publish = deployJob(workflow, "publish-binaries");
  assert.match(
    publish,
    /needs\.release\.result == 'success' && needs\.plan\.outputs\.has_binaries == 'true'/,
  );
  // Every step after the recovery is skipped when the release already landed.
  for (const step of steps.slice(recover + 1)) {
    assert.match(step, /steps\.recover\.outputs\.recovered != 'true'/);
  }
});

test("deploy.yml waits for selected static sites before versioning and tagging", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const job = deployJob(workflow, "release");
  assert.match(job, /deploy-static-sites/);
  assert.match(job, /!failure\(\)/);
});

test(
  "release refuses a checkout that is not the deployed revision",
  { skip },
  (t) => {
    const { work } = releaseFixture(t);
    addChangeset(work, "one", { a: "patch" });
    const result = runRelease(work, "0".repeat(40), []);
    assert.equal(result.status, 1);
    assert.match(result.stdout, /HEAD is not the deployed revision/);
  },
);

// --- deploy-provider.sh ----------------------------------------------------

// Stubs `curl`. Responses are keyed by `curl`. Each response is used once and
// the last one repeats; {exit} makes the call fail.
function stubProvider(dir, responses) {
  const bin = join(dir, "bin");
  mkdirSync(bin, { recursive: true });
  writeFileSync(join(bin, "package.json"), '{"type":"commonjs"}\n');
  writeFileSync(join(dir, "responses.json"), JSON.stringify(responses));
  writeFileSync(join(dir, "calls.log"), "");
  for (const command of ["curl"]) {
    const file = join(bin, command);
    writeFileSync(
      file,
      `#!/usr/bin/env node
const fs = require("node:fs");
const dir = ${JSON.stringify(dir)};
const command = ${JSON.stringify(command)};
const args = process.argv.slice(2);
const key = command === "curl" ? "curl" : args.slice(0, 2).join(" ");
fs.appendFileSync(dir + "/calls.log", command + " " + args.join(" ") + "\\n");
const responses = JSON.parse(fs.readFileSync(dir + "/responses.json", "utf8"));
const state = dir + "/count-" + key.replace(/\\W/g, "_");
const count = fs.existsSync(state) ? Number(fs.readFileSync(state, "utf8")) : 0;
fs.writeFileSync(state, String(count + 1));
const list = responses[key] ?? [{ stdout: "" }];
const response = list[Math.min(count, list.length - 1)];
if (response.ignoreTerm) {
  // Ignore SIGTERM (the handler also keeps the process alive) and record the
  // PID so a test can check that the process was killed.
  process.on("SIGTERM", () => {});
  fs.writeFileSync(dir + "/ignore-term.pid", String(process.pid));
}
if (response.sleep) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, response.sleep * 1000);
}
if (response.exit) {
  process.stderr.write("stub failure\\n");
  process.exit(response.exit);
}
process.stdout.write(
  typeof response.stdout === "string" ? response.stdout : JSON.stringify(response.stdout),
);
`,
    );
    chmodSync(file, 0o755);
  }
  return bin;
}

// The wait commands need GNU coreutils `timeout` (or `gtimeout`).
const hasTimeout = ["timeout", "gtimeout"].some(
  (command) => spawnSync("sh", ["-c", `command -v ${command}`]).status === 0,
);
const skipWait =
  skip || (!hasTimeout && "GNU coreutils timeout is not installed");

function runProvider(
  t,
  args,
  { responses = {}, input, env = {}, stubTiming = false } = {},
) {
  const dir = scratch(t);
  const bin = stubProvider(dir, responses);
  const timingFile = join(dir, "timing.bash");
  if (stubTiming) {
    // Turn SECONDS into an ordinary variable and advance it on each sleep.
    writeFileSync(
      timingFile,
      String.raw`
unset SECONDS
SECONDS=0
timeout() {
  # GNU timeout gets --signal=KILL from the provider; log the seconds only.
  if [[ "$1" == --signal=KILL ]]; then shift; fi
  printf 'timeout %s\n' "$1" >> "$STUB_DIR/calls.log"
  shift
  "$@"
}
sleep() {
  printf 'sleep %s\n' "$1" >> "$STUB_DIR/calls.log"
  SECONDS=$((SECONDS + $1))
}
`,
    );
  }
  const result = spawnSync("bash", [provider, ...args], {
    encoding: "utf8",
    input,
    env: {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      CLOUDFLARE_API_TOKEN: "token",
      CLOUDFLARE_ACCOUNT_ID: "account",
      DEPLOY_POLL_INTERVAL: "0",
      DEPLOY_POLL_TIMEOUT: "30",
      ...(stubTiming ? { BASH_ENV: timingFile, STUB_DIR: dir } : {}),
      ...env,
    },
  });
  return {
    ...result,
    dir,
    calls: readFileSync(join(dir, "calls.log"), "utf8"),
  };
}

const pagesStage = (name, status, environment = "production") => ({
  stdout: { result: { environment, latest_stage: { name, status } } },
});

test(
  "provider reads the Pages deployment id from Wrangler output",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(
      file,
      '{"type":"wrangler-session","version":1}\n{"type":"pages-deploy","version":1,"deployment_id":"pages-1"}\n',
    );
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), "pages-1");
    writeFileSync(file, '{"type":"wrangler-session","version":1}\n');
    assert.equal(runProvider(t, ["pages-id", file]).status, 1);
  },
);

test(
  "provider reads the same Pages deployment id from every spelling of the path",
  { skip },
  (t) => {
    const dir = scratch(t);
    const name = "-pages.ndjson";
    writeFileSync(
      join(dir, name),
      '{"type":"pages-deploy","version":1,"deployment_id":"pages-dash"}\n',
    );
    // A relative name that starts with `-` must not be read as a jq option.
    for (const path of ["./-pages.ndjson", "-pages.ndjson", join(dir, name)]) {
      const result = spawnSync("bash", [provider, "pages-id", path], {
        cwd: dir,
        encoding: "utf8",
        env: baseEnv,
      });
      assert.equal(result.status, 0, `${path}: ${result.stderr}`);
      assert.equal(result.stdout.trim(), "pages-dash", path);
    }
    // A name without a dash behaves the same, and a missing file keeps its error.
    writeFileSync(
      join(dir, "pages.ndjson"),
      '{"type":"pages-deploy","version":1,"deployment_id":"pages-plain"}\n',
    );
    const plain = spawnSync("bash", [provider, "pages-id", "pages.ndjson"], {
      cwd: dir,
      encoding: "utf8",
      env: baseEnv,
    });
    assert.equal(plain.stdout.trim(), "pages-plain", plain.stderr);
    const missing = spawnSync("bash", [provider, "pages-id", "-missing"], {
      cwd: dir,
      encoding: "utf8",
      env: baseEnv,
    });
    assert.equal(missing.status, 1);
    assert.equal(
      missing.stderr.trim(),
      "::error::wrangler pages deploy returned no deployment id.",
    );
  },
);

const providerUsage = /usage: .*pages-id <file> \| wait-pages <project> <id>/;

for (const args of [
  ["pages-id"],
  ["read-pages"],
  ["read-pages", "proj"],
  ["wait-pages"],
  ["wait-pages", "proj"],
]) {
  test(
    `provider prints the usage line for \`${args.join(" ")}\``,
    { skip },
    (t) => {
      const result = runProvider(t, args);
      assert.equal(result.status, 2, result.stderr);
      assert.match(result.stderr, providerUsage);
      assert.doesNotMatch(result.stderr, /unbound variable/);
      // The usage check stops the script before any provider CLI call.
      assert.equal(result.calls, "");
    },
  );
}

test(
  "provider reports a missing argument before a missing timeout command",
  { skip },
  (t) => {
    // A PATH that holds only `bash` hides both `timeout` and `gtimeout`.
    const bin = join(scratch(t), "bash-only");
    mkdirSync(bin);
    const bash = spawnSync("sh", ["-c", "command -v bash"], {
      encoding: "utf8",
    }).stdout.trim();
    symlinkSync(bash, join(bin, "bash"));
    const result = runProvider(t, ["wait-pages"], { env: { PATH: bin } });
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, providerUsage);
    assert.doesNotMatch(result.stderr, /timeout/);
  },
);

test("provider keeps its other bad-usage and error exits", { skip }, (t) => {
  // The Railway commands no longer exist.
  for (const args of [
    [],
    ["bogus"],
    ["railway-id"],
    ["wait-railway", "a", "b"],
  ]) {
    const result = runProvider(t, args);
    assert.equal(result.status, 2, result.stderr);
    assert.match(result.stderr, providerUsage);
  }
  // An empty value is an argument, not a missing one.
  const emptyFile = runProvider(t, ["pages-id", ""]);
  assert.equal(emptyFile.status, 1);
  assert.match(
    emptyFile.stderr,
    /::error::wrangler pages deploy returned no deployment id\./,
  );
});

test("provider waits for the Pages deploy stage", { skip: skipWait }, (t) => {
  const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
    responses: {
      curl: [
        pagesStage("build", "active"),
        pagesStage("deploy", "active"),
        pagesStage("deploy", "success"),
      ],
    },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const calls = result.calls.trimEnd().split("\n");
  assert.equal(calls.length, 3, result.calls);
  for (const call of calls) {
    assert.match(
      call,
      /^curl .* https:\/\/api\.cloudflare\.com\/client\/v4\/accounts\/account\/pages\/projects\/site\/deployments\/pages-1$/,
    );
  }
  assert.equal(
    result.stdout.replace(/\n$/, "").split("\n").at(-1),
    "Pages deployment pages-1 of site: production deploy success",
  );
});

test("provider uses decimal seconds for Pages polling", { skip }, (t) => {
  for (const [interval, timeout, timing, status] of [
    ["08", "010", ["timeout 10", "sleep 8", "timeout 2"], 0],
    ["8", "10", ["timeout 10", "sleep 8", "timeout 2"], 0],
    ["010", "08", ["timeout 8", "sleep 8"], 1],
    ["10", "8", ["timeout 8", "sleep 8"], 1],
    ["000", "08", ["timeout 8", "sleep 0", "timeout 8"], 0],
    ["08", "000", [], 1],
    ["", "", ["timeout 600", "sleep 10", "timeout 590"], 0],
  ]) {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [pagesStage("deploy", "active"), pagesStage("deploy", "success")],
      },
      env: { DEPLOY_POLL_INTERVAL: interval, DEPLOY_POLL_TIMEOUT: timeout },
      stubTiming: true,
    });
    const context = `interval=${JSON.stringify(interval)}, timeout=${JSON.stringify(timeout)}`;
    assert.equal(
      result.status,
      status,
      `${context}\n${result.stdout}${result.stderr}`,
    );
    assert.deepEqual(
      result.calls.split("\n").filter((call) => /^(timeout|sleep) /.test(call)),
      timing,
      context,
    );
  }
});

test(
  "provider fails on a failed or canceled Pages deployment",
  { skip: skipWait },
  (t) => {
    for (const [name, status] of [
      ["build", "failure"],
      ["deploy", "failure"],
      ["deploy", "canceled"],
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: {
          curl: [pagesStage(name, status), pagesStage("deploy", "success")],
        },
      });
      assert.equal(result.status, 1, `${name} ${status}`);
      assert.match(
        result.stdout,
        new RegExp(`ended with production ${name} ${status}`),
      );
      assert.equal(result.calls.trimEnd().split("\n").length, 1);
    }
  },
);

test(
  "provider rejects a Pages record without a deployment id",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(file, '{"type":"pages-deploy","version":1}\n');
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.match(result.stderr, /returned no deployment id/);
  },
);

test(
  "provider reports a missing or directory Wrangler output path without a jq error",
  { skip },
  (t) => {
    const dir = scratch(t);
    for (const path of [join(dir, "missing.ndjson"), dir]) {
      const result = runProvider(t, ["pages-id", path]);
      assert.equal(result.status, 1);
      assert.equal(result.stdout, "");
      assert.match(result.stderr, /returned no deployment id/);
      assert.doesNotMatch(result.stderr, /jq:/);
    }
  },
);

test(
  "provider reports a Wrangler output file with only non-JSON lines",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(file, "junk\n");
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.match(result.stderr, /returned no deployment id/);
    assert.doesNotMatch(result.stderr, /jq:/);
  },
);

test(
  "provider skips non-JSON lines around a Pages deploy record",
  { skip },
  (t) => {
    const dir = scratch(t);
    const file = join(dir, "wrangler.ndjson");
    writeFileSync(
      file,
      'junk\n{"type":"pages-deploy","version":1,"deployment_id":"pages-1"}\n',
    );
    const result = runProvider(t, ["pages-id", file]);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.stdout.trim(), "pages-1");
  },
);

test(
  "provider tolerates a few failed Pages status reads",
  { skip: skipWait },
  (t) => {
    const ok = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { exit: 22 },
          { exit: 22 },
          pagesStage("deploy", "active"),
          { exit: 22 },
          { exit: 22 },
          { exit: 22 },
          pagesStage("deploy", "success"),
        ],
      },
    });
    assert.equal(ok.status, 0, ok.stdout + ok.stderr);
    assert.match(ok.stdout, /failure 3 of 5/);
    const failed = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [{ exit: 22 }] },
    });
    assert.equal(failed.status, 1);
    assert.match(failed.stdout, /5 times in a row/);
  },
);

test(
  "provider retries unusable Pages status bodies",
  { skip: skipWait },
  (t) => {
    const success = pagesStage("deploy", "success");
    const successBody = JSON.stringify(success.stdout);
    for (const stdout of [
      "",
      " \n",
      "{",
      {},
      { result: null },
      { result: { latest_stage: { name: "deploy", status: "success" } } },
      { result: { environment: "production" } },
      {
        result: { environment: "production", latest_stage: { name: "deploy" } },
      },
      pagesStage("", "success").stdout,
      pagesStage("deploy", " ").stdout,
      pagesStage("deploy", "success\n").stdout,
      pagesStage("deploy", "success", true).stdout,
      `${successBody}\n${successBody}`,
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [{ stdout }, success] },
        env: { DEPLOY_POLL_ERRORS: "2" },
      });
      const context = JSON.stringify(stdout);
      assert.equal(
        result.status,
        0,
        `${context}\n${result.stdout}${result.stderr}`,
      );
      assert.match(result.stdout, /Could not read .* \(failure 1 of 2\)/);
      assert.match(result.stdout, /production deploy success/);
      assert.equal(result.calls.trimEnd().split("\n").length, 2, context);
    }
  },
);

test(
  "provider exhausts the Pages failed-read limit on unusable status bodies",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { stdout: "" },
          { stdout: {} },
          { stdout: "{" },
          pagesStage("deploy", "success"),
        ],
      },
      env: { DEPLOY_POLL_ERRORS: "3" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /failure 1 of 3/);
    assert.match(result.stdout, /failure 2 of 3/);
    assert.match(result.stdout, /Could not read .* 3 times in a row/);
    assert.equal(result.calls.trimEnd().split("\n").length, 3);
  },
);

test(
  "provider treats the Pages failed-read limit as decimal",
  { skip: skipWait },
  (t) => {
    const responses = {
      curl: [
        ...Array.from({ length: 8 }, () => ({ exit: 22 })),
        pagesStage("deploy", "success"),
      ],
    };
    for (const [limit, status, reads, message] of [
      ["08", 1, 8, /8 times in a row/],
      ["010", 0, 9, /production deploy success/],
      ["000", 1, 1, /0 times in a row/],
    ]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses,
        env: { DEPLOY_POLL_ERRORS: limit },
      });
      assert.equal(result.status, status, result.stdout + result.stderr);
      assert.equal(result.calls.trimEnd().split("\n").length, reads, limit);
      assert.match(result.stdout, message);
      assert.equal(result.stderr, "stub failure\n".repeat(Math.min(reads, 8)));
    }
  },
);

test(
  "provider rejects invalid Pages failed-read limits before polling",
  { skip: skipWait },
  (t) => {
    for (const limit of ["1+1", "18446744073709551624"]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [pagesStage("deploy", "success")] },
        env: { DEPLOY_POLL_ERRORS: limit },
      });
      assert.equal(result.status, 2, result.stdout + result.stderr);
      assert.equal(result.calls, "");
      assert.equal(
        result.stderr.trim(),
        "::error::DEPLOY_POLL_ERRORS must be a non-negative decimal integer in range.",
      );
    }
  },
);

test(
  "provider rejects out-of-range Pages poll durations before polling",
  { skip: skipWait },
  (t) => {
    const oversized = ["86401", "18446744073709551616", "9".repeat(40)];
    const invalid = [...oversized, "1+1", "-1", "1.5", "ten"];
    for (const name of ["DEPLOY_POLL_TIMEOUT", "DEPLOY_POLL_INTERVAL"]) {
      for (const value of invalid) {
        const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
          responses: { curl: [pagesStage("deploy", "success")] },
          env: { [name]: value },
          stubTiming: true,
        });
        const context = `${name}=${value}`;
        assert.equal(
          result.status,
          2,
          `${context}\n${result.stdout}${result.stderr}`,
        );
        // No status read, timeout, or sleep process ran.
        assert.equal(result.calls, "", context);
        assert.equal(result.stdout, "", context);
        assert.equal(
          result.stderr.trim(),
          `::error::${name} must be a non-negative decimal integer of at most 86400 seconds.`,
          context,
        );
      }
    }
  },
);

test(
  "provider accepts the maximum Pages poll duration with leading zeros",
  { skip: skipWait },
  (t) => {
    for (const value of ["86400", "0086400"]) {
      const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
        responses: { curl: [pagesStage("deploy", "success")] },
        env: { DEPLOY_POLL_TIMEOUT: value, DEPLOY_POLL_INTERVAL: value },
        stubTiming: true,
      });
      assert.equal(result.status, 0, result.stdout + result.stderr);
      assert.deepEqual(
        result.calls
          .split("\n")
          .filter((call) => /^(timeout|sleep) /.test(call)),
        ["timeout 86400"],
        value,
      );
    }
  },
);

test(
  "provider gives up on a Pages deployment after the timeout",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [pagesStage("deploy", "active")] },
      env: { DEPLOY_POLL_TIMEOUT: "0" },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /did not finish within 0 seconds/);
  },
);

test(
  "provider does not wait for a status read past the deadline",
  { skip: skipWait },
  (t) => {
    const started = Date.now();
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: { curl: [{ sleep: 5, ...pagesStage("deploy", "success") }] },
      env: { DEPLOY_POLL_TIMEOUT: "1" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /did not finish within 1 seconds/);
    assert.ok(Date.now() - started < 4000, "the slow read was not cut off");
  },
);

// Only GNU timeout signals the whole process group on SIGKILL. uutils timeout
// (the Ubuntu 26.04 default) kills the direct child only, so a SIGTERM-ignoring
// grandchild survives there; the provider cannot cover that case.
test(
  "provider kills a status read that ignores SIGTERM at the deadline",
  { skip: skipWait || deadlineSkipReason() },
  (t) => {
    const started = Date.now();
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          { sleep: 20, ignoreTerm: true, ...pagesStage("deploy", "success") },
        ],
      },
      env: { DEPLOY_POLL_TIMEOUT: "1" },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /did not finish within 1 seconds/);
    // The stub would otherwise sleep for 20s.
    assert.ok(Date.now() - started < 15000, "the status read held the poll");
    // The stub writes the PID of the TERM-ignoring process; none may remain.
    const pidFile = join(result.dir, "ignore-term.pid");
    assert.ok(existsSync(pidFile), "the TERM-ignoring stub did not run");
    const pid = Number(readFileSync(pidFile, "utf8"));
    // The kill is already sent, but the process disappears only after the
    // kernel and its new parent reap it, which a loaded host delays. A zombie
    // (state Z) is dead; wait up to 10s for it to go.
    const gone = () => {
      try {
        process.kill(pid, 0);
      } catch (error) {
        return error.code === "ESRCH";
      }
      try {
        return /^\d+ \(.*\) Z /s.test(
          readFileSync(`/proc/${pid}/stat`, "utf8"),
        );
      } catch {
        return true;
      }
    };
    for (let tries = 0; tries < 100 && !gone(); tries += 1) {
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 100);
    }
    assert.ok(gone(), "the TERM-ignoring status process is still running");
  },
);

// --- deploy-targets.sh -----------------------------------------------------

const targets = join(root, "scripts/ci/deploy-targets.sh");

const digest = `sha256:${"d".repeat(64)}`;

// The env file that the server env stub prints for the Infisical folder of a
// server, and the digest that the deploy loop passes to vps-deploy.sh.
const targetsServerEnv = (dir) => `LOG_LEVEL=info\nSERVICE_DIR=/${dir}\n`;
const targetsEnvDigest = (dir) =>
  `sha256:${createHash("sha256").update(targetsServerEnv(dir)).digest("hex")}`;

// Installs a `jq` wrapper that runs the real `jq` for every program except the
// target enumeration (a program with `@tsv`). Enumeration prints the first
// `rows` rows of the real output and then exits with `status`, as a producer
// that crashes or is killed after a partial list. It is not logged to
// `calls.log`, so the log keeps only the deploy commands.
function targetsJqWrapper(bin, rows, status) {
  const realJq = spawnSync("sh", ["-c", "command -v jq"], {
    encoding: "utf8",
  }).stdout.trim();
  const file = join(bin, "jq");
  writeFileSync(
    file,
    `#!/usr/bin/env bash
for arg in "$@"; do
  if [[ "$arg" == *@tsv* ]]; then
    "${realJq}" "$@" | head -n ${rows}
    exit ${status}
  fi
done
exec "${realJq}" "$@"
`,
  );
  chmodSync(file, 0o755);
}

// Runs deploy-targets.sh with stubbed `pnpm`, `docker`, `ssh`, server env
// command, guard and provider. The provider stub runs the local Pages ID
// parser and skips polling. The guard fails once `withdrawn` exists, as when a
// changeset is withdrawn on main. The server env stub prints
// `targetsServerEnv` for its folder argument. The `ssh` stub saves its
// standard input (the payload line and the remote script) to `remote-<n>.sh`. The script appends its job summary to `summary.md`
// in the fixture directory, never to the `GITHUB_STEP_SUMMARY` file that this
// process may inherit from a CI job; the content is returned as `summary`.
function runTargets(
  t,
  command,
  {
    env = {},
    pnpmBody = "",
    curlBody = "printf 200",
    dockerBody = "",
    flyBody,
    sshBody = "",
    serverEnvBody = 'printf "LOG_LEVEL=info\\nSERVICE_DIR=%s\\n" "$1"',
    relativeCdpath,
    guardResponses,
    jqRows,
    jqExit = 23,
  } = {},
) {
  const dir = scratch(t);
  const ghBin = guardResponses && stubGh(scratch(t), guardResponses);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  writeFileSync(join(dir, "calls.log"), "");
  if (jqRows !== undefined) targetsJqWrapper(bin, jqRows, jqExit);
  shellStub(bin, "sleep");
  shellStub(bin, "curl", curlBody);
  shellStub(
    bin,
    "pnpm",
    `if [[ "$1 $2 $3 $4" == "exec wrangler pages deploy" ]]; then
  (
    while (( $# > 0 )) && [[ "$1" != "--project-name" ]]; do shift; done
    jq -nc --arg id "pages-\${2:?missing Pages project}" \\
      '{type: "pages-deploy", version: 1, deployment_id: $id}' \\
      > "\${WRANGLER_OUTPUT_FILE_PATH:?missing Wrangler output path}"
  ) || exit 1
fi
${pnpmBody}`,
  );
  shellStub(
    bin,
    "docker",
    dockerBody ||
      `[[ "$1 $2" != "buildx imagetools" ]] || echo '{"digest":"${digest}"}'`,
  );
  shellStub(
    bin,
    "ssh",
    `n=$(ls "$STUB_DIR" | grep -c '^remote-' || true); cat > "$STUB_DIR/remote-$n.sh"\n${sshBody}`,
  );
  writeFileSync(join(dir, "ssh_config"), "Host vps\n");
  if (flyBody) shellStub(bin, "node", flyBody);
  const serverEnvStub = shellStub(bin, "serverenv", serverEnvBody);
  const guardStub = shellStub(
    bin,
    "guard",
    ghBin
      ? 'exec bash "$REAL_DEPLOY_GUARD"'
      : '[[ ! -e "$STUB_DIR/withdrawn" ]] || { echo "::error::The plan is stale"; exit 1; }',
  );
  const providerStub = shellStub(
    bin,
    "provider",
    `case "$1" in
  pages-id) exec "$REAL_DEPLOY_PROVIDER" "$@" ;;
  wait-pages) exit 0 ;;
  *) exit 2 ;;
esac`,
  );
  mkdirSync(join(dir, "servers"));
  // Site outputs, relative to the working directory, as after a build.
  for (const site of ["console", "docs", "site"]) {
    mkdirSync(join(dir, "apps", site, "dist"), { recursive: true });
  }
  for (const name of ["api", "worker"]) {
    const context = join(dir, `ctx-${name}`);
    mkdirSync(context);
    writeFileSync(join(context, "Dockerfile"), "FROM scratch\n");
    execFileSync("tar", [
      "-czf",
      join(dir, "servers", `${name}.tar.gz`),
      "-C",
      context,
      ".",
    ]);
  }
  const summary = join(dir, "summary.md");
  writeFileSync(summary, "");
  const script =
    relativeCdpath === undefined ? targets : "scripts/ci/deploy-targets.sh";
  if (relativeCdpath !== undefined) {
    mkdirSync(join(dir, "scripts/ci"), { recursive: true });
    symlinkSync(targets, join(dir, script));
    symlinkSync(guard, join(dir, "scripts/ci/check-pending-changesets.sh"));
    symlinkSync(
      join(dirname(guard), "changeset-plan.sh"),
      join(dir, "scripts/ci/changeset-plan.sh"),
    );
    mkdirSync(join(dir, "competing/scripts/ci"), { recursive: true });
  }
  const result = spawnSync("bash", [script, command], {
    cwd: dir,
    encoding: "utf8",
    env: {
      ...targetsEnv,
      CDPATH: relativeCdpath,
      PATH: [bin, ghBin, baseEnv.PATH].filter(Boolean).join(delimiter),
      REAL_DEPLOY_GUARD: guard,
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      GITHUB_RUN_NUMBER: "7",
      CHECK_RETRY_DELAY: "0",
      GITHUB_STEP_SUMMARY: summary,
      STUB_DIR: dir,
      RUNNER_TEMP: dir,
      SHA: "a".repeat(40),
      DEPLOY_GUARD: guardStub,
      CHANGESET_PLAN_FILE: writeChangesetPlan(dir, blobA, { a: blobA }),
      DEPLOY_PROVIDER: providerStub,
      REAL_DEPLOY_PROVIDER: provider,
      VPS_REGISTRY: "ghcr.io/delinoio/mono",
      VPS_SSH_CONFIG: join(dir, "ssh_config"),
      SERVER_ENV: serverEnvStub,
      SERVERS: JSON.stringify([
        {
          name: "@servers/api",
          target: "vps",
          imageName: "api",
          dir: "servers/api",
          version: "1.0.0",
          service: "api",
          hostname: "api.example.com",
          hostnames: "api.example.com,api-relay.example.com",
          port: "8080",
          upstreamProtocol: "h2c",
          udpPorts: "3478",
        },
        {
          name: "@servers/worker",
          target: "vps",
          imageName: "worker",
          dir: "servers/worker",
          version: "1.0.0",
          service: "worker-svc",
          hostname: "worker.example.com",
          hostnames: "worker.example.com",
          port: "9000",
          upstreamProtocol: "http1",
          udpPorts: "none",
        },
      ]),
      SITES: JSON.stringify([
        {
          name: "docs",
          version: "1.0.0",
          project: "docs",
          output: "apps/docs/dist",
        },
        {
          name: "site",
          version: "1.0.0",
          project: "site",
          output: "apps/site/dist",
        },
      ]),
      ...env,
    },
  });
  return {
    ...result,
    dir,
    summary: readFileSync(summary, "utf8"),
    calls: readFileSync(join(dir, "calls.log"), "utf8").trim().split("\n"),
  };
}

// Two sites in a plan order that is not alphabetical, so a script that sorts
// the sites by name no longer matches the order that the plan lists.
const nonalphabeticalSites = JSON.stringify([
  {
    name: "@apps/site",
    version: "1.0.0",
    project: "site",
    output: "apps/site/dist",
  },
  {
    name: "@apps/docs",
    version: "1.0.0",
    project: "docs",
    output: "apps/docs/dist",
  },
]);

test("targets check the plan before each site upload", { skip }, (t) => {
  const result = runTargets(t, "static-sites", {
    env: { SITES: nonalphabeticalSites },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const docsOutput = join(result.dir, "wrangler-docs.ndjson");
  const siteOutput = join(result.dir, "wrangler-site.ndjson");
  const order = result.calls.map((call) =>
    call.startsWith("pnpm exec wrangler ")
      ? `pnpm exec wrangler ${call.match(/ --project-name (\S+)/)?.[1]}`
      : call.trimEnd(),
  );
  assert.deepEqual(order, [
    "guard",
    "pnpm exec wrangler site",
    `provider pages-id ${siteOutput}`,
    "provider wait-pages site pages-site",
    "guard",
    "pnpm exec wrangler docs",
    `provider pages-id ${docsOutput}`,
    "provider wait-pages docs pages-docs",
  ]);
  for (const [output, id] of [
    [docsOutput, "pages-docs"],
    [siteOutput, "pages-site"],
  ]) {
    assert.deepEqual(JSON.parse(readFileSync(output, "utf8")), {
      type: "pages-deploy",
      version: 1,
      deployment_id: id,
    });
  }
});

test(
  "targets verify the SandCrew API before a Console upload",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(result.calls, [
      "curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --write-out %{http_code} --output /dev/null https://sandcrew.api.delino.io/healthz",
      "guard ",
      "pnpm exec wrangler pages deploy ./apps/console/dist --project-name console --branch main --commit-hash aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --commit-message @apps/console@0.1.8",
      `provider pages-id ${join(result.dir, "wrangler-console.ndjson")}`,
      "provider wait-pages console pages-console",
    ]);
  },
);

test(
  "targets block a Console upload when the SandCrew API is unavailable",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      curlBody: "printf 302",
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /SandCrew control plane health check failed/);
    assert.deepEqual(result.calls, [
      "curl --fail --silent --show-error --connect-timeout 5 --max-time 10 --write-out %{http_code} --output /dev/null https://sandcrew.api.delino.io/healthz",
    ]);
    assert.equal(result.summary, "## Static sites\n");
  },
);

test(
  "targets block a Console upload when the plan becomes stale during the SandCrew health check",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      curlBody: 'touch "$STUB_DIR/withdrawn"\nprintf 200',
      env: {
        SITES: JSON.stringify([
          {
            name: "@apps/console",
            version: "0.1.8",
            project: "console",
            output: "apps/console/dist",
          },
        ]),
      },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /The plan is stale/);
    assert.deepEqual(
      result.calls.map((call) => call.split(" ")[0]),
      ["curl", "guard"],
    );
    assert.equal(result.summary, "## Static sites\n");
  },
);

test(
  "targets resolve the default guard when invoked by relative path with CDPATH",
  { skip },
  (t) => {
    for (const relativeCdpath of [".", "competing:."]) {
      const result = runTargets(t, "static-sites", {
        relativeCdpath,
        env: { CHANGESET_PLAN_FILE: "", DEPLOY_GUARD: "" },
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, /CHANGESET_PLAN_FILE is missing/);
      assert.deepEqual(result.calls, [""]);
    }
  },
);

test(
  "targets perform no upload when the plan file is missing or invalid",
  { skip },
  (t) => {
    for (const command of ["servers", "static-sites"]) {
      for (const contents of [
        undefined,
        "{",
        JSON.stringify({
          sha: "0".repeat(40),
          blobs: { a: blobA },
          consumedBlobs: { a: blobA },
        }),
      ]) {
        const result = runTargets(t, command, {
          guardResponses: {},
          env: { CHANGESET_PLAN_FILE: invalidPlanFile(t, contents) },
        });
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(
          result.stdout,
          /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
        );
        assert.ok(
          !result.calls.some((call) =>
            /^(docker push|pnpm exec wrangler|ssh) /.test(call),
          ),
        );
      }
    }
  },
);

test(
  "a 1,686-entry plan drives deployment, release and recovery",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t, { pages: true });
    const plannedIds = Array.from(
      { length: 1684 },
      (_, i) =>
        `release-tooling-follow-up-change-${String(i).padStart(4, "0")}`,
    );
    for (const id of plannedIds)
      writeChangeset(work, id, { "@apps/docs": "patch" });
    writeChangeset(work, "ignored", { "@apps/delidev": "patch" });
    const sha = addChangeset(work, "empty", {});
    const plan = planRelease(work);
    const pending = changesetBlobs(work, sha);
    const { ignored, ...consumed } = pending;
    assert.equal(Object.keys(pending).length, 1686);
    assert.deepEqual(
      plan.ids.changesets.toSorted(),
      Object.keys(pending).toSorted(),
    );
    assert.deepEqual(
      plan.ids.consumedChangesets.toSorted(),
      Object.keys(consumed).toSorted(),
    );
    assert.equal(plan.sha, sha);
    assert.deepEqual(plan.blobs, pending);
    assert.deepEqual(plan.consumedBlobs, consumed);
    assert.equal(plan.outputs.has_static_sites, "true");
    assert.ok(Buffer.byteLength(JSON.stringify(plan.blobs)) > 131072);
    assert.ok(Buffer.byteLength(JSON.stringify(plan.consumedBlobs)) > 131072);

    // Model upload and download by ID, including a fresh runner for the
    // failed-job rerun. The run ID and the retained artifact ID stay the same.
    const artifactId = "1234";
    const artifact = join(
      dir,
      `run-${recoveryRunId}`,
      artifactId,
      "changeset-plan.json",
    );
    mkdirSync(dirname(artifact), { recursive: true });
    copyFileSync(plan.file, artifact);
    function download(attempt) {
      const file = join(
        dir,
        `attempt-${attempt}`,
        "changeset-plan",
        "changeset-plan.json",
      );
      mkdirSync(dirname(file), { recursive: true });
      copyFileSync(artifact, file);
      return file;
    }
    const planFile = download(1);

    // Exercise the real guard and upload loop with a large artifact.
    const omitted = plannedIds.at(-1);
    const listing = Object.entries(pending)
      .filter(([id]) => id !== omitted)
      .map(([id, blob]) => treeEntry(`${id}.md`, blob));
    const responses = (entries) => ({
      ...runs([7, "in_progress"]),
      [mainBranch]: [mainBranchResponse(sha)],
      [comparePath(sha, sha)]: [{ body: { status: "identical" } }],
      ...changesetTrees([...listing, ...entries]),
    });
    const unchanged = [treeEntry(`${omitted}.md`, pending[omitted])];
    const verified = runGuard(t, responses(unchanged), null, { planFile, sha });
    assert.equal(verified.status, 0, verified.stdout + verified.stderr);
    assert.match(verified.stdout, /all 1686 planned changesets are unchanged/);
    assert.equal(verified.calls[changesetTree], 1);

    for (const [entry, failure] of [
      [unchanged, null],
      [[treeEntry(`${omitted}.md`, blobNew)], /changed on main after planning/],
      [[], /is no longer on main/],
    ]) {
      const result = runTargets(t, "static-sites", {
        guardResponses: responses(entry),
        env: {
          CHANGESET_PLAN_FILE: planFile,
          SHA: sha,
          SITES: plan.outputs.static_sites,
        },
      });
      const uploads = result.calls.filter((call) =>
        call.startsWith("pnpm exec wrangler "),
      );
      if (failure) {
        assert.equal(result.status, 1, result.stdout + result.stderr);
        assert.match(result.stdout, failure);
        assert.deepEqual(uploads, []);
      } else {
        assert.equal(result.status, 0, result.stdout + result.stderr);
        assert.match(
          result.stdout,
          /all 1686 planned changesets are unchanged/,
        );
        assert.match(result.calls[0], /^guard /);
        assert.equal(uploads.length, 1);
      }
    }

    const releaseResult = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: planFile,
      GITHUB_RUN_ID: recoveryRunId,
    });
    assert.equal(
      releaseResult.status,
      0,
      releaseResult.stdout + releaseResult.stderr,
    );
    assert.equal(
      remoteGit(remote, "rev-parse", "@apps/docs@0.0.1^{commit}^"),
      sha,
    );
    assert.equal(
      remoteGit(remote, "rev-parse", "main:.changeset/ignored.md"),
      ignored,
    );
    assert.deepEqual(Object.keys(changesetBlobs(remote, "main")), ["ignored"]);

    git(work, "reset", "--quiet", "--hard", sha);
    git(work, "tag", "--delete", "@apps/docs@0.0.1");
    const rerunFile = download(2);
    assert.deepEqual(readFileSync(rerunFile), readFileSync(planFile));
    const recovered = runRecovery(t, {
      remote,
      work,
      sha,
      file: rerunFile,
      releases: plan.releases,
    });
    assert.equal(
      recovered.recovered,
      "recovered=true",
      recovered.stdout + recovered.stderr,
    );
    assert.match(recovered.stdout, /No newer run/);
    assert.ok(recovered.refsUnchanged);
  },
);

test("targets deploy site outputs from SITES_ROOT", { skip }, (t) => {
  const root = scratch(t);
  for (const site of ["docs", "site"]) {
    mkdirSync(join(root, "apps", site, "dist"), { recursive: true });
  }
  const result = runTargets(t, "static-sites", { env: { SITES_ROOT: root } });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const uploads = result.calls.filter((call) =>
    call.startsWith("pnpm exec wrangler"),
  );
  assert.equal(uploads.length, 2);
  assert.ok(
    uploads[0].includes(`pages deploy ${root}/apps/docs/dist `),
    uploads[0],
  );
});

test("targets write the job summary to a fixture-local file", { skip }, (t) => {
  const sites = runTargets(t, "static-sites");
  assert.equal(sites.status, 0, sites.stdout + sites.stderr);
  assert.equal(
    sites.summary,
    [
      "## Static sites",
      "- docs@1.0.0: Cloudflare Pages project `docs`, deployment `pages-docs`",
      "- site@1.0.0: Cloudflare Pages project `site`, deployment `pages-site`",
      "",
    ].join("\n"),
  );
  const servers = runTargets(t, "servers");
  assert.equal(servers.status, 0, servers.stdout + servers.stderr);
  const registry = "ghcr.io/delinoio/mono";
  assert.equal(
    servers.summary,
    [
      "## Servers",
      `- @servers/api@1.0.0: VPS service \`api\` at \`https://api.example.com\`, \`https://api-relay.example.com\`, image \`${registry}/api@${digest}\`, env snapshot \`${targetsEnvDigest("servers/api")}\``,
      `- @servers/worker@1.0.0: VPS service \`worker-svc\` at \`https://worker.example.com\`, image \`${registry}/worker-svc@${digest}\`, env snapshot \`${targetsEnvDigest("servers/worker")}\``,
      "",
    ].join("\n"),
  );
});

test("targets build sites without uploading them", { skip }, (t) => {
  // The plan order (site, docs) differs from the alphabetical order, so the
  // exact call list also proves that the build follows the plan.
  const result = runTargets(t, "build-static-sites", {
    env: { SITES: nonalphabeticalSites },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(result.calls, [
    "pnpm exec turbo run build --filter=@apps/site",
    "pnpm exec turbo run build --filter=@apps/docs",
  ]);
});

test(
  "targets accept a site output of regular files and directories",
  { skip },
  (t) => {
    const result = runTargets(t, "build-static-sites", {
      env: { SITES: nonalphabeticalSites },
      pnpmBody:
        "mkdir -p apps/site/dist/assets apps/docs/dist/guide; echo x > apps/site/dist/assets/app.js; echo x > apps/docs/dist/guide/index.html",
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(result.calls, [
      "pnpm exec turbo run build --filter=@apps/site",
      "pnpm exec turbo run build --filter=@apps/docs",
    ]);
  },
);

test(
  "targets reject a site output with a symlink or special file before the next build",
  { skip },
  (t) => {
    const entries = [
      ["a nested symlink", "ln -s /etc/hostname apps/site/dist/assets/link"],
      ["a FIFO", "mkfifo apps/site/dist/assets/pipe"],
    ];
    for (const [label, create] of entries) {
      const entry = label === "a FIFO" ? "pipe" : "link";
      const result = runTargets(t, "build-static-sites", {
        env: { SITES: nonalphabeticalSites },
        pnpmBody: `mkdir -p apps/site/dist/assets; echo x > apps/site/dist/assets/app.js; ${create}`,
      });
      assert.equal(result.status, 1, label);
      assert.match(
        result.stdout + result.stderr,
        new RegExp(
          `::error::The build output of @apps/site contains entries that are not regular files or directories: .*apps/site/dist/assets/${entry}`,
        ),
        label,
      );
      // The later site does not build.
      assert.deepEqual(
        result.calls,
        ["pnpm exec turbo run build --filter=@apps/site"],
        label,
      );
    }
  },
);

// Sites whose `deploy.buildEnv` maps build variables to repository variables.
const sitesWithBuildEnv = JSON.stringify([
  {
    name: "docs",
    version: "1.0.0",
    project: "docs",
    output: "apps/docs/dist",
    buildEnv: {
      PUBLIC_LOGTO_ENDPOINT: "LOGTO_ENDPOINT",
      PUBLIC_LOGTO_APP_ID: "DOCS_LOGTO_APP_ID",
    },
  },
  {
    name: "site",
    version: "1.0.0",
    project: "site",
    output: "apps/site/dist",
    buildEnv: {
      PUBLIC_LOGTO_ENDPOINT: "LOGTO_ENDPOINT",
      PUBLIC_LOGTO_APP_ID: "SITE_LOGTO_APP_ID",
    },
  },
]);

// Records the build variables that each `pnpm` call received.
const pnpmEnvBody =
  'printf "%s|%s|%s\\n" "${PUBLIC_LOGTO_ENDPOINT-unset}" "${PUBLIC_LOGTO_APP_ID-unset}" "${PUBLIC_OTHER-unset}" >> "$STUB_DIR/env.log"';

test("targets build each site with its mapped variables", { skip }, (t) => {
  const result = runTargets(t, "build-static-sites", {
    env: {
      SITES: sitesWithBuildEnv,
      PUBLIC_OTHER: "from runner",
      BUILD_VARIABLES: JSON.stringify({
        // GitHub variable names are case-insensitive.
        logto_endpoint: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "docs app\nwith a line feed",
        SITE_LOGTO_APP_ID: "site-app",
        UNUSED: "x",
      }),
    },
    pnpmBody: pnpmEnvBody,
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(result.calls, [
    "pnpm exec turbo run build --filter=docs",
    "pnpm exec turbo run build --filter=site",
  ]);
  assert.equal(
    readFileSync(join(result.dir, "env.log"), "utf8"),
    "https://auth.example.com|docs app\nwith a line feed|from runner\n" +
      "https://auth.example.com|site-app|from runner\n",
  );
  // Names only: the log does not repeat the values.
  assert.match(
    result.stdout,
    /Build variables: PUBLIC_LOGTO_ENDPOINT,PUBLIC_LOGTO_APP_ID/,
  );
  assert.doesNotMatch(result.stdout, /site-app/);
  assert.deepEqual(
    readdirSync(result.dir).filter((f) => f.startsWith("build-env-")),
    [],
  );
});

test(
  "targets fail before a site build when a mapped variable is missing",
  { skip },
  (t) => {
    for (const variables of [
      undefined,
      "",
      JSON.stringify({ LOGTO_ENDPOINT: "https://auth.example.com" }),
      JSON.stringify({
        LOGTO_ENDPOINT: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "",
      }),
      // Blank values: the consoles trim them, so they count as unset.
      ...[" ", "\t", " \t ", "\r\n", "\u00a0", "\ufeff", "\u3000"].map(
        (blank) =>
          JSON.stringify({
            LOGTO_ENDPOINT: "https://auth.example.com",
            DOCS_LOGTO_APP_ID: blank,
          }),
      ),
      JSON.stringify({
        LOGTO_ENDPOINT: "https://auth.example.com",
        DOCS_LOGTO_APP_ID: "a\u0000b",
      }),
    ]) {
      const result = runTargets(t, "build-static-sites", {
        env: {
          SITES: sitesWithBuildEnv,
          ...(variables === undefined ? {} : { BUILD_VARIABLES: variables }),
        },
        pnpmBody: pnpmEnvBody,
      });
      assert.equal(result.status, 1, variables);
      assert.match(
        result.stderr,
        /::error::The build of docs needs repository variables that are not set, are blank or contain NUL: .*PUBLIC_LOGTO_APP_ID \(repository variable DOCS_LOGTO_APP_ID\)/,
        variables,
      );
      assert.deepEqual(result.calls, [""], variables);
    }
  },
);

test(
  "targets reject BUILD_VARIABLES that is not an object of strings",
  { skip },
  (t) => {
    // `{} {}` and `false {}` are several JSON values: a check that looks only
    // at the last value would accept them.
    for (const variables of [
      "[]",
      "not json",
      '{"A":1}',
      "{} {}",
      "false {}",
    ]) {
      const result = runTargets(t, "build-static-sites", {
        env: { BUILD_VARIABLES: variables },
      });
      assert.equal(result.status, 1, variables);
      assert.match(result.stderr, /BUILD_VARIABLES is not a JSON object/);
      assert.deepEqual(result.calls, [""], variables);
    }
  },
);

test(
  "targets fail when a site build or its output is missing",
  { skip },
  (t) => {
    const dir = scratch(t);
    // `static-sites` without a prior build: the outputs do not exist.
    const result = spawnSync("bash", [targets, "static-sites"], {
      cwd: dir,
      encoding: "utf8",
      env: {
        ...targetsEnv,
        SITES: JSON.stringify([
          {
            name: "docs",
            version: "1.0.0",
            project: "docs",
            output: "apps/docs/dist",
          },
        ]),
        DEPLOY_GUARD: "/bin/false",
        GITHUB_STEP_SUMMARY: join(dir, "summary.md"),
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /was not built; run build-static-sites first/);
  },
);

test(
  "targets stop the next site upload when the plan goes stale",
  { skip },
  (t) => {
    const result = runTargets(t, "static-sites", {
      pnpmBody: '[[ "$2" != wrangler ]] || touch "$STUB_DIR/withdrawn"',
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /The plan is stale/);
    const uploads = result.calls.filter((call) =>
      call.startsWith("pnpm exec wrangler"),
    );
    assert.equal(uploads.length, 1);
    assert.match(uploads[0], /--project-name docs/);
  },
);

test(
  "targets stop the next server upload when the plan goes stale",
  { skip },
  (t) => {
    const result = runTargets(t, "servers", {
      sshBody: 'touch "$STUB_DIR/withdrawn"',
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /The plan is stale/);
    const deploys = result.calls.filter((call) => call.startsWith("ssh "));
    assert.equal(deploys.length, 1);
    assert.match(deploys[0], / api ghcr\.io\//);
  },
);

test(
  "targets deploy Fly and VPS targets in order and fail closed",
  { skip },
  (t) => {
    const fly = {
      name: "@servers/accounts-api",
      imageName: "accounts-api",
      service: "accounts-api",
      dir: "servers/accounts-api",
      version: "1.0.0",
      target: "fly",
      hostnames: "accounts.api.delino.io",
      port: "8080",
      upstreamProtocol: "http1",
      udpPorts: "none",
    };
    const vps = {
      ...fly,
      name: "@servers/ownsand-api",
      imageName: "ownsand-api",
      service: "ownsand-api",
      dir: "servers/ownsand-api",
      target: "vps",
      hostnames: "ownsand.api.delino.io",
      upstreamProtocol: "h2c",
      udpPorts: "3478",
    };
    const env = {
      SERVERS: JSON.stringify([fly, vps]),
      FLY_ACCOUNTS_API_TOKEN: "FlyV1 fixture-token",
    };
    const flyBody = `[[ "$FLY_API_TOKEN" == "FlyV1 fixture-token" ]] && [[ "$(cat)" == $'LOG_LEVEL=info\nSERVICE_DIR=/servers/accounts-api' ]]`;
    const mixed = runTargets(t, "servers", { env, flyBody });
    assert.equal(mixed.status, 0, mixed.stdout + mixed.stderr);
    const calls = mixed.calls.filter((line) =>
      /^(guard |ssh |node )/.test(line),
    );
    assert.equal(calls.length, 4);
    assert.equal(calls[0], "guard ");
    assert.ok(
      calls[1].endsWith(
        `fly-deploy.mjs accounts-api 8080 http1 registry.fly.io/delino-accounts-api@${digest}`,
      ),
    );
    assert.equal(calls[2], "guard ");
    assert.match(calls[3], /^ssh .* ownsand-api ghcr.io/);
    assert.doesNotMatch(
      mixed.calls.join("") + mixed.summary,
      /fixture-token|LOG_LEVEL=info/,
    );
    assert.match(mixed.summary, /Fly app .*delino-accounts-api/);
    const platformDigest = `sha256:${"b".repeat(64)}`;
    const amd64 = {
      platform: { os: "linux", architecture: "amd64" },
      digest: platformDigest,
    };
    const attestation = {
      platform: { os: "unknown", architecture: "unknown" },
      digest: `sha256:${"a".repeat(64)}`,
    };
    const withIndex = (manifests) =>
      runTargets(t, "servers", {
        env,
        flyBody,
        dockerBody: `[[ "$1 $2" != "buildx imagetools" ]] || echo '${JSON.stringify({ digest, manifests })}'`,
      });
    const indexed = withIndex([attestation, amd64]);
    assert.equal(indexed.status, 0, indexed.stdout + indexed.stderr);
    assert.ok(
      indexed.calls.some((line) =>
        line.endsWith(`registry.fly.io/delino-accounts-api@${platformDigest}`),
      ),
    );
    assert.ok(
      indexed.calls.some((line) =>
        line.includes(`ghcr.io/delinoio/mono/ownsand-api@${digest}`),
      ),
    );
    for (const manifests of [[attestation], [amd64, amd64]]) {
      const invalid = withIndex(manifests);
      assert.notEqual(invalid.status, 0);
      assert.match(invalid.stderr, /expected one linux\/amd64 manifest/);
      assert.ok(!invalid.calls.some((line) => /^(node|ssh) /.test(line)));
    }
    assert.equal(
      runTargets(t, "servers", {
        env: { ...env, SERVERS: JSON.stringify([fly]), VPS_SSH_CONFIG: "" },
        flyBody,
      }).status,
      0,
    );
    const failed = runTargets(t, "servers", { env, flyBody: "exit 1" });
    assert.notEqual(failed.status, 0);
    assert.ok(!failed.calls.some((line) => line.startsWith("ssh ")));
    for (const overrides of [
      { FLY_ACCOUNTS_API_TOKEN: "" },
      { SERVERS: JSON.stringify([vps, { ...fly, target: "unknown" }]) },
    ]) {
      const invalid = runTargets(t, "servers", {
        env: { ...env, ...overrides },
        flyBody,
      });
      assert.notEqual(invalid.status, 0);
      assert.deepEqual(invalid.calls, [""]);
    }
  },
);

test(
  "targets push each server image and deploy it by digest over SSH",
  { skip },
  (t) => {
    const result = runTargets(t, "servers");
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const sha = "a".repeat(40);
    const registry = "ghcr.io/delinoio/mono";
    const apiEnv = targetsEnvDigest("servers/api");
    const workerEnv = targetsEnvDigest("servers/worker");
    assert.deepEqual(result.calls, [
      "serverenv /servers/api",
      `docker load --quiet --input ${result.dir}/servers/api.tar.gz`,
      `docker tag api:${sha} ${registry}/api:${sha}`,
      `docker push --quiet ${registry}/api:${sha}`,
      `docker buildx imagetools inspect ${registry}/api:${sha} --format {{json .Manifest}}`,
      "guard ",
      `ssh -F ${result.dir}/ssh_config vps bash -s -- api ${registry}/api@${digest} 8080 api.example.com,api-relay.example.com h2c 3478 ${apiEnv}`,
      "serverenv /servers/worker",
      `docker load --quiet --input ${result.dir}/servers/worker.tar.gz`,
      `docker tag worker:${sha} ${registry}/worker-svc:${sha}`,
      `docker push --quiet ${registry}/worker-svc:${sha}`,
      `docker buildx imagetools inspect ${registry}/worker-svc:${sha} --format {{json .Manifest}}`,
      "guard ",
      `ssh -F ${result.dir}/ssh_config vps bash -s -- worker-svc ${registry}/worker-svc@${digest} 9000 worker.example.com http1 none ${workerEnv}`,
    ]);
    // The remote side receives the env file as the assignment of an
    // unexported variable, followed by the deploy script, on standard input.
    // The env file never appears in a process argument.
    const script = readFileSync(join(root, "scripts/ci/vps-deploy.sh"), "utf8");
    for (const [index, dir] of [
      [0, "servers/api"],
      [1, "servers/worker"],
    ]) {
      const payload = Buffer.from(targetsServerEnv(dir)).toString("base64");
      assert.equal(
        readFileSync(join(result.dir, `remote-${index}.sh`), "utf8"),
        `vps_env_payload='${payload}'\n${script}`,
      );
    }
    assert.ok(!result.calls.some((call) => call.includes("SERVICE_DIR")));
  },
);

test(
  "targets stop before the image push when the server env cannot be read",
  { skip },
  (t) => {
    const result = runTargets(t, "servers", {
      serverEnvBody: 'echo "::error::the folder has no secrets" >&2; exit 1',
    });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /the folder has no secrets/);
    assert.deepEqual(result.calls, ["serverenv /servers/api"]);
  },
);

test(
  "targets retry only the manifest lookup when a pushed tag is not yet visible",
  { skip },
  (t) => {
    const result = runTargets(t, "servers", {
      dockerBody: `if [[ "$1 $2" == "buildx imagetools" ]]; then
  if [[ ! -e "$STUB_DIR/visible" ]]; then
    touch "$STUB_DIR/visible"
    echo 'partial output'
    echo "ERROR: $4: not found" >&2
    exit 1
  fi
  echo '{"digest":"${digest}"}'
fi`,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const ref = `ghcr.io/delinoio/mono/api:${"a".repeat(40)}`;
    const inspect = `docker buildx imagetools inspect ${ref} --format {{json .Manifest}}`;
    assert.deepEqual(result.calls.slice(3, 8), [
      `docker push --quiet ${ref}`,
      inspect,
      "sleep 2",
      inspect,
      "guard ",
    ]);
    assert.ok(result.calls[8].startsWith("ssh "));
    assert.ok(
      result.calls[8].includes(`api ghcr.io/delinoio/mono/api@${digest} `),
    );
  },
);

test(
  "targets stop before deployment when the pushed tag stays unavailable",
  { skip },
  (t) => {
    const result = runTargets(t, "servers", {
      dockerBody: `if [[ "$1 $2" == "buildx imagetools" ]]; then
  echo '{"digest":"${digest}"}'
  echo "ERROR: $4: not found" >&2
  exit 1
fi`,
    });
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /not found/);
    assert.match(result.stderr, /after 5 attempts/);
    const ref = `ghcr.io/delinoio/mono/api:${"a".repeat(40)}`;
    const inspect = `docker buildx imagetools inspect ${ref} --format {{json .Manifest}}`;
    assert.deepEqual(result.calls.slice(3), [
      `docker push --quiet ${ref}`,
      inspect,
      "sleep 2",
      inspect,
      "sleep 4",
      inspect,
      "sleep 8",
      inspect,
      "sleep 16",
      inspect,
    ]);
    assert.doesNotMatch(result.summary, /VPS service/);
  },
);

test(
  "targets stop when the registry returns no digest or the remote deploy fails",
  { skip },
  (t) => {
    const noDigest = runTargets(t, "servers", {
      dockerBody: '[[ "$1 $2" != "buildx imagetools" ]] || echo "{}"',
    });
    assert.equal(noDigest.status, 1);
    assert.match(noDigest.stderr, /returned no digest/);
    assert.ok(!noDigest.calls.some((call) => call.startsWith("sleep ")));
    assert.ok(!noDigest.calls.some((call) => call.startsWith("ssh ")));
    const failed = runTargets(t, "servers", { sshBody: "exit 1" });
    assert.equal(failed.status, 1);
    assert.equal(
      failed.calls.filter((call) => call.startsWith("ssh ")).length,
      1,
    );
  },
);

test(
  "targets require the registry and the SSH configuration for servers",
  { skip },
  (t) => {
    for (const [env, message] of [
      [{ VPS_REGISTRY: "" }, /VPS_REGISTRY is not/],
      [{ VPS_REGISTRY: "ghcr.io" }, /VPS_REGISTRY is not/],
      [{ VPS_REGISTRY: "Registry/x y" }, /VPS_REGISTRY is not/],
      [{ VPS_SSH_CONFIG: "" }, /VPS_SSH_CONFIG is not/],
      [{ VPS_SSH_CONFIG: "/nonexistent" }, /VPS_SSH_CONFIG is not/],
    ]) {
      const result = runTargets(t, "servers", { env });
      assert.equal(result.status, 1, JSON.stringify(env));
      assert.match(result.stderr, message);
      assert.deepEqual(result.calls, [""]);
    }
  },
);

test(
  "provider fails on a Pages preview deployment",
  { skip: skipWait },
  (t) => {
    const result = runProvider(t, ["wait-pages", "site", "pages-1"], {
      responses: {
        curl: [
          pagesStage("deploy", "success", "preview"),
          pagesStage("deploy", "success"),
        ],
      },
    });
    assert.equal(result.status, 1);
    assert.match(result.stdout, /ended with preview deploy success/);
    assert.equal(result.calls.trimEnd().split("\n").length, 1);
  },
);

test("targets reject an empty or malformed target list", { skip }, (t) => {
  for (const [command, env] of [
    ["static-sites", { SITES: "" }],
    ["static-sites", { SITES: "[]" }],
    ["servers", { SERVERS: "not json" }],
    ["servers", { SERVERS: '[{"name":"api"}]' }],
    [
      "servers",
      {
        SERVERS:
          '[{"name":"api","version":"1.0.0","service":"api","hostname":"a.example.com"}]',
      },
    ],
    // A plan without the `hostnames` list of every host name.
    [
      "servers",
      {
        SERVERS: JSON.stringify([
          {
            name: "@servers/api",
            imageName: "api",
            dir: "servers/api",
            version: "1.0.0",
            service: "api",
            hostname: "a.example.com",
            port: "8080",
            upstreamProtocol: "http1",
            udpPorts: "none",
          },
        ]),
      },
    ],
  ]) {
    const result = runTargets(t, command, { env });
    assert.equal(result.status, 1, `${command} ${JSON.stringify(env)}`);
    assert.match(result.stderr, /is not a nonempty list of deployables/);
    assert.deepEqual(result.calls, [""]);
  }
});

// A jq producer that fails after no row or after a partial list must stop the
// run before any build or upload, even though the failing command runs inside
// the loop input and not in the loop itself.
test(
  "targets run no build or upload when the target listing fails",
  { skip },
  (t) => {
    const deployCall = /^(docker|pnpm|ssh|guard|provider)\b/;
    for (const command of ["servers", "build-static-sites", "static-sites"]) {
      for (const jqRows of [0, 1]) {
        const result = runTargets(t, command, { jqRows });
        const label = `${command} after ${jqRows} rows`;
        assert.equal(result.status, 1, label + result.stdout + result.stderr);
        assert.match(
          result.stderr,
          /::error::jq failed to list the deployables of (SERVERS|SITES)/,
          label,
        );
        assert.deepEqual(
          result.calls.filter((call) => deployCall.test(call)),
          [],
          label,
        );
      }
    }
  },
);

test(
  "targets run no build or upload when the target listing is truncated",
  { skip },
  (t) => {
    // A producer that exits 0 after a partial list still fails the row count.
    for (const command of ["servers", "build-static-sites", "static-sites"]) {
      const result = runTargets(t, command, { jqRows: 1, jqExit: 0 });
      assert.equal(result.status, 1, command + result.stdout + result.stderr);
      assert.match(
        result.stderr,
        /::error::jq listed 1 of 2 deployables of (SERVERS|SITES)/,
        command,
      );
      assert.deepEqual(
        result.calls.filter((call) => /^(docker|pnpm|ssh|guard) /.test(call)),
        [],
        command,
      );
    }
  },
);

test(
  "targets keep the plan order and stop at a failing target when the listing is intact",
  { skip },
  (t) => {
    // Controls: the wrapper emits the full listing and exits 0.
    const built = runTargets(t, "build-static-sites", {
      jqRows: 2,
      jqExit: 0,
    });
    assert.equal(built.status, 0, built.stdout + built.stderr);
    assert.deepEqual(built.calls, [
      "pnpm exec turbo run build --filter=docs",
      "pnpm exec turbo run build --filter=site",
    ]);
    const deployed = runTargets(t, "static-sites", { jqRows: 2, jqExit: 0 });
    assert.equal(deployed.status, 0, deployed.stdout + deployed.stderr);
    assert.deepEqual(
      deployed.calls
        .filter((call) => call.startsWith("pnpm exec wrangler "))
        .map((call) => call.match(/ --project-name (\S+)/)?.[1]),
      ["docs", "site"],
    );
    const servers = runTargets(t, "servers", { jqRows: 2, jqExit: 0 });
    assert.equal(servers.status, 0, servers.stdout + servers.stderr);
    assert.deepEqual(
      servers.calls
        .filter((call) => call.startsWith("docker push "))
        .map((call) => call.split("/").at(-1).split(":")[0]),
      ["api", "worker-svc"],
    );

    // A downstream failure of the first target still stops the loop.
    const failedBuild = runTargets(t, "build-static-sites", {
      jqRows: 2,
      jqExit: 0,
      pnpmBody: '[[ "$*" != *--filter=docs* ]] || exit 1',
    });
    assert.equal(failedBuild.status, 1);
    assert.deepEqual(failedBuild.calls, [
      "pnpm exec turbo run build --filter=docs",
    ]);
    const failedDeploy = runTargets(t, "servers", {
      jqRows: 2,
      jqExit: 0,
      dockerBody: '[[ "$1" != push ]] || exit 1',
    });
    assert.equal(failedDeploy.status, 1);
    assert.ok(!failedDeploy.calls.some((call) => call.startsWith("ssh ")));
    assert.equal(
      failedDeploy.calls.filter((call) => call.startsWith("docker push "))
        .length,
      1,
    );
  },
);
