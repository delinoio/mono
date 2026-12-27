// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for the shell steps of `.github/workflows/deploy.yml`:
// `check-pending-changesets.sh` (against a stubbed `gh`),
// `select-deploy-artifacts.sh` (against paginated Actions responses),
// `deploy-provider.sh` and `deploy-targets.sh` (against stubbed CLIs),
// `vps-deploy.sh` (against stubbed `docker` and stubbed or real `curl`),
// `provision.sh` (against stubbed host commands),
// `start-caddy.sh` (against a stubbed `docker`),
// `configure-docker-logs.sh` (against stubbed `docker`, `dockerd` and
// `systemctl`), and `deploy-release.sh` and `release-recovery.sh`
// (against a local bare remote).
import assert from "node:assert/strict";
import { ChildProcess, execFileSync, spawnSync } from "node:child_process";
import { createHash, generateKeyPairSync } from "node:crypto";
import { once } from "node:events";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  realpathSync,
  renameSync,
  statSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { main as deployPlan } from "./deploy-plan.mjs";
import { deadlineSkipReason } from "./fixture-deadline.mjs";
import { spawnProcessGroup } from "./fixture-process.mjs";
import { pythonSkipReason } from "./fixture-python.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { workflowJob } from "./workflow-job.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));
const guard = join(root, "scripts/ci/check-pending-changesets.sh");
const release = join(root, "scripts/ci/deploy-release.sh");
const recovery = join(root, "scripts/ci/release-recovery.sh");
const baseEnv = isolateGitEnvironment({ ...process.env });
// A host-exported retry limit would change the default outcomes of the
// provider retry and release branch-movement fixtures; drop it so the scripts
// run with their documented defaults. Per-test `env` overrides are spread after
// baseEnv and still reach the child process.
delete baseEnv.DEPLOY_POLL_ERRORS;
delete baseEnv.DEPLOY_RELEASE_MAX_ATTEMPTS;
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
const vpsEnv = { ...baseEnv };
delete vpsEnv.VPS_LOCK_TIMEOUT;
delete vpsEnv.VPS_PROXY_LOCK_TIMEOUT;
delete vpsEnv.VPS_STOP_TIMEOUT;
// The stubbed Docker reports the default network `delino` and the default
// proxy container `caddy`. A host-exported VPS_NETWORK or VPS_PROXY would make
// the default-command fixtures look up other names, so drop both and let the
// script use its defaults. Per-test `env` overrides are spread after vpsEnv and
// still reach the stubs.
delete vpsEnv.VPS_NETWORK;
delete vpsEnv.VPS_PROXY;
const provider = join(root, "scripts/ci/deploy-provider.sh");
// The scripts need Bash 4.4 or newer (`mapfile`, empty arrays under `set -u`);
// macOS ships Bash 3.2.
const bashVersion = spawnSync(
  "bash",
  ["-c", 'echo "${BASH_VERSINFO[0]} ${BASH_VERSINFO[1]}"'],
  {
    encoding: "utf8",
  },
)
  .stdout?.trim()
  .split(" ")
  .map(Number) ?? [0, 0];
// The scripts and the stubs call jq, which the Ubuntu runners provide.
const hasJq = spawnSync("sh", ["-c", "command -v jq"]).status === 0;
function skipReason() {
  if (process.platform === "win32") return "the deploy scripts run on Linux";
  if (!hasJq) return "jq is not installed";
  if (bashVersion[0] < 4 || (bashVersion[0] === 4 && bashVersion[1] < 4)) {
    return `the deploy scripts need Bash 4.4 or newer, found ${bashVersion.join(".")}`;
  }
  return false;
}
const skip = skipReason();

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

function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), "deploy-scripts-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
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

const jobsEndpoint =
  "repos/owner/repo/actions/runs/42/jobs?filter=all&per_page=100";
const artifactsEndpoint =
  "repos/owner/repo/actions/runs/42/artifacts?per_page=100";
const artifactSelector = join(root, "scripts/ci/select-deploy-artifacts.sh");

function artifactPages(field, entries, count = entries.length) {
  // Put the first entry on a separate page. Some required jobs and artifacts
  // are available only on the second page.
  const pages =
    entries.length > 1 ? [entries.slice(0, 1), entries.slice(1)] : [entries];
  return [
    {
      args: ["--paginate", "--slurp"],
      body: pages.map((rows) => ({ total_count: count, [field]: rows })),
    },
  ];
}

function buildJob(name, attempt, conclusion = "success", execution = attempt) {
  // The execution fields identify the run of the job. A failed-jobs rerun
  // lists a copy of each job that it did not run again under the new
  // attempt, with the execution fields of the original job.
  return {
    name: `Build server ${name}`,
    run_attempt: attempt,
    status: "completed",
    conclusion,
    started_at: `2026-01-01T00:0${execution}:00Z`,
    completed_at: `2026-01-01T00:0${execution}:30Z`,
    runner_id: 1000 + execution,
  };
}

// The copy of a build job that a failed-jobs rerun lists under `attempt`.
function copiedBuildJob(name, attempt, original = 1) {
  return buildJob(name, attempt, "success", original);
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
    jobs = [],
    artifacts,
    attempt = 2,
    plan = 20,
    siteId = "",
    hasSites = Boolean(siteId),
    jobCount = jobs.length,
  },
) {
  const dir = scratch(t);
  const bin = stubGh(dir, {
    ...(target === "servers" && {
      [jobsEndpoint]: artifactPages("jobs", jobs, jobCount),
    }),
    [artifactsEndpoint]: artifactPages("artifacts", artifacts),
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
    const oldJobs = [buildJob("accounts-api", 1), buildJob("ownsand-api", 1)];
    for (const scenario of [
      {
        title: "full rerun replaces the plan and all builds",
        plan: 30,
        builds: [
          buildArtifact(201, "accounts-api", { attempt: 2, plan: 30 }),
          buildArtifact(202, "ownsand-api", { attempt: 2, plan: 30 }),
          buildArtifact(203, "static-sites", { attempt: 2, plan: 30 }),
        ],
        jobs: [buildJob("accounts-api", 2), buildJob("ownsand-api", 2)],
        servers: "201,202",
        siteId: 203,
      },
      {
        title: "downstream-only rerun reuses both servers and the site",
        builds: [],
        jobs: [],
        servers: "101,102",
        siteId: 103,
      },
      {
        title: "failed-jobs rerun reuses the builds behind the listed copies",
        builds: [],
        jobs: [
          copiedBuildJob("accounts-api", 2),
          copiedBuildJob("ownsand-api", 2),
        ],
        servers: "101,102",
        siteId: 103,
      },
      {
        title: "mixed retry combines a rebuilt server and an unchanged sibling",
        builds: [buildArtifact(201, "accounts-api", { attempt: 2 })],
        jobs: [buildJob("accounts-api", 2)],
        servers: "201,102",
        siteId: 103,
      },
      {
        title: "mixed failed-jobs rerun combines a rebuild and a copy",
        builds: [buildArtifact(201, "accounts-api", { attempt: 2 })],
        jobs: [buildJob("accounts-api", 2), copiedBuildJob("ownsand-api", 2)],
        servers: "201,102",
        siteId: 103,
      },
      {
        title: "a second failed-jobs rerun follows copies to the first build",
        attempt: 3,
        builds: [buildArtifact(201, "accounts-api", { attempt: 2 })],
        jobs: [
          buildJob("accounts-api", 2),
          copiedBuildJob("ownsand-api", 2),
          copiedBuildJob("accounts-api", 3, 2),
          copiedBuildJob("ownsand-api", 3),
        ],
        servers: "201,102",
        siteId: 103,
      },
    ]) {
      await t.test(scenario.title, (t) => {
        const data = {
          plan: scenario.plan,
          attempt: scenario.attempt,
          jobs: [...oldJobs, ...scenario.jobs],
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
    const jobs = [buildJob("accounts-api", 1), buildJob("ownsand-api", 1)];
    for (const [label, target, data, error] of [
      [
        "missing",
        "servers",
        { artifacts: [ownsand] },
        /artifact named server-20-1-accounts-api, found 0/,
      ],
      [
        "wrong plan",
        "servers",
        {
          artifacts: [
            ownsand,
            buildArtifact(201, "accounts-api", { plan: 30 }),
          ],
        },
        /artifact named server-20-1-accounts-api, found 0/,
      ],
      [
        "expired",
        "servers",
        { artifacts: [ownsand, { ...accounts, expired: true }] },
        /Unusable artifact server-20-1-accounts-api/,
      ],
      [
        "ambiguous",
        "servers",
        { artifacts: [ownsand, accounts, { ...accounts, id: 201 }] },
        /artifact named server-20-1-accounts-api, found 2/,
      ],
      [
        "ambiguous producer",
        "servers",
        { jobs: [...jobs, buildJob("accounts-api", 1)] },
        /latest build job for accounts-api, found 2/,
      ],
      [
        "incomplete jobs pagination",
        "servers",
        { jobCount: 3 },
        /Incomplete jobs list/,
      ],
      [
        "failed producer after upload",
        "servers",
        {
          jobs: [...jobs, buildJob("accounts-api", 2, "failure")],
          artifacts: [
            accounts,
            ownsand,
            buildArtifact(201, "accounts-api", { attempt: 2 }),
          ],
        },
        /Latest build of accounts-api did not succeed/,
      ],
      [
        "copied build missing the original upload",
        "servers",
        {
          jobs: [...jobs, copiedBuildJob("accounts-api", 2)],
          artifacts: [ownsand, sites],
        },
        /artifact named server-20-1-accounts-api, found 0/,
      ],
      [
        "rebuilt server missing an upload",
        "servers",
        {
          jobs: [...jobs, buildJob("accounts-api", 2)],
        },
        /artifact named server-20-2-accounts-api, found 0/,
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
          jobs,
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
  assert.ok(
    builds.includes("name: Build server ${{ matrix.server.imageName }}"),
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

// Writes an executable shell stub that appends its name and arguments to
// `calls.log` and then runs `body`.
function shellStub(bin, name, body = "") {
  const file = join(bin, name);
  writeFileSync(
    file,
    `#!/usr/bin/env bash\necho "${name} $*" >> "$STUB_DIR/calls.log"\n${body}\n`,
  );
  chmodSync(file, 0o755);
  return file;
}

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
  for (const site of ["docs", "site"]) {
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

// --- vps-deploy.sh -----------------------------------------------------

// vps-deploy.sh serializes deployments with util-linux `flock`.
const realFlock = spawnSync("sh", ["-c", "command -v flock"], {
  encoding: "utf8",
}).stdout?.trim();
const hasPgrep = spawnSync("sh", ["-c", "command -v pgrep"]).status === 0;
const hasPython = spawnSync("sh", ["-c", "command -v python3"]).status === 0;

const isProxyLoad = (call) => call.startsWith("docker exec -i ");

// Asserts that every `docker stop`, `docker rm` and `docker kill` call in a
// fake Docker trace targets only the replacement container that the trace
// started with `docker run ... --name <replacement>`, and that none of them
// mentions a predecessor. Options such as `--time 60` or `--force` may precede
// the container name, so the check looks at every argument, not the prefix.
function assertOnlyReplacementCleanup(calls, predecessors) {
  const label = calls.join("\n");
  const runs = calls.filter((call) => call.startsWith("docker run "));
  assert.equal(runs.length, 1, label);
  const replacement = runs[0].match(/--name (api-\S+)/)?.[1];
  assert.ok(replacement, label);
  const removals = calls.filter((call) =>
    /^docker (stop|rm|kill)\b/.test(call),
  );
  assert.ok(removals.length > 0, label);
  for (const call of removals) {
    const words = call.split(/\s+/);
    for (const predecessor of predecessors) {
      assert.ok(!words.includes(predecessor), `${call}\n${label}`);
    }
    assert.ok(words.includes(replacement), `${call}\n${label}`);
    assert.ok(
      words.every((word) => word === replacement || !word.startsWith("api-")),
      `${call}\n${label}`,
    );
  }
}

const vpsDeploy = join(root, "scripts/ci/vps-deploy.sh");
// The script's route checks call `str.removesuffix`, so these fixtures need
// Python 3.9 or newer, not only a `python3` on PATH.
const skipVps =
  skip ||
  (!realFlock && "flock is not installed") ||
  pythonSkipReason() ||
  deadlineSkipReason();
// configure-docker-logs.sh edits the Docker daemon configuration with python3
// and exits 1 with "needs python3" without it, so its fixtures need python3.
// It also runs every driver query under GNU `timeout`, and the stalled-daemon
// fixtures need that command to kill a client at the limit.
const skipLogs =
  skip ||
  (!hasPython && "python3 is not installed") ||
  deadlineSkipReason({ needsTimeout: true }) ||
  false;
// start-caddy.sh readiness needs the Linux deadline helpers (/proc/uptime and
// GNU timeout), and its reload path needs python3. Provisioning fixtures that
// run the real script share these gates with the start-caddy fixtures. The
// reload gate names python3 before the deadline helpers so that a missing
// python3 is reported the same way on hosts with and without GNU timeout.
const caddyReadiness = { skip: skip || deadlineSkipReason() };
const caddyReloadFixture = {
  skip:
    skip || (!hasPython && "python3 is not installed") || deadlineSkipReason(),
};
const vpsDeploymentUuid = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
const vpsImage = `ghcr.io/delinoio/mono/api@sha256:${"e".repeat(64)}`;
const httpArgs = ["api", vpsImage, "8080", "api.example.com", "http1", "none"];

const accountsArgs = ["accounts-api", ...httpArgs.slice(1)];
const sandrunArgs = ["sandrun-api", ...httpArgs.slice(1)];

// Runs vps-deploy.sh the way deploy-targets.sh does (`bash -s` with the
// script on standard input) against stubbed `docker` and `curl`. `old` lists
// the IDs of running containers of the setup service. Use `oldByService` to
// seed a shared inventory for multiple services. Stub behavior:
//   STUB_STATUS   `docker inspect` container status (default running).
//   STUB_HEALTHY  `curl` completes a request when 1 (default 1); otherwise it
//                 fails with a transport error and no status.
//   STUB_UNHEALTHY_AFTER_ADAPT  1 makes `curl` fail once `caddy adapt` has run,
//                 so the readiness check under the proxy lock passes and the
//                 final check before the route load fails.
//   STUB_HTTP_CODE  HTTP status that a completed `curl` request prints (default 200).
//   STUB_PS_EXIT exit code of `docker ps` (default 0).
//   STUB_RELOAD   0 applies the candidate, 1 rejects it, lost-applied applies
//                 it and loses the result, lost leaves the load pending.
//   STUB_ADMIN    unavailable fails the verification read after a lost load;
//                 wrong-host, wrong-port and wrong-protocol change the route
//                 that it returns.
//   STUB_ADMIN_SNAPSHOT fails or corrupts the live config and tag read.
//   STUB_OLD_IDS and STUB_RUNNING_IDS override the two container lists for
//   STUB_INVENTORY_SERVICE, which defaults to the setup service.
//   STUB_STATE_ON_STOP expected image state when the named old container stops.
//   STUB_LOGS     exit code of `docker logs` (default 0).
//   STUB_STOP_FAIL  space-separated container name or ID patterns that
//                   `docker stop` fails for.
//   STUB_RM_FAIL    space-separated container IDs that plain `docker rm` fails for.
//   STUB_FORCE_RM_FAIL glob for the replacement name that `docker rm --force`
//                      fails for.
//   STUB_START_FAIL glob of the container names that `docker start` fails for.
//   STUB_OLD_IMAGES space-separated `<container ID>=<image>` pairs: the image
//                 that `docker inspect --format {{.Config.Image}}` prints for
//                 an old container (default: `olderImage`).
//   STUB_INSPECT_IMAGE_FAIL space-separated container IDs whose image
//                 `docker inspect` cannot read.
//   STUB_NETWORK_LISTS lines of attached IDs for successive network listings.
//   STUB_INSPECT_MISSING_IDS and STUB_INSPECT_DENIED_IDS make batch inspect
//                 emit a Docker error for these IDs, with partial output.
//   STUB_IMAGE_RM_FAIL space-separated image references that `docker image rm`
//                 fails for.
//   STUB_UNLABELLED_IMAGES space-separated image references and IDs without
//                 capability labels.
//   STUB_NO_CURSOR_START_IMAGES space-separated image references that carry
//                 the rollback guard label but not the Cursor start
//                 reservation label.
//   STUB_NO_SURPLUS_CLAIM_IMAGES space-separated image references that carry
//                 the rollback guard label but not the surplus claim
//                 recovery label.
//   STUB_NO_RENEWAL_RECOVERY_IMAGES space-separated image references that
//                 carry the rollback guard label but not the durable renewal
//                 recovery label.
//   STUB_SANDRUN_PENDING_CURSOR, STUB_SANDRUN_PENDING_SURPLUS and
//                 STUB_SANDRUN_PENDING_RENEWAL set the result of the
//                 `pending-cursor-start`, `pending-surplus-claims` and
//                 `pending-renewal-recovery` guard probes (default `clear`).
//   STUB_IMAGE_ID overrides the installed image ID resolved by a digest.
//   STUB_INVENTORY_REMAINS 1 leaves removed IDs in the inventory.
//   STUB_RUN_EXIT   exit code of `docker run` (default 0), printed with a
//                 Docker diagnostic when not 0.
//   STUB_CREATE_EXIT exit code of `docker create` (default 0), like STUB_RUN_EXIT.
//   STUB_BLOCK_ON  glob that a `docker` call (its arguments joined by spaces)
//                 must match to block until `<scratch>/release-docker` exists,
//                 so that a test can send a signal while the call runs. A
//                 blocked create records its name in `created-replacement`.
//   STUB_BLOCK_IGNORES_TERM makes the blocked command ignore TERM for four seconds.
//   STUB_STATUS_ADVANCE_CS and STUB_ADDRESS_ADVANCE_CS advance the fixture
//                 clock (see `clock` of `runVps`) by that many centiseconds
//                 when the replacement's status or address inspection runs.
//   STUB_ADDRESS overrides the replacement's inspected address.
// `stubs` adds stub commands (name -> shell body) that shadow system tools, and
// `prepare(deployRoot)` changes the scratch state before the run.
function setupVps(
  t,
  args = httpArgs,
  {
    old = [],
    oldByService = { [args[0]]: old },
    oldAlias = `${args[0]}-old`,
    envFile = "LOG_LEVEL=info\n",
    route,
    deploymentUuid = vpsDeploymentUuid,
    state,
    previous,
    stubs = {},
    prepare,
  } = {},
) {
  const dir = scratch(t);
  const bin = join(dir, "bin");
  const deployRoot = join(dir, "srv");
  mkdirSync(bin);
  mkdirSync(join(deployRoot, "env"), { recursive: true });
  mkdirSync(join(deployRoot, "caddy", "sites"), { recursive: true });
  writeFileSync(join(dir, "calls.log"), "");
  // The deployment identifier that vps-deploy.sh reads (a fixed UUID, and
  // a file that exists on every platform).
  writeFileSync(join(dir, "id-source"), `${deploymentUuid}\n`);
  // `null` leaves the env file out.
  if (envFile !== null) {
    writeFileSync(join(deployRoot, "env", `${args[0]}.env`), envFile);
  }
  if (state !== undefined || previous !== undefined) {
    mkdirSync(join(deployRoot, "state"));
  }
  if (state !== undefined) {
    writeFileSync(join(deployRoot, "state", `${args[0]}.current`), state);
  }
  if (previous !== undefined) {
    writeFileSync(join(deployRoot, "state", `${args[0]}.previous`), previous);
  }
  if (route !== undefined) {
    writeFileSync(
      join(deployRoot, "caddy", "sites", `${args[0]}.caddy`),
      route,
    );
  }
  writeFileSync(join(dir, "active-caddy.json"), "{}");
  if (route) {
    // A site address line lists one or more host names, like `a, b {`.
    const site = route.match(/^(\S+(?:, \S+)*) \{\s+reverse_proxy (\S+)/m);
    if (site) {
      writeFileSync(
        join(dir, "active-caddy.json"),
        JSON.stringify({
          apps: {
            http: {
              servers: {
                srv0: {
                  routes: [
                    {
                      match: [{ host: site[1].split(", ") }],
                      handle: [
                        {
                          handler: "subroute",
                          routes: [
                            {
                              handle: [
                                {
                                  handler: "reverse_proxy",
                                  upstreams: [{ dial: site[2] }],
                                },
                              ],
                            },
                          ],
                        },
                      ],
                    },
                  ],
                },
              },
            },
          },
        }),
      );
    }
  }
  shellStub(
    bin,
    "docker",
    `if [[ -n "\${STUB_BLOCK_ON:-}" && "$*" == \$STUB_BLOCK_ON ]] &&
  [[ "\${STUB_BLOCK_AFTER_PROXY_WAIT:-0}" != 1 || -e "$STUB_DIR/lock-contended" ]]; then
  if [[ "\${STUB_BLOCK_IGNORES_TERM:-}" == 1 ]]; then
    trap '' TERM
    sleep 4
  else
    if [[ "$1" == create && "$2" == --name ]]; then
      printf '%s\n' "$3" > "$STUB_DIR/created-replacement.tmp"
      mv "$STUB_DIR/created-replacement.tmp" "$STUB_DIR/created-replacement"
    fi
    # A blocked stub also ends when the scratch directory is removed.
    while [[ -d "$STUB_DIR" && ! -e "$STUB_DIR/release-docker" ]]; do sleep 0.05; done
  fi
fi
if [[ "$1" == --host ]]; then
  [[ "$2" == "${systemDockerHost}" && -z "\${DOCKER_CONTEXT:-}" ]] || exit 2
  shift 2
fi
if [[ "$1" == run && "$2" == --rm && "$*" == *" caddy validate "* ]]; then
  # The replacement image's startup validation of the Caddyfile.
  if [[ -n "\${STUB_CADDY_VALIDATE_FAIL:-}" ]]; then
    echo "Error: loading tls app module: loading certificates: open /etc/caddy/missing.pem: no such file or directory" >&2
    exit 1
  fi
  echo "Valid configuration" >&2
  exit 0
fi
if [[ "$1" == run && "$2" == --rm ]]; then
  set -- exec caddy-id caddy adapt
fi
case "$1" in
  container)
    case "$2" in
      ls) echo caddy-id ;;
      inspect) echo "\${STUB_CADDY_SETTINGS:-${caddyImage}|true|local}" ;;
      *) exit 1 ;;
    esac ;;
  network)
    [[ "$2" == inspect ]] || exit 1
    if [[ -n "\${STUB_NETWORK_LISTS:-}" ]]; then
      count=0
      if [[ -f "$STUB_DIR/network-list-count" ]]; then
        read -r count < "$STUB_DIR/network-list-count"
      fi
      count=$((count + 1))
      echo "$count" > "$STUB_DIR/network-list-count"
      sed -n "${"$"}{count}p" <<< "$STUB_NETWORK_LISTS"
    else
      printf "%s\\n" "\${STUB_ATTACHED_IDS:-}"
    fi ;;
  ps)
    [[ "\${STUB_PS_EXIT:-0}" == 0 ]] || exit "\$STUB_PS_EXIT"
    # The name check before the start: no container has the new name.
    [[ "$*" != *"--filter name="* ]] || exit 0
    inventory_mode="$2"
    inventory_service=
    while (( $# > 1 )); do
      if [[ "$1" == --filter && "$2" == label=io.delino.service=* ]]; then
        inventory_service="\${2#label=io.delino.service=}"
        break
      fi
      shift
    done
    [[ -n "$inventory_service" ]] || exit 0
    if [[ "$inventory_service" == "$STUB_INVENTORY_SERVICE" && "$inventory_mode" == --quiet && -n "\${STUB_RUNNING_IDS:-}" ]]; then
      ids="$STUB_RUNNING_IDS"
    elif [[ "$inventory_service" == "$STUB_INVENTORY_SERVICE" && -n "\${STUB_OLD_IDS:-}" ]]; then
      ids="$STUB_OLD_IDS"
    else
      ids=
      while read -r seeded_service seeded_ids; do
        if [[ "$seeded_service" == "$inventory_service" ]]; then
          ids="$seeded_ids"
          break
        fi
      done <<< "$STUB_SEEDED_INVENTORY"
    fi
    for id in $ids; do
      if [[ "\${STUB_INVENTORY_REMAINS:-0}" == 1 || ! -f "$STUB_DIR/removed-$id" ]]; then echo "$id"; fi
    done ;;
  inspect)
    if [[ "$2" == --type ]]; then
      set -o pipefail
      format="$4"
      shift 3
      output=(jq -s .)
      if [[ "$format" == --format ]]; then
        shift 2
        # The format "{{json .}}" prints one compact JSON document per container.
        output=(jq -c .)
      fi
      {
        status=0
        for id in "$@"; do
          if [[ " \${STUB_INSPECT_MISSING_IDS:-} " == *" $id "* ]]; then
            echo "Error response from daemon: No such container: $id" >&2
            status=1
            continue
          fi
          if [[ " \${STUB_INSPECT_DENIED_IDS:-} " == *" $id "* ]]; then
            echo "Error response from daemon: permission denied for $id" >&2
            status=1
            continue
          fi
          if [[ -f "$STUB_DIR/container-$id.json" ]]; then
            cat "$STUB_DIR/container-$id.json"
            continue
          fi
          [[ " \${STUB_INSPECT_IMAGE_FAIL:-} " != *" $id "* ]] || exit 1
          image="${olderImage}"
          for pair in \${STUB_OLD_IMAGES:-}; do
            [[ "\${pair%%=*}" != "$id" ]] || image="\${pair#*=}"
          done
          name="$id"
          [[ "$id" != old1 ]] || name="$STUB_OLD_ALIAS"
          jq -n --arg id "$id" --arg name "$name" --arg image "$image" \\
            --arg service "$STUB_INVENTORY_SERVICE" '{
            Id: $id, Name: ("/" + $name), Image: ($image | split("@")[1]),
            Config: {Image: $image, Labels: {"io.delino.service": $service, "io.delino.env-snapshot": "none"}},
            NetworkSettings: {Networks: {delino: {Aliases: [$name]}}}
          }'
        done
        exit "$status"
      } | "\${output[@]}"
      exit
    fi
    case "$3" in
      *State.Status*Image*) echo "running ${olderImage.split("@")[1]}" ;;
      *Config.Env*)
        for container in "\${@:4}"; do
          if [[ "$container" == old1 && "\${STUB_SANDRUN_DB_MISMATCH:-}" == 1 ]]; then
            echo '["DATABASE_URL=postgres://local/other-password-marker"]'
          elif [[ "$container" == old1 && "\${STUB_SANDRUN_DIRECT_DB_MISMATCH:-}" == 1 ]]; then
            echo '["DATABASE_URL=postgres://local/password-marker","DIRECT_DATABASE_URL=postgres://direct/password-marker"]'
          else
            echo '["DATABASE_URL=postgres://local/password-marker"]'
          fi
        done ;;
      *State.Status*)
        if [[ -n "\${STUB_STATUS_ADVANCE_CS:-}" ]]; then advance-clock "$STUB_STATUS_ADVANCE_CS"; fi
        echo "\${STUB_STATUS:-running}" ;;
      *Config.Image*)
        [[ " \${STUB_INSPECT_IMAGE_FAIL:-} " != *" \$4 "* ]] || exit 1
        image="${olderImage}"
        for pair in \${STUB_OLD_IMAGES:-}; do
          [[ "\${pair%%=*}" != "\$4" ]] || image="\${pair#*=}"
        done
        if [[ "$3" == *'{{.Image}}'* ]]; then
          echo "$image \${image##*@}"
        else
          echo "$image"
        fi ;;
      *)
        if [[ -n "\${STUB_ADDRESS_ADVANCE_CS:-}" ]]; then advance-clock "$STUB_ADDRESS_ADVANCE_CS"; fi
        echo "\${STUB_ADDRESS:-172.18.0.5}" ;;
    esac ;;
  run|create)
    code="\${STUB_RUN_EXIT:-0}"
    [[ "\$1" == run ]] || code="\${STUB_CREATE_EXIT:-0}"
    [[ "\$code" == 0 ]] || echo "docker: Error response from daemon: OCI runtime create failed" >&2
    if [[ "$code" == 0 ]]; then
      image="\${@: -1}"
      while (( $# > 1 )); do
        case "$1" in
          --name) name="$2" ;;
          --network-alias) alias="$2" ;;
          --label)
            case "$2" in
              io.delino.service=*) service="\${2#*=}" ;;
              io.delino.env-snapshot=*) snapshot="\${2#*=}" ;;
            esac ;;
        esac
        shift
      done
      jq -n --arg name "$name" --arg alias "$alias" --arg image "$image" \\
        --arg service "$service" --arg snapshot "$snapshot" '{
        Id: $name, Name: ("/" + $name), Image: ($image | split("@")[1]),
        Config: {Image: $image, Labels: {"io.delino.service": $service, "io.delino.env-snapshot": $snapshot}},
        NetworkSettings: {Networks: {delino: {Aliases: [$alias]}}}
      }' > "$STUB_DIR/container-$name.json"
    fi
    exit "\$code" ;;
  exec)
    if [[ "$2" == caddy && "$3" == wget ]]; then exit 0; fi
    if [[ "$4" == ownsand-rollback ]]; then
      case "$5" in
        status) echo "\${STUB_SANDRUN_STATUS:-open}" ;;
        fence)
          result="\${STUB_SANDRUN_FENCE_RESULT:-ready}"
          echo "$result"
          if [[ "$result" != ready ]]; then
            echo 'guard-internal-password-marker' >&2
            exit 1
          fi ;;
        cancel|resume) echo ready ;;
        pending-cursor-start|pending-surplus-claims|pending-renewal-recovery)
          if [[ "$5" == pending-cursor-start ]]; then
            result="\${STUB_SANDRUN_PENDING_CURSOR:-clear}"
          elif [[ "$5" == pending-renewal-recovery ]]; then
            result="\${STUB_SANDRUN_PENDING_RENEWAL:-clear}"
          else
            result="\${STUB_SANDRUN_PENDING_SURPLUS:-clear}"
          fi
          echo "$result"
          [[ "$result" == clear ]] || exit 1 ;;
      esac
      exit 0
    fi
    if [[ "$2" == caddy-id && "$3" == wget ]]; then exit 0; fi
    active="$STUB_DIR/active-caddy.json"
    if [[ "$2" == -i && "\${STUB_CADDY_STALE:-}" == 1 ]]; then
      jq '.logging = {}' "$active" > "$active.new"
      mv "$active.new" "$active"
    fi
    read -r checksum _ < <(cksum < "$active")
    etag="$(printf '"/config/ %s"' "$checksum")"
    if [[ "$2" == -i ]]; then
      if [[ "$*" != *"If-Match: $etag"* ]]; then
        echo -n 412
        exit 0
      fi
      case "\${STUB_RELOAD:-0}" in
        1) echo -n 500 ;;
        lost|lost-applied)
          cat > "$STUB_DIR/pending-caddy.json"
          printf '%s' "$etag" > "$STUB_DIR/pending-caddy.tag"
          if [[ "$STUB_RELOAD" == lost-applied ]]; then
            cp "$STUB_DIR/pending-caddy.json" "$active"
          fi
          exit 1 ;;
        *) cat > "$active"; echo -n 200 ;;
      esac
    elif [[ "$3" == caddy && "$4" == adapt ]]; then
      [[ "\${STUB_CADDY_ADAPT_FAIL:-0}" == 0 ]] || exit 1
      touch "$STUB_DIR/adapted"
      shopt -s nullglob
      # One line per site: its comma-separated host names, its upstream and
      # "h2c" when the site enables "versions h2c" ("http" otherwise).
      sites="$(awk '/^[a-z0-9.-]+(, [a-z0-9.-]+)* \{$/ { host = $0; sub(/ \{$/, "", host); gsub(/, /, ",", host) }
        /reverse_proxy / { dial = $2; protocol = "http" }
        /versions h2c/ { protocol = "h2c" }
        dial != "" && /^\}$/ { print host, dial, protocol; dial = "" }' /dev/null "$VPS_ROOT"/caddy/sites/*.caddy)"
      # Like Caddy, reject a host name that more than one site lists.
      duplicate="$(cut -d ' ' -f 1 <<< "$sites" | tr , '\\n' | sed '/^$/d' | sort | uniq -d | head -n 1)"
      if [[ -n "$duplicate" ]]; then
        echo "ambiguous site definition: $duplicate" >&2
        exit 1
      fi
      { [[ -z "$sites" ]] || printf '%s\\n' "$sites"; } |
        jq -Rn --arg email "\${STUB_CADDY_EMAIL:-}" --argjson transport "\${STUB_CADDY_TRANSPORT:-null}" '{apps: {
          tls: {automation: {policies: [{issuers: [{email: $email}]}]}},
          http: {servers: {srv0: {routes: [inputs | split(" ") |
          {match: [{host: (.[0] | split(","))}], handle: [{handler: "subroute",
            routes: [{handle: [{handler: "reverse_proxy", upstreams: [{dial: .[1]}]} +
              (if $transport != null then {transport: $transport}
               elif .[2] == "h2c" then {transport: {protocol: "http", versions: ["h2c"]}}
               else {} end)]}]}]}]}}}}}'
    elif [[ "$*" == *'%{http_code}'*'%header{etag}'* ]]; then
      case "\${STUB_CADDY_READ:-}" in
        unavailable) exit 1 ;;
        invalid-tag) etag= ;;
      esac
      cat "$active"
      printf '\\n200\\n%s' "$etag"
    elif [[ "$*" == *'%header{etag}'* ]]; then
      case "\${STUB_ADMIN_SNAPSHOT:-}" in
        unavailable) exit 1 ;;
        invalid-json) printf 'invalid JSON' ;;
        unknown-routes) printf '{"apps":{"http":{"servers":{"srv0":{"routes":[{}]}}}}}' ;;
        *) cat "$active" ;;
      esac
      if [[ "\${STUB_ADMIN_SNAPSHOT:-}" != missing-tag ]]; then
        printf '\\n%s' "$etag"
      fi
    else
      case "\${STUB_ADMIN:-}" in
        unavailable) exit 1 ;;
        wrong-host) sed 's/api.example.com/other.example.com/g' "$STUB_DIR/pending-caddy.json" ;;
        wrong-port) sed 's/:8080/:8081/g' "$STUB_DIR/pending-caddy.json" ;;
        # Right dial, other protocol: drop the transport of an h2c route, or add
        # h2c to a route without one.
        wrong-protocol) jq -c '(.. | objects | select(has("upstreams"))) |= (
          if has("transport") then del(.transport)
          else . + {transport: {protocol: "http", versions: ["h2c"]}} end)' \
          "$STUB_DIR/pending-caddy.json" ;;
        *) cat "$active" ;;
      esac
    fi ;;
  stop)
    if [[ -n "\${STUB_STATE_ON_STOP:-}" && "$4" == old1 ]]; then
      [[ "$(cat "$VPS_ROOT/state/api.current")" == "$STUB_STATE_ON_STOP" ]] || exit 1
    fi
    for pattern in \${STUB_STOP_FAIL:-}; do
      [[ "$4" != $pattern ]] || exit 1
    done ;;
  start) [[ -z "\${STUB_START_FAIL:-}" || "\$2" != \$STUB_START_FAIL ]] || exit 1 ;;
  image)
    case "$2" in
      inspect)
        if [[ "$4" == '{{json .Config.Env}}' ]]; then
          echo '["PATH=/usr/bin"]'
        elif [[ "$4" == '{{.Id}}' ]]; then
          echo "\${STUB_IMAGE_ID:-\${5##*@}}"
        elif [[ " \${STUB_UNLABELLED_IMAGES:-} " != *" $5 "* ]]; then
          case "$4" in
            *ownsand.pending-unlinks*) echo nullable-account-v1 ;;
            *sandrun.cursor-start*)
              [[ " \${STUB_NO_CURSOR_START_IMAGES:-} " == *" $5 "* ]] || echo reservation-v1 ;;
            *sandrun.surplus-claims*)
              [[ " \${STUB_NO_SURPLUS_CLAIM_IMAGES:-} " == *" $5 "* ]] || echo recovery-v1 ;;
            *sandrun.renewal-recovery*)
              [[ " \${STUB_NO_RENEWAL_RECOVERY_IMAGES:-} " == *" $5 "* ]] || echo durable-v1 ;;
            *sandrun.*) echo rollback-guard-v1 ;;
          esac
        fi ;;
      rm) [[ " \${STUB_IMAGE_RM_FAIL:-} " != *" $3 "* ]] || exit 1 ;;
    esac ;;
  rm)
    if [[ "$2" == --force ]]; then
      if [[ -n "\${STUB_FORCE_RM_FAIL:-}" && "$3" == $STUB_FORCE_RM_FAIL ]]; then
        echo "docker: forced removal failed for $3" >&2
        exit 1
      fi
    else
      [[ " \${STUB_RM_FAIL:-} " != *" $2 "* ]] || exit 1
      touch "$STUB_DIR/removed-$2"
    fi ;;
  logs)
    echo "server log line"
    if [[ "\${STUB_LOGS:-0}" != 0 ]]; then
      echo "docker: log read failed for $4" >&2
      exit "$STUB_LOGS"
    fi ;;
esac`,
  );
  shellStub(
    bin,
    "curl",
    '[[ "${STUB_HEALTHY:-1}" == 1 ]] || exit 7; [[ "${STUB_UNHEALTHY_AFTER_ADAPT:-0}" == 0 || ! -e "$STUB_DIR/adapted" ]] || exit 7; printf "%s" "${STUB_HTTP_CODE:-200}"',
  );
  // Advances the fixture clock by the given number of centiseconds. It needs
  // the `clock` option of `runVps`.
  const advance = join(bin, "advance-clock");
  writeFileSync(
    advance,
    `#!/usr/bin/env bash
IFS=' ' read -r uptime _ < "$STUB_DIR/clock" || exit 1
cs=$((10#\${uptime%.*} * 100 + 10#\${uptime#*.} + $1))
printf '%d.%02d 0.00\\n' "$((cs / 100))" "$((cs % 100))" > "$STUB_DIR/clock"
`,
  );
  chmodSync(advance, 0o755);
  for (const [name, body] of Object.entries(stubs)) {
    shellStub(bin, name, body);
  }
  prepare?.(deployRoot);
  const read = (path) => {
    try {
      return readFileSync(join(deployRoot, path), "utf8");
    } catch {
      return undefined;
    }
  };
  const calls = () =>
    normalizeCaddyCheckCalls(
      readFileSync(join(dir, "calls.log"), "utf8").trim().split("\n"),
    );
  const spawnEnv = (env = {}) => ({
    ...vpsEnv,
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
    STUB_DIR: dir,
    STUB_INVENTORY_SERVICE: args[0],
    STUB_OLD_ALIAS: oldAlias,
    STUB_SEEDED_INVENTORY: Object.entries(oldByService)
      .map(([name, ids]) => `${name} ${ids.join(" ")}`)
      .join("\n"),
    VPS_ROOT: deployRoot,
    VPS_ID_SOURCE: join(dir, "id-source"),
    VPS_HEALTH_TIMEOUT: "3",
    ...env,
  });
  return { dir, bin, deployRoot, read, calls, spawnEnv };
}

// `payload` is an env file that the run receives the way deploy-targets.sh
// sends it: as the base64 assignment of `vps_env_payload` before the script.
// `clock` (centiseconds) replaces the script's /proc/uptime read with a
// fixture clock file that starts at that value. Only `advance-clock` calls in
// the stubs move it, so a test controls the health deadline without sleeping.
function runVps(
  t,
  args = httpArgs,
  { env = {}, watchdog, payload, clock, ...options } = {},
) {
  const setup = setupVps(t, args, options);
  let script = readFileSync(vpsDeploy, "utf8");
  if (clock !== undefined) {
    const read = "IFS=' ' read -r uptime _ < /proc/uptime";
    assert.equal(script.split(read).length, 2, "one /proc/uptime read");
    script = script.replace(
      read,
      `IFS=' ' read -r uptime _ < "$STUB_DIR/clock"`,
    );
    writeFileSync(
      join(setup.dir, "clock"),
      `${Math.floor(clock / 100)}.${String(clock % 100).padStart(2, "0")} 0.00\n`,
    );
  }
  return executeVps(setup, args, env, watchdog, payload, script);
}

function executeVps(
  setup,
  args,
  env,
  watchdog,
  payload,
  script = readFileSync(vpsDeploy, "utf8"),
) {
  writeFileSync(join(setup.dir, "calls.log"), "");
  const start = performance.now();
  const prefix =
    payload === undefined
      ? ""
      : `vps_env_payload='${Buffer.from(payload).toString("base64")}'\n`;
  const result = spawnSync("bash", ["-s", "--", ...args], {
    encoding: "utf8",
    input: prefix + script,
    env: setup.spawnEnv(env),
    timeout: watchdog,
    killSignal: "SIGKILL",
  });
  return {
    ...result,
    elapsedMs: performance.now() - start,
    read: setup.read,
    calls: setup.calls(),
    deployRoot: setup.deployRoot,
    dir: setup.dir,
  };
}

const commands = (calls) =>
  calls.map((call) => call.split(" ").slice(0, 2).join(" "));

test(
  "vps deploy starts, checks, routes and then stops the old container",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, { old: ["old1"] });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(commands(result.calls), [
      "docker pull",
      "docker ps",
      "docker ps",
      "docker network",
      "docker run",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker exec",
      "docker exec",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker exec",
      "docker inspect",
      "docker stop",
      "docker rm",
      "docker image",
      "docker image",
    ]);
    const run = result.calls.find((call) => call.startsWith("docker run"));
    // The replacement joins a unique alias, never the alias of the running
    // container, so the live route cannot reach it before the health check.
    const alias = run.match(/--network-alias (\S+)/)[1];
    assert.equal(alias, `api-${vpsDeploymentUuid.replaceAll("-", "")}`);
    assert.ok(!/--network-alias api /.test(run), run);
    for (const part of [
      `--network delino --network-alias ${alias}`,
      "--label io.delino.service=api",
      "--restart unless-stopped",
      "/srv/env/api.env",
      "--env ADDR=:8080",
      vpsImage,
    ]) {
      assert.ok(run.includes(part), `${part} in ${run}`);
    }
    assert.match(
      result.calls.find((call) => call.startsWith("curl")),
      /http:\/\/172\.18\.0\.5:8080\/healthz/,
    );
    assert.match(
      result.calls.find((call) => call.startsWith("docker exec")),
      /^docker exec caddy caddy adapt --config \/etc\/caddy\/Caddyfile --adapter caddyfile$/,
    );
    assert.ok(result.calls.includes("docker stop --time 30 old1"));
    const route = result.read("caddy/sites/api.caddy");
    assert.match(route, /^api\.example\.com \{$/m);
    assert.equal(route.includes(`reverse_proxy ${alias}:8080 {`), true, route);
    assert.ok(!/reverse_proxy api:/.test(route), route);
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
  },
);

test(
  "vps deploy switches the route to the new alias on every deployment",
  { skip: skipVps },
  (t) => {
    const routePath = "caddy/sites/api.caddy";
    const upstream = /^[ \t]+reverse_proxy (\S+)/m;
    const first = runVps(t);
    assert.equal(first.status, 0, first.stderr);
    const route = first.read(routePath);
    assert.equal(
      route?.match(upstream)?.[1],
      `api-${vpsDeploymentUuid.replaceAll("-", "")}:8080`,
    );

    // Seed the first route and deploy the same image with a new identifier.
    const secondUuid = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c";
    const second = runVps(t, undefined, {
      old: ["old1"],
      route,
      oldAlias: route.match(upstream)[1].split(":")[0],
      deploymentUuid: secondUuid,
      env: { STUB_OLD_IMAGES: `old1=${vpsImage}` },
    });
    assert.equal(second.status, 0, second.stderr);
    assert.ok(second.calls.some(isProxyLoad));
    assert.equal(second.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(
      second.read(routePath)?.match(upstream)?.[1],
      `api-${secondUuid.replaceAll("-", "")}:8080`,
    );
  },
);

test(
  "vps deploy keeps the alias of a long service name a valid DNS label",
  { skip: skipVps },
  (t) => {
    const deploymentId = vpsDeploymentUuid.replaceAll("-", "");
    const cases = [
      ["a".repeat(63), "a".repeat(30)],
      [`${"b".repeat(29)}-${"c".repeat(33)}`, "b".repeat(29)],
      [`${"b".repeat(28)}--${"c".repeat(33)}`, "b".repeat(28)],
      ["d".repeat(36), "d".repeat(30)],
      ["api", "api"],
    ];
    for (const [service, expectedPrefix] of cases) {
      const result = runVps(
        t,
        [service, vpsImage, "8080", "api.example.com", "http1", "none"],
        { old: ["old1"] },
      );
      assert.equal(result.status, 0, `${service}: ${result.stderr}`);
      const run = result.calls.find((call) => call.startsWith("docker run"));
      const alias = run?.match(/--network-alias (\S+)/)?.[1];
      assert.equal(alias, `${expectedPrefix}-${deploymentId}`, service);
      assert.match(alias, /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/, service);
      const route = result.read(`caddy/sites/${service}.caddy`);
      assert.equal(
        route?.match(/^[ \t]+reverse_proxy (\S+)/m)?.[1],
        `${alias}:8080`,
        service,
      );
    }
  },
);

test(
  "Accounts first deployment on a clean host starts the replacement",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, accountsArgs);
    assert.equal(result.status, 0, result.stderr);
    assert.ok(result.calls.some((call) => call.startsWith("docker run ")));
    assert.equal(result.read("state/accounts-api.current"), `${vpsImage}\n`);
    assert.equal(result.read("state/accounts-api.cap-accounting"), undefined);
  },
);

test(
  "Accounts deploys and rolls back with the normal route order",
  { skip: skipVps },
  (t) => {
    const first = runVps(t, accountsArgs, {
      old: ["old1"],
      state: `${olderImage}\n`,
    });
    assert.equal(first.status, 0, first.stderr);
    assert.ok(first.calls.includes("docker stop --time 60 old1"));
    const order = [
      first.calls.findIndex((call) => call.startsWith("docker run ")),
      first.calls.findIndex((call) => call.startsWith("curl ")),
      first.calls.findIndex(isProxyLoad),
      first.calls.indexOf("docker stop --time 60 old1"),
    ];
    assert.ok(order.every((index, step) => index > (order[step - 1] ?? -1)));
    assert.equal(first.read("state/accounts-api.previous"), `${olderImage}\n`);

    const rollback = runVps(
      t,
      ["accounts-api", olderImage, ...httpArgs.slice(2)],
      {
        old: ["old1"],
        state: first.read("state/accounts-api.current"),
        previous: first.read("state/accounts-api.previous"),
        env: { VPS_STOP_TIMEOUT: "00075" },
      },
    );
    assert.equal(rollback.status, 0, rollback.stderr);
    assert.ok(rollback.calls.includes("docker stop --time 75 old1"));
    assert.equal(
      rollback.read("state/accounts-api.current"),
      `${olderImage}\n`,
    );
    assert.equal(rollback.read("state/accounts-api.previous"), `${vpsImage}\n`);
  },
);

test(
  "vps deploy rejects invalid Accounts stop timeouts before any change",
  { skip: skipVps },
  (t) => {
    for (const timeout of [
      "",
      "30",
      "59",
      "-1",
      "+60",
      "60.0",
      "60s",
      " 60",
      "9223372037",
      "18446744073709551676",
    ]) {
      const result = runVps(t, accountsArgs, {
        env: { VPS_STOP_TIMEOUT: timeout },
      });
      assert.equal(result.status, 1, JSON.stringify(timeout));
      assert.match(result.stderr, /VPS_STOP_TIMEOUT for accounts-api/);
      assert.deepEqual(result.calls, [""]);
      assert.equal(result.read("state/accounts-api.lock"), undefined);
      assert.equal(result.read("caddy/sites/accounts-api.caddy"), undefined);
    }
  },
);

test(
  "vps deploy stops failed Accounts replacements without changing the serving route",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    for (const [env, timeout] of [
      [{ STUB_HEALTHY: "0" }, 60],
      [{ STUB_RELOAD: "1", VPS_STOP_TIMEOUT: "75" }, 75],
    ]) {
      const result = runVps(t, accountsArgs, {
        route,
        old: ["old1"],
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
        env,
      });
      assert.equal(result.status, 1, result.stderr);
      const stop = result.calls.find((call) => call.startsWith("docker stop"));
      assert.match(
        stop,
        new RegExp(`^docker stop --time ${timeout} accounts-api-`),
      );
      const replacement = stop.split(" ").at(-1);
      assert.ok(
        result.calls.indexOf(stop) <
          result.calls.indexOf(`docker rm ${replacement}`),
      );
      assert.equal(
        result.calls.filter((call) => call.startsWith("docker stop")).length,
        1,
      );
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker rm --force")),
      );
      assert.equal(result.read("caddy/sites/accounts-api.caddy"), route);
      assert.equal(
        result.read("state/accounts-api.current"),
        `${olderImage}\n`,
      );
      assert.equal(
        result.read("state/accounts-api.previous"),
        `${oldestImage}\n`,
      );
    }
  },
);

test(
  "vps deploy leaves an Accounts replacement when its graceful stop fails",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, accountsArgs, {
      old: ["old1"],
      env: { STUB_RELOAD: "1", STUB_STOP_FAIL: "accounts-api-*" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /docker stop failed for the replacement accounts-api-.*; it was not removed/,
    );
    assert.match(result.stderr, /route of accounts-api was not switched/);
    assert.ok(
      result.calls.some((call) =>
        call.startsWith("docker stop --time 60 accounts-api-"),
      ),
    );
    assert.ok(!result.calls.some((call) => call.startsWith("docker rm ")));
  },
);

function assertSandRunCutoverOrder(calls, timeout) {
  const load = calls.findIndex(isProxyLoad);
  const writePrevious = calls.findIndex(
    (call) =>
      call.startsWith("mv ") && call.endsWith("/state/sandrun-api.previous"),
  );
  const writeCurrent = calls.findIndex(
    (call) =>
      call.startsWith("mv ") && call.endsWith("/state/sandrun-api.current"),
  );
  const stop = calls.indexOf(`docker stop --time ${timeout} old1`);
  assert.ok(
    load >= 0 &&
      load < writePrevious &&
      writePrevious < writeCurrent &&
      writeCurrent < stop,
    calls.join("\n"),
  );
}

test(
  "vps deploy publishes the SandRun route and image state before stopping the outgoing container",
  { skip: skipVps },
  (t) => {
    for (const [image, current, env, timeout] of [
      [vpsImage, olderImage, {}, 80],
      [olderImage, vpsImage, {}, 80],
      [olderImage, vpsImage, { VPS_STOP_TIMEOUT: "00090" }, 90],
    ]) {
      const result = runVps(t, [sandrunArgs[0], image, ...httpArgs.slice(2)], {
        old: ["old1"],
        state: `${current}\n`,
        previous: `${image}\n`,
        env,
        stubs: { mv: 'exec /bin/mv "$@"' },
      });
      assert.equal(result.status, 0, result.stderr);
      assertSandRunCutoverOrder(result.calls, timeout);
      assert.equal(result.read("state/sandrun-api.current"), `${image}\n`);
      assert.equal(result.read("state/sandrun-api.previous"), `${current}\n`);
    }
  },
);

test(
  "vps deploy rejects invalid SandRun stop timeouts before any change",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    for (const timeout of ["", "79", "80s", "9223372037"]) {
      const result = runVps(t, sandrunArgs, {
        old: ["old1"],
        route,
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
        env: { VPS_STOP_TIMEOUT: timeout },
      });
      assert.equal(result.status, 1, JSON.stringify(timeout));
      assert.match(
        result.stderr,
        /VPS_STOP_TIMEOUT for sandrun-api must be a whole number of seconds from 80 to 9223372036/,
      );
      assert.deepEqual(result.calls, [""]);
      assert.equal(result.read("state/sandrun-api.lock"), undefined);
      assert.equal(result.read("state/.proxy.lock"), undefined);
      assert.equal(result.read("caddy/sites/sandrun-api.caddy"), route);
      assert.equal(result.read("state/sandrun-api.current"), `${olderImage}\n`);
      assert.equal(
        result.read("state/sandrun-api.previous"),
        `${oldestImage}\n`,
      );
    }
  },
);

test(
  "vps deploy stops failed SandRun replacements and preserves the serving route and state",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    for (const [env, timeout, diagnostic] of [
      [{ STUB_HEALTHY: "0" }, 80, /did not pass the health check/],
      [{ STUB_RELOAD: "1" }, 80, /the route of sandrun-api was not switched/],
      [
        { STUB_RELOAD: "1", VPS_STOP_TIMEOUT: "0009223372036" },
        9223372036,
        /the route of sandrun-api was not switched/,
      ],
      [
        { STUB_RELOAD: "1", STUB_STOP_FAIL: "sandrun-api-*" },
        80,
        /the route of sandrun-api was not switched/,
      ],
    ]) {
      const result = runVps(t, sandrunArgs, {
        route,
        old: ["old1"],
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
        env,
      });
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, diagnostic);
      const run = result.calls.find((call) => call.startsWith("docker run "));
      const replacement = run.match(/--name (sandrun-api-\S+)/)[1];
      const stop = `docker stop --time ${timeout} ${replacement}`;
      const cleanup = result.calls.filter(
        (call) =>
          call.startsWith("docker stop ") || call.startsWith("docker rm "),
      );
      if (env.STUB_STOP_FAIL) {
        assert.deepEqual(cleanup, [stop]);
        assert.match(
          result.stderr,
          /docker stop failed for the replacement sandrun-api-.*; it was not removed/,
        );
      } else {
        assert.deepEqual(cleanup, [stop, `docker rm ${replacement}`]);
      }
      assert.equal(result.read("caddy/sites/sandrun-api.caddy"), route);
      assert.equal(result.read("state/sandrun-api.current"), `${olderImage}\n`);
      assert.equal(
        result.read("state/sandrun-api.previous"),
        `${oldestImage}\n`,
      );
    }
  },
);

test(
  "SandRun verifies legacy targets and never switches on a failed removal proof",
  { skip: skipVps },
  (t) => {
    const route = "api.example.com {\n\treverse_proxy before:8080\n}\n";
    const env = { STUB_UNLABELLED_IMAGES: olderImage };
    for (const [allowlisted, extraEnv, diagnostic] of [
      [false, {}, /has no verified OwnSand removal capability/],
      [true, { STUB_SANDRUN_DB_MISMATCH: "1" }, /matching database settings/],
      [
        true,
        { STUB_SANDRUN_DIRECT_DB_MISMATCH: "1" },
        /matching database settings/,
      ],
      [
        true,
        { STUB_SANDRUN_FENCE_RESULT: "tokens-remain" },
        /unfinished OwnSand removal/,
      ],
      [
        true,
        { STUB_SANDRUN_FENCE_RESULT: "drain-incomplete" },
        /could not drain/,
      ],
      [
        true,
        { STUB_SANDRUN_FENCE_RESULT: "database-error" },
        /could not verify OwnSand removal state/,
      ],
    ]) {
      const result = runVps(
        t,
        [sandrunArgs[0], olderImage, ...sandrunArgs.slice(2)],
        {
          old: ["old1"],
          route,
          state: `${vpsImage}\n`,
          env: { ...env, ...extraEnv },
          prepare(root) {
            if (allowlisted) {
              writeFileSync(
                join(root, "state/sandrun-api.removal-images"),
                `pre-lease ${olderImage}\n`,
              );
            }
          },
        },
      );
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, diagnostic);
      assert.doesNotMatch(result.stderr, /password-marker/);
      assert.equal(result.read("caddy/sites/sandrun-api.caddy"), route);
      assert.equal(result.read("state/sandrun-api.current"), `${vpsImage}\n`);
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker exec -i caddy")),
      );
      assert.ok(!result.calls.includes("docker stop --time 80 old1"));
      if (!allowlisted)
        assert.ok(!result.calls.some((call) => call.startsWith("docker run ")));
    }
  },
);

test(
  "SandRun rejects a guard image without Cursor start reservations before it starts",
  { skip: skipVps },
  (t) => {
    const route = "api.example.com {\n\treverse_proxy before:8080\n}\n";
    const rejected = runVps(
      t,
      [sandrunArgs[0], olderImage, ...sandrunArgs.slice(2)],
      {
        old: ["old1"],
        route,
        state: `${vpsImage}\n`,
        env: { STUB_NO_CURSOR_START_IMAGES: olderImage },
      },
    );
    assert.equal(rejected.status, 1, rejected.stderr);
    assert.match(rejected.stderr, /ignores Cursor start reservations/);
    assert.match(rejected.stderr, /the route was not changed/);
    assert.equal(rejected.read("caddy/sites/sandrun-api.caddy"), route);
    assert.equal(rejected.read("state/sandrun-api.current"), `${vpsImage}\n`);
    assert.ok(
      !rejected.calls.some(
        (call) =>
          call.startsWith("docker run ") ||
          call.startsWith("docker create ") ||
          call.startsWith("docker start ") ||
          call.includes("ownsand-rollback") ||
          call.startsWith("docker exec -i caddy") ||
          call.startsWith("docker stop "),
      ),
      rejected.calls.join("\n"),
    );
    const accepted = runVps(
      t,
      [sandrunArgs[0], olderImage, ...sandrunArgs.slice(2)],
      { old: ["old1"], state: `${vpsImage}\n` },
    );
    assert.equal(accepted.status, 0, accepted.stderr);
    assert.equal(accepted.read("state/sandrun-api.current"), `${olderImage}\n`);
  },
);

// The live route names the running container, so a rollback can switch it.
const sandrunPendingRoute =
  "api.example.com {\n\treverse_proxy sandrun-api-old:8080\n}\n";

// Runs a SandRun rollback to `olderImage` with the given stub variables. A
// `legacyClass` ("pre-lease" or "lease") lists the image in the reviewed
// allowlist and removes every capability label from it.
function runSandrunPendingRollback(t, { legacyClass, env = {} }) {
  return runVps(t, [sandrunArgs[0], olderImage, ...sandrunArgs.slice(2)], {
    old: ["old1"],
    route: sandrunPendingRoute,
    state: `${vpsImage}\n`,
    env: {
      ...(legacyClass ? { STUB_UNLABELLED_IMAGES: olderImage } : {}),
      ...env,
    },
    prepare(root) {
      if (legacyClass) {
        writeFileSync(
          join(root, "state/sandrun-api.removal-images"),
          `${legacyClass} ${olderImage}\n`,
        );
      }
    },
  });
}

// A rejected rollback creates the replacement, asks the running guard-capable
// container for the pending state and removes the replacement before it ever
// starts. The serving container, the route and the rollback state stay as
// they were.
function assertSandrunPendingRejected(result, diagnostic, probe) {
  assert.equal(result.status, 1, result.stderr);
  assert.match(result.stderr, diagnostic);
  assert.match(result.stderr, /The route was not changed/);
  assert.equal(
    result.read("caddy/sites/sandrun-api.caddy"),
    sandrunPendingRoute,
  );
  assert.equal(result.read("state/sandrun-api.current"), `${vpsImage}\n`);
  assert.ok(
    result.calls.some((call) =>
      call.endsWith(
        `docker exec old1 /usr/local/bin/sandrun-api ownsand-rollback ${probe}`,
      ),
    ),
    result.calls.join("\n"),
  );
  // The exact replacement that was created is stopped and removed after the
  // rejecting probe, so no unused container stays behind.
  const creates = result.calls.filter((call) =>
    call.startsWith("docker create "),
  );
  assert.equal(creates.length, 1, result.calls.join("\n"));
  const replacement = creates[0].match(/--name (sandrun-api-\S+)/)?.[1];
  assert.ok(replacement, creates[0]);
  const probed = result.calls.findIndex((call) =>
    call.endsWith(`ownsand-rollback ${probe}`),
  );
  const stopped = result.calls.indexOf(`docker stop --time 80 ${replacement}`);
  const removed = result.calls.indexOf(`docker rm ${replacement}`);
  assert.ok(stopped > probed, result.calls.join("\n"));
  assert.ok(removed > stopped, result.calls.join("\n"));
  assert.ok(
    !result.calls.some(
      (call) =>
        call.startsWith("docker run ") ||
        call.startsWith("docker start ") ||
        call.startsWith("docker exec -i caddy") ||
        call.includes("ownsand-rollback fence ") ||
        call === "docker stop --time 80 old1" ||
        call === "docker rm old1",
    ),
    result.calls.join("\n"),
  );
}

for (const legacyClass of ["pre-lease", "lease"]) {
  test(
    `SandRun rejects a ${legacyClass} target before it starts while a Cursor start is pending`,
    { skip: skipVps },
    (t) => {
      const rejected = runSandrunPendingRollback(t, {
        legacyClass,
        env: { STUB_SANDRUN_PENDING_CURSOR: "pending" },
      });
      assertSandrunPendingRejected(
        rejected,
        /cannot recover a pending Cursor program start.*io\.delino\.sandrun\.cursor-start=reservation-v1.*still holds one/,
        "pending-cursor-start",
      );
      // The same rollback without a pending start still succeeds.
      const accepted = runSandrunPendingRollback(t, { legacyClass });
      assert.equal(accepted.status, 0, accepted.stderr);
      assert.equal(
        accepted.read("state/sandrun-api.current"),
        `${olderImage}\n`,
      );
      assert.ok(
        accepted.calls.some((call) =>
          call.endsWith("ownsand-rollback pending-cursor-start"),
        ),
      );
    },
  );

  test(
    `SandRun rejects a ${legacyClass} target before it starts while a surplus claim is retained`,
    { skip: skipVps },
    (t) => {
      const rejected = runSandrunPendingRollback(t, {
        legacyClass,
        env: { STUB_SANDRUN_PENDING_SURPLUS: "pending" },
      });
      assertSandrunPendingRejected(
        rejected,
        /cannot recover a retained GitHub surplus claim.*io\.delino\.sandrun\.surplus-claims=recovery-v1.*still holds one/,
        "pending-surplus-claims",
      );
    },
  );

  test(
    `SandRun rejects a ${legacyClass} target before it starts while a vendor renewal marker is persisted`,
    { skip: skipVps },
    (t) => {
      const rejected = runSandrunPendingRollback(t, {
        legacyClass,
        env: { STUB_SANDRUN_PENDING_RENEWAL: "pending" },
      });
      assertSandrunPendingRejected(
        rejected,
        /cannot recover a persisted vendor renewal marker.*io\.delino\.sandrun\.renewal-recovery=durable-v1.*still holds one/,
        "pending-renewal-recovery",
      );
    },
  );
}

test(
  "SandRun rejects an unverifiable pending state before the target starts",
  { skip: skipVps },
  (t) => {
    for (const [legacyClass, env, probe] of [
      [
        "pre-lease",
        { STUB_SANDRUN_PENDING_CURSOR: "database-error" },
        "pending-cursor-start",
      ],
      [
        "lease",
        { STUB_SANDRUN_PENDING_SURPLUS: "database-error" },
        "pending-surplus-claims",
      ],
      [
        "lease",
        { STUB_SANDRUN_PENDING_RENEWAL: "invalid-command" },
        "pending-renewal-recovery",
      ],
    ]) {
      assertSandrunPendingRejected(
        runSandrunPendingRollback(t, { legacyClass, env }),
        /could not verify in the target database whether/,
        probe,
      );
    }
  },
);

test(
  "SandRun checks the database settings before it probes the pending state",
  { skip: skipVps },
  (t) => {
    const result = runSandrunPendingRollback(t, {
      legacyClass: "lease",
      env: { STUB_SANDRUN_DB_MISMATCH: "1" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /matching database settings/);
    assert.ok(
      !result.calls.some(
        (call) =>
          call.startsWith("docker run ") ||
          call.startsWith("docker start ") ||
          call.includes("ownsand-rollback"),
      ),
      result.calls.join("\n"),
    );
  },
);

test(
  "SandRun rejects a guard image without surplus claim recovery while a claim is retained",
  { skip: skipVps },
  (t) => {
    const noSurplus = { STUB_NO_SURPLUS_CLAIM_IMAGES: olderImage };
    assertSandrunPendingRejected(
      runSandrunPendingRollback(t, {
        env: { ...noSurplus, STUB_SANDRUN_PENDING_SURPLUS: "pending" },
      }),
      /cannot recover a retained GitHub surplus claim/,
      "pending-surplus-claims",
    );
    // No retained claim: the otherwise compatible rollback succeeds. The probe
    // runs in the running container because the target cannot run it.
    const clear = runSandrunPendingRollback(t, { env: noSurplus });
    assert.equal(clear.status, 0, clear.stderr);
    assert.equal(clear.read("state/sandrun-api.current"), `${olderImage}\n`);
    assert.ok(
      clear.calls.some((call) =>
        call.endsWith(
          "docker exec old1 /usr/local/bin/sandrun-api ownsand-rollback pending-surplus-claims",
        ),
      ),
      clear.calls.join("\n"),
    );
    // The cursor label is present, so no Cursor probe is needed.
    assert.ok(
      !clear.calls.some((call) =>
        call.endsWith("ownsand-rollback pending-cursor-start"),
      ),
    );
  },
);

test(
  "SandRun rejects a guard image without durable renewal recovery while a renewal marker is persisted",
  { skip: skipVps },
  (t) => {
    const noRenewal = { STUB_NO_RENEWAL_RECOVERY_IMAGES: olderImage };
    const rejected = runSandrunPendingRollback(t, {
      env: { ...noRenewal, STUB_SANDRUN_PENDING_RENEWAL: "pending" },
    });
    assertSandrunPendingRejected(
      rejected,
      /cannot recover a persisted vendor renewal marker/,
      "pending-renewal-recovery",
    );
    // The marker belongs to the database and the deployer only reads it, so a
    // rejection runs the probe and no other guard command: nothing fences,
    // cancels or resumes teardown admission.
    assert.deepEqual(
      rejected.calls.filter((call) => call.includes("ownsand-rollback")),
      [
        "docker exec old1 /usr/local/bin/sandrun-api ownsand-rollback pending-renewal-recovery",
      ],
    );
    // The other two labels are present, so no other probe runs.
    // Without a persisted marker, the otherwise compatible rollback succeeds.
    // The probe runs in the running container because the target cannot run it.
    const clear = runSandrunPendingRollback(t, { env: noRenewal });
    assert.equal(clear.status, 0, clear.stderr);
    assert.equal(clear.read("state/sandrun-api.current"), `${olderImage}\n`);
    assert.ok(
      clear.calls.some((call) =>
        call.endsWith(
          "docker exec old1 /usr/local/bin/sandrun-api ownsand-rollback pending-renewal-recovery",
        ),
      ),
      clear.calls.join("\n"),
    );
    assert.ok(
      !clear.calls.some(
        (call) =>
          call.endsWith("ownsand-rollback pending-cursor-start") ||
          call.endsWith("ownsand-rollback pending-surplus-claims"),
      ),
    );
  },
);

test(
  "SandRun lets a renewal-recovering image take over a persisted renewal marker without probing",
  { skip: skipVps },
  (t) => {
    const result = runSandrunPendingRollback(t, {
      env: { STUB_SANDRUN_PENDING_RENEWAL: "pending" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read("state/sandrun-api.current"), `${olderImage}\n`);
    assert.ok(
      !result.calls.some((call) => call.includes("ownsand-rollback pending-")),
      result.calls.join("\n"),
    );
    assert.ok(result.calls.some((call) => call.startsWith("docker run ")));
  },
);

test(
  "SandRun lets a claim-aware image resume recovery without probing the pending state",
  { skip: skipVps },
  (t) => {
    const result = runSandrunPendingRollback(t, {
      env: {
        STUB_SANDRUN_PENDING_SURPLUS: "pending",
        STUB_SANDRUN_PENDING_CURSOR: "pending",
        STUB_SANDRUN_PENDING_RENEWAL: "pending",
      },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read("state/sandrun-api.current"), `${olderImage}\n`);
    assert.ok(
      !result.calls.some((call) => call.includes("ownsand-rollback pending-")),
      result.calls.join("\n"),
    );
    assert.ok(result.calls.some((call) => call.startsWith("docker run ")));
  },
);

test(
  "SandRun keeps the pre-lease fence through cutover and on an unresolved route",
  { skip: skipVps },
  (t) => {
    for (const [reload, stopFail, cancels, retired] of [
      ["0", "", false, true],
      ["1", "", true, false],
      ["lost", "", false, false],
      ["0", "old1", false, false],
    ]) {
      const result = runVps(
        t,
        [sandrunArgs[0], olderImage, ...sandrunArgs.slice(2)],
        {
          old: ["old1"],
          route: "api.example.com {\n\treverse_proxy sandrun-api-old:8080\n}\n",
          state: `${vpsImage}\n`,
          env: {
            STUB_UNLABELLED_IMAGES: olderImage,
            STUB_RELOAD: reload,
            STUB_STOP_FAIL: stopFail,
          },
          prepare(root) {
            writeFileSync(
              join(root, "state/sandrun-api.removal-images"),
              `pre-lease ${olderImage}\n`,
            );
          },
        },
      );
      assert.equal(result.status, retired ? 0 : 1, result.stderr);
      const fence = result.calls.findIndex((call) =>
        call.includes("ownsand-rollback fence "),
      );
      const reloadCall = result.calls.findIndex((call) =>
        call.startsWith("docker exec -i caddy"),
      );
      assert.ok(fence >= 0 && fence < reloadCall, result.calls.join("\n"));
      assert.equal(
        result.calls.some((call) => call.includes("ownsand-rollback cancel ")),
        cancels,
      );
      assert.equal(result.calls.includes("docker rm old1"), retired);
      assert.ok(
        !result.calls.some((call) => call.endsWith("ownsand-rollback resume")),
      );
    }
  },
);

test(
  "SandRun resumes teardown only after retiring the pre-lease container",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, sandrunArgs, {
      old: ["old1"],
      env: { STUB_SANDRUN_STATUS: "fenced" },
    });
    assert.equal(result.status, 0, result.stderr);
    const retire = result.calls.indexOf("docker rm old1");
    const resume = result.calls.findIndex((call) =>
      call.endsWith("ownsand-rollback resume"),
    );
    assert.ok(retire >= 0 && retire < resume, result.calls.join("\n"));
  },
);

for (const destination of ["current", "previous"]) {
  test(
    `vps deploy rejects a directory at the ${destination} image state destination`,
    { skip: skipVps },
    (t) => {
      const path = `state/api.${destination}`;
      const result = runVps(t, undefined, {
        old: ["old1"],
        state: destination === "previous" ? `${olderImage}\n` : undefined,
        prepare(deployRoot) {
          mkdirSync(join(deployRoot, path), { recursive: true });
        },
      });

      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.ok(
        result.stderr.includes(`the route of api now serves ${vpsImage}`),
        result.stderr,
      );
      assert.match(result.stderr, /state files .* were not updated/);
      assert.ok(result.calls.some(isProxyLoad), result.calls.join("\n"));
      const alias = `api-${vpsDeploymentUuid.replaceAll("-", "")}`;
      assert.match(
        result.read("caddy/sites/api.caddy"),
        new RegExp(`reverse_proxy ${alias}:8080`),
      );
      assert.deepEqual(readdirSync(join(result.deployRoot, path)), []);
      assert.ok(
        !result.calls.some((call) => /^docker (stop|rm) /.test(call)),
        result.calls.join("\n"),
      );
      if (destination === "previous") {
        assert.equal(result.read("state/api.current"), `${olderImage}\n`);
      }
    },
  );
}

test(
  "vps deploy keeps the previous image for a rollback",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      state: `ghcr.io/delinoio/mono/api@sha256:${"0".repeat(64)}\n`,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(
      result.read("state/api.previous"),
      `ghcr.io/delinoio/mono/api@sha256:${"0".repeat(64)}\n`,
    );
  },
);

test(
  "vps deploy proxies h2c to a server with the h2c upstream protocol",
  { skip: skipVps },
  (t) => {
    const http1 = runVps(t);
    assert.equal(http1.status, 0, http1.stderr);
    assert.ok(!http1.read("caddy/sites/api.caddy").includes("transport"));
    const result = runVps(t, [
      "api",
      vpsImage,
      "8080",
      "api.example.com",
      "h2c",
      "none",
    ]);
    assert.equal(result.status, 0, result.stderr);
    const run = result.calls.find((call) => call.startsWith("docker run"));
    const alias = run.match(/--network-alias (\S+)/)[1];
    assert.equal(
      result.read("caddy/sites/api.caddy"),
      [
        "# Written by scripts/ci/vps-deploy.sh for api. Do not edit.",
        "api.example.com {",
        `\treverse_proxy ${alias}:8080 {`,
        "\t\tlb_try_duration 10s",
        "\t\ttransport http {",
        "\t\t\tversions h2c",
        "\t\t}",
        "\t}",
        "}",
        "",
      ].join("\n"),
    );
  },
);

const udpArgs = [
  "api",
  vpsImage,
  "8080",
  "api.example.com",
  "h2c",
  "3478,5349",
];

const ownsandArgs = ["ownsand-api", ...udpArgs.slice(1)];
const ownsandRoute =
  "api.example.com {\n  reverse_proxy ownsand-api-old:8080\n}\n";
const ownsandCurrent = "state/ownsand-api.current";
const ownsandSite = "caddy/sites/ownsand-api.caddy";

test(
  "OwnSand refuses an unverified rollback target or automatic fallback before changing serving state",
  { skip: skipVps },
  async (t) => {
    const legacyId = olderImage.split("@")[1];
    const cases = [
      [
        "rollback target",
        olderImage,
        olderImage,
        /OwnSand target .* no verified/,
      ],
      [
        "running fallback",
        vpsImage,
        legacyId,
        /OwnSand fallback container old1 .* no verified/,
      ],
    ];
    for (const [name, target, unlabelled, diagnostic] of cases) {
      await t.test(name, (t) => {
        const result = runVps(t, ["ownsand-api", target, ...udpArgs.slice(2)], {
          old: ["old1"],
          route: ownsandRoute,
          state: `${olderImage}\n`,
          env: { STUB_UNLABELLED_IMAGES: unlabelled },
        });
        assert.equal(result.status, 1, result.stdout);
        assert.match(result.stderr, diagnostic);
        assert.ok(
          result.calls.every((call) =>
            /^docker (pull|ps|inspect|image inspect|network inspect) /.test(
              call,
            ),
          ),
        );
        assert.equal(result.read(ownsandSite), ownsandRoute);
        assert.equal(result.read(ownsandCurrent), `${olderImage}\n`);
      });
    }
  },
);

test(
  "OwnSand accepts a reviewed fallback digest only if it resolves to the running image",
  { skip: skipVps },
  async (t) => {
    for (const matches of [true, false]) {
      await t.test(
        matches ? "matching image ID" : "different image ID",
        (t) => {
          const result = runVps(t, ownsandArgs, {
            old: ["old1"],
            route: ownsandRoute,
            state: `${olderImage}\n`,
            prepare(deployRoot) {
              writeFileSync(
                join(
                  deployRoot,
                  "state/ownsand-api.pending-unlink-compatible-images",
                ),
                `${olderImage}\n`,
              );
            },
            env: {
              STUB_UNLABELLED_IMAGES: olderImage.split("@")[1],
              ...(matches ? {} : { STUB_IMAGE_ID: vpsImage.split("@")[1] }),
            },
          });
          assert.equal(
            result.status,
            matches ? 0 : 1,
            result.stdout + result.stderr,
          );
          assert.equal(
            result.calls.includes("docker stop --time 60 old1"),
            matches,
          );
          assert.equal(
            result.read(ownsandCurrent),
            `${matches ? vpsImage : olderImage}\n`,
          );
        },
      );
    }
  },
);

test(
  "OwnSand restores a compatible UDP fallback on replacement failure and accepts it as a rollback target",
  { skip: skipVps },
  (t) => {
    const options = {
      old: ["old1"],
      route: ownsandRoute,
      state: `${olderImage}\n`,
      previous: `${vpsImage}\n`,
    };
    const failed = runVps(t, ownsandArgs, {
      ...options,
      env: { STUB_START_FAIL: "ownsand-api-*" },
    });
    assert.equal(failed.status, 1, failed.stdout);
    assert.ok(failed.calls.includes("docker stop --time 60 old1"));
    const replacementStops = failed.calls.filter((call) =>
      /^docker stop --time \d+ ownsand-api-/.test(call),
    );
    assert.deepEqual(
      replacementStops.map((call) => call.split(" ")[3]),
      ["60"],
    );
    assert.ok(failed.calls.includes("docker start old1"));
    assert.ok(!failed.calls.some(isProxyLoad));
    assert.equal(failed.read(ownsandSite), ownsandRoute);
    assert.equal(failed.read(ownsandCurrent), `${olderImage}\n`);

    const rollback = runVps(t, ownsandArgs, options);
    assert.equal(rollback.status, 0, rollback.stderr);
    assert.ok(rollback.calls.some(isProxyLoad));
    assert.equal(rollback.read(ownsandCurrent), `${vpsImage}\n`);
    assert.equal(
      rollback.read("state/ownsand-api.previous"),
      `${olderImage}\n`,
    );
  },
);

test(
  "vps deploy gives OwnSand outgoing containers a 60-second default stop timeout and validates overrides",
  { skip: skipVps },
  (t) => {
    const defaultRun = runVps(t, ownsandArgs, { old: ["old1"] });
    assert.equal(defaultRun.status, 0, defaultRun.stdout + defaultRun.stderr);
    assert.ok(defaultRun.calls.includes("docker stop --time 60 old1"));
    assert.ok(!defaultRun.calls.some((call) => call.includes("--time 30")));

    for (const [timeout, expected] of [
      ["60", 60],
      ["0075", 75],
      ["9223372036", 9223372036],
    ]) {
      const result = runVps(t, ownsandArgs, {
        old: ["old1"],
        env: { VPS_STOP_TIMEOUT: timeout },
      });
      assert.equal(result.status, 0, result.stdout + result.stderr);
      assert.ok(
        result.calls.includes(`docker stop --time ${expected} old1`),
        timeout,
      );
    }
  },
);

test(
  "vps deploy rejects invalid OwnSand stop timeouts before any change",
  { skip: skipVps },
  (t) => {
    for (const timeout of ["", "30", "59", "-1", "60s", " 60", "9223372037"]) {
      const result = runVps(t, ownsandArgs, {
        old: ["old1"],
        route: ownsandRoute,
        state: `${olderImage}\n`,
        previous: `${vpsImage}\n`,
        env: { VPS_STOP_TIMEOUT: timeout },
      });
      assert.equal(result.status, 1, JSON.stringify(timeout));
      assert.match(
        result.stderr,
        /VPS_STOP_TIMEOUT for ownsand-api must be a whole number of seconds from 60 to 9223372036/,
      );
      assert.deepEqual(result.calls, [""]);
      assert.equal(result.read("state/ownsand-api.lock"), undefined);
      assert.equal(result.read(ownsandSite), ownsandRoute);
      assert.equal(result.read(ownsandCurrent), `${olderImage}\n`);
    }
  },
);

test(
  "vps deploy stops the old container before it starts a replacement with UDP ports",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, udpArgs, { old: ["old1"] });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(commands(result.calls), [
      "docker pull",
      "docker ps",
      "docker ps",
      "docker network",
      "docker ps",
      "docker create",
      "docker stop",
      "docker start",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker exec",
      "docker exec",
      "docker inspect",
      "docker inspect",
      "curl --disable",
      "docker exec",
      "docker inspect",
      "docker stop",
      "docker rm",
      "docker image",
      "docker image",
    ]);
    const running = result.calls.filter((call) => call.startsWith("docker ps"));
    assert.ok(running[0].includes("--all"), running[0]);
    assert.ok(running[1].includes("--filter name=^/api-"), running[1]);
    assert.ok(!running[2].includes("--all"), running[2]);
    const create = result.calls.find((call) =>
      call.startsWith("docker create"),
    );
    for (const part of [
      "--publish 3478:3478/udp --publish 5349:5349/udp",
      "--label io.delino.service=api",
      "--restart unless-stopped",
      "--env ADDR=:8080",
      vpsImage,
    ]) {
      assert.ok(create.includes(part), `${part} in ${create}`);
    }
    const name = create.match(/--name (\S+)/)[1];
    assert.match(
      result.calls.find((call) => call.startsWith("docker stop")),
      / old1$/,
    );
    assert.equal(
      result.calls.find((call) => call.startsWith("docker start")),
      `docker start ${name}`,
    );
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
  },
);

test(
  "vps deploy starts the old container again when a replacement with UDP ports fails",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    for (const [label, env, message] of [
      [
        "health",
        { STUB_HEALTHY: "0" },
        /did not start or did not pass the health check; the previous containers were started again/,
      ],
      [
        "start",
        { STUB_START_FAIL: "api-*" },
        /did not start or did not pass the health check/,
      ],
      [
        "route",
        { STUB_RELOAD: "1" },
        /route of api was not switched; the previous containers were started again/,
      ],
    ]) {
      const result = runVps(t, udpArgs, {
        old: ["old1"],
        route,
        state: `${olderImage}\n`,
        env,
      });
      assert.equal(result.status, 1, label);
      assert.match(result.stderr, message, label);
      const tail = result.calls.slice(-2);
      assert.match(tail[0], /^docker rm --force api-/, label);
      assert.equal(tail[1], "docker start old1", label);
      assert.equal(result.read("caddy/sites/api.caddy"), route, label);
      assert.equal(result.read("state/api.current"), `${olderImage}\n`, label);
    }
    const stopFailed = runVps(t, udpArgs, {
      old: ["old1"],
      env: { STUB_STOP_FAIL: "old1" },
    });
    assert.equal(stopFailed.status, 1);
    assert.match(
      stopFailed.stderr,
      /docker stop failed for the previous container old1/,
    );
    assert.deepEqual(commands(stopFailed.calls).slice(-3), [
      "docker stop",
      "docker rm",
      "docker start",
    ]);
    assert.equal(stopFailed.calls.at(-1), "docker start old1");
    assert.ok(
      !stopFailed.calls.some((call) => /^docker start api-/.test(call)),
    );
    const stopFailedFinal = stopFailed.stderr.trimEnd().split("\n").at(-1);
    assert.match(
      stopFailedFinal,
      /the replacement was removed and the previous containers were started again\.$/,
    );
    assert.doesNotMatch(
      stopFailed.stderr,
      /docker rm failed for the replacement/,
    );
  },
);

test(
  "vps deploy names the replacement that a failed UDP stop could not remove",
  { skip: skipVps },
  (t) => {
    // The restart still runs for every previous container after the failed
    // removal, and the final error says that the replacement remains.
    const removalFailed = runVps(t, udpArgs, {
      old: ["old1", "old2"],
      env: { STUB_STOP_FAIL: "old2", STUB_FORCE_RM_FAIL: "api-*" },
    });
    assert.equal(removalFailed.status, 1);
    assert.match(
      removalFailed.stderr,
      /docker rm failed for the replacement api-\S+; it was not removed\./,
    );
    const finalError = removalFailed.stderr.trimEnd().split("\n").at(-1);
    assert.match(
      finalError,
      /docker stop failed for the previous container old2/,
    );
    assert.match(
      finalError,
      /the replacement api-\S+ could not be removed and remains; the previous containers were started again\.$/,
    );
    assert.doesNotMatch(finalError, /the replacement was removed/);
    assert.doesNotMatch(finalError, /UDP recovery incomplete/);
    assert.deepEqual(removalFailed.calls.slice(-2), [
      "docker start old1",
      "docker start old2",
    ]);

    // A failed removal and a failed restart are both reported.
    const bothFailed = runVps(t, udpArgs, {
      old: ["old1", "old2"],
      env: {
        STUB_STOP_FAIL: "old2",
        STUB_FORCE_RM_FAIL: "api-*",
        STUB_START_FAIL: "old1",
      },
    });
    assert.equal(bothFailed.status, 1);
    const bothFinal = bothFailed.stderr.trimEnd().split("\n").at(-1);
    assert.match(
      bothFinal,
      /UDP recovery incomplete\. Failed to start previous containers: old1\. The replacement api-\S+ could not be removed and remains; remove it by hand\./,
    );
    assert.doesNotMatch(
      bothFinal,
      /the previous containers were started again/,
    );
    assert.deepEqual(bothFailed.calls.slice(-2), [
      "docker start old1",
      "docker start old2",
    ]);
  },
);

test(
  "vps deploy reports incomplete UDP recovery after attempting every restart",
  { skip: skipVps },
  (t) => {
    for (const [label, env, reason] of [
      [
        "stop",
        { STUB_STOP_FAIL: "old2" },
        /docker stop failed for the previous container old2/,
      ],
      [
        "start",
        { STUB_START_FAIL: "@(api-*|old1)" },
        /did not start or did not pass the health check/,
      ],
      [
        "health",
        { STUB_HEALTHY: "0" },
        /did not start or did not pass the health check/,
      ],
      ["route", { STUB_RELOAD: "1" }, /route of api was not switched/],
    ]) {
      const result = runVps(t, udpArgs, {
        old: ["old1", "old2"],
        env: { STUB_START_FAIL: "old1", ...env },
      });
      assert.equal(result.status, 1, label);
      assert.match(
        result.stderr,
        /docker start failed for the previous container old1/,
        label,
      );
      const finalError = result.stderr.trimEnd().split("\n").at(-1);
      assert.match(finalError, reason, label);
      assert.match(finalError, /UDP recovery incomplete.+old1/, label);
      assert.doesNotMatch(
        result.stderr,
        /the previous containers were started again/,
        label,
      );
      assert.deepEqual(
        result.calls.slice(-2),
        ["docker start old1", "docker start old2"],
        label,
      );
    }
  },
);

test(
  "vps deploy cleans up an HTTP replacement on a pre-switch signal",
  {
    skip: skipVps,
  },
  async (t) => {
    for (const {
      name,
      signal = "SIGTERM",
      status = 143,
      args = httpArgs,
      launching = false,
      first = false,
      stopFails = false,
    } of [
      { name: "TERM during health" },
      { name: "INT during health", signal: "SIGINT", status: 130 },
      { name: "HUP during health", signal: "SIGHUP", status: 129 },
      { name: "TERM during launch", launching: true },
      { name: "first deployment", first: true },
      { name: "Accounts graceful stop", args: accountsArgs },
      { name: "Accounts rejected stop", args: accountsArgs, stopFails: true },
    ]) {
      await t.test(name, async (t) => {
        const service = args[0];
        const route = first ? undefined : "# old route\n";
        const state = first ? undefined : `${olderImage}\n`;
        const previous = first ? undefined : `${oldestImage}\n`;
        const setup = setupVps(t, args, {
          old: first ? [] : ["old1"],
          route,
          state,
          previous,
          stubs: { curl: blockingCurl },
        });
        const run = startVps(t, setup, args, {
          VPS_STOP_TIMEOUT: "75",
          STUB_BLOCK: launching ? "" : "1",
          STUB_BLOCK_ON: launching ? "run *" : "",
          STUB_STOP_FAIL: stopFails ? "accounts-api-*" : "",
        });
        await waitFor(
          () =>
            setup
              .calls()
              .some((call) =>
                call.startsWith(launching ? "docker run " : "curl "),
              ),
          launching ? "replacement launch" : "the replacement health check",
        );
        assert.equal(await run.child.kill(signal), true);
        writeFileSync(
          join(setup.dir, launching ? "release-docker" : "release"),
          "",
        );

        const result = await run.done;
        assert.equal(result.status, status, result.stderr);
        assert.match(
          result.stderr,
          new RegExp(`received ${signal} before the route`),
        );
        const calls = setup.calls();
        const replacement = calls
          .find((call) => call.startsWith("docker run "))
          .split(" ")[4];
        assert.ok(
          result.stderr.includes(`cleaning up the replacement ${replacement}`),
        );
        const changes = calls.filter((call) =>
          /^docker (exec|start|stop|rm) /.test(call),
        );
        if (service === "accounts-api") {
          const stop = `docker stop --time 75 ${replacement}`;
          if (stopFails) {
            assert.deepEqual(changes, [stop]);
            assert.ok(
              result.stderr.includes(
                `docker stop failed for the replacement ${replacement}`,
              ),
            );
          } else {
            assert.deepEqual(changes, [stop, `docker rm ${replacement}`]);
          }
        } else {
          assert.deepEqual(changes, [`docker rm --force ${replacement}`]);
        }
        assert.equal(setup.read(`caddy/sites/${service}.caddy`), route);
        assert.equal(setup.read(`state/${service}.current`), state);
        assert.equal(setup.read(`state/${service}.previous`), previous);
      });
    }
  },
);

test(
  "vps deploy removes only the UDP replacement on a signal during docker create",
  { skip: skipVps },
  async (t) => {
    const route = "# old route\n";
    const state = `${olderImage}\n`;
    const previous = `${oldestImage}\n`;
    for (const [signal, status] of [
      ["SIGTERM", 143],
      ["SIGINT", 130],
      ["SIGHUP", 129],
    ]) {
      await t.test(signal, async (t) => {
        const setup = setupVps(t, udpArgs, {
          old: ["old1"],
          route,
          state,
          previous,
        });
        const run = startVps(t, setup, udpArgs, {
          STUB_BLOCK_ON: "create *",
        });
        const created = join(setup.dir, "created-replacement");
        await waitFor(
          () => run.child.pid && existsSync(created),
          "creation of the UDP replacement",
        );
        const replacement = readFileSync(created, "utf8").trim();
        assert.match(replacement, /^api-/);
        assert.equal(await run.child.kill(signal), true);
        writeFileSync(join(setup.dir, "release-docker"), "");

        const result = await run.done;
        assert.equal(result.status, status, result.stderr);
        assert.match(
          result.stderr,
          new RegExp(`received ${signal} before the route`),
        );
        assert.deepEqual(
          setup
            .calls()
            .filter((call) => /^docker (exec|start|stop|rm) /.test(call)),
          [`docker rm --force ${replacement}`],
        );
        for (const [file, contents] of [
          ["caddy/sites/api.caddy", route],
          ["state/api.current", state],
          ["state/api.previous", previous],
        ]) {
          assert.deepEqual(
            readFileSync(join(setup.deployRoot, file)),
            Buffer.from(contents),
            file,
          );
        }
      });
    }
  },
);

// A signal that ends a deployment with UDP ports between the first stop and
// the route switch must leave the service as it was before the deployment.
// The `curl` stub blocks the health check (STUB_BLOCK) so that the signal
// arrives while the replacement waits for it; Bash runs its trap when that
// foreground command returns, so the test releases the check after the signal.
test(
  "vps deploy starts the old container again when a signal ends a replacement with UDP ports before the route switch",
  { skip: skipVps },
  async (t) => {
    const route = "# old route\n";
    for (const [signal, status] of [
      ["SIGTERM", 143],
      ["SIGINT", 130],
      ["SIGHUP", 129],
    ]) {
      const setup = setupVps(t, udpArgs, {
        old: ["old1", "old2"],
        route,
        state: `${olderImage}\n`,
        stubs: { curl: blockingCurl },
      });
      const run = startVps(t, setup, udpArgs, { STUB_BLOCK: "1" });
      await waitFor(
        () => setup.calls().some((call) => call.startsWith("curl")),
        `${signal}: the health check of the replacement`,
      );
      assert.equal(await run.child.kill(signal), true);
      writeFileSync(join(setup.dir, "release"), "");
      const result = await run.done;
      assert.equal(result.status, status, `${signal}: ${result.stderr}`);
      assert.match(
        result.stderr,
        new RegExp(`received ${signal} before the route`),
        signal,
      );
      const calls = setup.calls();
      assert.deepEqual(calls.slice(-3), [
        calls.at(-3),
        "docker start old1",
        "docker start old2",
      ]);
      assert.match(calls.at(-3), /^docker rm --force api-/, signal);
      assert.ok(!calls.some((call) => call.startsWith("docker exec")), signal);
      assert.equal(setup.read("caddy/sites/api.caddy"), route, signal);
      assert.equal(setup.read("state/api.current"), `${olderImage}\n`, signal);
    }
  },
);

test(
  "vps deploy names a previous container that does not start again after a signal",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, udpArgs, {
      old: ["old1", "old2"],
      stubs: { curl: blockingCurl },
    });
    const run = startVps(t, setup, udpArgs, {
      STUB_BLOCK: "1",
      STUB_START_FAIL: "old1",
    });
    await waitFor(
      () => setup.calls().some((call) => call.startsWith("curl")),
      "the health check of the replacement",
    );
    assert.equal(await run.child.kill("SIGTERM"), true);
    writeFileSync(join(setup.dir, "release"), "");
    const result = await run.done;
    assert.equal(result.status, 143, result.stderr);
    assert.match(
      result.stderr,
      /docker start failed for the previous container old1; old1 does not serve/,
    );
    assert.match(
      result.stderr.trimEnd().split("\n").at(-1),
      /UDP recovery incomplete.+old1/,
    );
    assert.deepEqual(setup.calls().slice(-2), [
      "docker start old1",
      "docker start old2",
    ]);
  },
);

// Holds the startup retry pause (`sleep 2`) until `<scratch>/release` exists or
// the health deadline kills it. Every other `sleep` runs as usual.
const blockingPause = `if [[ "$*" != 2 ]]; then command -p sleep "$@"; exit; fi
while [[ -d "$STUB_DIR" && ! -e "$STUB_DIR/release" ]]; do command -p sleep 0.05; done`;

test(
  "vps deploy reports on stderr a signal that arrives during the startup retry pause",
  { skip: skipVps },
  async (t) => {
    for (const {
      name,
      args = udpArgs,
      signal = "SIGTERM",
      status = 143,
      startFails = false,
      stopFails = false,
    } of [
      { name: "UDP TERM with a failed restart", startFails: true },
      {
        name: "UDP INT with a failed restart",
        signal: "SIGINT",
        status: 130,
        startFails: true,
      },
      {
        name: "UDP HUP with a failed restart",
        signal: "SIGHUP",
        status: 129,
        startFails: true,
      },
      { name: "UDP TERM with a successful restart" },
      { name: "HTTP TERM", args: httpArgs },
      {
        name: "Accounts TERM with a rejected stop",
        args: accountsArgs,
        stopFails: true,
      },
    ]) {
      await t.test(name, async (t) => {
        const setup = setupVps(t, args, {
          old: ["old1"],
          stubs: { sleep: blockingPause },
        });
        const run = startVps(t, setup, args, {
          // The health check fails at once, so the signal arrives in the
          // pause before the next attempt and not during a probe.
          STUB_HTTP_CODE: "503",
          // The deadline must not end the pause before the signal arrives.
          VPS_HEALTH_TIMEOUT: "30",
          STUB_START_FAIL: startFails ? "old1" : "",
          STUB_STOP_FAIL: stopFails ? "accounts-api-*" : "",
        });
        await waitFor(
          () => setup.calls().includes("sleep 2"),
          "the retry pause of the health check",
        );
        assert.equal(await run.child.kill(signal), true);
        writeFileSync(join(setup.dir, "release"), "");

        const result = await run.done;
        assert.equal(result.status, status, result.stderr);
        const replacement = setup
          .calls()
          .join("\n")
          .match(/^docker (?:run|create) .*?--name (\S+)/m)[1];
        const expected = [
          `::error::received ${signal} before the route of the service switched; cleaning up the replacement ${replacement}.`,
        ];
        if (stopFails) {
          expected.push(
            `::error::docker stop failed for the replacement ${replacement}; it was not removed.`,
          );
        }
        if (startFails) {
          expected.push(
            "::error::docker start failed for the previous container old1; old1 does not serve until it is started by hand.",
            "::error::UDP recovery incomplete. Failed to start previous containers: old1.",
          );
        }
        assert.deepEqual(result.stderr.trimEnd().split("\n"), expected);
        assert.ok(
          result.stdout.includes(`Last log lines of ${replacement}:`),
          result.stdout,
        );
        assert.equal(
          result.stdout.includes("Start the previous container old1 again"),
          args === udpArgs,
          result.stdout,
        );
      });
    }
  },
);

// Bash reports a command that the deadline kills as `Killed` on the stderr of
// the shell that waits for it. The retry pause must keep that notice out.
test(
  "vps deploy reports only the failed health check when the deadline ends the retry pause",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      old: ["old1"],
      stubs: { sleep: blockingPause },
      env: { STUB_HTTP_CODE: "503" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.ok(result.calls.includes("sleep 2"), result.calls.join("\n"));
    const replacement = result.calls
      .join("\n")
      .match(/^docker run .*?--name (\S+)/m)[1];
    assert.deepEqual(result.stderr.trimEnd().split("\n"), [
      `::error::${replacement} did not pass the health check within 3 seconds.`,
      `::error::${replacement} did not pass the health check; the previous container keeps serving.`,
    ]);
  },
);

test(
  "vps deploy keeps the replacement when a signal arrives during the route switch",
  { skip: skipVps },
  async (t) => {
    for (const delaySignal of [false, true]) {
      await t.test(
        delaySignal ? "delayed signal IPC" : "normal signal IPC",
        async (t) => {
          const route = "# old route\n";
          const setup = setupVps(t, udpArgs, {
            old: ["old1"],
            route,
            state: `${olderImage}\n`,
          });
          const release = join(setup.dir, "release-docker");
          let releasedBeforeDispatch;
          if (delaySignal) {
            const spawnChild = ChildProcess.prototype.spawn;
            t.mock.method(ChildProcess.prototype, "spawn", function (options) {
              const result = spawnChild.call(this, options);
              if (this.send) {
                const send = this.send;
                t.mock.method(this, "send", function (message, callback) {
                  if (message.type !== "signalCommand")
                    return send.call(this, message, callback);
                  // Simulate a queued IPC write before the owner can process it.
                  // The barrier must still be closed when we forward the request.
                  callback(null);
                  setImmediate(() => {
                    releasedBeforeDispatch = existsSync(release);
                    send.call(this, message, () => {});
                  });
                  return true;
                });
              }
              return result;
            });
          }
          const run = startVps(t, setup, udpArgs, {
            STUB_BLOCK_ON: "exec -i *",
          });
          await waitFor(
            () => setup.calls().some(isProxyLoad),
            "the proxy reload",
          );
          assert.equal(await run.child.kill("SIGTERM"), true);
          writeFileSync(release, "");
          const result = await run.done;
          assert.equal(result.status, 143, result.stderr);
          if (delaySignal) assert.equal(releasedBeforeDispatch, false);
          assert.match(
            result.stderr,
            /received SIGTERM during the route switch/,
          );
          const calls = setup.calls();
          // The route names the replacement, which stays; the previous containers
          // stay stopped and the state files name the replacement.
          assert.notEqual(setup.read("caddy/sites/api.caddy"), route);
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(setup.read("state/api.previous"), `${olderImage}\n`);
          assert.ok(
            !calls.some((call) => call.startsWith("docker rm --force")),
          );
          assert.ok(!calls.some((call) => call === "docker start old1"));
        },
      );
    }
  },
);

test(
  "vps deploy restores the previous containers when a signal arrives during a failed route switch",
  { skip: skipVps },
  async (t) => {
    const route = "# old route\n";
    const setup = setupVps(t, udpArgs, {
      old: ["old1"],
      route,
      state: `${olderImage}\n`,
    });
    const run = startVps(t, setup, udpArgs, {
      STUB_BLOCK_ON: "exec -i *",
      STUB_RELOAD: "1",
    });
    await waitFor(() => setup.calls().some(isProxyLoad), "the proxy reload");
    assert.equal(await run.child.kill("SIGTERM"), true);
    writeFileSync(join(setup.dir, "release-docker"), "");
    const result = await run.done;
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /previous containers were started again/);
    assert.equal(setup.calls().at(-1), "docker start old1");
    assert.equal(setup.read("caddy/sites/api.caddy"), route);
    assert.equal(setup.read("state/api.current"), `${olderImage}\n`);
  },
);

test(
  "vps deploy publishes the HTTP route and image state before honoring a signal",
  { skip: skipVps },
  async (t) => {
    const alias = `api-${vpsDeploymentUuid.replaceAll("-", "")}`;
    for (const phase of ["reload", "state publication"]) {
      for (const [signal, status] of [
        ["SIGTERM", 143],
        ["SIGINT", 130],
        ["SIGHUP", 129],
      ]) {
        await t.test(`${signal} during ${phase}`, async (t) => {
          const duringReload = phase === "reload";
          const setup = setupVps(t, httpArgs, {
            old: ["old1"],
            route: "# old route\n",
            state: `${olderImage}\n`,
            previous: `${oldestImage}\n`,
            stubs: duringReload
              ? {}
              : {
                  mv: `if [[ "\${@: -1}" == *.current ]]; then
  while [[ -d "$STUB_DIR" && ! -e "$STUB_DIR/release-state" ]]; do sleep 0.05; done
fi
exec /bin/mv "$@"`,
                },
          });
          const run = startVps(t, setup, httpArgs, {
            STUB_BLOCK_ON: duringReload ? "exec -i *" : "",
          });
          await waitFor(
            () =>
              setup
                .calls()
                .some((call) =>
                  duringReload
                    ? isProxyLoad(call)
                    : call.startsWith("mv ") &&
                      call.endsWith("/state/api.current"),
                ),
            phase,
          );
          assert.equal(setup.read("state/api.current"), `${olderImage}\n`);
          assert.equal(await run.child.kill(signal), true);
          writeFileSync(
            join(setup.dir, duringReload ? "release-docker" : "release-state"),
            "",
          );
          const result = await run.done;
          assert.equal(result.status, status, result.stderr);
          assert.match(result.stderr, new RegExp(`received ${signal}`));
          assert.match(
            result.stderr,
            /previous containers keep running.*cleanup was skipped/,
          );
          assert.ok(
            setup
              .read("caddy/sites/api.caddy")
              .includes(`reverse_proxy ${alias}:8080`),
          );
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(setup.read("state/api.previous"), `${olderImage}\n`);
          assert.ok(
            !setup
              .calls()
              .some((call) => /^docker (stop|start|rm|image) /.test(call)),
          );
        });
      }
    }
  },
);

test(
  "vps deploy finishes HTTP route failure handling before honoring a signal",
  { skip: skipVps },
  async (t) => {
    for (const route of ["# old route\n", undefined]) {
      await t.test(route ? "existing route" : "first deployment", async (t) => {
        const state = route ? `${olderImage}\n` : undefined;
        const previous = route ? `${oldestImage}\n` : undefined;
        const setup = setupVps(t, httpArgs, {
          old: route ? ["old1"] : [],
          route,
          state,
          previous,
        });
        const run = startVps(t, setup, httpArgs, {
          STUB_BLOCK_ON: "exec -i *",
          STUB_RELOAD: "1",
        });
        await waitFor(
          () => setup.calls().some(isProxyLoad),
          "the proxy reload",
        );
        assert.equal(await run.child.kill("SIGTERM"), true);
        writeFileSync(join(setup.dir, "release-docker"), "");
        const result = await run.done;
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, /the reverse proxy rejected the route/);
        assert.equal(setup.read("caddy/sites/api.caddy"), route);
        assert.equal(setup.read("state/api.current"), state);
        assert.equal(setup.read("state/api.previous"), previous);
        assert.match(setup.calls().at(-1), /^docker rm --force api-/);
        assert.ok(
          !setup.calls().some((call) => /^docker (stop|start) /.test(call)),
        );
      });
    }
  },
);

test(
  "vps deploy does not start the old container again when a signal arrives after the route switch",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, udpArgs, {
      old: ["old1"],
      state: `${olderImage}\n`,
    });
    // `docker rm old1` is the cleanup after the route switch.
    const run = startVps(t, setup, udpArgs, { STUB_BLOCK_ON: "rm old1" });
    await waitFor(
      () => setup.calls().some((call) => call === "docker rm old1"),
      "the cleanup of the previous container",
    );
    assert.equal(await run.child.kill("SIGTERM"), true);
    // Without a trap the signal ends the script at once, but the blocked stub
    // keeps the output pipes open, so the stub is released shortly after the
    // signal. A script that ignored the signal would then finish normally and
    // not end by the signal.
    await sleep(300);
    writeFileSync(join(setup.dir, "release-docker"), "");
    const result = await run.done;
    assert.equal(result.status, null);
    const calls = setup.calls();
    assert.ok(!calls.some((call) => call === "docker start old1"));
    assert.ok(!calls.some((call) => call.startsWith("docker rm --force")));
    assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
  },
);

const olderImage = `ghcr.io/delinoio/mono/api@sha256:${"0".repeat(64)}`;
const oldestImage = `ghcr.io/delinoio/mono/api@sha256:${"1".repeat(64)}`;

test(
  "vps deploy records the image and fails when the cleanup of an old container fails",
  { skip: skipVps },
  (t) => {
    const cases = [
      {
        name: "stop",
        env: { STUB_STOP_FAIL: "old1" },
        failed: "docker stop old1",
        message: /docker stop failed for the previous container old1/,
      },
      {
        name: "rm",
        env: { STUB_RM_FAIL: "old1" },
        failed: "docker rm old1",
        message: /docker rm failed for the previous container old1/,
      },
    ];
    for (const { name, env, failed, message } of cases) {
      const result = runVps(t, undefined, {
        old: ["old1", "old2"],
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
        env,
      });
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(result.stderr, message, name);
      assert.ok(result.stderr.includes(`(${failed})`), result.stderr);
      assert.match(
        result.stderr,
        /replacement api-\S+ already serves api/,
        name,
      );
      // The route serves the replacement, so the state names it, and the
      // image that served before it is the one to roll back to.
      assert.equal(result.read("state/api.current"), `${vpsImage}\n`, name);
      assert.equal(result.read("state/api.previous"), `${olderImage}\n`, name);
      assert.match(result.read("caddy/sites/api.caddy"), /reverse_proxy api-/);
      // The failure of one container does not skip the next one.
      assert.ok(
        result.calls.some((call) =>
          call.startsWith("docker stop --time 30 old2"),
        ),
        name,
      );
      assert.ok(
        result.calls.some((call) => call === "docker rm old2"),
        name,
      );
      assert.equal(
        result.calls.some((call) => call === "docker rm old1"),
        name === "rm",
        name,
      );
    }
  },
);

const imageCalls = (calls) =>
  calls.filter((call) => call.startsWith("docker image"));

test(
  "vps deploy removes the image of a removed old container after the removal",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, { old: ["old1"] });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    // The image is read before the container goes, removed after it, and the
    // prune of dangling images still runs last.
    assert.deepEqual(result.calls.slice(-5), [
      "docker inspect --format {{.Config.Image}} old1",
      "docker stop --time 30 old1",
      "docker rm old1",
      `docker image rm ${olderImage}`,
      "docker image prune --force",
    ]);
  },
);

test(
  "vps deploy removes no image when the old container ran the new image",
  { skip: skipVps },
  (t) => {
    // A retry of the same image after a failed cleanup.
    const result = runVps(t, undefined, {
      old: ["old1"],
      env: { STUB_OLD_IMAGES: `old1=${vpsImage}` },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(imageCalls(result.calls), ["docker image prune --force"]);
  },
);

test(
  "vps deploy removes each distinct old image once",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      old: ["old1", "old2", "old3"],
      env: {
        STUB_OLD_IMAGES: `old1=${olderImage} old2=${oldestImage} old3=${olderImage}`,
      },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    // old3 shares the image of old1, so the image goes after the last
    // container that used it, and only once.
    assert.deepEqual(imageCalls(result.calls), [
      `docker image rm ${olderImage}`,
      `docker image rm ${oldestImage}`,
      "docker image prune --force",
    ]);
    const lastRm = result.calls.lastIndexOf("docker rm old3");
    assert.ok(
      lastRm > 0 &&
        lastRm < result.calls.indexOf(`docker image rm ${olderImage}`),
    );
  },
);

test(
  "vps deploy still succeeds and prunes when the removal of an old image fails",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      old: ["old1"],
      state: `${olderImage}\n`,
      env: { STUB_IMAGE_RM_FAIL: olderImage },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.ok(
      result.stderr.includes(
        `docker image rm failed for the previous image ${olderImage}`,
      ),
      result.stderr,
    );
    assert.ok(!result.stderr.includes("::error::"), result.stderr);
    assert.equal(result.calls.at(-1), "docker image prune --force");
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
    assert.match(
      result.stdout,
      /api runs .* behind https:\/\/api\.example\.com/,
    );
  },
);

test(
  "vps deploy keeps the image of an old container that it could not remove or inspect",
  { skip: skipVps },
  (t) => {
    // old1 stays (its removal fails), so its image stays; old2 shares that
    // image. old3 has an unreadable image and old4 has its own image.
    const result = runVps(t, undefined, {
      old: ["old1", "old2", "old3", "old4"],
      env: {
        STUB_RM_FAIL: "old1",
        STUB_INSPECT_IMAGE_FAIL: "old3",
        STUB_OLD_IMAGES: `old1=${olderImage} old2=${olderImage} old4=${oldestImage}`,
      },
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stderr,
      /docker rm failed for the previous container old1/,
    );
    assert.match(
      result.stderr,
      /Could not read the image of the previous container old3/,
    );
    assert.deepEqual(imageCalls(result.calls), [
      `docker image rm ${oldestImage}`,
      "docker image prune --force",
    ]);
    assert.ok(result.calls.includes("docker rm old3"));
  },
);

test(
  "vps deploy removes the old image of a service with UDP ports",
  { skip: skipVps },
  (t) => {
    // The previous containers are already stopped when the cleanup starts.
    const result = runVps(t, udpArgs, { old: ["old1"] });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.deepEqual(imageCalls(result.calls), [
      `docker image rm ${olderImage}`,
      "docker image prune --force",
    ]);
    // `indexOf` returns -1 for a missing call, so require the container
    // removal to be present before comparing the order.
    const containerRm = result.calls.indexOf("docker rm old1");
    const imageRm = result.calls.indexOf(`docker image rm ${olderImage}`);
    assert.ok(
      containerRm >= 0 && imageRm > containerRm,
      result.calls.join("\n"),
    );
  },
);

test(
  "vps deploy keeps the previous image after an interrupted state write",
  { skip: skipVps },
  (t) => {
    // An interrupted earlier attempt left `current` empty or missing while
    // `previous` still names the image that served before it. Recording the
    // new image must not replace that rollback image with an empty file.
    for (const [name, state] of [
      ["empty current", ""],
      ["missing current", undefined],
    ]) {
      const result = runVps(t, undefined, {
        state,
        previous: `${olderImage}\n`,
      });
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      assert.equal(result.read("state/api.current"), `${vpsImage}\n`, name);
      assert.equal(result.read("state/api.previous"), `${olderImage}\n`, name);
      // The temporary files of the atomic writes do not stay behind.
      assert.deepEqual(
        readdirSync(join(result.deployRoot, "state"))
          .filter((file) => file !== "api.lock" && file !== ".proxy.lock")
          .sort(),
        ["api.current", "api.previous"],
        name,
      );
    }
  },
);

test(
  "vps deploy keeps the previous image when a retry finishes a failed cleanup",
  { skip: skipVps },
  (t) => {
    // The first attempt switched the route and recorded the image, but could
    // not stop the old container. The retry deploys the same image again.
    const result = runVps(t, undefined, {
      old: ["old1", "old2"],
      state: `${vpsImage}\n`,
      previous: `${olderImage}\n`,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(result.read("state/api.previous"), `${olderImage}\n`);
    for (const id of ["old1", "old2"]) {
      assert.ok(
        result.calls.some((call) => call === `docker stop --time 30 ${id}`),
        id,
      );
      assert.ok(
        result.calls.some((call) => call === `docker rm ${id}`),
        id,
      );
    }
  },
);

const envDigest = (content) =>
  createHash("sha256").update(content).digest("hex");
const snapshotEnv =
  "DATABASE_URL=postgres://u:secret-marker@db/app\nLOG_LEVEL=info\n";
const snapshotArgs = (content = snapshotEnv) => [
  ...httpArgs,
  `sha256:${envDigest(content)}`,
];

test(
  "vps deploy stores the env snapshot of the payload and records it with the image",
  { skip: skipVps },
  (t) => {
    const args = snapshotArgs();
    const hex = envDigest(snapshotEnv);
    const result = runVps(t, args, {
      old: ["old1"],
      envFile: null,
      state: `${olderImage}\n`,
      payload: snapshotEnv,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const snapshot = join(result.deployRoot, "env", "api", `${hex}.env`);
    assert.equal(readFileSync(snapshot, "utf8"), snapshotEnv);
    assert.equal(statSync(snapshot).mode & 0o777, 0o600);
    assert.equal(
      statSync(join(result.deployRoot, "env", "api")).mode & 0o777,
      0o700,
    );
    const run = result.calls.find((call) => call.startsWith("docker run"));
    assert.ok(run.includes(`--env-file ${snapshot} --env ADDR=:8080`), run);
    // The values reach Docker only through the snapshot file.
    assert.ok(
      !result.calls.some((call) => call.includes("secret-marker")),
      result.calls.join("\n"),
    );
    assert.ok(!(result.stdout + result.stderr).includes("secret-marker"));
    assert.equal(result.read("state/api.current"), `${vpsImage}\n${args[6]}\n`);
    assert.equal(result.read("state/api.previous"), `${olderImage}\n`);
    // No staging file stays behind.
    assert.deepEqual(readdirSync(join(result.deployRoot, "env", "api")), [
      `${hex}.env`,
    ]);
  },
);

test(
  "vps deploy rejects an env payload or argument before any docker command",
  { skip: skipVps },
  (t) => {
    const valid = snapshotArgs();
    for (const [name, args, payload, message] of [
      [
        "digest mismatch",
        valid,
        "LOG_LEVEL=debug\n",
        /env payload does not match the digest/,
      ],
      ["ADDR", snapshotArgs("ADDR=:1\n"), "ADDR=:1\n", /env payload sets ADDR/],
      [
        "name only",
        snapshotArgs("LOG_LEVEL\n"),
        "LOG_LEVEL\n",
        /line 1 that is not a NAME=value line/,
      ],
      [
        "comment",
        snapshotArgs("A=1\n# note\n"),
        "A=1\n# note\n",
        /line 2 that is not a NAME=value line/,
      ],
      [
        "carriage return",
        snapshotArgs("A=1\r\n"),
        "A=1\r\n",
        /line 1 that is not a NAME=value line/,
      ],
      [
        "NUL byte",
        snapshotArgs("A=1\0\nB=2\n"),
        "A=1\0\nB=2\n",
        /env payload contains a NUL byte/,
      ],
      // An empty payload is no payload, so the snapshot must exist already.
      ["empty", snapshotArgs(""), "", /does not exist; nothing was changed/],
      [
        "not a digest",
        [...httpArgs, "sha256:abc"],
        snapshotEnv,
        /is not a SHA-256 digest/,
      ],
      [
        "payload without digest",
        httpArgs,
        snapshotEnv,
        /needs the SHA-256 digest/,
      ],
    ]) {
      const result = runVps(t, args, {
        old: ["old1"],
        envFile: null,
        payload,
      });
      assert.equal(result.status, 1, name);
      assert.match(result.stderr, message, name);
      assert.deepEqual(result.calls, [""], name);
      assert.equal(result.read("state/api.current"), undefined, name);
      // A rejected payload leaves no snapshot and no staging file.
      const dir = join(result.deployRoot, "env", "api");
      assert.deepEqual(existsSync(dir) ? readdirSync(dir) : [], [], name);
      assert.ok(!result.stderr.includes("secret-marker"), name);
    }
  },
);

test(
  "vps deploy rolls back to a stored env snapshot without a payload",
  { skip: skipVps },
  (t) => {
    const args = snapshotArgs();
    const hex = envDigest(snapshotEnv);
    const result = runVps(t, args, {
      old: ["old1"],
      envFile: null,
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "env", "api"), { mode: 0o700 });
        writeFileSync(
          join(deployRoot, "env", "api", `${hex}.env`),
          snapshotEnv,
        );
      },
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const run = result.calls.find((call) => call.startsWith("docker run"));
    assert.ok(run.includes(`/env/api/${hex}.env --env ADDR=:8080`), run);

    const missing = runVps(t, args, { old: ["old1"], envFile: null });
    assert.equal(missing.status, 1);
    assert.match(
      missing.stderr,
      /env snapshot .* does not exist; nothing was changed/,
    );
    assert.deepEqual(missing.calls, [""]);

    const tampered = runVps(t, args, {
      old: ["old1"],
      envFile: null,
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "env", "api"), { mode: 0o700 });
        writeFileSync(
          join(deployRoot, "env", "api", `${hex}.env`),
          "LOG_LEVEL=debug\n",
        );
      },
    });
    assert.equal(tampered.status, 1);
    assert.match(tampered.stderr, /does not match the digest/);
    assert.deepEqual(tampered.calls, [""]);

    // A retained snapshot with a NUL byte has a matching digest, and still
    // fails before any docker command without printing a value.
    const nulContent = "SECRET=secret-marker\0\n";
    const nulArgs = snapshotArgs(nulContent);
    const nul = runVps(t, nulArgs, {
      old: ["old1"],
      envFile: null,
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "env", "api"), { mode: 0o700 });
        writeFileSync(
          join(deployRoot, "env", "api", `${envDigest(nulContent)}.env`),
          nulContent,
        );
      },
    });
    assert.equal(nul.status, 1);
    assert.match(nul.stderr, /env snapshot .* contains a NUL byte/);
    assert.ok(!nul.stderr.includes("secret-marker"));
    assert.deepEqual(nul.calls, [""]);
  },
);

test(
  "vps deploy treats a new env snapshot with the same image as a new deployment",
  { skip: skipVps },
  (t) => {
    const earlier = `sha256:${"a".repeat(64)}`;
    const args = snapshotArgs();
    // The same image with another env snapshot: the earlier deployment
    // becomes the rollback target.
    const rotated = runVps(t, args, {
      envFile: null,
      state: `${vpsImage}\n${earlier}\n`,
      previous: `${olderImage}\n`,
      payload: snapshotEnv,
    });
    assert.equal(rotated.status, 0, rotated.stderr);
    assert.equal(
      rotated.read("state/api.current"),
      `${vpsImage}\n${args[6]}\n`,
    );
    assert.equal(
      rotated.read("state/api.previous"),
      `${vpsImage}\n${earlier}\n`,
    );
    // A retry of the same image and env snapshot keeps the rollback target.
    const retry = runVps(t, args, {
      envFile: null,
      state: `${vpsImage}\n${args[6]}\n`,
      previous: `${olderImage}\n`,
      payload: snapshotEnv,
    });
    assert.equal(retry.status, 0, retry.stderr);
    assert.equal(retry.read("state/api.current"), `${vpsImage}\n${args[6]}\n`);
    assert.equal(retry.read("state/api.previous"), `${olderImage}\n`);
    // A deployment with the hand-kept env file records only the image.
    const legacy = runVps(t, undefined, {
      state: `${vpsImage}\n${args[6]}\n`,
    });
    assert.equal(legacy.status, 0, legacy.stderr);
    assert.equal(legacy.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(
      legacy.read("state/api.previous"),
      `${vpsImage}\n${args[6]}\n`,
    );
  },
);

// A service snapshot directory that an earlier run or a maintainer left with a
// wider mode than a new one.
const wideSnapshotDir = (hex, content) => (deployRoot) => {
  const dir = join(deployRoot, "env", "api");
  mkdirSync(dir);
  chmodSync(dir, 0o755);
  if (content !== undefined) {
    writeFileSync(join(dir, `${hex}.env`), content);
  }
};

test(
  "vps deploy and rollback restrict an existing env snapshot directory",
  { skip: skipVps },
  (t) => {
    const hex = envDigest(snapshotEnv);
    for (const [name, payload, stored] of [
      ["deployment", snapshotEnv, undefined],
      ["rollback", undefined, snapshotEnv],
    ]) {
      const result = runVps(t, snapshotArgs(), {
        old: ["old1"],
        envFile: null,
        payload,
        prepare: wideSnapshotDir(hex, stored),
      });
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      const dir = join(result.deployRoot, "env", "api");
      assert.equal(statSync(dir).mode & 0o777, 0o700, name);
      assert.equal(statSync(join(dir, `${hex}.env`)).mode & 0o777, 0o600, name);
    }
  },
);

test(
  "vps deploy fails when it cannot restrict the env snapshot directory",
  { skip: skipVps },
  (t) => {
    const hex = envDigest(snapshotEnv);
    const result = runVps(t, snapshotArgs(), {
      old: ["old1"],
      envFile: null,
      payload: snapshotEnv,
      prepare: wideSnapshotDir(hex),
      stubs: { chmod: '[[ "$1" != 0700 ]] || exit 1\nexec /bin/chmod "$@"' },
    });
    assert.equal(result.status, 1, result.stdout);
    assert.match(
      result.stderr,
      /could not restrict the access to .*env\/api; nothing was changed/,
    );
    assert.ok(
      !result.calls.some((call) => call.startsWith("docker")),
      result.calls.join("\n"),
    );
    assert.deepEqual(readdirSync(join(result.deployRoot, "env", "api")), []);
    assert.equal(result.read("state/api.current"), undefined);
  },
);

test(
  "vps deploy deletes the env snapshots that the state files no longer name",
  { skip: skipVps },
  (t) => {
    const hex = (c) => c.repeat(64);
    const args = snapshotArgs();
    const result = runVps(t, args, {
      envFile: null,
      state: `${vpsImage}\nsha256:${hex("a")}\n`,
      previous: `${olderImage}\nsha256:${hex("b")}\n`,
      payload: snapshotEnv,
      prepare: (deployRoot) => {
        const dir = join(deployRoot, "env", "api");
        mkdirSync(dir, { mode: 0o700 });
        for (const name of [
          `${hex("a")}.env`,
          `${hex("b")}.env`,
          `${hex("c")}.env`,
          ".0190a1b2c3d47e5f8a9b0c1d2e3f4a5c.env.new",
        ]) {
          writeFileSync(join(dir, name), "A=1\n");
        }
        // Other services keep their snapshots.
        mkdirSync(join(deployRoot, "env", "worker"), { mode: 0o700 });
        writeFileSync(
          join(deployRoot, "env", "worker", `${hex("c")}.env`),
          "A=1\n",
        );
      },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(
      readdirSync(join(result.deployRoot, "env", "api")).sort(),
      [`${envDigest(snapshotEnv)}.env`, `${hex("a")}.env`].sort(),
    );
    assert.deepEqual(readdirSync(join(result.deployRoot, "env", "worker")), [
      `${hex("c")}.env`,
    ]);
  },
);

test(
  "vps deploy keeps every env snapshot when the replacement does not take over",
  { skip: skipVps },
  (t) => {
    const args = snapshotArgs();
    const earlier = `sha256:${"a".repeat(64)}`;
    const result = runVps(t, args, {
      old: ["old1"],
      envFile: null,
      state: `${vpsImage}\n${earlier}\n`,
      payload: snapshotEnv,
      env: { STUB_HEALTHY: "0" },
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "env", "api"), { mode: 0o700 });
        writeFileSync(
          join(deployRoot, "env", "api", `${"a".repeat(64)}.env`),
          "A=1\n",
        );
      },
    });
    assert.equal(result.status, 1);
    assert.equal(result.read("state/api.current"), `${vpsImage}\n${earlier}\n`);
    assert.deepEqual(
      readdirSync(join(result.deployRoot, "env", "api")).sort(),
      [`${envDigest(snapshotEnv)}.env`, `${"a".repeat(64)}.env`].sort(),
    );
  },
);

test(
  "vps deploy keeps both state files when the health check or the proxy reload fails",
  { skip: skipVps },
  (t) => {
    for (const env of [{ STUB_HEALTHY: "0" }, { STUB_RELOAD: "1" }]) {
      const result = runVps(t, undefined, {
        old: ["old1"],
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
        env,
      });
      const label = JSON.stringify(env);
      assert.equal(result.status, 1, label);
      assert.equal(result.read("state/api.current"), `${olderImage}\n`, label);
      assert.equal(
        result.read("state/api.previous"),
        `${oldestImage}\n`,
        label,
      );
      assert.ok(!result.calls.some((call) => call.startsWith("docker stop")));
    }
  },
);

test(
  "vps deploy sends no load request when the replacement fails the final health check after route preparation",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      old: ["old1"],
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
      route: oldApiRoute,
      env: { STUB_UNHEALTHY_AFTER_ADAPT: "1" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /did not pass the final health check before the route load; no load request was sent for api/,
    );
    assert.match(
      result.stderr,
      /the route of api was not switched; the previous container keeps serving/,
    );
    const calls = result.calls;
    assert.ok(
      calls.some((call) => call.includes("caddy adapt")),
      calls.join("\n"),
    );
    assert.ok(!calls.some(isProxyLoad), calls.join("\n"));
    assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute);
    assert.equal(result.read("state/api.current"), `${olderImage}\n`);
    assert.equal(result.read("state/api.previous"), `${oldestImage}\n`);
    // The replacement is discarded and the predecessor is neither stopped nor removed.
    assertOnlyReplacementCleanup(calls, ["old1"]);
  },
);

test(
  "vps deploy fails before it starts a container when the container list cannot be read",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      old: ["old1"],
      env: { STUB_PS_EXIT: "1" },
    });
    assert.equal(result.status, 1);
    assert.match(
      result.stderr,
      /::error::could not list the existing containers/,
    );
    assert.deepEqual(commands(result.calls), ["docker pull", "docker ps"]);
  },
);

test(
  "vps deploy removes an unhealthy container and keeps the old one",
  { skip: skipVps },
  (t) => {
    for (const env of [{ STUB_HEALTHY: "0" }, { STUB_STATUS: "exited" }]) {
      const result = runVps(t, undefined, { old: ["old1"], env });
      const label = JSON.stringify(env);
      assert.equal(result.status, 1, label);
      assert.match(result.stderr, /did not pass the health check/, label);
      assert.match(result.stdout, /server log line/, label);
      assert.ok(
        result.calls.some((call) => call.startsWith("docker rm --force api-")),
        label,
      );
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker stop")),
        label,
      );
      assert.equal(result.read("caddy/sites/api.caddy"), undefined, label);
      assert.equal(result.read("state/api.current"), undefined, label);
      // The route is not written, so the live route still targets only the
      // current container.
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker exec")),
        label,
      );
    }
  },
);

test(
  "vps deploy preserves the start failure and serving state when replacement cleanup fails",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    const options = {
      old: ["old1"],
      route,
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
    };
    for (const [label, env] of [
      ["cleanup succeeds", {}],
      ["log read fails", { STUB_LOGS: "1" }],
      ["forced removal fails", { STUB_FORCE_RM_FAIL: "api-*" }],
    ]) {
      const result = runVps(t, undefined, {
        ...options,
        env: { STUB_RUN_EXIT: "125", ...env },
      });
      assert.equal(result.status, 1, `${label}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /::error::api-\d{14}-e{12}-[0-9a-f]{32} did not start; the previous container keeps serving\./,
        label,
      );
      // Docker's own diagnostic stays visible.
      assert.match(result.stderr, /OCI runtime create failed/, label);
      assert.deepEqual(
        commands(result.calls),
        [
          "docker pull",
          "docker ps",
          "docker ps",
          "docker network",
          "docker run",
          "docker logs",
          "docker rm",
        ],
        label,
      );
      const replacement = result.calls[4].match(/--name (api-\S+)/)[1];
      assert.equal(
        result.calls[5],
        `docker logs --tail 200 ${replacement}`,
        label,
      );
      assert.equal(result.calls[6], `docker rm --force ${replacement}`, label);
      assert.match(result.stdout, /server log line/, label);
      if (env.STUB_LOGS) {
        assert.ok(
          result.stdout.includes(`docker: log read failed for ${replacement}`),
          label,
        );
      } else {
        assert.doesNotMatch(result.stdout, /docker: log read failed/, label);
      }
      if (env.STUB_FORCE_RM_FAIL) {
        assert.ok(
          result.stderr.includes(
            `docker: forced removal failed for ${replacement}`,
          ),
          label,
        );
      } else {
        assert.doesNotMatch(
          result.stderr,
          /docker: forced removal failed/,
          label,
        );
      }
      assert.equal(result.read("caddy/sites/api.caddy"), route, label);
      assert.equal(result.read("state/api.current"), `${olderImage}\n`, label);
      assert.equal(
        result.read("state/api.previous"),
        `${oldestImage}\n`,
        label,
      );
    }
  },
);

test(
  "vps deploy removes the replacement and stops nothing when docker create fails",
  { skip: skipVps },
  (t) => {
    const route = "# old route\n";
    const result = runVps(t, udpArgs, {
      old: ["old1"],
      route,
      state: `${olderImage}\n`,
      env: { STUB_CREATE_EXIT: "125" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /::error::api-\d{14}-e{12}-[0-9a-f]{32} was not created; the previous containers keep serving\./,
    );
    assert.deepEqual(commands(result.calls), [
      "docker pull",
      "docker ps",
      "docker ps",
      "docker network",
      "docker ps",
      "docker create",
      "docker logs",
      "docker rm",
    ]);
    assert.match(result.calls.at(-1), /^docker rm --force api-/);
    assert.equal(result.read("caddy/sites/api.caddy"), route);
    assert.equal(result.read("state/api.current"), `${olderImage}\n`);
  },
);

test(
  "vps deploy validates the decimal health timeout before the UDP handoff",
  { skip: skipVps },
  (t) => {
    const options = {
      old: ["old1"],
      route: "# old route\n",
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
    };
    for (const timeout of [
      "-1",
      "+8",
      "8.5",
      " 8",
      "1+2",
      "9223372037",
      "999999999999999999999999",
    ]) {
      const result = runVps(t, udpArgs, {
        ...options,
        env: { VPS_HEALTH_TIMEOUT: timeout },
      });
      assert.equal(result.status, 1, timeout);
      assert.match(
        result.stderr,
        /VPS_HEALTH_TIMEOUT must be a whole number of seconds/,
        timeout,
      );
      assert.deepEqual(result.calls, [""], timeout);
      assert.equal(
        result.read("caddy/sites/api.caddy"),
        options.route,
        timeout,
      );
      assert.equal(result.read("state/api.current"), options.state, timeout);
      assert.equal(
        result.read("state/api.previous"),
        options.previous,
        timeout,
      );
    }

    const zero = runVps(t, udpArgs, {
      ...options,
      env: { VPS_HEALTH_TIMEOUT: "000" },
    });
    assert.equal(zero.status, 1);
    assert.match(zero.stderr, /did not pass the health check within 0 seconds/);
    assert.ok(!zero.calls.some((call) => call.startsWith("docker inspect")));
    assert.match(zero.calls.at(-2), /^docker rm --force api-/);
    assert.equal(zero.calls.at(-1), "docker start old1");

    for (const [timeout, seconds] of [
      ["08", 8],
      ["09", 9],
      ["010", 10],
      [undefined, 120],
      ["", 120],
    ]) {
      const result = runVps(t, udpArgs, {
        ...options,
        env: { VPS_HEALTH_TIMEOUT: timeout, STUB_STATUS: "exited" },
        // A fixture clock that no stub advances keeps the whole deadline for
        // the first inspection, so its budget does not depend on how slowly
        // the host starts the stubs.
        clock: 500000,
        stubs: { timeout: 'shift 2; exec "$@"' },
      });
      assert.equal(result.status, 1, timeout);
      assert.match(result.stderr, /is exited, not running/, timeout);
      const limit = result.calls.find((call) => call.startsWith("timeout "));
      assert.match(
        limit,
        new RegExp(`^timeout --signal=KILL ${seconds}\\.00s docker inspect `),
        timeout,
      );
      assert.ok(!result.calls.some((call) => call.startsWith("curl")));
      assert.match(result.calls.at(-2), /^docker rm --force api-/, timeout);
      assert.equal(result.calls.at(-1), "docker start old1", timeout);
    }
  },
);

test(
  "vps deploy preserves the serving route and image state when a probe outlives the deadline",
  { skip: skipVps },
  (t) => {
    for (const args of [httpArgs, udpArgs]) {
      const route = "# old route\n";
      const current = `${olderImage}\n`;
      const previous = `${oldestImage}\n`;
      const result = runVps(t, args, {
        old: ["old1"],
        route,
        state: current,
        previous,
        env: { VPS_HEALTH_TIMEOUT: "1" },
        stubs: { curl: "trap '' TERM; sleep 2; printf 200" },
        watchdog: 3000,
      });
      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /did not pass the health check within 1 seconds/,
      );
      assert.ok(result.calls.some((call) => call.startsWith("curl")));
      assert.ok(result.elapsedMs < 1800, `took ${result.elapsedMs} ms`);
      assert.ok(!result.calls.some((call) => call.startsWith("docker exec")));
      assert.equal(result.read("caddy/sites/api.caddy"), route);
      assert.equal(result.read("state/api.current"), current);
      assert.equal(result.read("state/api.previous"), previous);
      if (args === udpArgs) {
        assert.ok(result.calls.includes("docker stop --time 30 old1"));
        assert.match(result.calls.at(-2), /^docker rm --force api-/);
        assert.equal(result.calls.at(-1), "docker start old1");
      } else {
        assert.match(result.calls.at(-1), /^docker rm --force api-/);
        assert.ok(!result.calls.some((call) => call.startsWith("docker stop")));
      }
    }
  },
);

test(
  "vps deploy bounds both inspections and the retry pause by the remaining health budget",
  { skip: skipVps },
  (t) => {
    for (const env of [
      { STUB_BLOCK_ON: "inspect*State.Status*" },
      { STUB_BLOCK_ON: "inspect*NetworkSettings*" },
      { STUB_HTTP_CODE: "503" },
    ]) {
      const result = runVps(t, undefined, {
        env: {
          VPS_HEALTH_TIMEOUT: "1",
          STUB_BLOCK_IGNORES_TERM: "1",
          ...env,
        },
        watchdog: 2600,
      });
      const label = JSON.stringify(env);
      assert.equal(
        result.status,
        1,
        `${label} ${result.error ?? result.stderr}`,
      );
      assert.match(
        result.stderr,
        /did not pass the health check within 1 seconds/,
        label,
      );
      assert.ok(
        result.elapsedMs < 2000,
        `${label} took ${result.elapsedMs} ms`,
      );
      assert.equal(
        result.calls.filter((call) => call.startsWith("curl")).length,
        env.STUB_BLOCK_ON ? 0 : 1,
        label,
      );
    }
  },
);

test(
  "vps deploy shares the deadline across a slow inspection and probe",
  { skip: skipVps },
  (t) => {
    // A fixture clock replaces /proc/uptime, and the timeout stub passes the
    // command through without sleeping, so the logged budgets are exact.
    const result = runVps(t, undefined, {
      clock: 500000,
      env: {
        VPS_HEALTH_TIMEOUT: "1",
        STUB_STATUS_ADVANCE_CS: "60",
        STUB_ADDRESS_ADVANCE_CS: "5",
      },
      stubs: {
        timeout: 'shift 2; exec "$@"',
        // Finishes at the deadline: the 2xx must not count.
        curl: 'advance-clock 35; : > "$STUB_DIR/curl-completed"; printf 204',
      },
      watchdog: 2600,
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /did not pass the health check within 1 seconds/,
    );
    const budgets = result.calls
      .map((call) =>
        call.match(/^timeout --signal=KILL ([0-9.]+s) (docker inspect|curl)/),
      )
      .filter(Boolean)
      .map((match) => `${match[2]} ${match[1]}`);
    assert.deepEqual(budgets, [
      "docker inspect 1.00s",
      "docker inspect 0.40s",
      "curl 0.35s",
    ]);
    assert.ok(existsSync(join(result.dir, "curl-completed")));
    assert.ok(result.elapsedMs < 2000, `took ${result.elapsedMs} ms`);
    assert.ok(!result.calls.some((call) => call.startsWith("docker exec")));
  },
);

test(
  "vps deploy accepts a 2xx response only before the deadline",
  { skip: skipVps },
  (t) => {
    // The health budget is 100 centiseconds and curl finishes after `cs`.
    for (const [cs, accepted] of [
      [99, true],
      [100, false],
      [101, false],
    ]) {
      const label = `curl finishing after ${cs} cs`;
      const result = runVps(t, undefined, {
        clock: 500000,
        env: { VPS_HEALTH_TIMEOUT: "1" },
        stubs: {
          // Simulate the command returning before its timer is handled.
          timeout: 'shift 2; exec "$@"',
          curl: `advance-clock ${cs}; : > "$STUB_DIR/curl-completed"; printf 200`,
        },
        watchdog: 2600,
      });
      assert.ok(
        existsSync(join(result.dir, "curl-completed")),
        `${label}: curl did not complete`,
      );
      assert.ok(
        result.calls.some((call) => call.startsWith("curl")),
        label,
      );
      assert.equal(
        result.status,
        accepted ? 0 : 1,
        `${label} ${result.stdout}${result.stderr}`,
      );
      if (accepted) {
        assert.match(result.stdout, /passed the health check/, label);
        continue;
      }
      assert.match(
        result.stderr,
        /did not pass the health check within 1 seconds/,
        label,
      );
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker exec")),
        label,
      );
    }
  },
);

test("vps deploy accepts only a 2xx health status", { skip: skipVps }, (t) => {
  for (const code of ["200", "204"]) {
    const result = runVps(t, undefined, {
      old: ["old1"],
      env: { STUB_HTTP_CODE: code, VPS_HEALTH_TIMEOUT: "7" },
      stubs: {
        timeout: 'exec "$(PATH="${PATH#*:}" command -v timeout)" "$@"',
      },
    });
    assert.equal(result.status, 0, code + result.stdout + result.stderr);
    assert.ok(result.calls.some((call) => call.startsWith("docker stop")));
    assert.ok(
      result.calls.some((call) =>
        call.startsWith("timeout --signal=KILL 5.00s curl "),
      ),
    );
  }
  for (const code of ["302", "307", "404", "500", "000"]) {
    const result = runVps(t, undefined, {
      old: ["old1"],
      env: { STUB_HTTP_CODE: code },
    });
    assert.equal(result.status, 1, code);
    assert.match(result.stderr, /did not pass the health check/, code);
    assert.ok(
      result.calls.some((call) => call.startsWith("docker rm --force api-")),
      code,
    );
    assert.ok(
      !result.calls.some((call) => call.startsWith("docker stop")),
      code,
    );
    assert.equal(result.read("caddy/sites/api.caddy"), undefined, code);
    assert.equal(result.read("state/api.current"), undefined, code);
  }
});

const skipRealCurlVps =
  skipVps ||
  (spawnSync("curl", ["--version"]).status !== 0 && "curl is not installed");

test(
  "vps deploy probes the replacement directly despite HTTP proxy settings",
  { skip: skipRealCurlVps },
  async (t) => {
    for (const [name, response, noProxy] of [
      ["200 with an empty bypass list", 200, ""],
      ["200 with a nonmatching bypass list", 200, "example.invalid"],
      ["503", 503, ""],
      ["transport failure", null, ""],
    ]) {
      await t.test(name, { timeout: 10000 }, async (t) => {
        const requests = [];
        const proxyRequests = [];
        const origin = createServer((req, res) => {
          requests.push(`${req.method} ${req.url}`);
          if (response === null) {
            req.socket.destroy();
            return;
          }
          res.writeHead(response).end();
        });
        const proxy = createServer((req, res) => {
          proxyRequests.push(req.url);
          res.writeHead(502).end();
        });
        for (const server of [origin, proxy]) {
          server.listen(0, "127.0.0.1");
          t.after(() => new Promise((resolve) => server.close(resolve)));
          await once(server, "listening");
        }

        const args = [...httpArgs];
        args[2] = String(origin.address().port);
        const route = "# old route\n";
        const current = `${olderImage}\n`;
        const previous = `${oldestImage}\n`;
        const setup = setupVps(t, args, {
          old: ["old1"],
          route,
          state: current,
          previous,
          stubs: {
            curl: 'exec "$(PATH="${PATH#*:}" command -v curl)" --disable "$@"',
          },
        });
        const result = await startVps(t, setup, args, {
          STUB_ADDRESS: "127.0.0.1",
          http_proxy: `http://127.0.0.1:${proxy.address().port}`,
          NO_PROXY: noProxy,
          no_proxy: noProxy,
        }).done;

        assert.deepEqual(proxyRequests, [], "the proxy must receive no probes");
        assert.ok(requests.length > 0, "the origin must receive a probe");
        assert.ok(requests.every((request) => request === "GET /healthz"));
        if (response === 200) {
          assert.equal(result.status, 0, result.stdout + result.stderr);
          assert.match(
            setup.read("caddy/sites/api.caddy"),
            /reverse_proxy api-/,
          );
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(setup.read("state/api.previous"), current);
        } else {
          assert.equal(result.status, 1, result.stdout + result.stderr);
          assert.match(
            result.stderr,
            /did not pass the health check within 3 seconds/,
          );
          assert.ok(
            !setup.calls().some((call) => call.startsWith("docker exec")),
          );
          assert.equal(setup.read("caddy/sites/api.caddy"), route);
          assert.equal(setup.read("state/api.current"), current);
          assert.equal(setup.read("state/api.previous"), previous);
        }
      });
    }
  },
);

test(
  "vps deploy ignores curl defaults when probing replacement health",
  { skip: skipRealCurlVps },
  async (t) => {
    const curlHome = scratch(t);
    writeFileSync(join(curlHome, ".curlrc"), "location\n");

    for (const [name, redirect] of [
      ["persistent 302", true],
      ["direct 204", false],
    ]) {
      await t.test(name, { timeout: 10000 }, async (t) => {
        const requests = [];
        const origin = createServer((req, res) => {
          requests.push(`${req.method} ${req.url}`);
          if (redirect && req.url === "/healthz") {
            res.writeHead(302, { Location: "/redirect-target" }).end();
          } else {
            res.writeHead(204).end();
          }
        });
        origin.listen(0, "127.0.0.1");
        t.after(() => new Promise((resolve) => origin.close(resolve)));
        await once(origin, "listening");

        const port = origin.address().port;
        const args = [...httpArgs];
        args[2] = String(port);
        const current = `${olderImage}\n`;
        const previous = `${oldestImage}\n`;
        const setup = setupVps(t, args, {
          old: ["old1"],
          route: oldApiRoute,
          state: current,
          previous,
          stubs: {
            curl: 'exec "$(PATH="${PATH#*:}" command -v curl)" "$@"',
          },
        });
        const result = await startVps(t, setup, args, {
          CURL_HOME: curlHome,
          VPS_HEALTH_TIMEOUT: "4",
          STUB_ADDRESS: "127.0.0.1",
        }).done;
        const calls = setup.calls();
        const route = setup.read("caddy/sites/api.caddy");
        const output = result.stdout + result.stderr;

        assert.ok(requests.length >= 2, `Expected repeated probes: ${output}`);
        assert.ok(
          requests.every((request) => request === "GET /healthz"),
          JSON.stringify(requests),
        );
        if (redirect) {
          assert.equal(result.status, 1, output);
          assert.match(
            result.stderr,
            /did not pass the health check within 4 seconds/,
          );
          assert.equal(route, oldApiRoute);
          assert.equal(setup.read("state/api.current"), current);
          assert.equal(setup.read("state/api.previous"), previous);
          assert.ok(!calls.some((call) => call.startsWith("docker exec")));
          assert.ok(!calls.includes("docker stop --time 30 old1"));
          assert.ok(!calls.includes("docker rm old1"));
          assert.match(calls.at(-1), /^docker rm --force api-/);
        } else {
          assert.equal(result.status, 0, output);
          assert.equal(
            route?.match(/reverse_proxy (\S+)/)?.[1],
            `api-${vpsDeploymentUuid.replaceAll("-", "")}:${port}`,
          );
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(setup.read("state/api.previous"), current);
          assert.ok(calls.some(isProxyLoad));
          assert.ok(calls.includes("docker rm old1"));
        }
      });
    }
  },
);

test(
  "vps deploy restores the route when the proxy rejects it",
  { skip: skipVps },
  (t) => {
    const previous = "# old route\nold.example.com {\n}\n";
    const result = runVps(t, undefined, {
      old: ["old1"],
      route: previous,
      env: { STUB_RELOAD: "1" },
    });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /proxy rejected the route/);
    assert.ok(result.calls.some(isProxyLoad), result.stderr);
    assert.match(result.stderr, /route of api was not switched/);
    assert.equal(result.read("caddy/sites/api.caddy"), previous);
    assert.equal(result.read("caddy/sites/api.caddy.new"), undefined);
    assert.ok(
      result.calls.some((call) => call.startsWith("docker rm --force api-")),
    );
    assert.ok(!result.calls.some((call) => call.startsWith("docker stop")));
    // Without a previous route, the new route file is removed.
    const first = runVps(t, undefined, { env: { STUB_RELOAD: "1" } });
    assert.equal(first.status, 1);
    assert.equal(first.read("caddy/sites/api.caddy"), undefined);
  },
);

const oldApiRoute = "api.example.com {\n\treverse_proxy api-old:8080\n}\n";
const expectedApiDial = `api-${vpsDeploymentUuid.replaceAll("-", "")}:8080`;

test(
  "vps deploy retries a stale Docker inventory only for vanished unrelated attachments",
  { skip: skipVps },
  async (t) => {
    for (const scenario of [
      {
        name: "alias check retries",
        lists: ["old1 vanished", "old1", "old1"],
        listCount: 3,
      },
      {
        name: "live route lookup retries",
        lists: ["old1", "old1 vanished", "old1"],
        listCount: 3,
      },
      {
        name: "the fresh alias inventory still finds a collision",
        lists: ["old1 vanished", "old1 collision"],
        listCount: 2,
        error: /network alias .* is already in use/,
      },
      {
        name: "the fresh route inventory lacks a verified owner",
        lists: ["old1", "old1 vanished", "old1"],
        listCount: 3,
        oldAlias: "some-other-upstream",
        error: /could not verify the live deployment/,
      },
      {
        name: "a missing attachment still appears in the new listing",
        lists: ["old1 vanished", "old1 vanished"],
        listCount: 2,
        error: /could not inspect containers on network/,
      },
      {
        name: "a second disappearance exceeds the retry budget",
        lists: ["old1", "old1 vanished", "old1 another", "old1"],
        missing: "vanished another",
        listCount: 3,
        error: /could not verify the live deployment/,
      },
      {
        name: "a missing service container also matches the abbreviated ID",
        lists: ["old1234", "old1"],
        missing: "old1234",
        listCount: 1,
        error: /could not inspect containers on network/,
      },
      {
        name: "another Docker error occurs alongside an unrelated disappearance",
        lists: ["old1", "old1 vanished denied", "old1"],
        denied: "denied",
        listCount: 2,
        error: /could not verify the live deployment/,
      },
    ]) {
      await t.test(scenario.name, () => {
        const current = `${olderImage}\n`;
        const previous = `${oldestImage}\n`;
        const setup = setupVps(t, httpArgs, {
          old: ["old1"],
          oldAlias: scenario.oldAlias,
          route: oldApiRoute,
          state: current,
          previous,
        });
        writeFileSync(
          join(setup.dir, "container-collision.json"),
          JSON.stringify({
            Id: "collision",
            Name: "/unrelated-container",
            NetworkSettings: {
              Networks: {
                delino: { Aliases: [expectedApiDial.split(":")[0]] },
              },
            },
          }),
        );
        const result = executeVps(setup, httpArgs, {
          STUB_NETWORK_LISTS: scenario.lists.join("\n"),
          STUB_INSPECT_MISSING_IDS: scenario.missing ?? "vanished",
          STUB_INSPECT_DENIED_IDS: scenario.denied,
        });
        assert.equal(
          result.calls.filter((call) =>
            call.startsWith("docker network inspect "),
          ).length,
          scenario.listCount,
          result.stderr,
        );
        if (scenario.error) {
          assert.equal(result.status, 1, result.stderr);
          assert.match(result.stderr, scenario.error);
          assert.ok(!result.calls.some(isProxyLoad));
          assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute);
          assert.equal(result.read("state/api.current"), current);
          assert.equal(result.read("state/api.previous"), previous);
          return;
        }
        assert.equal(result.status, 0, result.stderr);
        assert.ok(result.calls.some(isProxyLoad));
        assert.equal(activeDial(setup.dir), expectedApiDial);
        assert.equal(result.read("state/api.previous"), current);
      });
    }
  },
);
const activeRoute = (dir, hostname) =>
  JSON.parse(
    readFileSync(join(dir, "active-caddy.json"), "utf8"),
  ).apps?.http.servers.srv0.routes.find((route) =>
    route.match[0].host.includes(hostname),
  );
const activeDial = (dir, hostname = "api.example.com") =>
  activeRoute(dir, hostname)?.handle[0].routes[0].handle[0].upstreams[0].dial;

const relayArgs = [
  "api",
  vpsImage,
  "8080",
  "api.example.com,relay.example.com",
  "h2c",
  "none",
];

test(
  "vps deploy routes every host name of a server through one site",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, relayArgs, { old: ["old1"] });
    const result = executeVps(setup, relayArgs);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const run = result.calls.find((call) => call.startsWith("docker run"));
    const alias = run.match(/--network-alias (\S+)/)[1];
    assert.equal(
      result.read("caddy/sites/api.caddy"),
      [
        "# Written by scripts/ci/vps-deploy.sh for api. Do not edit.",
        "api.example.com, relay.example.com {",
        `\treverse_proxy ${alias}:8080 {`,
        "\t\tlb_try_duration 10s",
        "\t\ttransport http {",
        "\t\t\tversions h2c",
        "\t\t}",
        "\t}",
        "}",
        "",
      ].join("\n"),
    );
    assert.deepEqual(activeRoute(setup.dir, "relay.example.com").match, [
      { host: ["api.example.com", "relay.example.com"] },
    ]);
    assert.equal(activeDial(setup.dir, "relay.example.com"), `${alias}:8080`);
    assert.match(
      result.stdout,
      /Reloaded the reverse proxy with the route https:\/\/api\.example\.com, https:\/\/relay\.example\.com -> /,
    );
    assert.match(
      result.stdout,
      /api runs \S+ behind https:\/\/api\.example\.com, https:\/\/relay\.example\.com$/m,
    );
  },
);

test(
  "vps deploy changes the host names of its own route",
  { skip: skipVps },
  (t) => {
    for (const [name, route, hostnames] of [
      ["one to two", oldApiRoute, "api.example.com,relay.example.com"],
      [
        "swap the primary",
        "relay.example.com, api.example.com {\n\treverse_proxy api-old:8080\n}\n",
        "api.example.com,relay.example.com",
      ],
      [
        "add a third",
        "api.example.com, relay.example.com {\n\treverse_proxy api-old:8080\n}\n",
        "api.example.com,relay.example.com,edge.example.com",
      ],
    ]) {
      const args = ["api", vpsImage, "8080", hostnames, "http1", "none"];
      const setup = setupVps(t, args, {
        old: ["old1"],
        route,
        state: `${olderImage}\n`,
      });
      const result = executeVps(setup, args);
      assert.equal(result.status, 0, `${name}: ${result.stderr}`);
      assert.deepEqual(
        activeRoute(setup.dir, "api.example.com").match,
        [{ host: hostnames.split(",") }],
        name,
      );
      assert.equal(
        activeDial(setup.dir, "relay.example.com"),
        expectedApiDial,
        name,
      );
      assert.equal(result.read("state/api.current"), `${vpsImage}\n`, name);
    }
  },
);

test(
  "vps deploy confirms a replacement from Caddy after losing the load result",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, httpArgs, {
      old: ["old1"],
      route: oldApiRoute,
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
    });
    const run = startVps(t, setup, httpArgs, {
      STUB_RELOAD: "lost-applied",
      STUB_STATE_ON_STOP: vpsImage,
    });
    const result = await run.done;
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /Confirmed the active reverse proxy route/);
    assert.equal(activeDial(setup.dir), expectedApiDial);
    assert.ok(setup.read("caddy/sites/api.caddy").includes(expectedApiDial));
    assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(setup.read("state/api.previous"), `${olderImage}\n`);
    assert.deepEqual(
      setup.calls().filter((call) => /^docker rm /.test(call)),
      ["docker rm old1"],
    );
  },
);

test(
  "vps deploy preserves both deployments when it cannot confirm a lost load",
  { skip: skipVps },
  async (t) => {
    for (const admin of ["active", "unavailable", "wrong-host", "wrong-port"]) {
      await t.test(admin, async (t) => {
        const setup = setupVps(t, udpArgs, {
          old: ["old1"],
          route: oldApiRoute,
          state: `${olderImage}\n`,
          previous: `${oldestImage}\n`,
        });
        const run = startVps(t, setup, udpArgs, {
          STUB_RELOAD: "lost",
          STUB_ADMIN: admin,
        });
        const result = await run.done;
        assert.equal(result.status, 1);
        assert.match(
          result.stderr,
          /route switch for api is unresolved.*Retained api-/,
        );
        assert.equal(activeDial(setup.dir), "api-old:8080");
        assert.ok(
          setup.read("caddy/sites/api.caddy").includes(expectedApiDial),
        );
        assert.equal(
          setup.read(
            `caddy/sites/api.caddy.previous.${vpsDeploymentUuid.replaceAll("-", "")}`,
          ),
          oldApiRoute,
        );
        assert.equal(setup.read("state/api.current"), `${olderImage}\n`);
        assert.equal(setup.read("state/api.previous"), `${oldestImage}\n`);
        assert.ok(setup.calls().includes("docker stop --time 30 old1"));
        assert.ok(
          !setup.calls().some((call) => /^docker (rm|image) /.test(call)),
        );
        assert.ok(!setup.calls().includes("docker start old1"));
      });
    }
  },
);

test(
  "vps deploy can switch after a lost load and fences the delayed request",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, udpArgs, {
      old: ["old1"],
      route: oldApiRoute,
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
    });
    const first = startVps(t, setup, udpArgs, { STUB_RELOAD: "lost" });
    assert.equal((await first.done).status, 1);
    const retained = setup
      .calls()
      .find((call) => call.startsWith("docker create "))
      .split(" ")[3];
    const pending = readFileSync(join(setup.dir, "pending-caddy.json"), "utf8");
    const tag = readFileSync(join(setup.dir, "pending-caddy.tag"), "utf8");
    const docker = join(setup.bin, "docker");
    const nextUuid = "0790a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
    writeFileSync(join(setup.dir, "id-source"), nextUuid);
    const nextArgs = [udpArgs[0], concurrentImage, ...udpArgs.slice(2)];
    const next = startVps(t, setup, nextArgs, {
      STUB_OLD_IDS: `old1 ${retained}`,
      STUB_RUNNING_IDS: retained,
    });
    const result = await next.done;
    assert.equal(result.status, 0, result.stderr);
    assert.equal(setup.read("state/api.current"), `${concurrentImage}\n`);
    assert.equal(setup.read("state/api.previous"), `${olderImage}\n`);
    assert.deepEqual(
      setup.calls().filter((call) => /^docker rm /.test(call)),
      ["docker rm old1", `docker rm ${retained}`],
    );
    assert.deepEqual(readdirSync(join(setup.deployRoot, "caddy/sites")), [
      "api.caddy",
    ]);
    const late = spawnSync(
      docker,
      ["exec", "-i", "caddy", "curl", "--header", `If-Match: ${tag}`],
      {
        env: setup.spawnEnv(),
        encoding: "utf8",
        input: pending,
      },
    );
    assert.equal(late.stdout, "412");
    assert.equal(
      activeDial(setup.dir),
      `api-${nextUuid.replaceAll("-", "")}:8080`,
    );
  },
);

// A first UDP run loses its load result: the live route still names `api-old`,
// which stays stopped, and the retained replacement runs. The helper returns
// the setup and the retained replacement for a retry.
function lostUdpLoad(t) {
  const setup = setupVps(t, udpArgs, {
    old: ["old1"],
    route: oldApiRoute,
    state: `${olderImage}\n`,
    previous: `${oldestImage}\n`,
  });
  const first = executeVps(setup, udpArgs, { STUB_RELOAD: "lost" });
  assert.equal(first.status, 1, first.stderr);
  const retained = first.calls
    .find((call) => call.startsWith("docker create "))
    .split(" ")[3];
  writeFileSync(
    join(setup.dir, "id-source"),
    "0790a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
  );
  const retryEnv = {
    STUB_OLD_IDS: `old1 ${retained}`,
    STUB_RUNNING_IDS: retained,
  };
  return { setup, retained, retryEnv };
}

test(
  "vps deploy restores the routed predecessor after a definitive failure that follows a lost load",
  { skip: skipVps },
  (t) => {
    for (const [label, env, reason] of [
      ["readiness", { STUB_HEALTHY: "0" }, /did not start or did not pass/],
      [
        "rejected switch",
        { STUB_RELOAD: "1" },
        /route of api was not switched/,
      ],
    ]) {
      const { setup, retained, retryEnv } = lostUdpLoad(t);
      const retry = executeVps(setup, udpArgs, { ...retryEnv, ...env });
      assert.equal(retry.status, 1, label + retry.stderr);
      assert.match(retry.stderr, reason, label);
      assert.doesNotMatch(retry.stderr, /UDP recovery incomplete/, label);
      assert.match(
        retry.stderr,
        /previous containers were started again/,
        label,
      );
      // The routed predecessor starts; the retained replacement stays stopped
      // because it would take the UDP ports from it again.
      assert.ok(retry.calls.includes("docker start old1"), label);
      assert.ok(!retry.calls.includes(`docker start ${retained}`), label);
    }
  },
);

test(
  "vps deploy restores the routed predecessor after a stop failure that follows a lost load",
  { skip: skipVps },
  (t) => {
    const { setup, retained, retryEnv } = lostUdpLoad(t);
    const retry = executeVps(setup, udpArgs, {
      ...retryEnv,
      STUB_STOP_FAIL: retained,
    });
    assert.equal(retry.status, 1, retry.stderr);
    assert.match(retry.stderr, /docker stop failed for the previous container/);
    assert.ok(retry.calls.includes("docker start old1"));
  },
);

// A retry after a lost load changes the primary host name and keeps the
// original one as an alias. The live route still lists only the original, so
// the routed predecessor must be found through the retained host name.
const changedPrimaryUdpArgs = [
  ...udpArgs.slice(0, 3),
  "relay.example.com,api.example.com",
  ...udpArgs.slice(4),
];

test(
  "vps deploy restores the routed predecessor after a failure when the retry changes the primary host name",
  { skip: skipVps },
  (t) => {
    for (const [label, env, reason] of [
      ["readiness", { STUB_HEALTHY: "0" }, /did not start or did not pass/],
      [
        "rejected switch",
        { STUB_RELOAD: "1" },
        /route of api was not switched/,
      ],
    ]) {
      const { setup, retained, retryEnv } = lostUdpLoad(t);
      const retry = executeVps(setup, changedPrimaryUdpArgs, {
        ...retryEnv,
        ...env,
      });
      assert.equal(retry.status, 1, label + retry.stderr);
      assert.match(retry.stderr, reason, label);
      assert.doesNotMatch(retry.stderr, /UDP recovery incomplete/, label);
      assert.match(
        retry.stderr,
        /previous containers were started again/,
        label,
      );
      // The retained host name routes to the stopped predecessor, which is
      // the container to restore. The retained replacement stays stopped.
      assert.ok(retry.calls.includes("docker start old1"), label);
      assert.ok(!retry.calls.includes(`docker start ${retained}`), label);
    }
  },
);

test(
  "vps deploy reports an incomplete UDP recovery when no single route serves the changed host names",
  { skip: skipVps },
  (t) => {
    const route = (host, dial) => ({
      match: [{ host: [host] }],
      handle: [
        {
          handler: "subroute",
          routes: [
            {
              handle: [{ handler: "reverse_proxy", upstreams: [{ dial }] }],
            },
          ],
        },
      ],
    });
    for (const [label, mutate] of [
      ["unavailable route", (setup) => ({ STUB_ADMIN: "unavailable", setup })],
      [
        "two routes",
        (setup) => {
          // Another site lists the new primary and a different container.
          const file = join(setup.dir, "active-caddy.json");
          const live = JSON.parse(readFileSync(file, "utf8"));
          live.apps.http.servers.srv0.routes.push(
            route("relay.example.com", "api-other:8080"),
          );
          writeFileSync(file, JSON.stringify(live));
          return {};
        },
      ],
    ]) {
      const { setup, retained, retryEnv } = lostUdpLoad(t);
      const extra = mutate(setup);
      delete extra.setup;
      const retry = executeVps(setup, changedPrimaryUdpArgs, {
        ...retryEnv,
        STUB_HEALTHY: "0",
        ...extra,
      });
      assert.equal(retry.status, 1, label + retry.stderr);
      assert.match(
        retry.stderr.trimEnd().split("\n").at(-1),
        /UDP recovery incomplete.+routed container/,
        label,
      );
      // The running containers still restart; the stopped one is not guessed.
      assert.ok(retry.calls.includes(`docker start ${retained}`), label);
      assert.ok(!retry.calls.includes("docker start old1"), label);
    }
  },
);

// An OwnSand run loses its load result like `lostUdpLoad`: the live route
// still names the stopped `old1` and the retained replacement runs. Only the
// preflight checks running containers, so the routed predecessor is checked
// when a failed retry decides whether to start it again.
test(
  "OwnSand restarts a stopped routed predecessor after a failed replacement only if it supports pending unlinks",
  { skip: skipVps },
  async (t) => {
    for (const [name, compatible] of [
      ["compatible predecessor", true],
      ["incompatible predecessor", false],
    ]) {
      await t.test(name, (t) => {
        const setup = setupVps(t, ownsandArgs, {
          old: ["old1"],
          route: ownsandRoute,
          state: `${olderImage}\n`,
          previous: `${oldestImage}\n`,
        });
        const first = executeVps(setup, ownsandArgs, { STUB_RELOAD: "lost" });
        assert.equal(first.status, 1, first.stderr);
        const retained = first.calls
          .find((call) => call.startsWith("docker create "))
          .split(" ")[3];
        writeFileSync(
          join(setup.dir, "id-source"),
          "0790a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
        );
        const retry = executeVps(setup, ownsandArgs, {
          STUB_OLD_IDS: `old1 ${retained}`,
          STUB_RUNNING_IDS: retained,
          STUB_OLD_IMAGES: `${retained}=${vpsImage}`,
          STUB_HEALTHY: "0",
          // The retained replacement carries the label; the predecessor is
          // unlabelled and absent from the reviewed list unless compatible.
          ...(compatible === false
            ? { STUB_UNLABELLED_IMAGES: olderImage.split("@")[1] }
            : {}),
        });
        assert.equal(retry.status, 1, retry.stderr);
        assert.match(retry.stderr, /did not start or did not pass/);
        assert.equal(
          retry.calls.includes("docker start old1"),
          compatible === true,
        );
        if (compatible !== true) {
          assert.match(
            retry.stderr,
            /has no verified nullable pending unlink support/,
          );
          assert.doesNotMatch(retry.stderr, /UDP recovery incomplete/);
        }
        // A restarted predecessor would take the UDP ports from the retained
        // replacement, so only one of them starts. Without the predecessor, the
        // running compatible fallback restarts as before.
        assert.equal(
          retry.calls.includes(`docker start ${retained}`),
          compatible !== true,
        );
        // The checked predecessor never changes the serving state.
        assert.equal(retry.read(ownsandCurrent), `${olderImage}\n`);
      });
    }
  },
);

test(
  "vps deploy names the containers that a UDP recovery cannot start or establish",
  { skip: skipVps },
  (t) => {
    const failed = lostUdpLoad(t);
    const start = executeVps(failed.setup, udpArgs, {
      ...failed.retryEnv,
      STUB_HEALTHY: "0",
      STUB_START_FAIL: "old1",
    });
    assert.equal(start.status, 1, start.stderr);
    assert.match(
      start.stderr.trimEnd().split("\n").at(-1),
      /UDP recovery incomplete.+old1/,
    );

    const unknown = lostUdpLoad(t);
    const lost = executeVps(unknown.setup, udpArgs, {
      ...unknown.retryEnv,
      STUB_HEALTHY: "0",
      STUB_ADMIN: "unavailable",
    });
    assert.equal(lost.status, 1, lost.stderr);
    assert.match(
      lost.stderr.trimEnd().split("\n").at(-1),
      /UDP recovery incomplete.+routed container/,
    );
    // The running containers are still restarted as before.
    assert.ok(lost.calls.includes(`docker start ${unknown.retained}`));
  },
);

test(
  "vps deploy reports an unverified UDP route when only stopped containers precede a discarded replacement",
  { skip: skipVps },
  (t) => {
    for (const [label, env] of [
      ["final readiness", { STUB_UNHEALTHY_AFTER_ADAPT: "1" }],
      ["rejected switch", { STUB_RELOAD: "1" }],
    ]) {
      // The live route lookup is unavailable. A blank running list leaves only
      // the stopped predecessor.
      const result = runVps(t, udpArgs, {
        env: {
          ...env,
          STUB_ADMIN: "unavailable",
          STUB_OLD_IDS: "old1",
          STUB_RUNNING_IDS: " ",
        },
      });
      assert.equal(result.status, 1, label + result.stderr);
      const finalError = result.stderr.trimEnd().split("\n").at(-1);
      assert.match(
        finalError,
        /UDP recovery incomplete\. Could not establish the routed container.+no container of the service is confirmed to serve\./,
        label,
      );
      assert.doesNotMatch(finalError, /keeps serving/, label);
      const replacement = result.calls
        .find((call) => call.startsWith("docker create "))
        .split(" ")[3];
      assert.ok(
        result.calls.includes(`docker rm ${replacement}`) ||
          result.calls.includes(`docker rm --force ${replacement}`),
        label + result.calls.join("\n"),
      );
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker start old1")),
        label,
      );
    }
  },
);

test(
  "vps deploy keeps every container when the route is unresolved after a lost load",
  { skip: skipVps },
  (t) => {
    const { setup, retained, retryEnv } = lostUdpLoad(t);
    const retry = executeVps(setup, udpArgs, {
      ...retryEnv,
      STUB_RELOAD: "lost",
    });
    assert.equal(retry.status, 1, retry.stderr);
    assert.match(retry.stderr, /route switch for api is unresolved/);
    // Only the new replacement starts; no previous container restarts or goes.
    assert.ok(!retry.calls.includes("docker start old1"));
    assert.ok(!retry.calls.includes(`docker start ${retained}`));
    assert.ok(!retry.calls.some((call) => call.startsWith("docker rm ")));
  },
);

test(
  "vps deploy records the live snapshot after an unconfirmed switch",
  { skip: skipVps },
  (t) => {
    const hostnames = "api.example.com,relay.example.com";
    const initial = `${olderImage}\n`;
    const previous = `${oldestImage}\n`;
    const b = snapshotArgs();
    b[3] = hostnames;
    b[5] = udpArgs[5];
    const setup = setupVps(t, b, {
      old: ["old1"],
      route: oldApiRoute,
      state: initial,
      previous,
    });
    const lost = executeVps(
      setup,
      b,
      { STUB_RELOAD: "lost-applied", STUB_ADMIN: "unavailable" },
      undefined,
      snapshotEnv,
    );
    assert.equal(lost.status, 1, lost.stderr);
    assert.match(lost.stderr, /route switch for api is unresolved/);
    assert.equal(activeDial(setup.dir, "relay.example.com"), expectedApiDial);
    assert.equal(lost.read("state/api.current"), initial);
    assert.equal(lost.read("state/api.previous"), previous);
    let retained = lost.calls
      .find((call) => call.startsWith("docker create "))
      .split(" ")[3];

    for (const byte of ["a", "b"]) {
      writeFileSync(join(setup.dir, "id-source"), byte.repeat(32));
      const retry = executeVps(setup, b, {
        STUB_OLD_IDS: `old1 ${retained}`,
        STUB_RUNNING_IDS: retained,
      });
      assert.equal(retry.status, 0, retry.stderr);
      assert.equal(retry.read("state/api.current"), `${b[1]}\n${b[6]}\n`);
      assert.equal(retry.read("state/api.previous"), initial);
      retained = retry.calls
        .find((call) => call.startsWith("docker create "))
        .split(" ")[3];
    }

    const nextEnv = "LOG_LEVEL=trace\n";
    const c = [...b];
    c[6] = `sha256:${createHash("sha256").update(nextEnv).digest("hex")}`;
    writeFileSync(join(setup.dir, "id-source"), "c".repeat(32));
    const next = executeVps(
      setup,
      c,
      {
        STUB_OLD_IDS: retained,
        STUB_RUNNING_IDS: retained,
      },
      undefined,
      nextEnv,
    );
    assert.equal(next.status, 0, next.stderr);
    assert.equal(next.read("state/api.current"), `${c[1]}\n${c[6]}\n`);
    const record = next.read("state/api.previous");
    assert.equal(record, `${b[1]}\n${b[6]}\n`);
    retained = next.calls
      .find((call) => call.startsWith("docker create "))
      .split(" ")[3];

    writeFileSync(join(setup.dir, "id-source"), "d".repeat(32));
    const [image, env] = record.trimEnd().split("\n");
    const rollback = executeVps(setup, [c[0], image, ...c.slice(2, 6), env], {
      STUB_OLD_IDS: retained,
      STUB_RUNNING_IDS: retained,
    });
    assert.equal(rollback.status, 0, rollback.stderr);
    assert.equal(rollback.read("state/api.current"), record);
    assert.equal(rollback.read("state/api.previous"), `${c[1]}\n${c[6]}\n`);
    assert.equal(
      activeDial(setup.dir, "relay.example.com"),
      `api-${"d".repeat(32)}:8080`,
    );
  },
);

test(
  "vps deploy keeps the live predecessor as the rollback target after a partial state write",
  { skip: skipVps },
  (t) => {
    // A is the saved current deployment. The route already serves B after an
    // unresolved switch whose state write never ran. Deploying C publishes B
    // as the previous deployment, and then the write of the current
    // deployment fails. Retrying C must keep B, not fall back to A.
    const hostnames = "api.example.com,relay.example.com";
    const a = `${olderImage}\n`;
    const older = `${oldestImage}\n`;
    const b = snapshotArgs();
    b[3] = hostnames;
    b[5] = udpArgs[5];
    const nextEnv = "LOG_LEVEL=trace\n";
    const c = [...b];
    c[6] = `sha256:${envDigest(nextEnv)}`;
    const bRecord = `${b[1]}\n${b[6]}\n`;
    const cRecord = `${c[1]}\n${c[6]}\n`;
    const snapshot = (setup, args) =>
      join(setup.deployRoot, "env", "api", `${args[6].slice(7)}.env`);
    const setup = setupVps(t, b, {
      old: ["old1"],
      route: oldApiRoute,
      state: a,
      previous: older,
      stubs: {
        // Fails only the rename that publishes the current deployment.
        mv: `if [[ "\${STUB_FAIL_CURRENT:-}" == 1 && "\${*: -1}" == */state/api.current ]]; then exit 1; fi
exec "$(command -v -p mv)" "$@"`,
      },
    });
    const created = (result) =>
      result.calls
        .find((call) => call.startsWith("docker create "))
        .split(" ")[3];

    const lost = executeVps(
      setup,
      b,
      { STUB_RELOAD: "lost-applied", STUB_ADMIN: "unavailable" },
      undefined,
      snapshotEnv,
    );
    assert.equal(lost.status, 1, lost.stderr);
    assert.match(lost.stderr, /route switch for api is unresolved/);
    assert.equal(lost.read("state/api.current"), a);
    assert.equal(lost.read("state/api.previous"), older);
    const replacementB = created(lost);

    writeFileSync(join(setup.dir, "id-source"), "c".repeat(32));
    const failed = executeVps(
      setup,
      c,
      {
        STUB_OLD_IDS: `old1 ${replacementB}`,
        STUB_RUNNING_IDS: replacementB,
        STUB_FAIL_CURRENT: "1",
      },
      undefined,
      nextEnv,
    );
    assert.equal(failed.status, 1, failed.stderr);
    assert.match(failed.stderr, /state files .* were not updated/);
    assert.equal(failed.read("state/api.current"), a);
    assert.equal(failed.read("state/api.previous"), bRecord);
    const replacementC = created(failed);

    writeFileSync(join(setup.dir, "id-source"), "d".repeat(32));
    const retry = executeVps(
      setup,
      c,
      { STUB_OLD_IDS: replacementC, STUB_RUNNING_IDS: replacementC },
      undefined,
      nextEnv,
    );
    assert.equal(retry.status, 0, retry.stderr);
    assert.equal(retry.read("state/api.current"), cRecord);
    assert.equal(retry.read("state/api.previous"), bRecord);
    // The rollback target keeps its env snapshot, and the retry leaves no
    // staging or transition file.
    assert.equal(readFileSync(snapshot(setup, b), "utf8"), snapshotEnv);
    assert.equal(readFileSync(snapshot(setup, c), "utf8"), nextEnv);
    assert.deepEqual(
      readdirSync(join(retry.deployRoot, "state"))
        .filter((file) => file !== "api.lock" && file !== ".proxy.lock")
        .sort(),
      ["api.current", "api.previous"],
    );
  },
);

test(
  "vps deploy ignores a state transition that names another deployment",
  { skip: skipVps },
  (t) => {
    // A retry with no live predecessor falls back to the recorded current
    // deployment. A leftover transition of another deployment must not
    // replace that rollback target.
    const staleBy = `${vpsImage}-other`;
    const result = runVps(t, undefined, {
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
      prepare(deployRoot) {
        writeFileSync(
          join(deployRoot, "state", "api.transition"),
          `deployed\n${staleBy}\npredecessor\n${oldestImage}\n`,
        );
      },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(result.read("state/api.previous"), `${olderImage}\n`);
    assert.equal(result.read("state/api.transition"), undefined);
  },
);

test(
  "vps deploy verifies the outgoing legacy env before loading a route",
  { skip: skipVps },
  (t) => {
    for (const scenario of [
      "verified",
      "ambiguous env",
      "unreadable",
      "ambiguous alias",
      "stale ETag",
      "unrelated damaged snapshots",
      "ambiguous env with damaged snapshot",
      "damaged snapshots only",
      "damaged snapshots with manual env",
    ]) {
      const damagedSecret = "DAMAGED_SECRET=hunter2";
      const damaged = scenario.includes("damaged");
      const current = `${vpsImage}\n`;
      const previous = `${oldestImage}\n`;
      const oldEnv = "LOG_LEVEL=warn\n";
      const hash = (content) =>
        createHash("sha256").update(content).digest("hex");
      const digest = hash(oldEnv);
      const setup = setupVps(t, udpArgs, {
        old: ["old1"],
        route: oldApiRoute,
        state: current,
        previous,
        prepare(root) {
          const snapshots = join(root, "env/api");
          mkdirSync(snapshots);
          if (
            scenario !== "damaged snapshots only" &&
            scenario !== "damaged snapshots with manual env"
          ) {
            writeFileSync(join(snapshots, `${digest}.env`), oldEnv);
          }
          if (
            scenario === "ambiguous env" ||
            scenario === "ambiguous env with damaged snapshot"
          ) {
            const duplicate = oldEnv.trimEnd();
            writeFileSync(join(snapshots, `${hash(duplicate)}.env`), duplicate);
          }
          if (scenario === "damaged snapshots with manual env") {
            writeFileSync(
              join(root, "env/api.env"),
              "# manual\n LOG_LEVEL=warn\n",
            );
          }
          if (damaged) {
            // Hash mismatch, malformed content with a matching hash (CRLF and
            // the reserved ADDR key) and an unreadable entry. None of them may
            // establish an identity or hide an intact snapshot.
            writeFileSync(
              join(snapshots, `${hash("other")}.env`),
              damagedSecret,
            );
            const crlf = `${damagedSecret}\r\n`;
            writeFileSync(join(snapshots, `${hash(crlf)}.env`), crlf);
            const addr = `${damagedSecret}\nADDR=:1\n`;
            writeFileSync(join(snapshots, `${hash(addr)}.env`), addr);
            mkdirSync(join(snapshots, `${hash("directory")}.env`));
          }
        },
      });
      const old = {
        Id: "old1",
        Name: "/old1",
        Image: olderImage.split("@")[1],
        Config: {
          Image: olderImage,
          Labels: { "io.delino.service": "api" },
          Env: ["PATH=/usr/bin", "ADDR=:8080", "LOG_LEVEL=warn"],
        },
        NetworkSettings: { Networks: { delino: { Aliases: ["api-old"] } } },
      };
      if (scenario !== "unreadable") {
        writeFileSync(
          join(setup.dir, "container-old1.json"),
          JSON.stringify(old),
        );
      }
      if (scenario === "ambiguous alias") {
        writeFileSync(
          join(setup.dir, "container-external.json"),
          JSON.stringify({ ...old, Id: "external" }),
        );
      }
      const result = executeVps(setup, udpArgs, {
        STUB_INSPECT_IMAGE_FAIL: scenario === "unreadable" ? "old1" : "",
        STUB_ATTACHED_IDS: scenario === "ambiguous alias" ? "external" : "",
        STUB_CADDY_STALE: scenario === "stale ETag" ? "1" : "",
      });
      if (damaged) {
        // The report names the damaged files, never their content.
        assert.match(
          result.stderr,
          /::warning::ignored 4 damaged env snapshot/,
        );
        assert.ok(!result.stderr.includes(damagedSecret), scenario);
        assert.ok(!result.stderr.includes("hunter2"), scenario);
      } else {
        assert.ok(!result.stderr.includes("damaged env snapshot"), scenario);
      }
      if (
        scenario === "verified" ||
        scenario === "unrelated damaged snapshots"
      ) {
        assert.equal(result.status, 0, `${scenario}: ${result.stderr}`);
        assert.equal(
          result.read("state/api.previous"),
          `${olderImage}\nsha256:${digest}\n`,
          scenario,
        );
        continue;
      }
      if (scenario === "damaged snapshots with manual env") {
        // No intact snapshot matches, so the manual env file decides.
        assert.equal(result.status, 0, `${scenario}: ${result.stderr}`);
        assert.equal(result.read("state/api.previous"), `${olderImage}\n`);
        continue;
      }
      assert.equal(result.status, 1, scenario);
      assert.equal(
        result.calls.some(isProxyLoad),
        scenario === "stale ETag",
        scenario,
      );
      assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute, scenario);
      assert.equal(result.read("state/api.current"), current, scenario);
      assert.equal(result.read("state/api.previous"), previous, scenario);
      assert.ok(result.calls.includes("docker start old1"), scenario);
      assert.ok(!result.calls.includes("docker rm old1"), scenario);
    }
  },
);

test(
  "vps deploy fails and keeps the route when a route step fails",
  { skip: skipVps },
  (t) => {
    const previous = "# old route\nold.example.com {\n}\n";
    const current = `ghcr.io/delinoio/mono/api@sha256:${"0".repeat(64)}\n`;
    const cases = [
      {
        name: "directory",
        message: /could not create the directory of the route file/,
        stubs: {
          mkdir: `case "\${@: -1}" in */caddy/sites) exit 1 ;; esac\nexec /bin/mkdir "$@"`,
        },
      },
      {
        name: "backup",
        message: /could not back up the route file/,
        // The copy fails after it wrote a part of the backup.
        stubs: { cp: `printf partial > "\${@: -1}"\nexit 1` },
      },
      {
        name: "write",
        message: /could not write the new route/,
        // A directory in the place of the temporary file makes the write fail
        // also when the tests run as root.
        prepare: (root) => mkdirSync(join(root, "caddy/sites/api.caddy.new")),
      },
      {
        name: "install",
        message: /could not install the new route/,
        stubs: { mv: "exit 1" },
      },
    ];
    for (const { name, message, stubs, prepare } of cases) {
      const result = runVps(t, undefined, {
        old: ["old1"],
        route: previous,
        state: current,
        stubs,
        prepare,
      });
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(result.stderr, message, name);
      assert.match(result.stderr, /route of api was not switched/, name);
      // The proxy still has the original route and nothing reloaded it.
      assert.equal(result.read("caddy/sites/api.caddy"), previous, name);
      // The attempt leaves no backup, not even a partial one.
      assert.equal(
        result.read(
          `caddy/sites/api.caddy.previous.${vpsDeploymentUuid.replaceAll("-", "")}`,
        ),
        undefined,
        name,
      );
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker exec")),
        name,
      );
      // The old container keeps serving and the replacement is removed.
      assert.ok(
        !result.calls.some((call) => call.startsWith("docker stop")),
        name,
      );
      assert.ok(
        result.calls.some((call) => call.startsWith("docker rm --force api-")),
        name,
      );
      assert.match(result.stdout, /Last log lines of api-/, name);
      assert.equal(result.read("state/api.current"), current, name);
      assert.equal(result.read("state/api.previous"), undefined, name);
    }
  },
);

test(
  "vps deploy fails and keeps the route directory when it blocks a UDP deployment",
  { skip: skipVps },
  (t) => {
    const current = `${olderImage}\n`;
    const previous = `${oldestImage}\n`;
    const sentinel = "keep this file\n";
    const sites = "caddy/sites";
    const route = `${sites}/api.caddy`;
    const result = runVps(t, udpArgs, {
      old: ["old1"],
      state: current,
      previous,
      prepare(root) {
        mkdirSync(join(root, route));
        writeFileSync(join(root, route, "sentinel"), sentinel);
      },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.ok(
      result.stderr.includes(
        `::error::could not install the new route as ${join(result.deployRoot, route)}.`,
      ),
      result.stderr,
    );
    assert.match(
      result.stderr,
      /route of api was not switched; the previous containers were started again/,
    );
    assert.deepEqual(readdirSync(join(result.deployRoot, sites)), [
      "api.caddy",
    ]);
    assert.deepEqual(readdirSync(join(result.deployRoot, route)), ["sentinel"]);
    assert.equal(result.read(`${route}/sentinel`), sentinel);
    assert.equal(result.read("state/api.current"), current);
    assert.equal(result.read("state/api.previous"), previous);
    assert.ok(!result.calls.some((call) => call.startsWith("docker exec ")));
    assert.ok(result.calls.includes("docker stop --time 30 old1"));
    assert.match(result.calls.at(-2), /^docker rm --force api-/);
    assert.equal(result.calls.at(-1), "docker start old1");
  },
);

test(
  "vps deploy prints the replacement logs before it removes it when the route fails",
  { skip: skipVps },
  (t) => {
    // A failing `docker logs` must neither stop the cleanup nor change the
    // verdict.
    for (const logs of ["0", "1"]) {
      const result = runVps(t, undefined, {
        old: ["old1"],
        env: { STUB_RELOAD: "1", STUB_LOGS: logs },
      });
      assert.equal(result.status, 1, logs);
      assert.match(result.stdout, /Last log lines of api-/, logs);
      assert.match(result.stdout, /server log line/, logs);
      const logsAt = result.calls.findIndex((call) =>
        /^docker logs --tail 200 api-/.test(call),
      );
      const removeAt = result.calls.findIndex((call) =>
        call.startsWith("docker rm --force api-"),
      );
      assert.ok(logsAt >= 0, logs);
      assert.ok(removeAt > logsAt, `${logs}: logs before rm`);
      assert.ok(!result.calls.some((call) => call.startsWith("docker stop")));
    }
  },
);

// Starts vps-deploy.sh without waiting for it, for the fixtures that run
// several deployments at once. The promise resolves with the exit status and
// the output; the process and its process group are killed when the test ends,
// so that a blocked stub does not keep the test runner alive after a failure.
function startVps(t, setup, args, env = {}) {
  const { child, done } = spawnProcessGroup(t, "bash", ["-s", "--", ...args], {
    env: setup.spawnEnv(env),
  });
  child.stdin.end(readFileSync(vpsDeploy, "utf8"));
  return { child, done };
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitFor(condition, what) {
  for (let waited = 0; waited < 15000; waited += 50) {
    if (condition()) return;
    await sleep(50);
  }
  assert.fail(`timed out waiting for ${what}`);
}

// The contender must encounter the held lock before the test releases it.
async function startContendingVps(t, setup, args, lockName, env = {}) {
  const bin = join(setup.dir, "lock-probe-bin");
  const marker = join(setup.dir, "lock-contended");
  mkdirSync(bin);
  shellStub(
    bin,
    "flock",
    `fd="\${@: -1}"
# Check the inherited descriptor against the expected lock file's inode.
if [[ "$fd" =~ ^[0-9]+$ && /proc/self/fd/"$fd" -ef "$STUB_EXPECTED_LOCK" ]]; then
  "$STUB_REAL_FLOCK" --nonblock --conflict-exit-code 99 "$fd"
  result=$?
  if [[ "$result" != 99 ]]; then
    printf 'expected contention on %s, but the flock probe exited %s\\n' "$STUB_EXPECTED_LOCK" "$result" >&2
    exit 1
  fi
  : > "$STUB_LOCK_MARKER" || exit 1
fi
exec "$STUB_REAL_FLOCK" "$@"`,
  );

  const run = startVps(t, setup, args, {
    PATH: `${bin}${delimiter}${setup.spawnEnv().PATH}`,
    STUB_EXPECTED_LOCK: join(setup.deployRoot, "state", lockName),
    STUB_REAL_FLOCK: realFlock,
    STUB_LOCK_MARKER: marker,
    ...env,
  });
  let outcome;
  void run.done.then(
    (result) => (outcome = result),
    (error) => (outcome = error),
  );
  await waitFor(() => {
    assert.ok(
      !outcome,
      `deployment exited before contending for ${lockName}: ${outcome?.stderr ?? outcome}`,
    );
    return existsSync(marker);
  }, `contention on ${lockName}`);
  return run;
}

// The `curl` of a run with STUB_BLOCK set does not answer until `release`
// exists, so that the run holds its deployment lock for as long as the test
// needs.
const blockingCurl = `if [[ -n "\${STUB_BLOCK:-}" ]]; then
  while [[ ! -e "$STUB_DIR/release" ]]; do sleep 0.05; done
fi
printf 200`;

const concurrentImage = `ghcr.io/delinoio/mono/api@sha256:${"f".repeat(64)}`;

test(
  "vps deploy serializes concurrent deployments of one service",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, undefined, {
      old: ["old1"],
      stubs: { curl: blockingCurl },
    });
    const first = startVps(
      t,
      setup,
      ["api", vpsImage, "8080", "api.example.com", "http1", "none"],
      { STUB_BLOCK: "1" },
    );
    // The first run holds the lock once it waits for its health check.
    await waitFor(
      () => setup.calls().some((call) => call.startsWith("curl")),
      "the first deployment to reach its health check",
    );
    // The second run is the direct rollback of the documentation: another
    // image of the same service while the first deployment still runs.
    const running = setup
      .calls()
      .find((call) => call.startsWith("docker run "))
      .match(/ --name (\S+)/)[1];
    writeFileSync(join(setup.dir, "id-source"), "c".repeat(32));
    const second = await startContendingVps(
      t,
      setup,
      ["api", concurrentImage, "8080", "api.example.com", "http1", "none"],
      "api.lock",
      { STUB_OLD_IDS: running },
    );
    assert.deepEqual(
      setup.calls().filter((call) => call.includes(concurrentImage)),
      [],
      "the second deployment must wait for the lock",
    );
    assert.equal(setup.read("state/api.current"), undefined);
    writeFileSync(join(setup.dir, "release"), "");
    const [firstResult, secondResult] = await Promise.all([
      first.done,
      second.done,
    ]);
    assert.equal(firstResult.status, 0, firstResult.stderr);
    assert.equal(secondResult.status, 0, secondResult.stderr);
    const calls = setup.calls();
    const secondStart = calls.findIndex((call) =>
      call.includes(concurrentImage),
    );
    const firstEnd = calls.findIndex((call) =>
      call.startsWith("docker image prune"),
    );
    // The first run ends (its last call is `docker image prune`) before the
    // second run makes its first call, so the second run never removes a
    // container or rewrites the route files in the middle of the first run.
    assert.ok(firstEnd >= 0 && secondStart > firstEnd, calls.join("\n"));
    assert.equal(
      calls.filter((call) => call.startsWith("docker image prune")).length,
      2,
    );
    assert.equal(setup.read("state/api.current"), `${concurrentImage}\n`);
    assert.equal(setup.read("state/api.previous"), `${vpsImage}\n`);
    assert.equal(setup.read("caddy/sites/api.caddy.new"), undefined);
    assert.deepEqual(readdirSync(join(setup.deployRoot, "caddy/sites")), [
      "api.caddy",
    ]);
  },
);

test(
  "vps deploy gives up without a change when the lock stays held",
  { skip: skipVps },
  async (t) => {
    const setup = setupVps(t, undefined, {
      old: ["old1"],
      stubs: { curl: blockingCurl },
    });
    const first = startVps(
      t,
      setup,
      ["api", vpsImage, "8080", "api.example.com", "http1", "none"],
      { STUB_BLOCK: "1" },
    );
    await waitFor(
      () => setup.calls().some((call) => call.startsWith("curl")),
      "the first deployment to reach its health check",
    );
    const before = setup.calls();
    const second = await startVps(
      t,
      setup,
      ["api", concurrentImage, "8080", "api.example.com", "http1", "none"],
      { VPS_LOCK_TIMEOUT: "1" },
    ).done;
    assert.equal(second.status, 1);
    assert.match(
      second.stderr,
      /another deployment of api held .*api\.lock for 1 seconds; nothing was changed/,
    );
    assert.deepEqual(setup.calls(), before);
    writeFileSync(join(setup.dir, "release"), "");
    assert.equal((await first.done).status, 0);
    assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
  },
);

test(
  "vps deploy does not make deployments of different services wait",
  { skip: skipVps },
  async (t) => {
    for (const existing of [true, false]) {
      await t.test(
        existing ? "existing worker" : "first worker deploy",
        async (t) => {
          const setup = setupVps(t, apiArgs, {
            oldByService: existing
              ? { api: ["old1"], worker: ["worker-old"] }
              : { api: ["old1"] },
            stubs: { curl: blockingCurl },
            prepare: (deployRoot) =>
              writeFileSync(
                join(deployRoot, "env/worker.env"),
                "LOG_LEVEL=info\n",
              ),
          });
          const cleanupCalls = () =>
            setup.calls().filter((call) => /^docker (stop|rm) /.test(call));
          const workerCleanup = existing
            ? ["docker stop --time 30 worker-old", "docker rm worker-old"]
            : [];
          const api = startVps(t, setup, apiArgs, { STUB_BLOCK: "1" });
          await waitFor(
            () => setup.calls().some((call) => call.startsWith("curl")),
            "the API deployment to reach its health check",
          );

          const worker = await startVps(t, setup, workerArgs).done;
          assert.equal(worker.status, 0, worker.stderr);
          assert.equal(
            setup.read("state/worker.current"),
            `${concurrentImage}\n`,
          );
          assert.equal(setup.read("state/api.current"), undefined);
          assert.deepEqual(cleanupCalls(), workerCleanup);

          writeFileSync(join(setup.dir, "release"), "");
          const result = await api.done;
          assert.equal(result.status, 0, result.stderr);
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.deepEqual(cleanupCalls(), [
            ...workerCleanup,
            "docker stop --time 30 old1",
            "docker rm old1",
          ]);
        },
      );
    }
  },
);

test(
  "vps deploy fails before any change when the lock file cannot be opened",
  { skip: skipVps },
  (t) => {
    const result = runVps(t, undefined, {
      // A directory in the place of the lock file.
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "state", "api.lock"), { recursive: true });
      },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /could not open the lock file .*api\.lock/);
    assert.deepEqual(result.calls, [""]);
  },
);

test(
  "vps deploy rejects bad arguments and configuration before any change",
  { skip: skipVps },
  (t) => {
    const image = vpsImage;
    for (const [args, options, message] of [
      [["api", image, "8080"], {}, /usage: vps-deploy\.sh/],
      [["api", image, "8080", "api.example.com"], {}, /usage: vps-deploy\.sh/],
      [
        ["api", image, "8080", "api.example.com", "h2", "none"],
        {},
        /upstream protocol/,
      ],
      [["api", image, "8080", "api.example.com", "http1", ""], {}, /UDP ports/],
      [
        ["api", image, "8080", "api.example.com", "http1", "3478,"],
        {},
        /UDP ports/,
      ],
      [
        ["api", image, "8080", "api.example.com", "http1", "443"],
        {},
        /UDP port '443'/,
      ],
      [
        ["api", image, "8080", "api.example.com", "http1", "3478,70000"],
        {},
        /UDP port '70000'/,
      ],
      [
        ["api", image, "8080", "api.example.com", "http1", "3478,3478"],
        {},
        /UDP port 3478 is listed twice/,
      ],
      [
        ["API", image, "8080", "api.example.com", "http1", "none"],
        {},
        /service name/,
      ],
      [
        ["api;x", image, "8080", "api.example.com", "http1", "none"],
        {},
        /service name/,
      ],
      [
        [
          "api",
          "registry/api:latest",
          "8080",
          "api.example.com",
          "http1",
          "none",
        ],
        {},
        /pinned by digest/,
      ],
      [["api", image, "80", "api.example.com", "http1", "none"], {}, /port/],
      [["api", image, "70000", "api.example.com", "http1", "none"], {}, /port/],
      [["api", image, "8080", "localhost", "http1", "none"], {}, /host name/],
      [
        ["api", image, "8080", "a.example.com;x", "http1", "none"],
        {},
        /host name/,
      ],
      [
        [
          "api",
          image,
          "8080",
          `${"a".repeat(64)}.example.com`,
          "http1",
          "none",
        ],
        {},
        /host name/,
      ],
      [
        ["api", image, "8080", `api.${"a".repeat(64)}.com`, "http1", "none"],
        {},
        /host name/,
      ],
      ...[
        "",
        ",api.example.com",
        "api.example.com,",
        "api.example.com,,relay.example.com",
      ].map((hostnames) => [
        ["api", image, "8080", hostnames, "http1", "none"],
        {},
        /contain an empty host name/,
      ]),
      ...[
        "api.example.com, relay.example.com",
        "api.example.com\nrelay.example.com",
        "api.example.com;relay.example.com",
      ].map((hostnames) => [
        ["api", image, "8080", hostnames, "http1", "none"],
        {},
        /are not a comma-separated list of host names/,
      ]),
      [
        ["api", image, "8080", "api.example.com,localhost", "http1", "none"],
        {},
        /the host name 'localhost' is not valid/,
      ],
      [
        [
          "api",
          image,
          "8080",
          `api.example.com,${"a".repeat(64)}.example.com`,
          "http1",
          "none",
        ],
        {},
        /host name/,
      ],
      [
        [
          "api",
          image,
          "8080",
          "api.example.com,relay.example.com,api.example.com",
          "http1",
          "none",
        ],
        {},
        /the host name api\.example\.com is listed twice/,
      ],
      [
        ["api", image, "8080", "api.example.com", "http1", "none"],
        { envFile: null },
        /api\.env does not exist/,
      ],
      [
        ["api", image, "8080", "api.example.com", "http1", "none"],
        { envFile: "ADDR=:1\n" },
        /sets ADDR/,
      ],
    ]) {
      const result = runVps(t, args, options);
      const label = JSON.stringify([args, options]);
      assert.notEqual(result.status, 0, label);
      assert.match(result.stderr, message, label);
      assert.deepEqual(result.calls, [""], label);
    }
    // A 63-character label is the longest valid one and passes validation.
    const valid = runVps(
      t,
      ["api", image, "8080", `${"a".repeat(63)}.example.com`, "http1", "none"],
      {},
    );
    assert.doesNotMatch(valid.stderr, /host name/);
  },
);

// --- provision.sh ----------------------------------------------------------

const hasSshKeygen =
  spawnSync("sh", ["-c", "command -v ssh-keygen"]).status === 0;
const skipProvision =
  skip ||
  (!realFlock && "flock is not installed") ||
  (!hasSshKeygen && "ssh-keygen is not installed");
const systemDockerHost = "unix:///var/run/docker.sock";
const systemDocker = `docker --host ${systemDockerHost}`;
const alternateDockerSelectors = ["host", "context", "saved context"];

function provisioningPublicKey() {
  const type = "ssh-ed25519";
  const { publicKey } = generateKeyPairSync("ed25519");
  const key = Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url");
  // OpenSSH encodes the key type and raw key as length-prefixed strings.
  const blob = Buffer.concat([
    Buffer.from([0, 0, 0, type.length]),
    Buffer.from(type),
    Buffer.from([0, 0, 0, key.length]),
    key,
  ]);
  return `${type} ${blob.toString("base64")} provision fixture\n`;
}

function provisioningDockerEnv(dir, selector) {
  const config = join(dir, "docker-config");
  const context = "alternate";
  const host = "unix:///alternate/docker.sock";
  const contextId = createHash("sha256").update(context).digest("hex");
  const metadata = join(config, "contexts", "meta", contextId);
  mkdirSync(metadata, { recursive: true });
  writeFileSync(
    join(metadata, "meta.json"),
    JSON.stringify({ Name: context, Endpoints: { docker: { Host: host } } }),
  );
  writeFileSync(
    join(config, "config.json"),
    JSON.stringify({
      currentContext: selector === "saved context" ? context : "default",
    }),
  );
  return {
    DOCKER_CONFIG: config,
    DOCKER_HOST: selector === "host" ? host : undefined,
    DOCKER_CONTEXT: selector === "context" ? context : undefined,
  };
}

function provisionFixture(
  t,
  {
    cli = true,
    loadState = "loaded",
    queryStatus = 0,
    aptStatus = 0,
    endpoint,
    networkMissing = false,
    daemonDown = false,
    useLogHelpers = false,
    activeState = "active",
    liveReadFails = false,
    validateFails = false,
    chownFails = false,
    mvFails = false,
    keyFails,
  } = {},
) {
  const dir = scratch(t);
  const provision = join(dir, "provision.sh");
  const calls = join(dir, "calls");
  const dockerCalls = join(dir, "docker-calls");
  const route = join(dir, "caddy", "sites", "api.caddy");
  const dockerEnv = provisioningDockerEnv(dir, endpoint);
  const source = readFileSync(join(root, "scripts/vps/provision.sh"), "utf8");
  // Keep privileged writes in the fixture and bypass the root check.
  writeFileSync(
    provision,
    source
      .replace('root="/srv/delino"', 'root="$PROVISION_FIXTURE_ROOT"')
      .replace("if (( EUID != 0 )); then", "if false; then")
      .replaceAll("/etc/apt/", "./apt/")
      .replace("/etc/os-release", "./os-release")
      .replace("/etc/docker/daemon.json", "./daemon.json"),
  );
  mkdirSync(join(dir, "apt", "sources.list.d"), { recursive: true });
  writeFileSync(join(dir, "os-release"), "VERSION_CODENAME=noble\n");
  writeFileSync(join(dir, "key.pub"), provisioningPublicKey());
  writeFileSync(join(dir, "load-state"), loadState);
  // `printf` is a Bash builtin, so a PATH stub cannot fail the key write. Write
  // a partial line, as a full disk does, then report the failure.
  writeFileSync(
    join(dir, "bash-env"),
    `
printf() {
  if [[ "\${PROVISION_KEY_FAILS:-}" == write && "$1" == 'restrict %s\\n' ]]; then
    builtin printf 'restr'
    return 1
  fi
  builtin printf "$@"
}
`,
  );
  // Keep a Docker CLI on the host out of the fresh-install fixture.
  for (const name of [
    "bash",
    "chmod",
    "cut",
    "dirname",
    "flock",
    "mkdir",
    "mktemp",
    "rm",
    "ssh-keygen",
    "touch",
    ...(useLogHelpers ? ["cat", "cp", "python3", "timeout"] : []),
  ]) {
    const executable = execFileSync(
      "sh",
      ["-c", 'command -v "$1"', "sh", name],
      {
        encoding: "utf8",
      },
    ).trim();
    symlinkSync(executable, join(dir, name));
  }
  // The `mv` stub runs the real command by absolute path, so a multi-call
  // binary still sees its own name.
  const realMv = execFileSync("sh", ["-c", "command -v mv"], {
    encoding: "utf8",
  }).trim();
  // Open a separate descriptor so flock tests the lock held by provision.sh.
  const requireProxyLock = `
lock="$PROVISION_FIXTURE_ROOT/state/.proxy.lock"
[[ -f "$lock" ]] || exit 1
flock --nonblock --conflict-exit-code 13 "$lock" true
[[ "$?" == 13 ]] || exit 1
`;
  for (const [name, body] of Object.entries({
    ...(cli && { docker: 'exec bash ./docker-stub "$@"' }),
    "docker-stub": `
printf 'docker %s\\n' "$*" >> docker-calls
if [[ "\${DOCKER_CONTEXT:-}" || "$1" != --host || "$2" != "${systemDockerHost}" ]]; then
  echo alternate >> docker-calls
  exit 0
fi
shift 2
if [[ "$PROVISION_DAEMON_DOWN" == true && ! -f daemon-restarted ]]; then
  echo "Cannot connect to the system Docker daemon" >&2
  exit 1
fi
if [[ "$*" == "network inspect delino" && "$PROVISION_NETWORK_MISSING" == true ]]; then
  exit 1
fi
${
  useLogHelpers
    ? `
case "$1 $2" in
  'info --format') cat driver ;;
  'container ls') if [[ -f active-caddy.json ]]; then echo caddy-id; fi ;;
  'container inspect') echo 'fixture-image|true|local' ;;
  'run --rm')
    # The temporary container that provisions the Caddyfile (caddy validate).
    if [[ "$PROVISION_VALIDATE_FAILS" == true ]]; then
      echo "Error: loading tls app module: loading certificates: open /etc/caddy/missing.pem: no such file or directory" >&2
      exit 1
    fi
    ;;
  'exec caddy-id')
    ${requireProxyLock}
    case "$3" in
      caddy) cat candidate-caddy.json ;;
      curl)
        [[ "$PROVISION_LIVE_READ_FAILS" == false ]] || exit 1
        cat active-caddy.json
        printf '\\n200\\n"/config/ abcd"'
        ;;
      *) exit 2 ;;
    esac
    ;;
esac
`
    : ""
}
`,
    systemctl: `
printf 'systemctl %s\\n' "$*" >> calls
case "$*" in
  'show --property=LoadState --value docker.service')
    printf '%s\\n' "$(< load-state)"
    exit "$PROVISION_QUERY_STATUS"
    ;;
  'show --property=ActiveState --value docker.service') echo "$PROVISION_ACTIVE_STATE" ;;
  'restart docker')
    ${requireProxyLock}
    printf 'local\\n' > driver
    touch daemon-restarted
    if [[ -f active-caddy.json ]]; then cp candidate-caddy.json active-caddy.json; fi
    ;;
  'enable --now docker') ${requireProxyLock} ;;
  *) exit 2 ;;
esac
`,
    "apt-get": `
printf 'apt-get %s\\n' "$*" >> calls
if [[ "$1" == install && "$3" == docker-ce ]]; then
  if (( PROVISION_APT_STATUS != 0 )); then
    echo "fixture apt install failed" >&2
    exit "$PROVISION_APT_STATUS"
  fi
  printf 'loaded\\n' > load-state
  printf '#!/usr/bin/env bash\\nexec bash ./docker-stub "$@"\\n' > docker
  chmod +x docker
fi
`,
    curl: 'printf "fixture signing key\\n" > "${@: -1}"',
    dpkg: "echo amd64",
    usermod: "exit 0",
    id: "exit 0",
    getent:
      'printf "deploy:x:1:1::%s/home:/bin/bash\\n" "$PROVISION_FIXTURE_ROOT"',
    // Apply the requested mode as `install -d -m` does, but skip the owner and
    // group, so the fixture does not need root.
    install:
      'if [[ "$*" == "-m 0755 -d ./apt/keyrings" ]]; then mkdir -p ./apt/keyrings; else mkdir -p "${@:8}" && chmod "$3" "${@:8}"; fi',
    // Fail only the staged Caddyfile; the SSH key files must still succeed.
    chown: `
if [[ "$PROVISION_CHOWN_FAILS" == true && "$*" == *Caddyfile* ]]; then exit 1; fi
[[ "$PROVISION_KEY_FAILS" != chown || "$*" != *authorized_keys* ]] || exit 1
printf '%s\\n' "$*" >> chown-calls
`,
    // Publishing the Caddyfile must happen under the proxy lock.
    mv: `
if [[ "$*" == *authorized_keys* ]]; then
  [[ "$PROVISION_KEY_FAILS" != mv ]] || exit 1
else
  ${requireProxyLock}
  [[ "$PROVISION_MV_FAILS" == false ]] || exit 1
fi
exec "${realMv}" "$@"
`,
    runuser: '[[ "$1 $2 $3" == "-u deploy --" ]] && exec "${@:4}"',
    "configure-docker-logs.sh": `
printf 'configure-docker-logs.sh %s\\n' "$*" >> calls
${requireProxyLock}
${useLogHelpers ? 'exec bash ./apply-docker-logs.sh "$@"' : ""}
route="$PROVISION_FIXTURE_ROOT/caddy/sites/api.caddy"
if [[ -f "$route" ]]; then
  printf '%s\\n' "$(< "$route")" > route-seen-by-log-setup
fi
`,
    "start-caddy.sh": `
${useLogHelpers ? 'if [[ "$1" == --check-routes-before-restart ]]; then exec bash ./check-caddy.sh "$@"; fi' : ""}
echo start-caddy.sh >> calls
[[ -f "$2/caddy/Caddyfile" ]] || exit 1
${requireProxyLock}
touch "$2/caddy-started"
`,
  })) {
    writeFileSync(join(dir, name), `#!/usr/bin/env bash\n${body}\n`, {
      mode: 0o755,
    });
  }
  if (useLogHelpers) {
    copyFileSync(
      join(root, "scripts/vps/configure-docker-logs.sh"),
      join(dir, "apply-docker-logs.sh"),
    );
    copyFileSync(
      join(root, "scripts/vps/start-caddy.sh"),
      join(dir, "check-caddy.sh"),
    );
  }
  const readCalls = (path) =>
    readFileSync(path, "utf8").trim().split("\n").filter(Boolean);
  const invocation = (prefix, env = {}) => {
    writeFileSync(calls, "");
    writeFileSync(dockerCalls, "");
    const [command, ...args] = [
      ...prefix,
      "bash",
      provision,
      join(dir, "key.pub"),
      "test@example.com",
    ];
    return [
      command,
      args,
      {
        cwd: dir,
        encoding: "utf8",
        env: {
          ...baseEnv,
          ...dockerEnv,
          PATH: dir,
          PROVISION_FIXTURE_ROOT: dir,
          PROVISION_QUERY_STATUS: String(queryStatus),
          PROVISION_APT_STATUS: String(aptStatus),
          PROVISION_NETWORK_MISSING: String(networkMissing),
          PROVISION_DAEMON_DOWN: String(daemonDown),
          PROVISION_ACTIVE_STATE: activeState,
          PROVISION_LIVE_READ_FAILS: String(liveReadFails),
          PROVISION_VALIDATE_FAILS: String(validateFails),
          PROVISION_CHOWN_FAILS: String(chownFails),
          PROVISION_MV_FAILS: String(mvFails),
          PROVISION_KEY_FAILS: keyFails ?? "",
          BASH_ENV: join(dir, "bash-env"),
          VPS_PROXY_LOCK_TIMEOUT: "0",
          ...env,
        },
      },
    ];
  };
  return {
    dir,
    caddyfile: join(dir, "caddy", "Caddyfile"),
    chownCalls: () => readCalls(join(dir, "chown-calls")),
    lock: join(dir, "state", ".proxy.lock"),
    route,
    routeSeenByLogSetup: join(dir, "route-seen-by-log-setup"),
    helperRan: () => existsSync(join(dir, "caddy-started")),
    calls: () => readCalls(calls),
    start: (env) => spawnProcessGroup(t, ...invocation([], env)),
    run: (prefix = []) => {
      const result = spawnSync(...invocation(prefix));
      return {
        ...result,
        calls: readCalls(calls),
        dockerCalls: readCalls(dockerCalls),
      };
    },
  };
}

const queryDockerUnit =
  "systemctl show --property=LoadState --value docker.service";
const installDockerEngine = [
  "apt-get update",
  "apt-get install -y ca-certificates curl",
  "apt-get update",
  "apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin",
];
const configureDockerAndCaddy = (fixture) => [
  `configure-docker-logs.sh ./daemon.json ${fixture.dir}`,
  "systemctl enable --now docker",
  "start-caddy.sh",
];
const networkCreateCalls = [
  `${systemDocker} network inspect delino`,
  `${systemDocker} network create delino`,
];

test(
  "provision rejects a parser-invalid deployment SSH key before changing the credential",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    const sshDir = join(fixture.dir, "home", ".ssh");
    const authorizedKeys = join(sshDir, "authorized_keys");
    const keyPath = join(fixture.dir, "key.pub");
    const sentinel = "previous authorized key\n";
    mkdirSync(sshDir, { recursive: true });
    writeFileSync(authorizedKeys, sentinel);
    writeFileSync(keyPath, "ssh-ed25519 AAAA parser-invalid fixture\n");

    const result = fixture.run();

    assert.equal(result.status, 1);
    assert.equal(result.stdout, "");
    assert.equal(
      result.stderr,
      `error: ${keyPath} does not hold one SSH public key.\n`,
    );
    assert.deepEqual(result.calls, []);
    assert.deepEqual(result.dockerCalls, []);
    assert.equal(readFileSync(authorizedKeys, "utf8"), sentinel);
  },
);

test(
  "provision installs the validated deployment SSH key with its restriction",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    const sshDir = join(fixture.dir, "home", ".ssh");
    const authorizedKeys = join(sshDir, "authorized_keys");
    const key = readFileSync(join(fixture.dir, "key.pub"), "utf8");
    mkdirSync(sshDir, { recursive: true });
    writeFileSync(authorizedKeys, "previous authorized key\n");

    const before = statSync(authorizedKeys).ino;

    const result = fixture.run();

    assert.equal(result.status, 0, result.stderr);
    assert.equal(readFileSync(authorizedKeys, "utf8"), `restrict ${key}`);
    assert.equal(statSync(authorizedKeys).mode & 0o777, 0o600);
    // A rename installs a new inode; an in-place truncation would keep it.
    assert.notEqual(statSync(authorizedKeys).ino, before);
    assert.deepEqual(readdirSync(sshDir), ["authorized_keys"]);
    // The staged file gets its owner before the rename publishes it.
    assert.ok(
      fixture
        .chownCalls()
        .some((call) =>
          call.startsWith(`deploy:deploy ${sshDir}/.authorized_keys.`),
        ),
    );
  },
);

test(
  "provision keeps the installed deployment key when it cannot write the replacement",
  { skip: skipProvision },
  (t) => {
    const previous = "restrict ssh-ed25519 AAAA previous\n";
    for (const keyFails of ["write", "chown", "mv"]) {
      const fixture = provisionFixture(t, { keyFails });
      const sshDir = join(fixture.dir, "home", ".ssh");
      const authorizedKeys = join(sshDir, "authorized_keys");
      mkdirSync(sshDir, { recursive: true });
      writeFileSync(authorizedKeys, previous, { mode: 0o600 });
      const before = statSync(authorizedKeys).ino;

      const result = fixture.run();

      assert.equal(result.status, 1, `${keyFails}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /error: could not (stage|install) the deployment key; .*authorized_keys is unchanged\./,
        keyFails,
      );
      assert.equal(readFileSync(authorizedKeys, "utf8"), previous, keyFails);
      assert.equal(statSync(authorizedKeys).ino, before, keyFails);
      assert.equal(statSync(authorizedKeys).mode & 0o777, 0o600, keyFails);
      assert.deepEqual(readdirSync(sshDir), ["authorized_keys"], keyFails);
      assert.equal(fixture.helperRan(), false, keyFails);
    }

    // A directory at the destination makes `mv` succeed by moving the staged
    // file into it.
    const blocked = provisionFixture(t);
    const blockedKeys = join(blocked.dir, "home", ".ssh", "authorized_keys");
    mkdirSync(blockedKeys, { recursive: true });
    const rejected = blocked.run();
    assert.equal(rejected.status, 1, rejected.stderr);
    assert.match(rejected.stderr, /authorized_keys is a directory\./);
    assert.deepEqual(readdirSync(dirname(blockedKeys)), ["authorized_keys"]);
    assert.deepEqual(readdirSync(blockedKeys), []);
    assert.equal(blocked.helperRan(), false);
  },
);

test(
  "provision completion guidance matches anonymous pulls of public server images",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);

    const result = fixture.run();

    assert.equal(result.status, 0, result.stderr);
    assert.match(
      result.stdout,
      /Done\. Next: make sure the server packages are public/,
    );
    assert.match(
      result.stdout,
      /pulls anonymously and needs no registry login/,
    );
    assert.match(result.stdout, /Infisical/);
    assert.match(result.stdout, /inbound firewall/);
    assert.doesNotMatch(result.stdout, /log in to the registry/);
  },
);

test(
  "provision creates the env snapshot directory with mode 0700 and keeps it on a rerun",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    const envDir = join(fixture.dir, "env");
    for (const attempt of ["first run", "rerun"]) {
      const result = fixture.run();
      assert.equal(result.status, 0, result.stderr);
      assert.equal(statSync(envDir).mode & 0o777, 0o700, attempt);
    }
  },
);

test(
  "provision creates the network on the system daemon",
  { skip: skipProvision },
  (t) => {
    for (const endpoint of alternateDockerSelectors) {
      const fixture = provisionFixture(t, { endpoint, networkMissing: true });
      const result = fixture.run();
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(result.dockerCalls, networkCreateCalls, endpoint);
      assert.ok(fixture.helperRan());
    }
  },
);

test(
  "provision fails when the system Docker daemon is unavailable",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t, {
      endpoint: "context",
      daemonDown: true,
    });
    const result = fixture.run();
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Cannot connect to the system Docker daemon/);
    assert.doesNotMatch(result.stdout, /Done/);
    assert.deepEqual(result.dockerCalls, networkCreateCalls);
    assert.equal(fixture.helperRan(), false);
  },
);

test(
  "provision installs Engine on a CLI-only host and skips apt on rerun",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t, { loadState: "not-found" });
    const first = fixture.run();
    assert.equal(first.status, 0, first.stderr);
    assert.deepEqual(first.calls, [
      queryDockerUnit,
      ...installDockerEngine,
      ...configureDockerAndCaddy(fixture),
    ]);
    const second = fixture.run();
    assert.equal(second.status, 0, second.stderr);
    assert.deepEqual(second.calls, [
      queryDockerUnit,
      ...configureDockerAndCaddy(fixture),
    ]);
  },
);

test(
  "provision reaches log setup and startup with a loaded but stopped Docker unit",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    const result = fixture.run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      queryDockerUnit,
      ...configureDockerAndCaddy(fixture),
    ]);
  },
);

test(
  "provision installs Engine when the Docker CLI is absent",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t, { cli: false });
    const result = fixture.run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      ...installDockerEngine,
      ...configureDockerAndCaddy(fixture),
    ]);
  },
);

test(
  "provision stops before log setup when the Engine install fails",
  { skip: skipProvision },
  (t) => {
    const result = provisionFixture(t, {
      loadState: "not-found",
      aptStatus: 42,
    }).run();
    assert.equal(result.status, 42, result.stderr);
    assert.match(result.stderr, /fixture apt install failed/);
    assert.deepEqual(result.calls, [queryDockerUnit, ...installDockerEngine]);
  },
);

test(
  "provision stops before apt or log setup when it cannot establish the Docker unit state",
  { skip: skipProvision },
  (t) => {
    for (const [options, diagnostic] of [
      [
        { loadState: "", queryStatus: 1 },
        /could not query the load state of docker\.service/,
      ],
      [
        { loadState: "unknown" },
        /unexpected load state for docker\.service: unknown/,
      ],
    ]) {
      const result = provisionFixture(t, options).run();
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, diagnostic);
      assert.deepEqual(result.calls, [queryDockerUnit]);
    }
  },
);

test(
  "provision checks the live Caddy address and protocol before restarting Docker",
  {
    skip: skipProvision || caddyReloadFixture.skip,
  },
  (t) => {
    const hostname = "api.example.com";
    const config = (dial, transport) =>
      JSON.stringify({
        apps: {
          http: {
            servers: {
              srv0: {
                routes: [
                  {
                    match: [{ host: [hostname] }],
                    handle: [
                      {
                        handler: "subroute",
                        routes: [
                          {
                            handle: [
                              {
                                handler: "reverse_proxy",
                                upstreams: [{ dial }],
                                transport,
                              },
                            ],
                          },
                        ],
                      },
                    ],
                  },
                ],
              },
            },
          },
        },
      });
    const live = config("api-old:8080", {
      protocol: "http",
      versions: ["h2c"],
    });
    for (const {
      candidate,
      driver = "json-file",
      onDisk = "json-file",
      liveReadFails = false,
      validateFails = false,
      // Whether the guard reaches `caddy validate` (it needs a live restart
      // that the route check lets through).
      validated = false,
      diagnostic,
    } of [
      {
        candidate: config("api-pending:8080", {
          protocol: "http",
          versions: ["h2c"],
        }),
        diagnostic: /would change the Caddy route for api\.example\.com/,
      },
      {
        candidate: config("api-old:8080"),
        onDisk: "local",
        diagnostic: /would change the Caddy route for api\.example\.com/,
      },
      {
        candidate: live,
        liveReadFails: true,
        diagnostic: /could not read the live Caddy configuration and tag/,
      },
      {
        // The Caddyfile adapts and keeps every route, but Caddy cannot start
        // with it, so the restart would take the only proxy down.
        candidate: live,
        validateFails: true,
        validated: true,
        diagnostic:
          /running caddy container's image cannot start with the provisioning Caddyfile; Docker is not restarted/,
      },
      { candidate: live, validated: true },
      { candidate: live, onDisk: "local", validated: true },
      {
        candidate: live,
        onDisk: "local",
        driver: "local",
        liveReadFails: true,
      },
    ]) {
      const fixture = provisionFixture(t, {
        useLogHelpers: true,
        liveReadFails,
        validateFails,
      });
      mkdirSync(dirname(fixture.route), { recursive: true });
      mkdirSync(dirname(fixture.lock), { recursive: true });
      const daemonConfig = join(fixture.dir, "daemon.json");
      const originalDaemon = `{ "log-driver": "${onDisk}" }\n`;
      writeFileSync(daemonConfig, originalDaemon);
      writeFileSync(join(fixture.dir, "driver"), `${driver}\n`);
      writeFileSync(join(fixture.dir, "candidate-caddy.json"), candidate);
      const recovery = new Map([
        [fixture.route, "# pending site\n"],
        [`${fixture.route}.previous`, "# previous site\n"],
        [join(fixture.dir, "state", "api.current"), "active image\n"],
        [join(fixture.dir, "active-caddy.json"), live],
      ]);
      for (const [path, content] of recovery) writeFileSync(path, content);
      writeFileSync(fixture.caddyfile, "# original Caddyfile\n");

      const result = fixture.run();
      if (diagnostic) {
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, diagnostic);
        assert.equal(fixture.helperRan(), false);
        assert.ok(!result.calls.includes("systemctl restart docker"));
        assert.equal(readFileSync(daemonConfig, "utf8"), originalDaemon);
        assert.equal(
          readFileSync(fixture.caddyfile, "utf8"),
          "# original Caddyfile\n",
        );
      } else {
        assert.equal(result.status, 0, result.stderr);
        assert.equal(fixture.helperRan(), true);
        assert.equal(
          result.calls.includes("systemctl restart docker"),
          driver !== "local",
        );
        assert.match(
          readFileSync(fixture.caddyfile, "utf8"),
          /email test@example\.com/,
        );
        assert.equal(
          JSON.parse(readFileSync(daemonConfig, "utf8"))["log-driver"],
          "local",
        );
      }
      assert.equal(result.dockerCalls.includes(caddyRead), driver !== "local");
      // The guard validates the Caddyfile with the image of the running
      // container, in a temporary container without network or live volumes.
      const validations = result.dockerCalls.filter((call) =>
        call.includes(" caddy validate "),
      );
      if (validated) {
        assert.equal(validations.length, 1, String(validations));
        assert.equal(
          validations[0].replace(
            /caddy-check-validate-\d+/,
            "caddy-check-validate-PID",
          ),
          `docker --host ${systemDockerHost} run --rm --name caddy-check-validate-PID --network none --volume ${fixture.dir}/caddy:/etc/caddy:ro --tmpfs /data --tmpfs /config fixture-image caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile`,
        );
      } else {
        assert.deepEqual(validations, []);
      }
      for (const [path, content] of recovery) {
        assert.equal(readFileSync(path, "utf8"), content);
      }
    }
  },
);

test(
  "provision permits a first restart when Docker has no managed proxy",
  {
    skip: skipProvision || caddyReloadFixture.skip,
  },
  (t) => {
    for (const options of [
      {},
      { daemonDown: true, activeState: "inactive" },
      { daemonDown: true, activeState: "active" },
    ]) {
      const fixture = provisionFixture(t, { useLogHelpers: true, ...options });
      const result = fixture.run();
      const permitted = options.activeState !== "active";
      assert.equal(result.status, permitted ? 0 : 1, result.stderr);
      assert.equal(
        result.calls.includes("systemctl restart docker"),
        permitted,
      );
      assert.equal(fixture.helperRan(), permitted);
      if (!permitted) {
        assert.match(result.stderr, /cannot look up the caddy container/);
        assert.equal(existsSync(join(fixture.dir, "daemon.json")), false);
      }
    }
  },
);

test(
  "provision holds the proxy lock through start-caddy and preserves its inode",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    const first = fixture.run();
    assert.equal(first.status, 0, first.stderr);
    assert.ok(fixture.helperRan());
    const { ino } = statSync(fixture.lock);
    const second = fixture.run();
    assert.equal(second.status, 0, second.stderr);
    assert.deepEqual(second.calls, [
      queryDockerUnit,
      ...configureDockerAndCaddy(fixture),
    ]);
    assert.equal(statSync(fixture.lock).ino, ino);
  },
);

test(
  "provision waits for a route rollback before configuring Docker or Caddy",
  { skip: skipProvision || (!hasPgrep && "pgrep is not installed") },
  async (t) => {
    const fixture = provisionFixture(t);
    mkdirSync(dirname(fixture.lock), { recursive: true });
    mkdirSync(dirname(fixture.route), { recursive: true });
    writeFileSync(fixture.route, "# uncommitted route\n");
    const ready = join(fixture.dir, "proxy-locked");
    const lock = spawnProcessGroup(t, "bash", [
      "-c",
      'exec 9>> "$1"; flock 9 && touch "$2" && read -r _',
      "bash",
      fixture.lock,
      ready,
    ]);
    await waitFor(() => existsSync(ready), "the proxy lock to be held");
    const run = fixture.start({
      VPS_PROXY_LOCK_TIMEOUT: "",
      VPS_LOCK_TIMEOUT: "20",
    });
    await waitForLockWait(run, "provisioning to wait for the proxy lock");
    assert.deepEqual(fixture.calls(), [queryDockerUnit]);

    const restoredRoute = "# restored route\n";
    writeFileSync(fixture.route, restoredRoute);
    lock.child.stdin.end("release\n");
    assert.equal((await lock.done).status, 0);

    const result = await run.done;
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(fixture.calls(), [
      queryDockerUnit,
      ...configureDockerAndCaddy(fixture),
    ]);
    assert.equal(
      readFileSync(fixture.routeSeenByLogSetup, "utf8"),
      restoredRoute,
    );
    assert.ok(fixture.helperRan());
  },
);

test(
  "provision leaves Docker and Caddy untouched when the proxy lock is unavailable",
  { skip: skipProvision },
  (t) => {
    const fixture = provisionFixture(t);
    mkdirSync(dirname(fixture.lock), { recursive: true });
    mkdirSync(dirname(fixture.caddyfile), { recursive: true });
    writeFileSync(fixture.lock, "");
    const previous = "# existing configuration\n";
    writeFileSync(fixture.caddyfile, previous);

    const contended = fixture.run(["flock", fixture.lock]);
    assert.equal(contended.status, 1, contended.stderr);
    assert.match(
      contended.stderr,
      /could not acquire the proxy lock .*wait limit: 0 seconds/,
    );
    assert.deepEqual(contended.calls, [queryDockerUnit]);
    assert.deepEqual(contended.dockerCalls, []);
    assert.equal(readFileSync(fixture.caddyfile, "utf8"), previous);
    assert.equal(fixture.helperRan(), false);

    rmSync(fixture.lock);
    mkdirSync(fixture.lock);
    const cannotOpen = fixture.run();
    assert.equal(cannotOpen.status, 1, cannotOpen.stderr);
    assert.match(cannotOpen.stderr, /could not open the proxy lock file/);
    assert.deepEqual(cannotOpen.calls, [queryDockerUnit]);
    assert.deepEqual(cannotOpen.dockerCalls, []);
    assert.equal(readFileSync(fixture.caddyfile, "utf8"), previous);
    assert.equal(fixture.helperRan(), false);
  },
);

test(
  "provision publishes the Caddyfile by rename and keeps the previous file when staging or install fails",
  { skip: skipProvision },
  (t) => {
    const previous = "# existing configuration\n";
    const stagedNames = (fixture) =>
      readdirSync(dirname(fixture.caddyfile)).filter((name) =>
        name.startsWith(".Caddyfile"),
      );
    for (const options of [{ chownFails: true }, { mvFails: true }]) {
      const fixture = provisionFixture(t, options);
      mkdirSync(dirname(fixture.caddyfile), { recursive: true });
      writeFileSync(fixture.caddyfile, previous);
      const before = statSync(fixture.caddyfile).ino;

      const result = fixture.run();

      assert.equal(result.status, 1, result.stderr);
      assert.match(
        result.stderr,
        /error: could not (stage|install) the Caddyfile; .*Caddyfile is unchanged\./,
      );
      assert.equal(readFileSync(fixture.caddyfile, "utf8"), previous);
      assert.equal(statSync(fixture.caddyfile).ino, before);
      assert.deepEqual(stagedNames(fixture), []);
      assert.equal(fixture.helperRan(), false);
    }

    // A directory at the destination makes `mv` succeed by moving the staged
    // file into it, so provisioning must reject it before it stages anything.
    const blocked = provisionFixture(t);
    mkdirSync(blocked.caddyfile, { recursive: true });
    const rejected = blocked.run();
    assert.equal(rejected.status, 1, rejected.stderr);
    assert.match(
      rejected.stderr,
      /error: could not install the Caddyfile; .*Caddyfile is a directory\./,
    );
    assert.deepEqual(readdirSync(blocked.caddyfile), []);
    assert.deepEqual(stagedNames(blocked), []);
    assert.deepEqual(
      rejected.dockerCalls.filter((call) => call.includes("network")),
      [],
    );
    assert.equal(blocked.helperRan(), false);
    assert.ok(!rejected.calls.includes("start-caddy.sh"));

    const fixture = provisionFixture(t);
    mkdirSync(dirname(fixture.caddyfile), { recursive: true });
    writeFileSync(fixture.caddyfile, previous);
    const before = statSync(fixture.caddyfile).ino;

    const result = fixture.run();

    // The `mv` stub fails unless provision.sh holds the proxy lock.
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(fixture.caddyfile, "utf8"),
      "{\n\temail test@example.com\n}\n\n# One route file per server, written by scripts/ci/vps-deploy.sh.\nimport sites/*.caddy\n",
    );
    assert.equal(statSync(fixture.caddyfile).mode & 0o777, 0o644);
    // A rename installs a new inode; an in-place truncation would keep it.
    assert.notEqual(statSync(fixture.caddyfile).ino, before);
    assert.deepEqual(stagedNames(fixture), []);
    assert.ok(fixture.helperRan());
  },
);

// --- start-caddy.sh --------------------------------------------------------

const startCaddy = join(root, "scripts/vps/start-caddy.sh");
const caddyImage = `caddy:2.11.9@sha256:${"c".repeat(64)}`;

// Runs start-caddy.sh against a stubbed `docker`. Stub behavior:
//   container     stores the current image, running flag and log driver.
//                 A missing file represents a missing container.
//   STUB_DAEMON_LOG_DRIVER  the default driver for a run without --log-driver.
//   STUB_FAIL     the `docker` subcommand that prints a daemon error and
//                 fails (for example `start`).
//   STUB_NO_IMAGE set when the pinned image is not local: `docker image
//                 inspect` fails, as for an image that was never pulled.
//   STUB_STATE    the container state that the readiness check reads
//                 (default `running`); STUB_STATE_GONE makes that read fail.
//   STUB_LIST_FAIL makes the container name lookup fail.
//   STUB_INSPECT_FAIL makes the initial settings inspection fail.
//   STUB_INSPECT_SETTINGS overrides the output of the settings inspection.
//   STUB_RACING_CONTAINER claims the name just before the run command.
//   STUB_WGET_FAILS  the number of readiness probes that fail before one
//                 succeeds, or `always`.
//   wgetMessages  one diagnostic for each failed probe, in order. An empty
//                 string, and each probe after the last one, prints a blank
//                 line. Without it, each failure prints STUB_WGET_MESSAGE.
//   STUB_STATE_DELAY stalls the state read.
//   STUB_WGET_DELAY delays the admin probe.
//   STUB_WGET_IGNORES_TERM makes the probe and its sleep ignore SIGTERM.
// The readiness wait runs with a short deadline and interval.
function setupCaddy(
  t,
  {
    inspect,
    logDriver = "local",
    daemonLogDriver = "local",
    fail,
    noImage,
    args,
    state,
    gone,
    wgetFails,
    wgetMessages,
    allowLateProbe,
    shortCheckLimit,
    endpoint,
    env: extra,
  } = {},
) {
  const dir = scratch(t);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  const container = join(dir, "container");
  if (inspect !== undefined)
    writeFileSync(container, `${inspect} ${logDriver}\n`);
  shellStub(
    bin,
    "docker",
    `if [[ "\${DOCKER_CONTEXT:-}" || "$1" != --host || "$2" != "${systemDockerHost}" ]]; then
  echo "Docker command did not select the system daemon" >&2
  exit 2
fi
shift 2
if [[ "\${STUB_FAIL:-}" == "$1" && "\${3:-}" != wget && ( "$1" != run || "$2" != --rm ) ]]; then
  echo "Error response from daemon: stub $1 failed" >&2
  exit 1
fi
case "$1" in
  container)
    case "$2" in
      ls)
        if [[ -n "\${STUB_LIST_FAIL:-}" ]]; then
          echo "Error response from daemon: stub container lookup failed" >&2
          exit 1
        fi
        if [[ -f "$STUB_DIR/container" ]]; then echo caddy-id; fi
        ;;
      inspect)
        if [[ -n "\${STUB_INSPECT_FAIL:-}" ]]; then
          echo "Error response from daemon: stub inspect failed" >&2
          exit 1
        fi
        if [[ -v STUB_INSPECT_SETTINGS ]]; then
          printf '%s\\n' "$STUB_INSPECT_SETTINGS"
        else
          read -r image running driver < "$STUB_DIR/container"
          printf '%s|%s|%s\\n' "$image" "$running" "$driver"
        fi
        ;;
      *) exit 1 ;;
    esac
    ;;
  inspect)
    if [[ "$3" == "{{.State.Status}}" ]]; then
      # A child sleep can keep the captured output pipe open if Bash job
      # control puts it in a separate process group.
      if [[ -n "\${STUB_STATE_DELAY:-}" ]]; then exec sleep "$STUB_STATE_DELAY"; fi
      [[ -z "\${STUB_STATE_GONE:-}" ]] || { echo "Error: No such object: caddy" >&2; exit 1; }
      echo "\${STUB_STATE:-running}"
    else
      exit 1
    fi
    ;;
  image)
    if [[ "$2" == "inspect" && -n "\${STUB_NO_IMAGE:-}" ]]; then exit 1; fi
    ;;
  rm)
    # A temporary check container exists only while a check hangs; the daemon
    # removes a finished one itself (--rm), as the real error shows.
    if [[ "$3" == caddy-check-* ]]; then
      echo "$3" >> "$STUB_DIR/removed-checks"
      if [[ -f "$STUB_DIR/check-container" ]]; then
        rm -f "$STUB_DIR/check-container"
      else
        echo "Error response from daemon: No such container: $3" >&2
        exit 1
      fi
    else
      rm "$STUB_DIR/container"
    fi ;;
  run)
    if [[ "$2" == --rm && "$*" == *" caddy validate "* ]]; then
      if [[ -n "\${STUB_VALIDATE_HANG:-}" ]]; then
        # The container outlives the killed client and keeps its name.
        echo "$4" > "$STUB_DIR/check-container"
        exec sleep 60
      fi
      if [[ -n "\${STUB_VALIDATE_FAIL:-}" ]]; then
        echo "Error: loading tls app module: loading certificates: open /etc/caddy/missing.pem: no such file or directory" >&2
        exit 1
      fi
      echo "Valid configuration" >&2
      exit 0
    fi
    if [[ "$2" == --rm ]]; then
      if [[ -n "\${STUB_ADAPT_HANG:-}" ]]; then
        echo "$4" > "$STUB_DIR/check-container"
        exec sleep 60
      fi
      printf '{}\\n'
      exit 0
    fi
    if [[ -n "\${STUB_RACING_CONTAINER:-}" ]]; then
      printf '%s\\n' "$STUB_RACING_CONTAINER" > "$STUB_DIR/container"
      echo 'Error response from daemon: the container name "/caddy" is already in use' >&2
      exit 1
    fi
    driver="$STUB_DAEMON_LOG_DRIVER"
    for (( i = 1; i < $#; i++ )); do
      if [[ "\${!i}" == --log-driver ]]; then
        next=$((i + 1))
        driver="\${!next}"
      fi
    done
    printf '%s true %s\\n' "\${!#}" "$driver" > "$STUB_DIR/container"
    ;;
  exec)
    if [[ "$2" == caddy-id && "$3" == caddy && "$4" == adapt ]]; then
      printf '{}\\n'
    elif [[ "$2" == caddy-id && "$3" == curl ]]; then
      printf '{}\\n200\\n"/config/ abcd"'
    elif [[ "$2" == -i && "$3" == caddy-id && "$4" == curl ]]; then
      cmp -s <(printf '{}\\n') - || exit 1
      printf '200'
    elif [[ "$*" == *wget* ]]; then
      if [[ -n "\${STUB_WGET_IGNORES_TERM:-}" ]]; then trap '' TERM; fi
      if [[ -n "\${STUB_WGET_DELAY:-}" ]]; then sleep "$STUB_WGET_DELAY"; fi
      count="$(cat "$STUB_DIR/wget.count" 2> /dev/null || echo 0)"
      echo $((count + 1)) > "$STUB_DIR/wget.count"
      if [[ "\${STUB_WGET_FAILS:-0}" == always ]] || (( count < \${STUB_WGET_FAILS:-0} )); then
        if [[ -f "$STUB_DIR/wget.messages" ]]; then
          message="$(sed -n "$((count + 1))p" "$STUB_DIR/wget.messages")"
        else
          message="\${STUB_WGET_MESSAGE:-}"
          if [[ -z "$message" ]]; then message="wget: can't connect to remote host"; fi
        fi
        printf '%b\\n' "$message" >&2
        exit 1
      fi
    fi
    ;;
esac`,
  );
  const env = {
    ...baseEnv,
    ...provisioningDockerEnv(dir, endpoint),
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
  };
  env.STUB_DIR = dir;
  env.STUB_DAEMON_LOG_DRIVER = daemonLogDriver;
  if (fail !== undefined) env.STUB_FAIL = fail;
  if (noImage) env.STUB_NO_IMAGE = "1";
  if (state !== undefined) env.STUB_STATE = state;
  if (gone) env.STUB_STATE_GONE = "1";
  if (wgetFails !== undefined) env.STUB_WGET_FAILS = String(wgetFails);
  if (wgetMessages !== undefined)
    writeFileSync(join(dir, "wget.messages"), `${wgetMessages.join("\n")}\n`);
  env.START_CADDY_READY_TIMEOUT = "2";
  env.START_CADDY_READY_INTERVAL = "0.1";
  if (shortCheckLimit) {
    // Shorten the 25-second limit of the replacement checks for the test.
    env.BASH_ENV = join(dir, "timeout.bash");
    writeFileSync(
      env.BASH_ENV,
      `timeout() {
        if [[ "$2" == 25s ]]; then
          command timeout "$1" 0.5s "\${@:3}"
        else
          command timeout "$@"
        fi
      }
`,
    );
  }
  if (allowLateProbe) {
    // Let the probe return success past the deadline to test the final check.
    env.BASH_ENV = join(dir, "timeout.bash");
    writeFileSync(
      env.BASH_ENV,
      `timeout() {
        if [[ "$3" == docker && "$6" == exec ]]; then
          shift 2
          "$@"
        else
          command timeout "$@"
        fi
      }
`,
    );
  }
  Object.assign(env, extra);
  return (overrides = {}) => {
    writeFileSync(join(dir, "calls.log"), "");
    const startedAt = performance.now();
    const result = spawnSync(
      "bash",
      [startCaddy, ...(args ?? [caddyImage, "/srv/delino", "delino"])],
      { encoding: "utf8", env: { ...env, ...overrides } },
    );
    return {
      ...result,
      dir,
      elapsedMs: performance.now() - startedAt,
      calls: normalizeCaddyCheckCalls(
        readFileSync(join(dir, "calls.log"), "utf8")
          .trim()
          .split("\n")
          .filter(Boolean),
      ),
      container: existsSync(container)
        ? readFileSync(container, "utf8").trim()
        : null,
    };
  };
}

function runCaddy(t, options) {
  return setupCaddy(t, options)();
}

// start-caddy names each temporary check container after its process ID, so
// that a leftover from an earlier run cannot clash. Replace the ID so recorded
// calls stay comparable.
const normalizeCaddyCheckCalls = (calls) =>
  calls.map((call) =>
    call.replace(/(caddy-check-(?:adapt|validate))-\d+/g, "$1-PID"),
  );

const caddyZeroDeadline = {
  skip: skip || deadlineSkipReason({ needsTimeout: false }),
};

const caddyRun = `${systemDocker} run --detach --name caddy --network delino --restart unless-stopped --log-driver local --publish 80:80 --publish 443:443 --publish 443:443/udp --volume /srv/delino/caddy:/etc/caddy:ro --volume caddy-data:/data --volume caddy-config:/config ${caddyImage}`;
const caddyList = `${systemDocker} container ls --all --no-trunc --filter name=^/caddy$ --format {{.ID}}`;
const caddyInspect = `${systemDocker} container inspect --format {{.Config.Image}}|{{.State.Running}}|{{.HostConfig.LogConfig.Type}} caddy-id`;
const caddyRemove = `${systemDocker} rm --force caddy-id`;
const caddyStart = `${systemDocker} start caddy`;
const caddyState = `${systemDocker} inspect --format {{.State.Status}} caddy`;
const caddyProbe = `${systemDocker} exec caddy wget -q -T 2 -O /dev/null http://127.0.0.1:2019/config/`;
const oldCaddyImage = `caddy:2.10.0@sha256:${"a".repeat(64)}`;
const caddyImageInspect = `${systemDocker} image inspect ${caddyImage}`;
const caddyPull = `${systemDocker} pull ${caddyImage}`;
const caddyAdapt = `${systemDocker} exec caddy-id caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile`;
const caddyReplacementAdapt = (root = "/srv/delino") =>
  `${systemDocker} run --rm --name caddy-check-adapt-PID --network none --volume ${root}/caddy:/etc/caddy:ro ${caddyImage} caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile`;
const caddyReplacementValidate = (root = "/srv/delino") =>
  `${systemDocker} run --rm --name caddy-check-validate-PID --network none --volume ${root}/caddy:/etc/caddy:ro --tmpfs /data --tmpfs /config ${caddyImage} caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile`;
// The cleanup of a temporary check container after a failed or timed-out check.
const caddyCheckRemove = (check) =>
  `${systemDocker} rm --force caddy-check-${check}-PID`;
const caddyAdminOptions =
  "curl --disable --silent --show-error --noproxy * --max-time 20";
const caddyAdminUrl = "http://127.0.0.1:2019/config/";
const caddyRead = `${systemDocker} exec caddy-id ${caddyAdminOptions} --fail --write-out \\n%{http_code}\\n%header{etag} ${caddyAdminUrl}`;
const caddyLoad = `${systemDocker} exec -i caddy-id ${caddyAdminOptions} --header If-Match: "/config/ abcd" --header Content-Type: application/json --header Caddy-Config-Source-File: /etc/caddy/Caddyfile --header Caddy-Config-Source-Adapter: caddyfile --data-binary @- --output /dev/stderr --write-out %{http_code} ${caddyAdminUrl}`;
const caddyReloadReadiness = [
  `${systemDocker} inspect --format {{.State.Status}} caddy-id`,
  `${systemDocker} exec caddy-id wget -q -T 2 -O /dev/null ${caddyAdminUrl}`,
];
const caddyReload = [...caddyReloadReadiness, caddyAdapt, caddyRead, caddyLoad];
const caddyLogs = `DOCKER_CONTEXT= ${systemDocker} logs caddy`;

test(
  "start-caddy uses the system daemon for create, start and reload",
  caddyReloadFixture,
  (t) => {
    for (const endpoint of alternateDockerSelectors) {
      for (const [inspect, operations] of [
        [undefined, [caddyImageInspect, caddyRun, caddyState, caddyProbe]],
        [
          `${caddyImage} false`,
          [caddyInspect, caddyStart, caddyState, caddyProbe],
        ],
        [`${caddyImage} true`, [caddyInspect, ...caddyReload]],
      ]) {
        const result = runCaddy(t, { endpoint, inspect });
        assert.equal(result.status, 0, result.stderr);
        assert.deepEqual(result.calls, [caddyList, ...operations], endpoint);
      }
    }
  },
);

test("start-caddy creates a missing container", caddyReadiness, (t) => {
  const result = runCaddy(t, { daemonLogDriver: "json-file" });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.container, `${caddyImage} true local`);
  assert.deepEqual(result.calls, [
    caddyList,
    caddyImageInspect,
    caddyRun,
    caddyState,
    caddyProbe,
  ]);
});

test("start-caddy reloads a running container", caddyReloadFixture, (t) => {
  const result = runCaddy(t, { inspect: `${caddyImage} true` });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [caddyList, caddyInspect, ...caddyReload]);
});

function reloadCaddyUnderLock(setup, env = {}) {
  writeFileSync(join(setup.dir, "calls.log"), "");
  return spawnSync(
    realFlock,
    [
      join(setup.deployRoot, "state/.proxy.lock"),
      "bash",
      startCaddy,
      caddyImage,
      setup.deployRoot,
      "delino",
    ],
    { encoding: "utf8", env: setup.spawnEnv(env) },
  );
}

test(
  "start-caddy blocks a retained route after a lost load until deployment reconciles it",
  { skip: skipVps },
  (t) => {
    const oldState = {
      old: ["old1"],
      route: oldApiRoute,
      state: `${olderImage}\n`,
      previous: `${oldestImage}\n`,
    };
    for (const settings of [
      undefined,
      `${oldCaddyImage}|true|local`,
      `${caddyImage}|true|json-file`,
    ]) {
      for (const existing of [true, false]) {
        const setup = setupVps(t, httpArgs, existing ? oldState : {});
        const lost = executeVps(setup, httpArgs, { STUB_RELOAD: "lost" });
        assert.equal(lost.status, 1, lost.stderr);
        assert.match(lost.stderr, /route switch for api is unresolved/);
        const site = "caddy/sites/api.caddy";
        const backup = `${site}.previous.${vpsDeploymentUuid.replaceAll("-", "")}`;
        const paths = [site, backup, "state/api.current", "state/api.previous"];
        const before = paths.map(setup.read);
        const liveFile = join(setup.dir, "active-caddy.json");
        const active = readFileSync(liveFile, "utf8");
        assert.match(before[0], new RegExp(expectedApiDial));
        assert.deepEqual(
          before.slice(1),
          existing
            ? [oldState.route, oldState.state, oldState.previous]
            : [undefined, undefined, undefined],
        );

        const checkCalls = [
          caddyList,
          caddyInspect,
          ...(settings
            ? [caddyImageInspect, caddyReplacementAdapt(setup.deployRoot)]
            : [...caddyReloadReadiness, caddyAdapt]),
          caddyRead,
        ];
        const blocked = reloadCaddyUnderLock(setup, {
          STUB_CADDY_SETTINGS: settings,
        });
        assert.equal(blocked.status, 1, blocked.stderr);
        assert.match(
          blocked.stderr,
          /api\.example\.com.*deployment or rollback/,
        );
        assert.deepEqual(setup.calls(), checkCalls);
        assert.equal(readFileSync(liveFile, "utf8"), active);
        assert.deepEqual(paths.map(setup.read), before);
        assert.equal(existsSync(join(setup.dir, "removed-old1")), false);

        const retryUuid = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c";
        writeFileSync(join(setup.dir, "id-source"), `${retryUuid}\n`);
        const retry = executeVps(setup, httpArgs, {}, undefined);
        assert.equal(retry.status, 0, retry.stderr);
        const dial = `api-${retryUuid.replaceAll("-", "")}:8080`;
        assert.equal(activeDial(setup.dir), dial);
        assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
        assert.equal(
          setup.read("state/api.previous"),
          existing ? oldState.state : undefined,
        );
        const email = "updated@example.com";
        const reload = reloadCaddyUnderLock(setup, {
          STUB_CADDY_SETTINGS: settings,
          STUB_CADDY_EMAIL: email,
        });
        assert.equal(reload.status, 0, reload.stderr);
        if (settings) {
          assert.deepEqual(setup.calls(), [
            ...checkCalls,
            caddyReplacementValidate(setup.deployRoot),
            caddyRemove,
            caddyRun.replace("/srv/delino", setup.deployRoot),
            caddyState,
            caddyProbe,
          ]);
        } else {
          assert.deepEqual(setup.calls().slice(0, -1), checkCalls);
          assert.match(
            setup.calls().at(-1),
            /exec -i caddy-id .*If-Match: "\/config\/ [0-9a-f]+"/,
          );
          const live = JSON.parse(readFileSync(liveFile, "utf8"));
          assert.equal(
            live.apps.tls.automation.policies[0].issuers[0].email,
            email,
          );
        }
        assert.equal(activeDial(setup.dir), dial);
      }
    }
  },
);

test(
  "start-caddy blocks removal of a live service route",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, httpArgs, { route: oldApiRoute });
    rmSync(join(setup.deployRoot, "caddy/sites/api.caddy"));
    mkdirSync(join(setup.deployRoot, "state"));
    const result = reloadCaddyUnderLock(setup);
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /api\.example\.com.*deployment or rollback/);
    assert.deepEqual(setup.calls(), [
      caddyList,
      caddyInspect,
      ...caddyReloadReadiness,
      caddyAdapt,
      caddyRead,
    ]);
    assert.equal(activeDial(setup.dir), "api-old:8080");
  },
);

test(
  "start-caddy keeps the live proxy when a Caddyfile adapts but fails startup validation",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, httpArgs);
    const api = executeVps(setup, httpArgs);
    assert.equal(api.status, 0, api.stderr);
    const liveFile = join(setup.dir, "active-caddy.json");
    const active = readFileSync(liveFile, "utf8");
    const result = reloadCaddyUnderLock(setup, {
      STUB_CADDY_SETTINGS: `${oldCaddyImage}|true|local`,
      STUB_CADDY_VALIDATE_FAIL: "1",
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /missing\.pem: no such file/);
    assert.match(result.stderr, /replacement Caddy image cannot start/);
    // The adapted routes match the live ones, yet nothing removes the proxy.
    assert.deepEqual(setup.calls(), [
      caddyList,
      caddyInspect,
      caddyImageInspect,
      caddyReplacementAdapt(setup.deployRoot),
      caddyRead,
      caddyReplacementValidate(setup.deployRoot),
      caddyCheckRemove("validate"),
    ]);
    assert.equal(readFileSync(liveFile, "utf8"), active);
  },
);

test(
  "start-caddy keeps service routes that list several host names",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, relayArgs, {
      prepare: (root) =>
        writeFileSync(join(root, "env/worker.env"), "LOG_LEVEL=info\n"),
    });
    const api = executeVps(setup, relayArgs);
    assert.equal(api.status, 0, api.stderr);
    const worker = executeVps(setup, [
      ...workerArgs.slice(0, 3),
      "worker.example.com,shared.example.com",
      ...workerArgs.slice(4),
    ]);
    assert.equal(worker.status, 0, worker.stderr);
    const dials = ["relay.example.com", "shared.example.com"].map((host) =>
      activeDial(setup.dir, host),
    );
    const email = "updated@example.com";
    const reload = reloadCaddyUnderLock(setup, { STUB_CADDY_EMAIL: email });
    assert.equal(reload.status, 0, reload.stderr);
    assert.match(
      setup.calls().at(-1),
      /exec -i caddy-id .*If-Match: "\/config\/ [0-9a-f]+"/,
    );
    const live = JSON.parse(
      readFileSync(join(setup.dir, "active-caddy.json"), "utf8"),
    );
    assert.equal(live.apps.tls.automation.policies[0].issuers[0].email, email);
    assert.deepEqual(
      live.apps.http.servers.srv0.routes.map((route) => route.match),
      [
        [{ host: ["api.example.com", "relay.example.com"] }],
        [{ host: ["worker.example.com", "shared.example.com"] }],
      ],
    );
    assert.deepEqual(
      ["relay.example.com", "shared.example.com"].map((host) =>
        activeDial(setup.dir, host),
      ),
      dials,
    );
  },
);

test(
  "start-caddy preserves the effective upstream protocol before reload and replacement",
  { skip: skipVps },
  (t) => {
    const h2c = { protocol: "http", versions: ["h2c"] };
    const explicitHttp = { protocol: "http", versions: ["1.1", "2"] };
    const email = "updated@example.com";
    for (const [liveTransport, diskTransport, allowed] of [
      [h2c, undefined, false],
      [undefined, h2c, false],
      [h2c, h2c, true],
      [undefined, explicitHttp, true],
      [explicitHttp, undefined, true],
    ]) {
      for (const settings of [undefined, `${caddyImage}|true|json-file`]) {
        const setup = setupVps(t, relayArgs);
        const api = executeVps(setup, relayArgs);
        assert.equal(api.status, 0, api.stderr);
        const path = join(setup.dir, "active-caddy.json");
        const config = JSON.parse(readFileSync(path, "utf8"));
        const proxy =
          config.apps.http.servers.srv0.routes[0].handle[0].routes[0].handle[0];
        proxy.transport = liveTransport;
        const live = JSON.stringify(config);
        writeFileSync(path, live);

        const result = reloadCaddyUnderLock(setup, {
          STUB_CADDY_SETTINGS: settings,
          // The override replaces the transport that the relay's own site file
          // would adapt to. An omitted transport is the default HTTP one.
          STUB_CADDY_TRANSPORT: JSON.stringify(
            diskTransport ?? { protocol: "http" },
          ),
          STUB_CADDY_EMAIL: email,
        });
        assert.equal(result.status, allowed ? 0 : 1, result.stderr);
        const calls = setup.calls();
        if (!allowed) {
          assert.match(
            result.stderr,
            /would change the Caddy route for api\.example\.com/,
          );
          assert.equal(calls.at(-1), caddyRead);
          assert.equal(readFileSync(path, "utf8"), live);
        } else if (settings) {
          assert.ok(calls.includes(caddyRemove));
        } else {
          assert.match(
            calls.at(-1),
            /exec -i caddy-id .*If-Match: "\/config\/ [0-9a-f]+"/,
          );
          const next = JSON.parse(readFileSync(path, "utf8"));
          assert.equal(
            next.apps.tls.automation.policies[0].issuers[0].email,
            email,
          );
          assert.deepEqual(next.apps.http.servers.srv0.routes[0].match, [
            { host: ["api.example.com", "relay.example.com"] },
          ]);
        }
      }
    }
  },
);

test(
  "start-caddy blocks a host name that a site file adds before it is live",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, httpArgs);
    const api = executeVps(setup, httpArgs);
    assert.equal(api.status, 0, api.stderr);
    const site = join(setup.deployRoot, "caddy/sites/api.caddy");
    writeFileSync(
      site,
      readFileSync(site, "utf8").replace(
        /^api\.example\.com \{$/m,
        "api.example.com, relay.example.com {",
      ),
    );
    const liveFile = join(setup.dir, "active-caddy.json");
    const active = readFileSync(liveFile, "utf8");
    const result = reloadCaddyUnderLock(setup, {
      STUB_CADDY_SETTINGS: `${oldCaddyImage}|true|local`,
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /change the Caddy route for relay\.example\.com.*deployment or rollback/,
    );
    assert.deepEqual(setup.calls(), [
      caddyList,
      caddyInspect,
      caddyImageInspect,
      caddyReplacementAdapt(setup.deployRoot),
      caddyRead,
    ]);
    assert.equal(readFileSync(liveFile, "utf8"), active);
  },
);

test(
  "start-caddy fails closed on an unusable candidate or live snapshot",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, httpArgs, {
      route: oldApiRoute,
      state: `${olderImage}\n`,
    });
    const liveFile = join(setup.dir, "active-caddy.json");
    const active = readFileSync(liveFile, "utf8");
    for (const [env, diagnostic, calls] of [
      [{ STUB_CADDY_ADAPT_FAIL: "1" }, /could not adapt/, []],
      [
        { STUB_CADDY_READ: "unavailable" },
        /could not read the live/,
        [caddyRead],
      ],
      [
        { STUB_CADDY_READ: "invalid-tag" },
        /lacks a successful status or valid tag/,
        [caddyRead],
      ],
    ]) {
      for (const settings of [undefined, `${caddyImage}|true|json-file`]) {
        const result = reloadCaddyUnderLock(setup, {
          ...env,
          STUB_CADDY_SETTINGS: settings,
        });
        assert.equal(result.status, 1);
        assert.match(result.stderr, diagnostic);
        assert.deepEqual(setup.calls(), [
          caddyList,
          caddyInspect,
          ...(settings
            ? [
                caddyImageInspect,
                caddyReplacementAdapt(setup.deployRoot),
                // A failed adaptation removes its temporary container.
                ...(env.STUB_CADDY_ADAPT_FAIL
                  ? [caddyCheckRemove("adapt")]
                  : []),
              ]
            : [...caddyReloadReadiness, caddyAdapt]),
          ...calls,
        ]);
        assert.equal(readFileSync(liveFile, "utf8"), active);
      }
    }

    for (const [live, diagnostic] of [
      [
        "invalid JSON",
        /cannot read service routes from the live Caddy configuration/,
      ],
      [
        active.replace('"reverse_proxy"', '"static_response"'),
        /unrecognized service route for api\.example\.com/,
      ],
      [
        active.replace(
          '"upstreams":',
          '"transport":{"protocol":"http","tls":{}},"upstreams":',
        ),
        /unrecognized service route for api\.example\.com/,
      ],
      [
        active.replace(
          '"host":["api.example.com"]',
          '"host":["api.example.com","api.example.com"]',
        ),
        /unrecognized service route for api\.example\.com, api\.example\.com/,
      ],
      [
        active.replace('"host":["api.example.com"]', '"host":[]'),
        /unrecognized service route\./,
      ],
      [
        active.replace(
          '"host":["api.example.com"]',
          '"host":["api.example.com","Relay.example.com"]',
        ),
        /unrecognized service route for api\.example\.com, Relay\.example\.com/,
      ],
    ]) {
      writeFileSync(liveFile, live);
      const result = reloadCaddyUnderLock(setup);
      assert.equal(result.status, 1);
      assert.match(result.stderr, diagnostic);
      assert.deepEqual(setup.calls(), [
        caddyList,
        caddyInspect,
        ...caddyReloadReadiness,
        caddyAdapt,
        caddyRead,
      ]);
      assert.equal(readFileSync(liveFile, "utf8"), live);
    }
  },
);

test(
  "start-caddy rejects a stale tag without applying the candidate",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, httpArgs, {
      route: oldApiRoute,
      state: `${olderImage}\n`,
    });
    const result = reloadCaddyUnderLock(setup, {
      STUB_CADDY_EMAIL: "updated@example.com",
      STUB_CADDY_STALE: "1",
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /live Caddy configuration changed.*HTTP 412/);
    assert.deepEqual(setup.calls().slice(0, -1), [
      caddyList,
      caddyInspect,
      ...caddyReloadReadiness,
      caddyAdapt,
      caddyRead,
    ]);
    assert.match(setup.calls().at(-1), /exec -i caddy-id .*If-Match:/);
    const active = JSON.parse(
      readFileSync(join(setup.dir, "active-caddy.json"), "utf8"),
    );
    assert.deepEqual(active.logging, {});
    assert.equal(active.apps.tls, undefined);
    assert.equal(activeDial(setup.dir), "api-old:8080");
  },
);

test("start-caddy starts a stopped container", caddyReadiness, (t) => {
  const result = runCaddy(t, { inspect: `${caddyImage} false` });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    caddyList,
    caddyInspect,
    caddyStart,
    caddyState,
    caddyProbe,
  ]);
});

test(
  "start-caddy probes after create and start with padded timeouts",
  caddyReadiness,
  (t) => {
    const createCalls = [caddyImageInspect, caddyRun];
    const startCalls = [caddyInspect, caddyStart];
    for (const timeout of ["08", "8", "09", "9"]) {
      for (const [inspect, operationCalls] of [
        [undefined, createCalls],
        [`${caddyImage} false`, startCalls],
      ]) {
        const result = runCaddy(t, {
          inspect,
          env: { START_CADDY_READY_TIMEOUT: timeout },
        });
        const label = `${inspect ?? "missing"} with timeout ${timeout}`;
        assert.equal(result.status, 0, `${label}: ${result.stderr}`);
        assert.deepEqual(
          result.calls,
          [caddyList, ...operationCalls, caddyState, caddyProbe],
          label,
        );
      }
    }
  },
);

test(
  "start-caddy recreates a container with another image",
  caddyReloadFixture,
  (t) => {
    for (const running of ["true", "false"]) {
      const result = runCaddy(t, {
        inspect: `caddy:2.10.0@sha256:${"a".repeat(64)} ${running}`,
      });
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(
        result.calls,
        [
          caddyList,
          caddyInspect,
          caddyImageInspect,
          ...(running === "true"
            ? [caddyReplacementAdapt(), caddyRead, caddyReplacementValidate()]
            : []),
          caddyRemove,
          caddyRun,
          caddyState,
          caddyProbe,
        ],
        running,
      );
    }
  },
);

test(
  "start-caddy keeps a running container when the replacement image cannot validate the Caddyfile",
  caddyReloadFixture,
  (t) => {
    for (const [settings, logDriver, label] of [
      [`caddy:2.10.0@sha256:${"a".repeat(64)} true`, "local", "another image"],
      [`${caddyImage} true`, "json-file", "another log driver"],
    ]) {
      const result = runCaddy(t, {
        inspect: settings,
        logDriver,
        env: { STUB_VALIDATE_FAIL: "1" },
      });
      assert.equal(result.status, 1, label);
      // The Caddy diagnostic reaches standard error with the guidance.
      assert.match(result.stderr, /missing\.pem: no such file/, label);
      assert.match(
        result.stderr,
        /replacement Caddy image cannot start with the provisioning Caddyfile.*unchanged/,
        label,
      );
      // The check ends before the removal, so the old container keeps serving.
      assert.deepEqual(
        result.calls,
        [
          caddyList,
          caddyInspect,
          caddyImageInspect,
          caddyReplacementAdapt(),
          caddyRead,
          caddyReplacementValidate(),
          caddyCheckRemove("validate"),
        ],
        label,
      );
      // Only the temporary check container is removed; the proxy stays.
      assert.ok(
        !result.calls.some(
          (call) =>
            / run --detach /.test(call) ||
            (/ rm /.test(call) && call !== caddyCheckRemove("validate")),
        ),
        label,
      );
      assert.equal(result.container, `${settings} ${logDriver}`, label);
    }
  },
);

// `configure-docker-logs.sh` runs this mode before it restarts Docker, which
// restarts the container with the image it was created from.
const caddyRestartGuard = ["--check-routes-before-restart", "/srv/delino"];
const caddyRestartValidate = (image) =>
  caddyReplacementValidate().replace(caddyImage, image);

test(
  "start-caddy validates the Caddyfile with the running image before a Docker restart",
  caddyReloadFixture,
  (t) => {
    // An image other than the pinned one proves that the check uses the image
    // of the running container, not a replacement target.
    const result = runCaddy(t, {
      inspect: `${oldCaddyImage} true`,
      args: caddyRestartGuard,
    });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.calls, [
      caddyList,
      caddyInspect,
      caddyAdapt,
      caddyRead,
      caddyRestartValidate(oldCaddyImage),
    ]);
    // A stopped container or an absent one needs no check before a restart.
    for (const inspect of [`${oldCaddyImage} false`, undefined]) {
      const skipped = runCaddy(t, { inspect, args: caddyRestartGuard });
      assert.equal(skipped.status, 0, skipped.stderr);
      assert.ok(
        !skipped.calls.some((call) => call.includes(" caddy validate ")),
        String(inspect),
      );
    }
  },
);

test(
  "start-caddy fails the restart guard when the running image cannot validate the Caddyfile",
  caddyReloadFixture,
  (t) => {
    const result = runCaddy(t, {
      inspect: `${oldCaddyImage} true`,
      args: caddyRestartGuard,
      env: { STUB_VALIDATE_FAIL: "1" },
    });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /missing\.pem: no such file/);
    assert.match(
      result.stderr,
      /running caddy container's image cannot start with the provisioning Caddyfile; Docker is not restarted/,
    );
    // Only the temporary check container is removed; the proxy stays.
    assert.deepEqual(result.calls, [
      caddyList,
      caddyInspect,
      caddyAdapt,
      caddyRead,
      caddyRestartValidate(oldCaddyImage),
      caddyCheckRemove("validate"),
    ]);
    assert.equal(result.container, `${oldCaddyImage} true local`);
  },
);

test(
  "start-caddy removes only its own check container when a replacement check outlives the limit",
  caddyReloadFixture,
  (t) => {
    for (const [hang, check, calls] of [
      [
        "STUB_ADAPT_HANG",
        "adapt",
        [caddyReplacementAdapt(), caddyCheckRemove("adapt")],
      ],
      [
        "STUB_VALIDATE_HANG",
        "validate",
        [
          caddyReplacementAdapt(),
          caddyRead,
          caddyReplacementValidate(),
          caddyCheckRemove("validate"),
        ],
      ],
    ]) {
      const settings = `caddy:2.10.0@sha256:${"a".repeat(64)} true`;
      const setup = setupCaddy(t, {
        inspect: settings,
        shortCheckLimit: true,
        env: { [hang]: "1" },
      });
      const result = setup();
      assert.equal(result.status, 1, `${check}: ${result.stderr}`);
      assert.match(result.stderr, /could not adapt|cannot start/, check);
      assert.deepEqual(
        result.calls,
        [caddyList, caddyInspect, caddyImageInspect, ...calls],
        check,
      );
      // The killed client left a named container; the script removed exactly
      // that container, and the proxy and its settings stay as they were.
      const removed = readFileSync(join(result.dir, "removed-checks"), "utf8")
        .trim()
        .split("\n");
      assert.equal(removed.length, 1, check);
      assert.match(removed[0], new RegExp(`^caddy-check-${check}-[0-9]+$`));
      assert.equal(existsSync(join(result.dir, "check-container")), false);
      assert.ok(!result.calls.includes(caddyRemove), check);
      assert.equal(result.container, `${settings} local`, check);
      assert.ok(result.elapsedMs < 10000, check);
    }
  },
);

test(
  "start-caddy validates with the replacement image, scratch storage and no network",
  caddyReloadFixture,
  (t) => {
    const result = runCaddy(t, {
      inspect: `caddy:2.10.0@sha256:${"a".repeat(64)} true`,
    });
    assert.equal(result.status, 0, result.stderr);
    const validate = result.calls.find((call) =>
      call.includes(" caddy validate "),
    );
    assert.equal(validate, caddyReplacementValidate());
    assert.match(
      validate,
      / run --rm --name caddy-check-validate-PID --network none /,
    );
    assert.ok(validate.includes("--volume /srv/delino/caddy:/etc/caddy:ro"));
    // The live certificate and state volumes stay out of the check.
    assert.ok(validate.includes("--tmpfs /data --tmpfs /config"));
    assert.ok(!validate.includes("caddy-data"));
    assert.ok(!validate.includes("caddy-config"));
    // Validation runs before the removal, which runs before the new container.
    assert.ok(
      result.calls.indexOf(validate) < result.calls.indexOf(caddyRemove),
    );
    assert.ok(
      result.calls.indexOf(caddyRemove) < result.calls.indexOf(caddyRun),
    );
  },
);

test(
  "start-caddy migrates same-image legacy containers and then reuses them",
  caddyReloadFixture,
  (t) => {
    for (const running of ["true", "false"]) {
      const run = setupCaddy(t, {
        inspect: `${caddyImage} ${running}`,
        logDriver: "json-file",
      });
      const first = run();
      assert.equal(first.status, 0, first.stderr);
      assert.equal(first.container, `${caddyImage} true local`);
      assert.deepEqual(first.calls, [
        caddyList,
        caddyInspect,
        caddyImageInspect,
        ...(running === "true"
          ? [caddyReplacementAdapt(), caddyRead, caddyReplacementValidate()]
          : []),
        caddyRemove,
        caddyRun,
        caddyState,
        caddyProbe,
      ]);

      const second = run();
      assert.equal(second.status, 0, second.stderr);
      assert.equal(second.container, first.container);
      assert.deepEqual(second.calls, [caddyList, caddyInspect, ...caddyReload]);
    }
  },
);

test(
  "start-caddy pulls a missing image before it removes the container",
  caddyReloadFixture,
  (t) => {
    for (const inspect of [
      undefined,
      `caddy:2.10.0@sha256:${"a".repeat(64)} true`,
    ]) {
      const result = runCaddy(t, { inspect, noImage: true });
      assert.equal(result.status, 0, result.stderr);
      assert.deepEqual(
        result.calls,
        [
          caddyList,
          ...(inspect ? [caddyInspect] : []),
          caddyImageInspect,
          caddyPull,
          ...(inspect
            ? [
                caddyReplacementAdapt(),
                caddyRead,
                caddyReplacementValidate(),
                caddyRemove,
              ]
            : []),
          caddyRun,
          caddyState,
          caddyProbe,
        ],
        String(inspect),
      );
    }
  },
);

test(
  "start-caddy keeps the old container when the pull fails",
  { skip },
  (t) => {
    for (const inspect of [
      undefined,
      `caddy:2.10.0@sha256:${"a".repeat(64)} true`,
      `${caddyImage} true`,
    ]) {
      const result = runCaddy(t, {
        inspect,
        logDriver: "json-file",
        noImage: true,
        fail: "pull",
      });
      const label = String(inspect);
      assert.notEqual(result.status, 0, label);
      assert.match(
        result.stderr,
        /Error response from daemon: stub pull failed/,
        label,
      );
      assert.deepEqual(
        result.calls,
        [
          caddyList,
          ...(inspect ? [caddyInspect] : []),
          caddyImageInspect,
          caddyPull,
        ],
        label,
      );
      assert.equal(result.container, inspect ? `${inspect} json-file` : null);
    }
  },
);

test(
  "start-caddy needs no pull for a same-image container",
  caddyReloadFixture,
  (t) => {
    for (const running of ["true", "false"]) {
      const result = runCaddy(t, {
        inspect: `${caddyImage} ${running}`,
        noImage: true,
        fail: "pull",
      });
      assert.equal(result.status, 0, result.stderr);
      assert.ok(!result.calls.includes(caddyPull));
    }
  },
);

test(
  "start-caddy keeps the existing container when its settings are incomplete",
  { skip },
  (t) => {
    for (const settings of [
      "",
      "|true|local",
      "<no value>|true|local",
      `${caddyImage}||local`,
      `${caddyImage}|unknown|local`,
      `${caddyImage}|true|`,
      `${caddyImage}|true|<no value>`,
      `${caddyImage}|true|local|unknown`,
      `${caddyImage}|true|local\ncaddy:other|true|local`,
    ]) {
      const result = runCaddy(t, {
        inspect: `${caddyImage} true`,
        env: { STUB_INSPECT_SETTINGS: settings },
      });
      assert.notEqual(result.status, 0);
      assert.match(
        result.stderr,
        /cannot determine the image, running state and log driver/,
      );
      assert.deepEqual(result.calls, [caddyList, caddyInspect]);
      assert.equal(result.container, `${caddyImage} true local`);
    }
  },
);

test(
  "start-caddy preserves the container on inspect failure and reloads it on rerun",
  caddyReloadFixture,
  (t) => {
    const run = setupCaddy(t, {
      inspect: `${caddyImage} true`,
    });
    const result = run({ STUB_INSPECT_FAIL: "1" });
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /Error response from daemon: stub inspect failed/,
    );
    assert.match(
      result.stderr,
      /cannot inspect the settings of the caddy container/,
    );
    assert.deepEqual(result.calls, [caddyList, caddyInspect]);
    assert.equal(result.container, `${caddyImage} true local`);

    const rerun = run();
    assert.equal(rerun.status, 0, rerun.stderr);
    assert.deepEqual(rerun.calls, [caddyList, caddyInspect, ...caddyReload]);
    assert.equal(rerun.container, result.container);
  },
);

test(
  "start-caddy keeps the existing container when name lookup fails",
  { skip },
  (t) => {
    const result = runCaddy(t, {
      inspect: `${caddyImage} true`,
      env: { STUB_LIST_FAIL: "1" },
    });
    assert.notEqual(result.status, 0);
    assert.match(
      result.stderr,
      /Error response from daemon: stub container lookup failed/,
    );
    assert.match(result.stderr, /cannot look up the caddy container/);
    assert.deepEqual(result.calls, [caddyList]);
    assert.equal(result.container, `${caddyImage} true local`);
  },
);

test(
  "start-caddy leaves a container that claims the name during creation",
  { skip },
  (t) => {
    const racingContainer = "caddy:other true local";
    const result = runCaddy(t, {
      env: { STUB_RACING_CONTAINER: racingContainer },
    });
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /container name "\/caddy" is already in use/);
    assert.deepEqual(result.calls, [caddyList, caddyImageInspect, caddyRun]);
    assert.equal(result.container, racingContainer);
  },
);

test(
  "start-caddy fails with the Docker diagnostic",
  caddyReloadFixture,
  (t) => {
    for (const [inspect, fail] of [
      [`${caddyImage} false`, "start"],
      [`${caddyImage} true`, "exec"],
      [undefined, "run"],
      ["caddy:other true", "run"],
    ]) {
      const result = runCaddy(t, { inspect, fail });
      const label = `${inspect} ${fail}`;
      assert.notEqual(result.status, 0, label);
      assert.match(
        result.stderr,
        new RegExp(`Error response from daemon: stub ${fail} failed`),
        label,
      );
    }
  },
);

test("start-caddy rejects bad usage before any change", { skip }, (t) => {
  const result = runCaddy(t, { args: [caddyImage, "/srv/delino"] });
  assert.equal(result.status, 2);
  assert.match(result.stderr, /usage: start-caddy\.sh/);
  assert.deepEqual(result.calls, []);
});

// --- configure-docker-logs.sh ----------------------------------------------

const configureLogs = join(root, "scripts/vps/configure-docker-logs.sh");

// The configuration and the stub daemon's driver persist across runs.
//
// Every query of the active driver runs under GNU `timeout`. The `timeout`
// stub records the requested signal and limit in `timeouts.log` (not in the
// call log) and runs the real GNU `timeout` with the short limit of
// `stallLimit`, so a stalled query ends in under a second. `stallQueries`
// lists the 1-based numbers of the driver queries in one run whose `docker`
// process never answers. `guard` passes a provisioning root, which makes the
// script run a stub route guard (`guardStatus`) before a restart.
function logsFixture(
  t,
  {
    content,
    readOnlyDirectory,
    noDirectory,
    driver = "local",
    guard = false,
  } = {},
) {
  const dir = scratch(t);
  const bin = join(dir, "bin");
  mkdirSync(bin);
  const calls = join(dir, "calls.log");
  writeFileSync(join(dir, "driver"), driver);
  const dockerd = shellStub(
    dir,
    "dockerd",
    `[[ "$*" == "--version" ]] || exit 2
[[ -n "$STUB_ENGINE_VERSION" ]] || exit 1
printf 'Docker version %s, build abc123\\n' "$STUB_ENGINE_VERSION"`,
  );
  // Redirect the service's absolute daemon path in the fixture copy only.
  const script = join(dir, "configure-docker-logs.sh");
  writeFileSync(
    script,
    readFileSync(configureLogs, "utf8").replace('"/usr/bin/dockerd"', () =>
      JSON.stringify(dockerd),
    ),
  );
  const realTimeout = spawnSync("sh", ["-c", "command -v timeout"], {
    encoding: "utf8",
  }).stdout.trim();
  const timeouts = join(dir, "timeouts.log");
  const timeoutStub = join(bin, "timeout");
  writeFileSync(
    timeoutStub,
    `#!/usr/bin/env bash
printf '%s %s\\n' "$1" "$2" >> "$STUB_DIR/timeouts.log"
[[ "$1" == --signal=KILL && "$2" == 25s ]] || exit 2
exec ${JSON.stringify(realTimeout)} --signal=KILL "$STUB_TIMEOUT_LIMIT" "\${@:3}"
`,
  );
  chmodSync(timeoutStub, 0o755);
  if (guard) {
    // The script finds the route guard next to itself.
    shellStub(
      dir,
      "start-caddy.sh",
      `[[ "$1" == --check-routes-before-restart ]] || exit 2
if [[ "$STUB_GUARD_STATUS" != 0 ]]; then
  echo "error: stub route guard rejected the routes" >&2
fi
exit "$STUB_GUARD_STATUS"`,
    );
  }
  shellStub(
    bin,
    "docker",
    `[[ -z "$DOCKER_CONTEXT" && "$*" == "--host unix:///var/run/docker.sock info --format {{.LoggingDriver}}" ]] || exit 2
query=1
[[ -f "$STUB_DIR/queries" ]] && query=$(( $(< "$STUB_DIR/queries") + 1 ))
printf '%s' "$query" > "$STUB_DIR/queries"
case ",$STUB_STALL_QUERIES," in
  *",$query,"*) exec sleep 60 ;;
esac
driver="$(< "$STUB_DIR/driver")"
[[ -n "$driver" ]] || exit 1
printf '%s\\n' "$driver"`,
  );
  shellStub(
    bin,
    "systemctl",
    `[[ "$*" == "restart docker" ]] || exit 2
if [[ "$STUB_RESTART_STATUS" != 0 ]]; then
  exit "$STUB_RESTART_STATUS"
fi
printf '%s' "$STUB_RESTARTED_DRIVER" > "$STUB_DIR/driver"`,
  );
  const configDirectory = join(dir, "docker");
  if (!noDirectory) mkdirSync(configDirectory);
  const config = join(configDirectory, "daemon.json");
  if (content !== undefined) writeFileSync(config, content, { mode: 0o600 });

  return {
    run({
      restartStatus = 0,
      restartedDriver = "local",
      engineVersion = "",
      stallQueries = [],
      stallLimit = "0.3s",
      guardStatus = 0,
    } = {}) {
      writeFileSync(calls, "");
      writeFileSync(timeouts, "");
      rmSync(join(dir, "queries"), { force: true });
      if (readOnlyDirectory) chmodSync(configDirectory, 0o555);
      const started = Date.now();
      const result = spawnSync(
        "bash",
        [script, config, ...(guard ? [dir] : [])],
        {
          encoding: "utf8",
          env: {
            ...baseEnv,
            PATH: `${bin}${delimiter}${baseEnv.PATH}`,
            DOCKER_CONTEXT: "remote-context",
            DOCKER_HOST: "tcp://remote.example:2375",
            STUB_DIR: dir,
            STUB_ENGINE_VERSION: engineVersion,
            STUB_RESTART_STATUS: String(restartStatus),
            STUB_RESTARTED_DRIVER: restartedDriver,
            STUB_STALL_QUERIES: stallQueries.join(","),
            STUB_TIMEOUT_LIMIT: stallLimit,
            STUB_GUARD_STATUS: String(guardStatus),
          },
        },
      );
      // Restore the permission now, so the scratch directory can be removed.
      if (readOnlyDirectory) chmodSync(configDirectory, 0o755);
      return {
        ...result,
        elapsedMs: Date.now() - started,
        timeouts: readFileSync(timeouts, "utf8")
          .trim()
          .split("\n")
          .filter(Boolean),
        config,
        read: () => readFileSync(config, "utf8"),
        leftovers: () =>
          existsSync(configDirectory)
            ? readdirSync(configDirectory).filter(
                (name) => name !== "daemon.json",
              )
            : [],
        calls: readFileSync(calls, "utf8").trim().split("\n").filter(Boolean),
      };
    },
  };
}

const restartDocker = "systemctl restart docker";
const queryEngineVersion = "dockerd --version";
const queryLogDriver =
  "docker --host unix:///var/run/docker.sock info --format {{.LoggingDriver}}";

test(
  "configure-docker-logs creates a missing file",
  { skip: skipLogs },
  (t) => {
    const result = logsFixture(t).run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.read()), { "log-driver": "local" });
    assert.deepEqual(result.calls, [restartDocker, queryLogDriver]);
    assert.deepEqual(result.leftovers(), []);
  },
);

test(
  "configure-docker-logs keeps the other settings and is idempotent",
  { skip: skipLogs },
  (t) => {
    const original = {
      "data-root": "/mnt/docker",
      "registry-mirrors": ["https://mirror.example.com"],
      "log-driver": "json-file",
      "log-opts": {
        "max-size": "10m",
        labels: "NaN",
        env: "Infinity",
        tag: "-Infinity",
        mode: "non-blocking",
        "max-buffer-size": "1m",
        "cache-disabled": "false",
        "cache-max-size": "10m",
        "cache-labels": "service",
      },
      "default-address-pools": [{ base: "10.10.0.0/16", size: 24 }],
    };
    const fixture = logsFixture(t, {
      content: JSON.stringify(original),
      driver: "json-file",
    });
    const first = fixture.run({ engineVersion: "29.5.0" });
    assert.equal(first.status, 0, first.stderr);
    assert.deepEqual(JSON.parse(first.read()), {
      ...original,
      "log-driver": "local",
    });
    assert.deepEqual(first.calls, [
      queryEngineVersion,
      restartDocker,
      queryLogDriver,
    ]);
    assert.equal(statSync(first.config).mode & 0o777, 0o600);
    assert.deepEqual(first.leftovers(), []);

    // A second run on the written file changes nothing and restarts nothing.
    const written = first.read();
    const second = fixture.run();
    assert.equal(second.status, 0, second.stderr);
    assert.equal(second.read(), written);
    assert.deepEqual(second.calls, [queryLogDriver]);
  },
);

test(
  "configure-docker-logs rejects version-dependent options before switching on an older or unverified Engine",
  { skip: skipLogs },
  (t) => {
    for (const [engineVersion, option, reason] of [
      ["28.5.2", "labels", "found Docker Engine 28.5.2"],
      ["29.4.3", "labels", "found Docker Engine 29.4.3"],
      ["29.4.3", "cache-labels", "found Docker Engine 29.4.3"],
      ["", "labels", "could not verify a stable release"],
      ["29.5", "env", "could not verify a stable release"],
      ["30.0.0-rc.1", "cache-tag", "could not verify a stable release"],
    ]) {
      const original = {
        "log-driver": "json-file",
        "log-opts": { [option]: "service" },
      };
      const content = `${JSON.stringify(original, null, 2)}\n\n`;
      const result = logsFixture(t, { content, driver: "json-file" }).run({
        engineVersion,
      });
      assert.equal(result.status, 1, result.stderr);
      assert.ok(result.stderr.includes(`('${option}')`), result.stderr);
      assert.ok(result.stderr.includes(reason), result.stderr);
      assert.match(result.stderr, /require Docker Engine 29\.5\.0 or newer/);
      assert.equal(result.read(), content);
      assert.deepEqual(result.calls, [queryEngineVersion]);
      assert.deepEqual(result.leftovers(), []);
    }
  },
);

test(
  "configure-docker-logs compares Engine version components numerically",
  { skip: skipLogs },
  (t) => {
    const original = {
      "log-driver": "json-file",
      "log-opts": { "labels-regex": "^service$", "cache-env-regex": "^APP_" },
    };
    const result = logsFixture(t, {
      content: JSON.stringify(original),
      driver: "json-file",
    }).run({ engineVersion: "29.10.0" });
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.read()), {
      ...original,
      "log-driver": "local",
    });
    assert.deepEqual(result.calls, [
      queryEngineVersion,
      restartDocker,
      queryLogDriver,
    ]);
  },
);

test(
  "configure-docker-logs switches with baseline options without an Engine probe",
  { skip: skipLogs },
  (t) => {
    const original = {
      "log-driver": "json-file",
      "log-opts": { "max-size": "10m", "cache-max-size": "10m" },
    };
    const result = logsFixture(t, {
      content: JSON.stringify(original),
      driver: "json-file",
    }).run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.read()), {
      ...original,
      "log-driver": "local",
    });
    assert.deepEqual(result.calls, [restartDocker, queryLogDriver]);
  },
);

test(
  "configure-docker-logs keeps a single log file valid for the local driver",
  { skip: skipLogs },
  (t) => {
    const migrated = logsFixture(t, {
      content: JSON.stringify({
        "log-driver": "json-file",
        "log-opts": { "max-file": "1", "max-size": "10m" },
      }),
      driver: "json-file",
    }).run();
    assert.equal(migrated.status, 0, migrated.stderr);
    assert.deepEqual(JSON.parse(migrated.read()), {
      "log-driver": "local",
      "log-opts": { "max-file": "1", "max-size": "10m", compress: "false" },
    });
    assert.deepEqual(migrated.calls, [restartDocker, queryLogDriver]);

    const compatible = {
      "log-driver": "json-file",
      "log-opts": { "max-file": "3", compress: "true" },
    };
    const control = logsFixture(t, {
      content: JSON.stringify(compatible),
      driver: "json-file",
    }).run();
    assert.equal(control.status, 0, control.stderr);
    assert.deepEqual(JSON.parse(control.read()), {
      ...compatible,
      "log-driver": "local",
    });

    for (const compress of ["true", "True", "1", "t", true]) {
      const content = `${JSON.stringify({
        "log-driver": "json-file",
        "log-opts": { "max-file": "1", compress },
      })}\n`;
      const result = logsFixture(t, { content, driver: "json-file" }).run();
      assert.notEqual(result.status, 0, String(compress));
      assert.match(result.stderr, /'max-file'.*1.*'compress'/);
      assert.equal(result.read(), content);
      assert.deepEqual(result.calls, []);
      assert.deepEqual(result.leftovers(), []);
    }
  },
);

test(
  "configure-docker-logs refuses unsupported logging options before switching",
  { skip: skipLogs },
  (t) => {
    for (const [original, driver, option] of [
      [
        {
          "log-driver": "syslog",
          "log-opts": { "syslog-address": "udp://127.0.0.1:514" },
          "data-root": "/srv/docker",
        },
        "syslog",
        "syslog-address",
      ],
      [
        { "log-opts": { "syslog-address": "udp://127.0.0.1:514" } },
        "json-file",
        "syslog-address",
      ],
      [
        { "log-opts": { "cache-syslog-address": "udp://127.0.0.1:514" } },
        "json-file",
        "cache-syslog-address",
      ],
    ]) {
      const content = `${JSON.stringify(original, null, 2)}\n\n`;
      const result = logsFixture(t, { content, driver }).run();
      assert.notEqual(result.status, 0, option);
      assert.ok(
        result.stderr.includes(
          `unsupported by the local log driver ('${option}')`,
        ),
        result.stderr,
      );
      assert.match(
        result.stderr,
        /Review log-opts before rerunning provisioning/,
      );
      assert.equal(result.read(), content, option);
      assert.deepEqual(result.calls, [], option);
      assert.deepEqual(result.leftovers(), [], option);
    }
  },
);

test(
  "configure-docker-logs adds the key to an object without it",
  {
    skip: skipLogs,
  },
  (t) => {
    const result = logsFixture(t, {
      content: '{"data-root": "/mnt/docker"}',
    }).run();
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(JSON.parse(result.read()), {
      "data-root": "/mnt/docker",
      "log-driver": "local",
    });
    assert.deepEqual(result.calls, [restartDocker, queryLogDriver]);
  },
);

test(
  "configure-docker-logs leaves a correct file byte for byte",
  { skip: skipLogs },
  (t) => {
    // Unusual formatting, key order and an extra setting must all stay.
    const content =
      '{"data-root":"/x",   "log-driver":"local", "log-opts":{"labels":"NaN","env":"Infinity","tag":"-Infinity"}}\n\n';
    const result = logsFixture(t, { content }).run();
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.read(), content);
    assert.deepEqual(result.calls, [queryLogDriver]);
  },
);

test(
  "configure-docker-logs applies an unchanged file after an interruption",
  { skip: skipLogs },
  (t) => {
    const content = '{"data-root":"/x",   "log-driver":"local"}\n\n';
    for (const driver of ["json-file", ""]) {
      const fixture = logsFixture(t, { content, driver });
      const first = fixture.run();
      assert.equal(first.status, 0, first.stderr);
      assert.equal(first.read(), content);
      assert.deepEqual(first.calls, [
        queryLogDriver,
        restartDocker,
        queryLogDriver,
      ]);

      const second = fixture.run();
      assert.equal(second.status, 0, second.stderr);
      assert.equal(second.read(), content);
      assert.deepEqual(second.calls, [queryLogDriver]);
    }
  },
);

test(
  "configure-docker-logs recovers on a rerun after a failed restart",
  { skip: skipLogs },
  (t) => {
    const fixture = logsFixture(t, {
      content: '{"log-driver":"json-file","data-root":"/srv/docker"}',
      driver: "json-file",
    });
    const first = fixture.run({ restartStatus: 1 });
    assert.notEqual(first.status, 0);
    assert.match(first.stderr, /could not restart Docker/);
    assert.deepEqual(first.calls, [restartDocker]);
    const written = first.read();
    assert.deepEqual(JSON.parse(written), {
      "log-driver": "local",
      "data-root": "/srv/docker",
    });

    const second = fixture.run();
    assert.equal(second.status, 0, second.stderr);
    assert.equal(second.read(), written);
    assert.deepEqual(second.calls, [
      queryLogDriver,
      restartDocker,
      queryLogDriver,
    ]);
  },
);

test(
  "configure-docker-logs fails if a restart does not confirm local",
  { skip: skipLogs },
  (t) => {
    const content = '{"log-driver":"local"}\n';
    for (const [restartedDriver, diagnostic] of [
      ["", /could not read Docker's active log driver .* after restart/],
      [
        "json-file",
        /Docker reports log driver 'json-file' after restart; expected local/,
      ],
    ]) {
      const fixture = logsFixture(t, { content, driver: "json-file" });
      const result = fixture.run({ restartedDriver });
      assert.notEqual(result.status, 0);
      assert.match(result.stderr, diagnostic);
      assert.equal(result.read(), content);
      assert.deepEqual(result.calls, [
        queryLogDriver,
        restartDocker,
        queryLogDriver,
      ]);
    }
  },
);

// A daemon that accepts the connection but never answers must not hold the
// caller's proxy lock. Each query stops at the 25-second limit; the stub
// `timeout` records the requested limit and applies a short one instead.
const logQueryLimit = "--signal=KILL 25s";

test(
  "configure-docker-logs bounds every driver query with a KILL deadline",
  { skip: skipLogs },
  (t) => {
    const content = '{"log-driver":"local"}\n';
    // Answered queries: the idempotent check and both queries of a restart.
    const idempotent = logsFixture(t, { content }).run();
    assert.equal(idempotent.status, 0, idempotent.stderr);
    assert.deepEqual(idempotent.timeouts, [logQueryLimit]);
    const restarted = logsFixture(t, { content, driver: "json-file" }).run();
    assert.equal(restarted.status, 0, restarted.stderr);
    assert.deepEqual(restarted.timeouts, [logQueryLimit, logQueryLimit]);
  },
);

test(
  "configure-docker-logs restarts when the first driver query stalls",
  { skip: skipLogs },
  (t) => {
    const content = '{"data-root":"/x",   "log-driver":"local"}\n\n';
    const fixture = logsFixture(t, { content });
    const result = fixture.run({ stallQueries: [1] });
    assert.equal(result.status, 0, result.stderr);
    assert.ok(result.elapsedMs < 20000, "the stalled query was not cut off");
    assert.match(result.stderr, /did not report .* within 25 seconds/);
    assert.match(result.stdout, /restarting Docker to apply it/);
    // The configuration stays byte for byte; Docker restarts and answers.
    assert.equal(result.read(), content);
    assert.deepEqual(result.calls, [
      queryLogDriver,
      restartDocker,
      queryLogDriver,
    ]);
    assert.deepEqual(result.timeouts, [logQueryLimit, logQueryLimit]);
  },
);

test(
  "configure-docker-logs runs the route guard before restarting after a stalled query",
  { skip: skipLogs },
  (t) => {
    const content = '{"log-driver":"local"}\n';
    const fixture = logsFixture(t, { content, guard: true });
    const accepted = fixture.run({ stallQueries: [1] });
    assert.equal(accepted.status, 0, accepted.stderr);
    assert.deepEqual(
      accepted.calls.map((call) =>
        call.startsWith("start-caddy.sh ") ? "guard" : call,
      ),
      [queryLogDriver, "guard", restartDocker, queryLogDriver],
    );

    // A guard that rejects the routes prevents the restart and is reported.
    const rejected = fixture.run({ stallQueries: [1], guardStatus: 1 });
    assert.notEqual(rejected.status, 0);
    assert.match(rejected.stderr, /stub route guard rejected the routes/);
    assert.equal(rejected.read(), content);
    assert.deepEqual(
      rejected.calls.map((call) =>
        call.startsWith("start-caddy.sh ") ? "guard" : call,
      ),
      [queryLogDriver, "guard"],
    );
    assert.ok(
      rejected.calls.every((call) => call !== restartDocker),
      "Docker restarted despite the rejected routes",
    );
  },
);

test(
  "configure-docker-logs fails with a diagnostic when the query after a restart stalls",
  { skip: skipLogs },
  (t) => {
    const content = '{"log-driver":"local"}\n';
    // After a written file the post-restart query is the first query; for an
    // unchanged file it is the second, whether or not the first one stalled.
    for (const [fileContent, driver, stallQueries, queries] of [
      ['{"data-root":"/x"}', "json-file", [1], 1],
      [content, "json-file", [2], 2],
      [content, "json-file", [1, 2], 2],
    ]) {
      const fixture = logsFixture(t, { content: fileContent, driver });
      const result = fixture.run({ stallQueries });
      assert.notEqual(result.status, 0, String(stallQueries));
      assert.ok(result.elapsedMs < 20000, "the stalled query was not cut off");
      assert.match(
        result.stderr,
        /did not report its active log driver within 25 seconds after restart/,
      );
      assert.ok(result.calls.includes(restartDocker));
      assert.equal(
        result.calls.filter((call) => call === queryLogDriver).length,
        queries,
      );
    }
  },
);

test(
  "configure-docker-logs rejects invalid input before any change",
  { skip: skipLogs },
  (t) => {
    for (const content of [
      "{ not json",
      "",
      "[]",
      '["log-driver", "local"]',
      '{"log-opts": ["max-size"]}',
      '"local"',
      "null",
      "42",
    ]) {
      const result = logsFixture(t, { content }).run();
      const label = JSON.stringify(content);
      assert.notEqual(result.status, 0, label);
      assert.match(result.stderr, /error: .*daemon\.json/, label);
      assert.equal(result.read(), content, label);
      assert.deepEqual(result.calls, [], label);
      assert.deepEqual(result.leftovers(), [], label);
    }
  },
);

test(
  "configure-docker-logs rejects unquoted non-finite literals",
  { skip: skipLogs },
  (t) => {
    for (const driver of ["json-file", "local"]) {
      for (const literal of ["NaN", "Infinity", "-Infinity"]) {
        const content = `{"log-driver":"${driver}","default-address-pools":[{"base":"10.10.0.0/16","size":${literal}}]}\n`;
        const result = logsFixture(t, { content, driver }).run();
        const label = `${driver} with ${literal}`;
        assert.notEqual(result.status, 0, label);
        assert.ok(
          result.stderr.includes(
            `${realpathSync(result.config)} is not valid JSON`,
          ),
          label,
        );
        assert.ok(
          result.stderr.includes(`(unexpected literal ${literal})`),
          label,
        );
        assert.equal(result.read(), content, label);
        assert.deepEqual(result.calls, [], label);
        assert.deepEqual(result.leftovers(), [], label);
      }
    }
  },
);

test(
  "configure-docker-logs keeps the file and Docker when the write fails",
  { skip: skipLogs },
  (t) => {
    // The directory of a missing configuration directory makes the write
    // fail for every user, root included.
    const missing = logsFixture(t, { noDirectory: true }).run();
    assert.notEqual(missing.status, 0);
    assert.match(missing.stderr, /cannot write .*daemon\.json/);
    assert.deepEqual(missing.calls, []);

    // A read-only directory blocks the temporary file for an unprivileged
    // user; root ignores directory permissions.
    if (process.getuid?.() === 0) return;
    const content = '{"data-root": "/mnt/docker"}';
    const result = logsFixture(t, { content, readOnlyDirectory: true }).run();
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /cannot write .*daemon\.json/);
    assert.match(result.stderr, /was not changed and Docker was not restarted/);
    assert.equal(result.read(), content);
    assert.deepEqual(result.calls, []);
  },
);

test(
  "start-caddy waits until Caddy answers its admin API",
  caddyReadiness,
  (t) => {
    for (const inspect of [undefined, `${caddyImage} false`]) {
      const result = runCaddy(t, { inspect, wgetFails: 2 });
      const label = String(inspect);
      assert.equal(result.status, 0, `${label}: ${result.stderr}`);
      const probes = result.calls.filter((call) => call === caddyProbe);
      assert.equal(probes.length, 3, label);
      assert.equal(
        result.calls.filter((call) => call === caddyState).length,
        3,
        label,
      );
    }
  },
);

test(
  "start-caddy fails at once for a container that is not running",
  caddyReadiness,
  (t) => {
    for (const inspect of [undefined, `${caddyImage} false`]) {
      for (const state of ["exited", "dead", "restarting"]) {
        const result = runCaddy(t, { inspect, state });
        const label = `${inspect} ${state}`;
        assert.notEqual(result.status, 0, label);
        assert.match(result.stderr, new RegExp(`container is ${state}`), label);
        assert.ok(result.stderr.includes(caddyLogs), label);
        assert.deepEqual(
          result.calls.filter((call) => call === caddyProbe),
          [],
          label,
        );
        assert.equal(
          result.calls.filter((call) => call === caddyState).length,
          1,
          label,
        );
      }
    }
  },
);

test("start-caddy fails when Caddy never answers", caddyReadiness, (t) => {
  for (const [inspect, logDriver] of [
    [undefined, "local"],
    [`${caddyImage} false`, "local"],
    ...(hasPython ? [[`${caddyImage} true`, "json-file"]] : []),
  ]) {
    const result = runCaddy(t, { inspect, logDriver, wgetFails: "always" });
    const label = String(inspect);
    assert.notEqual(result.status, 0, label);
    assert.match(result.stderr, /did not answer its admin API/, label);
    assert.match(result.stderr, /within 2 seconds/, label);
    assert.match(result.stderr, /container state is running/, label);
    assert.ok(result.stderr.includes(caddyLogs), label);
    const probes = result.calls.filter((call) => call === caddyProbe).length;
    // The deadline bounds the attempts: at least two, far below an
    // unbounded loop.
    assert.ok(probes >= 2 && probes <= 60, `${label}: ${probes} probes`);
  }
});

test(
  "start-caddy reports the latest bounded probe diagnostic",
  caddyReadiness,
  (t) => {
    const result = runCaddy(t, {
      wgetFails: "always",
      wgetMessages: [
        "wget: first probe error",
        "OCI runtime exec failed: \\033[31mcannot exec in a stopped container\\033[0m\\r\\nsecond line " +
          "x".repeat(600),
        "",
      ],
    });
    assert.equal(result.status, 1, result.stderr);
    // The third and later probes print a blank diagnostic.
    const probes = Number(readFileSync(join(result.dir, "wget.count"), "utf8"));
    assert.ok(probes >= 3, `${probes} failed probes`);
    const line = result.stderr
      .split("\n")
      .find((entry) => entry.startsWith("Last probe error: "));
    assert.ok(line, result.stderr);
    assert.match(
      line,
      /OCI runtime exec failed: .*cannot exec in a stopped container/,
    );
    assert.doesNotMatch(line, /first probe error/);
    // eslint-disable-next-line no-control-regex
    assert.doesNotMatch(line, /[\u0000-\u001f\u007f]/);
    assert.ok(
      line.length <= "Last probe error: ".length + 300,
      `${line.length}`,
    );
    assert.ok(result.stderr.includes(caddyLogs));
  },
);

test(
  "start-caddy still succeeds after a transient probe failure",
  caddyReadiness,
  (t) => {
    const result = runCaddy(t, {
      wgetFails: 1,
      env: { STUB_WGET_MESSAGE: "OCI runtime exec failed" },
    });
    assert.equal(result.status, 0, result.stderr);
    assert.doesNotMatch(result.stderr, /Last probe error/);
  },
);

test(
  "start-caddy skips readiness commands at a zero deadline",
  caddyZeroDeadline,
  (t) => {
    for (const timeout of ["0", "000"]) {
      const result = runCaddy(t, {
        inspect: `${caddyImage} false`,
        env: { START_CADDY_READY_TIMEOUT: timeout },
      });
      assert.equal(result.status, 1, result.stderr);
      assert.match(result.stderr, new RegExp(`within ${timeout} seconds`));
      assert.match(result.stderr, /container state is unavailable/);
      assert.deepEqual(result.calls, [caddyList, caddyInspect, caddyStart]);
    }
  },
);

test("start-caddy accepts a probe before the deadline", caddyReadiness, (t) => {
  const result = runCaddy(t, {
    inspect: `${caddyImage} false`,
    env: { START_CADDY_READY_TIMEOUT: "1", STUB_WGET_DELAY: "0.2" },
  });
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(result.calls, [
    caddyList,
    caddyInspect,
    caddyStart,
    caddyState,
    caddyProbe,
  ]);
});

for (const { name, env, wgetFails, allowLateProbe, state, attempts } of [
  {
    name: "a stalled inspect",
    env: { STUB_STATE_DELAY: "8" },
    state: "unavailable",
    attempts: [],
  },
  {
    name: "a slow admin response",
    env: { STUB_WGET_DELAY: "3" },
    state: "running",
    attempts: [caddyProbe],
  },
  {
    name: "an admin probe that ignores SIGTERM",
    env: { STUB_WGET_DELAY: "8", STUB_WGET_IGNORES_TERM: "1" },
    state: "running",
    attempts: [caddyProbe],
  },
  {
    name: "a retry interval longer than the remaining budget",
    env: { START_CADDY_READY_INTERVAL: "8" },
    wgetFails: "always",
    state: "running",
    attempts: [caddyProbe],
  },
  {
    name: "a successful probe that returns after the deadline",
    env: { STUB_WGET_DELAY: "1.2" },
    allowLateProbe: true,
    state: "running",
    attempts: [caddyProbe],
  },
]) {
  test(
    `start-caddy enforces the deadline with ${name}`,
    caddyReadiness,
    (t) => {
      const result = runCaddy(t, {
        inspect: `${caddyImage} false`,
        wgetFails,
        allowLateProbe,
        env: { START_CADDY_READY_TIMEOUT: "1", ...env },
      });
      assert.equal(result.status, 1, result.stderr);
      assert.ok(result.elapsedMs < 3_000, `took ${result.elapsedMs} ms`);
      assert.match(result.stderr, /within 1 seconds/);
      assert.match(result.stderr, new RegExp(`container state is ${state}`));
      assert.ok(result.stderr.includes(caddyLogs));
      assert.deepEqual(result.calls, [
        caddyList,
        caddyInspect,
        caddyStart,
        caddyState,
        ...attempts,
      ]);
    },
  );
}

test("start-caddy fails when the container disappears", caddyReadiness, (t) => {
  const result = runCaddy(t, { gone: true });
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /cannot read the state of the caddy container/);
  assert.ok(result.stderr.includes(caddyLogs));
  assert.deepEqual(
    result.calls.filter((call) => call === caddyProbe),
    [],
  );
});

test(
  "start-caddy waits for a running container before reload",
  caddyReloadFixture,
  (t) => {
    const result = runCaddy(t, { inspect: `${caddyImage} true`, wgetFails: 2 });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.container, `${caddyImage} true local`);
    assert.deepEqual(result.calls, [
      caddyList,
      caddyInspect,
      ...caddyReloadReadiness,
      ...caddyReloadReadiness,
      ...caddyReload,
    ]);
  },
);

test(
  "start-caddy skips reload when a running container never answers",
  caddyReadiness,
  (t) => {
    const result = runCaddy(t, {
      inspect: `${caddyImage} true`,
      wgetFails: "always",
      env: { START_CADDY_READY_TIMEOUT: "1" },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /did not answer its admin API .* within 1 seconds; the container state is running/,
    );
    assert.ok(result.stderr.includes(caddyLogs));
    assert.equal(result.container, `${caddyImage} true local`);
    assert.deepEqual(result.calls.slice(0, 2), [caddyList, caddyInspect]);
    const readinessCalls = result.calls.slice(2);
    assert.ok(readinessCalls.includes(caddyReloadReadiness[1]));
    assert.ok(
      readinessCalls.every((call) => caddyReloadReadiness.includes(call)),
    );
  },
);

test("start-caddy rejects a bad readiness setting", { skip }, (t) => {
  for (const env of [
    { START_CADDY_READY_TIMEOUT: "soon" },
    { START_CADDY_READY_INTERVAL: "-1" },
  ]) {
    const result = runCaddy(t, { env });
    assert.equal(result.status, 2, JSON.stringify(env));
    assert.match(result.stderr, /START_CADDY_READY_TIMEOUT/);
    assert.deepEqual(result.calls, []);
  }
});

test(
  "start-caddy rejects a readiness timeout that overflows",
  { skip },
  (t) => {
    for (const timeout of [
      "18446744073709551616",
      "90000000000000001",
      "000090000000000000001",
      "999999999999999999999999",
    ]) {
      const result = runCaddy(t, {
        inspect: `${caddyImage} false`,
        env: { START_CADDY_READY_TIMEOUT: timeout },
      });
      assert.equal(result.status, 2, timeout);
      assert.match(result.stderr, /START_CADDY_READY_TIMEOUT/, timeout);
      assert.deepEqual(result.calls, [], timeout);
    }
  },
);

test(
  "start-caddy keeps the maximum and leading-zero readiness timeouts",
  caddyReadiness,
  (t) => {
    for (const timeout of ["90000000000000000", "0090000000000000000", "007"]) {
      const result = runCaddy(t, {
        inspect: `${caddyImage} false`,
        env: { START_CADDY_READY_TIMEOUT: timeout },
      });
      assert.equal(result.status, 0, `${timeout}: ${result.stderr}`);
      assert.deepEqual(result.calls.slice(0, 3), [
        caddyList,
        caddyInspect,
        caddyStart,
      ]);
    }
  },
);

// The proxy lock `state/.proxy.lock` serializes the route change and the
// proxy reload of every service on the VPS. The tests below pause the
// first deployment inside the admin POST (STUB_BLOCK_ON, released by the
// `release-docker` file) and start the deployment of another service.
// Waits until the run waits for the proxy lock: its `flock` child process is
// alive only while the lock is held by another process, because the service
// lock of the run was free.
async function waitForLockWait(run, what) {
  await waitFor(
    () =>
      run.child.pid !== undefined &&
      spawnSync("pgrep", ["-P", String(run.child.pid), "-x", "flock"])
        .status === 0,
    what,
  );
}

const workerArgs = [
  "worker",
  concurrentImage,
  "9000",
  "worker.example.com",
  "http1",
  "none",
];
const apiArgs = ["api", vpsImage, "8080", "api.example.com", "http1", "none"];

// A `mv` stub that records its calls (like every stub) and then runs the real
// `mv`, so that a test can see when a route file is restored.
const loggingMv = 'exec "$(command -v -p mv)" "$@"';

// Starts the deployment of `api` and pauses it inside the proxy reload, with
// the route of `api` already installed. Returns the setup and the run.
async function startPausedApiReload(
  t,
  { env = {}, route = "# previous api route\n" } = {},
) {
  const setup = setupVps(t, apiArgs, {
    route,
    old: route === oldApiRoute ? ["old1"] : [],
    stubs: { mv: loggingMv },
    prepare: (deployRoot) =>
      writeFileSync(join(deployRoot, "env", "worker.env"), "LOG_LEVEL=info\n"),
  });
  const first = startVps(t, setup, apiArgs, {
    STUB_BLOCK_ON: "exec -i *",
    ...env,
  });
  await waitFor(
    () => setup.calls().some(isProxyLoad),
    "the first proxy reload",
  );
  return { setup, first };
}

test(
  "vps deploy cleans up an HTTP replacement on a signal while waiting for the proxy lock",
  { skip: skipVps },
  async (t) => {
    const route = "# old route\n";
    const state = `${olderImage}\n`;
    const previous = `${oldestImage}\n`;
    const setup = setupVps(t, httpArgs, {
      old: ["old1"],
      route,
      state,
      previous,
    });
    const ready = join(setup.dir, "proxy-locked");
    const lock = spawnProcessGroup(t, "bash", [
      "-c",
      'exec 9>"$1"; flock 9 && touch "$2" && read -r _',
      "bash",
      join(setup.deployRoot, "state/.proxy.lock"),
      ready,
    ]);
    await waitFor(() => existsSync(ready), "the proxy lock to be held");
    const run = await startContendingVps(t, setup, httpArgs, ".proxy.lock");
    assert.equal(await run.child.kill("SIGTERM"), true);
    lock.child.stdin.end("release\n");
    assert.equal((await lock.done).status, 0);

    const result = await run.done;
    assert.equal(result.status, 143, result.stderr);
    assert.match(result.stderr, /received SIGTERM before the route/);
    const calls = setup.calls();
    const replacement = calls
      .find((call) => call.startsWith("docker run "))
      .split(" ")[4];
    assert.deepEqual(
      calls.filter((call) => /^docker (exec|start|stop|rm) /.test(call)),
      [`docker rm --force ${replacement}`],
    );
    assert.equal(setup.read("caddy/sites/api.caddy"), route);
    assert.equal(setup.read("state/api.current"), state);
    assert.equal(setup.read("state/api.previous"), previous);
  },
);

test(
  "vps deploy checks replacement health again after acquiring the proxy lock",
  { skip: skipVps },
  async (t) => {
    for (const { name, udp = "none", code, blockStatus, signal } of [
      { name: "HTTP replacement becomes unhealthy", code: "503" },
      { name: "UDP replacement becomes unhealthy", udp: "3478", code: "503" },
      { name: "replacement stays healthy", code: "204" },
      { name: "the current status inspection times out", blockStatus: true },
      { name: "signal during the fresh probe", signal: "SIGTERM" },
    ]) {
      await t.test(name, async (t) => {
        const route = oldApiRoute;
        const state = `${olderImage}\n`;
        const previous = `${oldestImage}\n`;
        const args = [...httpArgs.slice(0, -1), udp];
        const setup = setupVps(t, args, {
          old: ["old1"],
          route,
          state,
          previous,
          stubs: {
            curl: `response="$STUB_DIR/health-response"
if [[ -e "$STUB_DIR/hold-probe" ]]; then
  : > "$STUB_DIR/probe-blocked"
  while [[ -e "$STUB_DIR/hold-probe" ]]; do sleep 0.05; done
fi
cat "$response"`,
          },
        });
        const response = join(setup.dir, "health-response");
        writeFileSync(response, "200");
        const ready = join(setup.dir, "proxy-locked");
        const lock = spawnProcessGroup(t, "bash", [
          "-c",
          'exec 9>"$1"; flock 9 && touch "$2" && read -r _',
          "bash",
          join(setup.deployRoot, "state/.proxy.lock"),
          ready,
        ]);
        await waitFor(() => existsSync(ready), "the proxy lock to be held");
        const run = await startContendingVps(
          t,
          setup,
          args,
          ".proxy.lock",
          blockStatus
            ? {
                VPS_HEALTH_TIMEOUT: "1",
                STUB_BLOCK_ON: "inspect*State.Status*",
                STUB_BLOCK_AFTER_PROXY_WAIT: "1",
                STUB_BLOCK_IGNORES_TERM: "1",
              }
            : code === "204"
              ? {}
              : { STUB_BLOCK_ON: "logs --tail *" },
        );
        assert.equal(
          setup.calls().filter((call) => call.startsWith("curl ")).length,
          1,
        );
        if (code) writeFileSync(response, code);
        const holdProbe = join(setup.dir, "hold-probe");
        if (signal) writeFileSync(holdProbe, "");
        const releasedAt = performance.now();
        lock.child.stdin.end("release\n");
        assert.equal((await lock.done).status, 0);
        if (signal) {
          await waitFor(
            () => existsSync(join(setup.dir, "probe-blocked")),
            "the fresh probe to block",
          );
          assert.equal(await run.child.kill(signal), true);
          rmSync(holdProbe);
        }
        if (!blockStatus && code !== "204") {
          await waitFor(
            () => setup.calls().some((call) => call.startsWith("docker logs ")),
            "replacement cleanup to start",
          );
          const tryLock = (name) =>
            spawnSync(realFlock, [
              "--nonblock",
              "--conflict-exit-code",
              "99",
              join(setup.deployRoot, "state", name),
              "true",
            ]).status;
          assert.equal(tryLock(".proxy.lock"), 0);
          assert.equal(tryLock("api.lock"), 99);
          writeFileSync(join(setup.dir, "release-docker"), "");
        }
        const result = await run.done;
        const calls = setup.calls();
        const statuses = calls.filter((call) => call.includes(".State.Status"));
        const addresses = calls.filter((call) => call.includes(".IPAddress"));
        const probes = calls.filter((call) => call.startsWith("curl "));
        // The healthy case adds the final check before the route load.
        const final = code === "204" ? 1 : 0;
        assert.equal(statuses.length, 2 + final);
        assert.equal(addresses.length, (blockStatus ? 1 : 2) + final);
        assert.equal(probes.length, (blockStatus ? 1 : 2) + final);
        const routePath = "caddy/sites/api.caddy";
        if (code === "204") {
          assert.equal(result.status, 0, result.stderr);
          // Probe calls are identical strings, so locate the second probe
          // (the check under the proxy lock) by position. Route preparation
          // follows it and the final probe sits right before the load.
          const curlIndexes = calls.flatMap((call, index) =>
            call.startsWith("curl ") ? [index] : [],
          );
          const firstExec = calls.findIndex((call) =>
            call.startsWith("docker exec "),
          );
          assert.ok(firstExec > curlIndexes[1]);
          assert.ok(curlIndexes[2] > firstExec);
          assert.ok(curlIndexes[2] < calls.findIndex(isProxyLoad));
          assert.notEqual(setup.read(routePath), route);
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(setup.read("state/api.previous"), state);
          assert.ok(calls.includes("docker rm old1"));
          return;
        }

        assert.equal(result.status, signal ? 143 : 1, result.stderr);
        if (blockStatus) {
          assert.match(
            result.stderr,
            /did not pass the health check within 1 seconds/,
          );
          assert.ok(performance.now() - releasedAt < 2500);
        }
        if (signal)
          assert.match(result.stderr, /received SIGTERM before the route/);
        assert.equal(setup.read(routePath), route);
        assert.equal(setup.read("state/api.current"), state);
        assert.equal(setup.read("state/api.previous"), previous);
        assert.deepEqual(readdirSync(join(setup.deployRoot, "caddy/sites")), [
          "api.caddy",
        ]);
        const cleanup = calls.filter((call) =>
          /^docker (exec|start|stop|rm) /.test(call),
        );
        if (udp === "none") {
          assert.equal(cleanup.length, 1, cleanup.join("\n"));
          assert.match(cleanup[0], /^docker rm --force api-/);
        } else {
          assert.equal(cleanup.length, 4, cleanup.join("\n"));
          assert.equal(cleanup[0], "docker stop --time 30 old1");
          assert.match(cleanup[1], /^docker start api-/);
          assert.equal(cleanup[2], cleanup[1].replace("start", "rm --force"));
          assert.equal(cleanup[3], "docker start old1");
        }
      });
    }
  },
);

test(
  "vps deploy serializes the route changes and proxy reloads of different services",
  { skip: skipVps },
  async (t) => {
    const { setup, first } = await startPausedApiReload(t);
    const second = await startContendingVps(
      t,
      setup,
      workerArgs,
      ".proxy.lock",
    );
    // The second run did not touch its route file or the proxy, while the
    // first run still reloads.
    assert.equal(setup.read("caddy/sites/worker.caddy"), undefined);
    assert.equal(setup.read("caddy/sites/worker.caddy.new"), undefined);
    assert.equal(setup.calls().filter(isProxyLoad).length, 1);
    writeFileSync(join(setup.dir, "release-docker"), "");
    const [firstResult, secondResult] = await Promise.all([
      first.done,
      second.done,
    ]);
    assert.equal(firstResult.status, 0, firstResult.stderr);
    assert.equal(secondResult.status, 0, secondResult.stderr);
    assert.match(setup.read("caddy/sites/api.caddy"), /api\.example\.com/);
    assert.match(
      setup.read("caddy/sites/worker.caddy"),
      /worker\.example\.com/,
    );
    assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
    assert.equal(setup.read("state/worker.current"), `${concurrentImage}\n`);
    assert.equal(setup.calls().filter(isProxyLoad).length, 2);
  },
);

test(
  "vps deploy blocks another service from activating an unresolved route",
  { skip: skipVps },
  async (t) => {
    for (const existing of [true, false]) {
      await t.test(
        existing ? "replacement route and UDP recovery" : "first route",
        (t) => {
          const workerEnv = {};
          let workerContainer;
          const worker = existing
            ? [...workerArgs.slice(0, -1), "9001"]
            : workerArgs;
          const setup = setupVps(t, apiArgs, {
            route: existing ? oldApiRoute : undefined,
            state: existing ? `${olderImage}\n` : undefined,
            previous: existing ? `${oldestImage}\n` : undefined,
            prepare: (root) => {
              writeFileSync(join(root, "env/worker.env"), "LOG_LEVEL=info\n");
            },
          });
          if (existing) {
            const seed = executeVps(setup, [
              worker[0],
              olderImage,
              ...worker.slice(2),
            ]);
            assert.equal(seed.status, 0, seed.stderr);
            workerContainer = seed.calls
              .find((call) => call.startsWith("docker create "))
              .match(/ --name (\S+)/)[1];
            Object.assign(workerEnv, {
              STUB_INVENTORY_SERVICE: worker[0],
              STUB_OLD_IDS: workerContainer,
              STUB_RUNNING_IDS: workerContainer,
            });
          }

          const lost = executeVps(setup, apiArgs, {
            STUB_RELOAD: "lost",
            STUB_OLD_IDS: existing ? "old1" : "",
          });
          assert.equal(lost.status, 1, lost.stderr);
          assert.match(lost.stderr, /route switch for api is unresolved/);
          const retained = lost.calls
            .find((call) => call.startsWith("docker run "))
            .match(/ --name (\S+)/)[1];
          const apiSite = "caddy/sites/api.caddy";
          const backupSuffix = `.previous.${vpsDeploymentUuid.replaceAll("-", "")}`;
          const backup = apiSite + backupSuffix;
          const paths = [
            apiSite,
            backup,
            "state/api.current",
            "state/api.previous",
            "caddy/sites/worker.caddy",
            "caddy/sites/worker.caddy" + backupSuffix,
            "state/worker.current",
            "state/worker.previous",
          ];
          const before = paths.map(setup.read);
          const workerDial = activeDial(setup.dir, worker[3]);
          assert.equal(
            activeDial(setup.dir),
            existing ? "api-old:8080" : undefined,
          );
          assert.match(before[0], /reverse_proxy api-/);
          assert.equal(before[1], existing ? oldApiRoute : undefined);

          const rejected = executeVps(setup, worker, workerEnv);
          assert.equal(rejected.status, 1, rejected.stderr);
          assert.match(
            rejected.stderr,
            /changes the route for 'api\.example\.com'.*Retry that service deployment or rollback/,
          );
          assert.ok(!rejected.calls.some(isProxyLoad));
          assert.deepEqual(paths.map(setup.read), before);
          assert.equal(
            activeDial(setup.dir),
            existing ? "api-old:8080" : undefined,
          );
          assert.equal(activeDial(setup.dir, worker[3]), workerDial);
          const replacement = rejected.calls
            .find((call) =>
              call.startsWith(existing ? "docker create " : "docker run "),
            )
            .match(/ --name (\S+)/)[1];
          assert.deepEqual(
            rejected.calls.filter((call) =>
              /^docker (start|stop|rm) /.test(call),
            ),
            existing
              ? [
                  `docker stop --time 30 ${workerContainer}`,
                  `docker start ${replacement}`,
                  `docker rm --force ${replacement}`,
                  `docker start ${workerContainer}`,
                ]
              : [`docker rm --force ${replacement}`],
          );

          const uuid = "0790a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b";
          writeFileSync(join(setup.dir, "id-source"), uuid);
          const recovered = executeVps(setup, apiArgs, {
            STUB_OLD_IDS: existing ? `old1 ${retained}` : retained,
            STUB_STATE_ON_STOP: vpsImage,
          });
          assert.equal(recovered.status, 0, recovered.stderr);
          const apiDial = `api-${uuid.replaceAll("-", "")}:8080`;
          assert.equal(activeDial(setup.dir), apiDial);
          assert.equal(activeDial(setup.dir, worker[3]), workerDial);
          assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
          assert.equal(
            setup.read("state/api.previous"),
            existing ? `${olderImage}\n` : undefined,
          );
          assert.equal(setup.read(backup), undefined);
          assert.ok(recovered.calls.includes(`docker rm ${retained}`));

          const retry = executeVps(setup, worker, workerEnv);
          assert.equal(retry.status, 0, retry.stderr);
          assert.equal(
            setup.read("state/worker.current"),
            `${concurrentImage}\n`,
          );
          assert.equal(activeDial(setup.dir), apiDial);
          assert.equal(
            activeDial(setup.dir, worker[3]),
            `worker-${uuid.replaceAll("-", "")}:9000`,
          );
        },
      );
    }
  },
);

test(
  "vps deploy blocks removal of another live route",
  { skip: skipVps },
  (t) => {
    const setup = setupVps(t, apiArgs, {
      route: oldApiRoute,
      prepare: (root) => {
        rmSync(join(root, "caddy/sites/api.caddy"));
        writeFileSync(join(root, "env/worker.env"), "LOG_LEVEL=info\n");
      },
    });
    const result = executeVps(setup, workerArgs);
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /changes the route for 'api\.example\.com'/);
    assert.ok(!result.calls.some(isProxyLoad));
    assert.equal(activeDial(setup.dir), "api-old:8080");
    assert.equal(setup.read("caddy/sites/worker.caddy"), undefined);
  },
);

const workerRelayArgs = [
  ...workerArgs.slice(0, 3),
  "worker.example.com,shared.example.com",
  ...workerArgs.slice(4),
];

// Deploys `worker` with two host names next to the old `api` route, so that
// the live configuration has both routes.
function setupWorkerRelay(t) {
  const setup = setupVps(t, apiArgs, {
    old: ["old1"],
    route: oldApiRoute,
    state: `${olderImage}\n`,
    prepare: (root) =>
      writeFileSync(join(root, "env/worker.env"), "LOG_LEVEL=info\n"),
  });
  const seed = executeVps(setup, workerRelayArgs);
  assert.equal(seed.status, 0, seed.stderr);
  const workerDial = activeDial(setup.dir, "shared.example.com");
  assert.deepEqual(activeRoute(setup.dir, "shared.example.com").match, [
    { host: ["worker.example.com", "shared.example.com"] },
  ]);
  // The environment that makes the stub list the running `worker` container
  // of the seed deployment, so that a later `worker` run can replace it.
  const workerContainer = seed.calls
    .find((call) => call.startsWith("docker run "))
    .match(/ --name (\S+)/)[1];
  const workerEnv = {
    STUB_INVENTORY_SERVICE: "worker",
    STUB_OLD_IDS: workerContainer,
    STUB_RUNNING_IDS: workerContainer,
  };
  return { setup, workerDial, workerEnv };
}

// A deployment identifier that differs from the one of the seed deployment in
// `setupWorkerRelay`, and the upstream alias that `worker` gets from it. A
// later `worker` run that reuses the seed identifier would get the alias of
// the seed container, so a route that still points at the seed would look like
// a route that points at the replacement.
const workerReplacementUuid = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5d";
const workerReplacementDial = `worker-${workerReplacementUuid.replaceAll("-", "")}:9000`;

// Makes the next run of the script create the replacement with a fresh
// deployment identifier, and returns the dial that its routes must use.
function useWorkerReplacementUuid(setup) {
  writeFileSync(join(setup.dir, "id-source"), `${workerReplacementUuid}\n`);
  return workerReplacementDial;
}

test(
  "vps deploy keeps other routes that serve several host names",
  { skip: skipVps },
  (t) => {
    const { setup, workerDial } = setupWorkerRelay(t);
    const result = executeVps(setup, relayArgs);
    assert.equal(result.status, 0, result.stderr);
    assert.equal(activeDial(setup.dir, "relay.example.com"), expectedApiDial);
    assert.equal(activeDial(setup.dir, "worker.example.com"), workerDial);
    assert.equal(activeDial(setup.dir, "shared.example.com"), workerDial);
  },
);

test(
  "vps deploy removes an additional host name of its own service and keeps other routes",
  { skip: skipVps },
  (t) => {
    const { setup, workerDial, workerEnv } = setupWorkerRelay(t);
    const apiDial = activeDial(setup.dir);
    assert.equal(apiDial, "api-old:8080");
    const replacementDial = useWorkerReplacementUuid(setup);
    assert.notEqual(replacementDial, workerDial);
    const result = executeVps(setup, workerArgs, workerEnv);
    assert.equal(result.status, 0, result.stderr);
    assert.ok(result.calls.some(isProxyLoad));
    assert.equal(activeDial(setup.dir, "worker.example.com"), replacementDial);
    assert.equal(activeRoute(setup.dir, "shared.example.com"), undefined);
    assert.deepEqual(activeRoute(setup.dir, "worker.example.com").match, [
      { host: ["worker.example.com"] },
    ]);
    assert.equal(activeDial(setup.dir), apiDial);
    assert.doesNotMatch(result.read("caddy/sites/worker.caddy"), /shared/);
  },
);

test(
  "vps deploy lets a rollback shrink the host names of its own service",
  { skip: skipVps },
  (t) => {
    const { setup, workerDial, workerEnv } = setupWorkerRelay(t);
    const replacementDial = useWorkerReplacementUuid(setup);
    assert.notEqual(replacementDial, workerDial);
    // A rollback runs the script again for the earlier image and manifest.
    const result = executeVps(
      setup,
      ["worker", olderImage, ...workerArgs.slice(2)],
      workerEnv,
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(activeRoute(setup.dir, "shared.example.com"), undefined);
    assert.equal(activeDial(setup.dir, "worker.example.com"), replacementDial);
    assert.equal(activeDial(setup.dir), "api-old:8080");
  },
);

test(
  "vps deploy still rejects a change to another route when it removes its own host name",
  { skip: skipVps },
  (t) => {
    for (const [name, prepare] of [
      // The route of `api` disappears from the candidate.
      ["removed route", (root) => rmSync(join(root, "caddy/sites/api.caddy"))],
      // The route of `api` points at another upstream in the candidate.
      [
        "moved route",
        (root) =>
          writeFileSync(
            join(root, "caddy/sites/api.caddy"),
            oldApiRoute.replace("api-old", "api-moved"),
          ),
      ],
    ]) {
      const { setup, workerDial, workerEnv } = setupWorkerRelay(t);
      prepare(setup.deployRoot);
      const result = executeVps(setup, workerArgs, workerEnv);
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /changes the route for 'api\.example\.com'/,
        name,
      );
      assert.ok(!result.calls.some(isProxyLoad), name);
      assert.equal(activeDial(setup.dir), "api-old:8080", name);
      assert.equal(activeDial(setup.dir, "shared.example.com"), workerDial);
    }
  },
);

// Replaces the transport of the live route that lists `hostname`, or removes
// it when `transport` is undefined.
function setLiveTransport(dir, hostname, transport) {
  const path = join(dir, "active-caddy.json");
  const live = JSON.parse(readFileSync(path, "utf8"));
  const route = live.apps.http.servers.srv0.routes.find((candidate) =>
    candidate.match[0].host.includes(hostname),
  );
  const proxy = route.handle[0].routes[0].handle[0];
  if (transport === undefined) {
    delete proxy.transport;
  } else {
    proxy.transport = transport;
  }
  writeFileSync(path, JSON.stringify(live));
}

const h2cTransport = { protocol: "http", versions: ["h2c"] };

test(
  "vps deploy rejects a protocol-only change of another route",
  { skip: skipVps },
  (t) => {
    // `worker` is deployed with http1 and its site file adapts without a
    // transport. A live route with another effective protocol and the same
    // dial is a change of another route, so the load must not overwrite it.
    for (const [name, transport, dial] of [
      ["h2c added", h2cTransport, undefined],
      ["h2c added and dial moved", h2cTransport, "worker-moved:9000"],
    ]) {
      const { setup, workerDial } = setupWorkerRelay(t);
      setLiveTransport(setup.dir, "worker.example.com", transport);
      if (dial !== undefined) {
        const path = join(setup.dir, "active-caddy.json");
        writeFileSync(
          path,
          readFileSync(path, "utf8").replaceAll(workerDial, dial),
        );
      }
      const result = executeVps(setup, relayArgs);
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /changes the route for 'worker\.example\.com'/,
        name,
      );
      assert.ok(!result.calls.some(isProxyLoad), name);
      assert.equal(activeDial(setup.dir), "api-old:8080", name);
      assert.deepEqual(
        activeRoute(setup.dir, "worker.example.com").handle[0].routes[0]
          .handle[0].transport,
        h2cTransport,
        name,
      );
    }
  },
);

test(
  "vps deploy rejects a dropped h2c transport of another route",
  { skip: skipVps },
  (t) => {
    const { setup, workerEnv } = setupWorkerRelay(t);
    // Redeploy `worker` with h2c so that its live route has the transport,
    // then deploy `api` while the worker site file drops it again.
    const seed = executeVps(
      setup,
      ["worker", ...workerArgs.slice(1, 4), "h2c", "none"],
      workerEnv,
    );
    assert.equal(seed.status, 0, seed.stderr);
    assert.deepEqual(
      activeRoute(setup.dir, "worker.example.com").handle[0].routes[0].handle[0]
        .transport,
      h2cTransport,
    );
    writeFileSync(
      join(setup.deployRoot, "caddy/sites/worker.caddy"),
      readFileSync(
        join(setup.deployRoot, "caddy/sites/worker.caddy"),
        "utf8",
      ).replace(/\t\ttransport http \{\n\t\t\tversions h2c\n\t\t\}\n/, ""),
    );
    const result = executeVps(setup, apiArgs);
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /changes the route for 'worker\.example\.com'/);
    assert.ok(!result.calls.some(isProxyLoad));
    assert.equal(activeDial(setup.dir), "api-old:8080");
  },
);

test(
  "vps deploy treats an omitted transport and an explicit HTTP default alike on another route",
  { skip: skipVps },
  (t) => {
    for (const transport of [
      { protocol: "http" },
      { protocol: "http", versions: ["1.1", "2"] },
      { protocol: "http", versions: [] },
    ]) {
      const { setup, workerDial } = setupWorkerRelay(t);
      setLiveTransport(setup.dir, "worker.example.com", transport);
      const result = executeVps(setup, relayArgs);
      assert.equal(result.status, 0, JSON.stringify(transport) + result.stderr);
      assert.ok(result.calls.some(isProxyLoad));
      assert.equal(activeDial(setup.dir, "relay.example.com"), expectedApiDial);
      assert.equal(activeDial(setup.dir, "worker.example.com"), workerDial);
    }
  },
);

test(
  "vps deploy rejects an unrecognized transport on another route",
  { skip: skipVps },
  (t) => {
    for (const transport of [
      { protocol: "fastcgi" },
      { protocol: "http", versions: ["h3"] },
      { protocol: "http", versions: "h2c" },
      { protocol: "http", versions: ["h2c"], tls: {} },
      "http",
    ]) {
      const { setup } = setupWorkerRelay(t);
      setLiveTransport(setup.dir, "worker.example.com", transport);
      const result = executeVps(setup, relayArgs);
      const name = JSON.stringify(transport);
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /could not compare managed hostname targets/,
        name,
      );
      assert.ok(!result.calls.some(isProxyLoad), name);
      assert.equal(activeDial(setup.dir), "api-old:8080", name);
    }
  },
);

test(
  "vps deploy requires the candidate route to carry the requested protocol",
  { skip: skipVps },
  (t) => {
    // STUB_CADDY_TRANSPORT replaces the transport that the stubbed adapter
    // derives from the site file.
    for (const [args, transport, allowed] of [
      // h2c requested, candidate without a transport or with an HTTP default.
      [relayArgs, { protocol: "http" }, false],
      [relayArgs, { protocol: "http", versions: ["1.1", "2"] }, false],
      // http1 requested, candidate with h2c.
      [apiArgs, h2cTransport, false],
      // Unrecognized forms never match.
      [apiArgs, { protocol: "http", versions: ["h3"] }, false],
      [relayArgs, { protocol: "http", versions: ["h2c"], tls: {} }, false],
      // Controls: the candidate matches the request.
      [relayArgs, h2cTransport, true],
      [apiArgs, { protocol: "http", versions: ["1.1", "2"] }, true],
      [apiArgs, { protocol: "http" }, true],
    ]) {
      const setup = setupVps(t, args, {
        old: ["old1"],
        route: oldApiRoute,
        state: `${olderImage}\n`,
      });
      const name = `${args[4]} ${JSON.stringify(transport)}`;
      const result = executeVps(setup, args, {
        STUB_CADDY_TRANSPORT: JSON.stringify(transport),
      });
      assert.equal(result.status, allowed ? 0 : 1, `${name}: ${result.stderr}`);
      assert.equal(result.calls.some(isProxyLoad), allowed, name);
      if (!allowed) {
        assert.match(
          result.stderr,
          /does not select \S+ \((h2c|http)\) for api\.example\.com/,
          name,
        );
        assert.equal(activeDial(setup.dir), "api-old:8080", name);
        assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute, name);
      }
    }
  },
);

test(
  "vps deploy confirms a lost load only for the requested protocol",
  { skip: skipVps },
  (t) => {
    for (const [args, admin, confirmed] of [
      // Controls: the applied route matches the request.
      [relayArgs, "active", true],
      [apiArgs, "active", true],
      // Right dial, other protocol.
      [relayArgs, "wrong-protocol", false],
      [apiArgs, "wrong-protocol", false],
    ]) {
      const setup = setupVps(t, args, {
        old: ["old1"],
        route: oldApiRoute,
        state: `${olderImage}\n`,
        previous: `${oldestImage}\n`,
      });
      const name = `${args[4]} ${admin}`;
      const result = executeVps(setup, args, {
        STUB_RELOAD: confirmed ? "lost-applied" : "lost",
        STUB_ADMIN: confirmed ? "active" : admin,
      });
      if (confirmed) {
        assert.equal(result.status, 0, `${name}: ${result.stderr}`);
        assert.match(result.stdout, /Confirmed the active reverse proxy route/);
        assert.equal(result.read("state/api.current"), `${vpsImage}\n`, name);
        continue;
      }
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(
        result.stderr,
        /route switch for api is unresolved.*Retained api-/,
        name,
      );
      assert.equal(activeDial(setup.dir), "api-old:8080", name);
      assert.equal(
        result.read(
          `caddy/sites/api.caddy.previous.${vpsDeploymentUuid.replaceAll("-", "")}`,
        ),
        oldApiRoute,
        name,
      );
      assert.equal(result.read("state/api.current"), `${olderImage}\n`, name);
      assert.equal(result.read("state/api.previous"), `${oldestImage}\n`, name);
      assert.ok(
        !result.calls.some((call) => /^docker (rm|image) /.test(call)),
        name,
      );
    }
  },
);

test(
  "vps deploy does not let a service remove a host name that another route owns",
  { skip: skipVps },
  (t) => {
    const { setup, workerDial, workerEnv } = setupWorkerRelay(t);
    // `shared.example.com` now belongs to its own route and not to the route
    // of `worker`, so dropping it from the candidate changes another route.
    const live = JSON.parse(
      readFileSync(join(setup.dir, "active-caddy.json"), "utf8"),
    );
    const routes = live.apps.http.servers.srv0.routes;
    const workerRoute = routes.find((route) =>
      route.match[0].host.includes("worker.example.com"),
    );
    workerRoute.match[0].host = ["worker.example.com"];
    routes.push({
      ...structuredClone(workerRoute),
      match: [{ host: ["shared.example.com"] }],
    });
    writeFileSync(join(setup.dir, "active-caddy.json"), JSON.stringify(live));
    const result = executeVps(setup, workerArgs, workerEnv);
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, /changes the route for 'shared\.example\.com'/);
    assert.ok(!result.calls.some(isProxyLoad));
    assert.equal(activeDial(setup.dir, "shared.example.com"), workerDial);
    assert.equal(activeDial(setup.dir), "api-old:8080");
  },
);

test(
  "vps deploy rejects a host name that another route serves",
  { skip: skipVps },
  (t) => {
    const sharedArgs = [
      ...apiArgs.slice(0, 3),
      "api.example.com,shared.example.com",
      ...apiArgs.slice(4),
    ];
    for (const [name, prepare, diagnostic] of [
      // Caddy rejects two sites that list the same host name.
      ["site file", () => {}, /could not adapt the Caddy configuration/],
      // A route that only the live configuration still has.
      [
        "live route",
        (root) => rmSync(join(root, "caddy/sites/worker.caddy")),
        /serves the hostnames api\.example\.com, shared\.example\.com from more than one route/,
      ],
    ]) {
      const { setup, workerDial } = setupWorkerRelay(t);
      prepare(setup.deployRoot);
      const result = executeVps(setup, sharedArgs);
      assert.equal(result.status, 1, `${name}: ${result.stderr}`);
      assert.match(result.stderr, diagnostic, name);
      assert.ok(!result.calls.some(isProxyLoad), name);
      assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute, name);
      assert.equal(activeDial(setup.dir), "api-old:8080", name);
      assert.equal(
        activeDial(setup.dir, "shared.example.com"),
        workerDial,
        name,
      );
      assert.equal(result.read("state/api.current"), `${olderImage}\n`, name);
    }
  },
);

test(
  "vps deploy rejects the route when the live Caddy snapshot cannot be checked",
  { skip: skipVps },
  (t) => {
    for (const [snapshot, diagnostic] of [
      ["unavailable", /could not read the live Caddy configuration and tag/],
      ["missing-tag", /could not read the live Caddy configuration and tag/],
      ["invalid-json", /could not compare managed hostname targets/],
      ["unknown-routes", /could not compare managed hostname targets/],
    ]) {
      const result = runVps(t, apiArgs, {
        route: oldApiRoute,
        state: `${olderImage}\n`,
        env: { STUB_ADMIN_SNAPSHOT: snapshot },
      });
      assert.equal(result.status, 1, snapshot);
      assert.match(result.stderr, diagnostic, snapshot);
      assert.ok(!result.calls.some(isProxyLoad), snapshot);
      assert.equal(result.read("caddy/sites/api.caddy"), oldApiRoute, snapshot);
      assert.equal(
        result.read("state/api.current"),
        `${olderImage}\n`,
        snapshot,
      );
      assert.ok(
        result.calls.some((call) => call.startsWith("docker rm --force api-")),
        snapshot,
      );
    }
  },
);

test(
  "vps deploy restores a rejected route before another service adapts the Caddyfile",
  { skip: skipVps },
  async (t) => {
    const { setup, first } = await startPausedApiReload(t, {
      env: { STUB_RELOAD: "1" },
      route: oldApiRoute,
    });
    const second = await startContendingVps(
      t,
      setup,
      workerArgs,
      ".proxy.lock",
    );
    // The rejected route of the first run is still installed while it reloads.
    assert.ok(setup.read("caddy/sites/api.caddy").includes(expectedApiDial));
    writeFileSync(join(setup.dir, "release-docker"), "");
    const [firstResult, secondResult] = await Promise.all([
      first.done,
      second.done,
    ]);
    assert.equal(firstResult.status, 1, firstResult.stderr);
    assert.match(firstResult.stderr, /rejected the route of api/);
    assert.equal(secondResult.status, 0, secondResult.stderr);
    assert.equal(setup.read("caddy/sites/api.caddy"), oldApiRoute);
    assert.match(
      setup.read("caddy/sites/worker.caddy"),
      /worker\.example\.com/,
    );
    const calls = setup.calls();
    const apiRoutePath = join(setup.deployRoot, "caddy/sites/api.caddy");
    const deploymentId = vpsDeploymentUuid.replaceAll("-", "");
    const restoreApiRoute = `mv -f ${apiRoutePath}.previous.${deploymentId} ${apiRoutePath}`;
    const adapt =
      "docker exec caddy caddy adapt --config /etc/caddy/Caddyfile --adapter caddyfile";
    const proxySteps = calls.flatMap((call) => {
      if (call === restoreApiRoute) return ["restore API route"];
      if (call === adapt) return ["adapt Caddyfile"];
      if (isProxyLoad(call)) return ["post Caddy configuration"];
      return [];
    });
    assert.deepEqual(
      proxySteps,
      [
        "adapt Caddyfile",
        "post Caddy configuration",
        "restore API route",
        "adapt Caddyfile",
        "post Caddy configuration",
      ],
      calls.join("\n"),
    );
    assert.equal(activeDial(setup.dir), "api-old:8080");
    assert.equal(
      activeDial(setup.dir, "worker.example.com"),
      `worker-${deploymentId}:9000`,
    );
  },
);

test(
  "vps deploy changes no route when the proxy lock stays held",
  { skip: skipVps },
  async (t) => {
    const { setup, first } = await startPausedApiReload(t);
    const second = await startVps(t, setup, workerArgs, {
      VPS_PROXY_LOCK_TIMEOUT: "1",
    }).done;
    assert.equal(second.status, 1, second.stderr);
    assert.match(
      second.stderr,
      /another deployment held the proxy lock .*\.proxy\.lock for 1 seconds; the route of worker was not changed/,
    );
    assert.match(
      second.stderr,
      /the route of worker was not switched; the previous container keeps serving/,
    );
    assert.equal(setup.read("caddy/sites/worker.caddy"), undefined);
    assert.equal(setup.read("caddy/sites/worker.caddy.new"), undefined);
    assert.equal(setup.read("caddy/sites/worker.caddy.previous"), undefined);
    assert.equal(setup.read("state/worker.current"), undefined);
    assert.equal(setup.calls().filter(isProxyLoad).length, 1);
    // The replacement of the failed run is removed; the first run is intact.
    assert.ok(
      setup.calls().some((call) => /^docker rm --force worker-/.test(call)),
    );
    writeFileSync(join(setup.dir, "release-docker"), "");
    assert.equal((await first.done).status, 0);
    assert.match(setup.read("caddy/sites/api.caddy"), /api\.example\.com/);
    assert.equal(setup.read("state/api.current"), `${vpsImage}\n`);
  },
);

test(
  "vps deploy changes no route when the proxy lock file cannot be opened",
  { skip: skipVps },
  (t) => {
    const route = "# previous api route\n";
    const result = runVps(t, undefined, {
      route,
      // A directory in the place of the proxy lock file.
      prepare: (deployRoot) => {
        mkdirSync(join(deployRoot, "state", ".proxy.lock"), {
          recursive: true,
        });
      },
    });
    assert.equal(result.status, 1, result.stderr);
    assert.match(
      result.stderr,
      /could not open the proxy lock file .*\.proxy\.lock/,
    );
    assert.match(result.stderr, /the route of api was not switched/);
    assert.equal(result.read("caddy/sites/api.caddy"), route);
    assert.equal(result.read("caddy/sites/api.caddy.new"), undefined);
    assert.equal(result.read("caddy/sites/api.caddy.previous"), undefined);
    assert.equal(result.read("state/api.current"), undefined);
    assert.ok(!result.calls.some((call) => call.startsWith("docker exec")));
  },
);

test(
  "Fly drain stops only the selected, recorded VPS predecessor",
  { skip },
  (t) => {
    const dir = scratch(t);
    const image = "ghcr.io/example/sandrun-api@sha256:" + "1".repeat(64);
    mkdirSync(join(dir, "state"));
    writeFileSync(join(dir, "state/sandrun-api.current"), image + "\n");
    writeFileSync(join(dir, "flock"), "#!/bin/sh\nexit 0\n", { mode: 0o700 });
    writeFileSync(
      join(dir, "docker"),
      `#!/bin/sh
echo "$*" >> "$VPS_ROOT/calls"
case "$*" in
  "ps --all --quiet --filter label=io.delino.service=sandrun-api") echo "$IDS" ;;
  "inspect --format {{.Config.Image}} abc") echo "$IMAGE" ;;
  "inspect --format {{.State.Status}} abc") echo exited ;;
  "ps --quiet --filter label=io.delino.service=sandrun-api") echo "$REMAINING" ;;
  "update --restart=no abc"|"stop --time 80 abc") ;;
  *) exit 1 ;;
esac
`,
      { mode: 0o700 },
    );
    const run = (service, overrides = {}) => {
      writeFileSync(join(dir, "calls"), "");
      const result = spawnSync(
        "bash",
        [join(root, "scripts/ci/fly-drain.sh"), service],
        {
          env: {
            ...baseEnv,
            PATH: dir + delimiter + baseEnv.PATH,
            VPS_ROOT: dir,
            IMAGE: image,
            IDS: "abc",
            REMAINING: "",
            ...overrides,
          },
        },
      );
      return {
        status: result.status,
        calls: readFileSync(join(dir, "calls"), "utf8"),
      };
    };
    for (const args of [
      ["ownsand-api"],
      ["sandrun-api", { IDS: "abc\ndef" }],
      ["sandrun-api", { IMAGE: "wrong" }],
    ]) {
      const result = run(...args);
      assert.notEqual(result.status, 0);
      assert.doesNotMatch(result.calls, /stop|update/);
    }
    assert.notEqual(run("sandrun-api", { REMAINING: "abc" }).status, 0);
    const result = run("sandrun-api");
    assert.equal(result.status, 0);
    assert.match(result.calls, /update --restart=no abc\nstop --time 80 abc/);
  },
);
