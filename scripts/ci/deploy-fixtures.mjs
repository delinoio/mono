// SPDX-License-Identifier: Apache-2.0
//
// Fixtures shared by the deploy script tests (`deploy-guard.test.mjs`,
// `deploy-artifacts.test.mjs`, `deploy-release.test.mjs`,
// `deploy-targets.test.mjs`, `deploy-workflow.test.mjs`,
// `deploy-provider.test.mjs` and `vps-host-scripts.test.mjs`). This module is
// not a test file, so `node --test scripts/ci/*.test.mjs` does not collect it.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { workflowJob } from "./workflow-job.mjs";

export const root = fileURLToPath(new URL("../..", import.meta.url));
export const baseEnv = isolateGitEnvironment({ ...process.env });
// A host-exported retry limit would change the default outcomes of the
// provider retry and release branch-movement fixtures; drop it so the scripts
// run with their documented defaults. Per-test `env` overrides are spread after
// baseEnv and still reach the child process.
delete baseEnv.DEPLOY_POLL_ERRORS;
delete baseEnv.DEPLOY_RELEASE_MAX_ATTEMPTS;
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
export const skip = skipReason();

export function scratch(t) {
  const dir = mkdtempSync(join(tmpdir(), "deploy-scripts-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

// Writes an executable shell stub that appends its name and arguments to
// `calls.log` and then runs `body`.
export function shellStub(bin, name, body = "") {
  const file = join(bin, name);
  writeFileSync(
    file,
    `#!/usr/bin/env bash\necho "${name} $*" >> "$STUB_DIR/calls.log"\n${body}\n`,
  );
  chmodSync(file, 0o755);
  return file;
}

export const guard = join(root, "scripts/ci/check-pending-changesets.sh");
export const release = join(root, "scripts/ci/deploy-release.sh");
export const recovery = join(root, "scripts/ci/release-recovery.sh");

export function readYamlFixture(path) {
  return readFileSync(join(root, path), "utf8").replaceAll("\r\n", "\n");
}

// A `gh` stub that answers `gh api <path> [--jq <filter>]` from a JSON map of
// path prefix to a list of responses. Each response is used once, and the
// last one repeats. A response is {body, stderr?} for JSON, {raw} for raw
// stdout or {error} for failure.

export function stubGh(dir, responses) {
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

export const plannedSha = "c".repeat(40);
export const blobA = "a".repeat(40);
export const blobNew = "b".repeat(40);

export function writeChangesetPlan(dir, sha, blobs, consumedBlobs = blobs) {
  const file = join(dir, "changeset-plan.json");
  writeFileSync(file, JSON.stringify({ sha, blobs, consumedBlobs }));
  return file;
}

export function guardFixture(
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

export function runGuard(t, responses, blobs, options) {
  return guardFixture(t, responses, blobs, options)();
}

export const runPage = (entries) => ({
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
export const runPages = (...pages) => ({
  "repos/owner/repo/actions/workflows/deploy.yml/runs": [
    ...pages.map(runPage),
    runPage([]),
  ],
});
export const runs = (...entries) => runPages(entries);
// One page of jobs, then an empty page. More pages: pass arrays.
// The guard must list the jobs of every attempt with `filter=all`. The stub
// matches path prefixes, so a request with another filter finds no response.
export const jobPages = (runNumber, ...pages) => ({
  [`repos/owner/repo/actions/runs/${1000 + runNumber}/jobs?filter=all&per_page=100`]:
    [
      ...pages.map((startedAt) => ({
        body: { jobs: startedAt.map((started_at) => ({ started_at })) },
      })),
      { body: { jobs: [] } },
    ],
});
export const jobs = (runNumber, ...startedAt) => jobPages(runNumber, startedAt);
export function runHistoryAtLimit(lastRun = [8, "queued", null, 2]) {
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

export const runHistoryLimitError =
  /Could not verify the plan: GitHub's workflow run history limit of 1,000 results .* Start a new deployment/;

export const trees = "repos/owner/repo/git/trees";
export const mainBranch = "repos/owner/repo/branches/main";
export const mainSha = "1".repeat(40);
export const rootSha = "e".repeat(40);
export const rootTree = `${trees}/${rootSha}`;
export const treeSha = "d".repeat(40);
export const changesetTree = `${trees}/${treeSha}`;
export const mainBranchResponse = (sha = mainSha, tree = rootSha) => ({
  body: { commit: { sha, commit: { tree: { sha: tree } } } },
});
export const comparePath = (base = plannedSha, head = mainSha) =>
  `repos/owner/repo/compare/${base}...${head}`;
// `baseTree` is the root tree of the planned revision. By default, it is the
// tree of `main`, so the guard does not need to read it.
export const compareResponse = (status = "ahead", baseTree = rootSha) => ({
  body: { status, base_commit: { commit: { tree: { sha: baseTree } } } },
});
export const treeEntry = (path, sha, type = "blob") => ({ path, sha, type });
export const treeResponse = (sha, tree) => ({
  body: { sha, tree, truncated: false },
});
export const mainTreeResponse = (subtree = treeSha, root = rootSha) =>
  treeResponse(root, [treeEntry(".changeset", subtree, "tree")]);
export const changesetTrees = (entries) => ({
  [rootTree]: [mainTreeResponse()],
  [changesetTree]: [treeResponse(treeSha, entries)],
});
export const changeset = (id, sha) =>
  changesetTrees([treeEntry(`${id}.md`, sha)]);
// The guard must not compare the planned commit with main or read the root
// tree or the `.changeset` subtree before it knows that the run history is
// complete. Returns the requests of the args log that do so.

// Include valid JSON with invalid IDs, SHAs, revisions, and subsets.
export function invalidChangesetPlans(sha, blobs, id) {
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

export function invalidPlanFile(t, contents) {
  const file = join(scratch(t), "changeset-plan.json");
  if (contents !== undefined) writeFileSync(file, contents);
  return file;
}

export function deployJob(workflow, job) {
  return workflowJob(workflow, job) ?? "";
}

export const recordingStepName = "Record the planned changeset files";

// The text of the step named `name` in `job`, without its leading `- `. Only
// the step's own lines are returned, so a later step cannot satisfy a check on
// this one. Fails with a diagnostic that names the step when it is absent.
export function workflowStep(workflow, job, name) {
  const step = deployJob(workflow, job)
    .split(/^ {6}- /m)
    .slice(1)
    .find((candidate) => candidate.startsWith(`name: ${name}\n`));
  assert.ok(step, `job ${job} has no step named "${name}"`);
  return step;
}

// The shell script of the `run: |` block that belongs to the step named
// `name` in `job`.
export function workflowStepRunScript(workflow, job, name) {
  const script = workflowStep(workflow, job, name).match(
    /^ {8}run: \|\n((?: {10}.*\n)+)/m,
  )?.[1];
  assert.ok(script, `step "${name}" in job ${job} has no \`run: |\` block`);
  return script;
}
