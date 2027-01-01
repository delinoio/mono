// SPDX-License-Identifier: Apache-2.0
//
// Tests for `.github/workflows/deploy.yml` and `.github/workflows/ownsand-linux-image.yml`.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  existsSync,
  linkSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import {
  baseEnv,
  deployJob,
  readYamlFixture,
  recordingStepName,
  root,
  scratch,
  skip,
  workflowStep,
  workflowStepRunScript,
} from "./deploy-fixtures.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { plan } from "./plan.mjs";

const dispatchRevisionStepName =
  "Require the deploy workflow of the dispatch revision";

function dispatchRevisionPaths(workflow) {
  const script = workflowStepRunScript(
    workflow,
    "plan",
    dispatchRevisionStepName,
  );
  const match = script.match(
    /git diff --quiet "\$DISPATCH_SHA" HEAD -- ([^;\n]+);/,
  );
  assert.ok(
    match,
    `the "${dispatchRevisionStepName}" step compares the dispatch revision with the planned revision`,
  );
  return match[1].trim().split(/\s+/);
}

function workflowRunScripts(workflow) {
  const lines = workflow.split("\n");
  const scripts = [];
  for (let index = 0; index < lines.length; index += 1) {
    const match = /^(\s*)(-\s+)?run:[ \t]*(.*)$/.exec(lines[index]);
    if (!match) continue;
    const indent = match[1].length + (match[2]?.length ?? 0);
    const value = match[3].trim();
    if (/^[|>](?:[+-]?\d*|\d[+-]?)(?:[ \t]+#.*)?$/.test(value)) {
      const block = [];
      index += 1;
      for (; index < lines.length; index += 1) {
        const line = lines[index];
        if (line.trim() !== "" && line.search(/\S/) <= indent) {
          index -= 1;
          break;
        }
        block.push(line);
      }
      scripts.push(block.join("\n"));
    } else {
      const scalar = [value];
      while (index + 1 < lines.length) {
        const next = lines[index + 1];
        if (next.trim() !== "" && next.search(/\S/) <= indent) break;
        index += 1;
        scalar.push(next);
      }
      scripts.push(scalar.join("\n"));
    }
  }
  return scripts;
}

function normalizeRepositoryPath(path) {
  return path
    .trim()
    .replaceAll("\\", "/")
    .replace(/^\.\//, "")
    .replace(/^\$GITHUB_WORKSPACE\//i, "")
    .replace(/^\$\{GITHUB_WORKSPACE\}\//i, "")
    .replace(/^\$\{\{\s*github\.workspace\s*\}\}\//i, "");
}

function repositoryScriptReferences(workflow) {
  const references = new Set();
  for (const script of workflowRunScripts(workflow)) {
    for (const line of script.split("\n")) {
      const command = line.trim().replaceAll("\\", "/");
      if (command === "" || command.startsWith("#")) continue;
      for (const match of command.matchAll(
        /(?:^|[\s"'=(/;&|])((?:\.\/)?(?:cmds|scripts\/ci)\/[A-Za-z0-9._/-]+)/g,
      )) {
        const path = normalizeRepositoryPath(match[1]);
        if (path.endsWith("/") || path.endsWith("...") || path.includes("*")) {
          continue;
        }
        references.add(path);
      }
    }
  }
  return [...references].sort();
}

function workingDirectoryReferences(workflow) {
  const references = new Set();
  for (const match of workflow.matchAll(
    /^[ \t]*(?:-\s+)?working-directory:[ \t]*(.+?)[ \t]*(?:#.*)?$/gm,
  )) {
    const path = normalizeRepositoryPath(match[1].replace(/^["']|["']$/g, ""));
    if (
      path === "cmds" ||
      path.startsWith("cmds/") ||
      path === "scripts/ci" ||
      path.startsWith("scripts/ci/")
    ) {
      references.add(path);
    }
  }
  return [...references].sort();
}

function localReusableWorkflowPaths(workflow) {
  const workflows = new Set();
  for (const match of workflow.matchAll(
    /^[ \t]*(?:- )?uses:[ \t]*["']?\.\/(\.github\/workflows\/[A-Za-z0-9._/-]+)/gm,
  )) {
    workflows.add(match[1]);
  }
  return workflows;
}

function readRepositoryWorkflow(path) {
  return existsSync(join(root, path)) ? readYamlFixture(path) : null;
}

function referencedLocalWorkflows(
  workflow,
  readWorkflow = readRepositoryWorkflow,
) {
  const workflows = new Map();
  const pending = [...localReusableWorkflowPaths(workflow)];
  while (pending.length > 0) {
    const path = pending.pop();
    if (workflows.has(path)) continue;
    const text = readWorkflow(path);
    workflows.set(path, text);
    if (text === null) continue;
    for (const nested of localReusableWorkflowPaths(text)) {
      if (!workflows.has(nested)) pending.push(nested);
    }
  }
  return workflows;
}

function entryCoversPath(entry, path) {
  if (entry.endsWith("/")) {
    return path === entry.slice(0, -1) || path.startsWith(entry);
  }
  return path === entry || path.startsWith(`${entry}/`);
}

function missingDispatchRevisionPaths(workflow, readWorkflow) {
  const entries = dispatchRevisionPaths(workflow);
  const workflows = referencedLocalWorkflows(workflow, readWorkflow);
  const required = new Set([
    ".github/workflows/deploy.yml",
    ...workflows.keys(),
    ...repositoryScriptReferences(workflow),
    ...workingDirectoryReferences(workflow),
  ]);
  for (const text of workflows.values()) {
    if (text === null) continue;
    for (const path of repositoryScriptReferences(text)) required.add(path);
    for (const path of workingDirectoryReferences(text)) required.add(path);
  }
  return [...required]
    .filter((path) => !entries.some((entry) => entryCoversPath(entry, path)))
    .sort();
}

function withoutDispatchRevisionPath(workflow, path) {
  const script = workflowStepRunScript(
    workflow,
    "plan",
    dispatchRevisionStepName,
  );
  const escaped = path.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const mutated = script.replace(new RegExp(` ${escaped}(?=\\s|;)`, "u"), "");
  assert.notEqual(mutated, script, `the dispatch revision list has ${path}`);
  return workflow.replace(script, () => mutated);
}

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
      target === "servers"
        ? "- name: Check that every server archive was downloaded"
        : "artifact-ids: ${{ steps.build-artifacts.outputs.ids }}",
    );
    const mutate = deploy.indexOf(`scripts/ci/deploy-targets.sh ${target}`);
    assert.ok(consume > select && mutate > consume);
    if (target === "static-sites") {
      assert.match(
        deploy,
        /if: \$\{\{ steps\.build-artifacts\.outputs\.ids != '' \}\}\n +uses: actions\/download-artifact@/,
      );
    }
    assert.doesNotMatch(deploy, /pattern: server-|name: static-sites\n/);
  }
});

test(
  "deploy.yml validates isolated server archives before registry login",
  { skip },
  async (t) => {
    const workflow = readYamlFixture(".github/workflows/deploy.yml");
    const job = deployJob(workflow, "deploy-servers");
    const step = "Check that every server archive was downloaded";
    const check = job.indexOf(`- name: ${step}`);
    const login = job.indexOf("- name: Log in to the registry");
    assert.ok(check > 0 && check < login);
    const gate = workflowStepRunScript(workflow, "deploy-servers", step);
    const accounts = "accounts-api";
    const ownsand = "ownsand-api";
    const archive = (dir, image) => join(dir, `${image}.tar.gz`);
    function prepare(t, names) {
      const dir = scratch(t);
      const artifacts = join(dir, "server-artifacts");
      const servers = join(dir, "servers");
      for (const name of names) {
        const download = join(artifacts, name);
        mkdirSync(download, { recursive: true });
        writeFileSync(archive(download, name), `fixture for ${name}`);
      }
      return { artifacts, dir, servers };
    }
    const run = (dir, names) =>
      spawnSync("bash", ["-eo", "pipefail", "-c", gate], {
        encoding: "utf8",
        env: {
          ...baseEnv,
          RUNNER_TEMP: dir,
          SERVERS: JSON.stringify(names.map((imageName) => ({ imageName }))),
        },
      });
    for (const names of [[accounts], [accounts, ownsand]]) {
      await t.test(
        `stages exactly ${names.length} valid server archives`,
        (t) => {
          const { artifacts, dir, servers } = prepare(t, names);
          const expected = names.map((name) =>
            readFileSync(archive(join(artifacts, name), name)),
          );
          const result = run(dir, names);
          assert.equal(result.status, 0, result.stderr);
          assert.deepEqual(
            readdirSync(servers).sort(),
            names.map((name) => `${name}.tar.gz`),
          );
          for (const [index, name] of names.entries()) {
            assert.deepEqual(
              readFileSync(archive(servers, name)),
              expected[index],
            );
            assert.deepEqual(readdirSync(join(artifacts, name)), []);
          }
        },
      );
    }
    await t.test(
      "rejects a partial download before moving any archive",
      (t) => {
        const { dir, servers } = prepare(t, [accounts]);
        const result = run(dir, [accounts, ownsand]);
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, /Invalid server artifact for ownsand-api/u);
        assert.ok(!existsSync(servers));
      },
    );
    for (const [label, change] of [
      [
        "a foreign archive",
        (download) =>
          writeFileSync(archive(download, accounts), "extra fixture"),
      ],
      [
        "a hidden entry",
        (download) => writeFileSync(join(download, ".extra"), ""),
      ],
      [
        "a symbolic link",
        (download, source) => {
          rmSync(archive(download, ownsand));
          symlinkSync(source, archive(download, ownsand));
        },
      ],
      [
        "a hard link",
        (download, source) => {
          rmSync(archive(download, ownsand));
          linkSync(source, archive(download, ownsand));
        },
      ],
      [
        "an empty archive",
        (download) => writeFileSync(archive(download, ownsand), ""),
      ],
    ]) {
      await t.test(`rejects ${label} before moving any archive`, (t) => {
        const { artifacts, dir, servers } = prepare(t, [accounts, ownsand]);
        const source = join(dir, "fixture");
        writeFileSync(source, "fixture");
        change(join(artifacts, ownsand), source);
        const result = run(dir, [accounts, ownsand]);
        assert.equal(result.status, 1, result.stderr);
        assert.match(result.stderr, /Invalid server artifact for ownsand-api/u);
        assert.ok(!existsSync(servers));
      });
    }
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

test("deploy.yml checks every local workflow and repository script for the dispatch revision", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  assert.deepEqual(missingDispatchRevisionPaths(workflow), []);

  const addedWorkflow = `${workflow}\n  extra-installers:\n    uses: ./.github/workflows/extra-installers.yml\n`;
  assert.deepEqual(missingDispatchRevisionPaths(addedWorkflow), [
    ".github/workflows/extra-installers.yml",
  ]);

  for (const [line, expected] of [
    [
      "      - run: cmds/ownsand-agent/scripts/extra.sh",
      "cmds/ownsand-agent/scripts/extra.sh",
    ],
    [
      '      - run: "$GITHUB_WORKSPACE/cmds/ownsand-agent/scripts/workspace.sh"',
      "cmds/ownsand-agent/scripts/workspace.sh",
    ],
    [
      "      - run: set -e;cmds/ownsand-agent/scripts/semicolon.sh",
      "cmds/ownsand-agent/scripts/semicolon.sh",
    ],
    [
      "      - run: | # note\n          cmds/ownsand-agent/scripts/block.sh",
      "cmds/ownsand-agent/scripts/block.sh",
    ],
    [
      "      - run: bash\n          cmds/ownsand-agent/scripts/multiline.sh",
      "cmds/ownsand-agent/scripts/multiline.sh",
    ],
    [
      "      - run: |2-\n          cmds/ownsand-agent/scripts/indent-block.sh",
      "cmds/ownsand-agent/scripts/indent-block.sh",
    ],
    [
      "      - run: .\\cmds\\ownsand-agent\\scripts\\windows.ps1",
      "cmds/ownsand-agent/scripts/windows.ps1",
    ],
  ]) {
    const addedScript = `${workflow}\n  extra-packaging:\n    runs-on: ubuntu-latest\n    steps:\n${line}\n`;
    assert.deepEqual(missingDispatchRevisionPaths(addedScript), [expected]);
  }

  const withWorkingDirectory = `${workflow}\n  extra-working-directory:\n    runs-on: ubuntu-latest\n    steps:\n      - working-directory: cmds/ownsand-agent/scripts\n        run: ./extra.sh\n`;
  assert.deepEqual(missingDispatchRevisionPaths(withWorkingDirectory), [
    "cmds/ownsand-agent/scripts",
  ]);

  const withWorkspaceWorkingDirectory =
    workflow +
    "\n  extra-workspace-working-directory:\n    runs-on: ubuntu-latest\n    steps:\n      - working-directory: ${{ github.workspace }}/cmds/ownsand-agent/scripts\n        run: ./extra.sh\n";
  assert.deepEqual(
    missingDispatchRevisionPaths(withWorkspaceWorkingDirectory),
    ["cmds/ownsand-agent/scripts"],
  );

  const withCmdsWorkingDirectory =
    workflow +
    "\n  extra-cmds-working-directory:\n    runs-on: ubuntu-latest\n    steps:\n      - working-directory: cmds\n        run: foo/x.sh\n";
  assert.deepEqual(missingDispatchRevisionPaths(withCmdsWorkingDirectory), [
    "cmds",
  ]);

  const nestedWorkflow = `${workflow}\n  extra-nested:\n    uses: ./.github/workflows/outer.yml\n`;
  assert.deepEqual(
    missingDispatchRevisionPaths(nestedWorkflow, (path) =>
      path === ".github/workflows/outer.yml"
        ? "jobs:\n  inner:\n    uses: ./.github/workflows/inner.yml\n"
        : null,
    ),
    [".github/workflows/inner.yml", ".github/workflows/outer.yml"],
  );

  for (const path of dispatchRevisionPaths(workflow)) {
    const missing = missingDispatchRevisionPaths(
      withoutDispatchRevisionPath(workflow, path),
    );
    assert.ok(
      missing.length > 0,
      `removing ${path} from the dispatch revision path list must fail the coverage check`,
    );
  }
});

test("the workflow contract lists the dispatch revision paths of deploy.yml", () => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const contract = readYamlFixture("docs/repository-workflow-contract.md");
  const described = contract.match(
    /^1\. `plan` fails when (.+?) differs between the dispatch revision and the current `main`/m,
  );
  assert.ok(described, "the contract describes the plan revision check");
  const documented = [...described[1].matchAll(/`([^`]+)`/g)].map(
    (match) => match[1],
  );
  assert.deepEqual(documented.sort(), dispatchRevisionPaths(workflow).sort());
});

test("the planner selects the deploy workflow test for each called local workflow", (t) => {
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const called = [...referencedLocalWorkflows(workflow).keys()].sort();
  assert.ok(called.length > 0, "deploy.yml calls local reusable workflows");
  const env = isolateGitEnvironment({ ...process.env });
  for (const path of called) {
    const dir = scratch(t);
    const git = (...args) =>
      execFileSync("git", args, { cwd: dir, env, encoding: "utf8" }).trim();
    git("init", "--quiet");
    git("config", "user.name", "CI fixture");
    git("config", "user.email", "fixture@example.invalid");
    git("config", "core.hooksPath", ".no-hooks");
    writeFileSync(join(dir, "LICENSE"), "fixture\n");
    git("add", ".");
    git("commit", "--quiet", "--allow-empty", "-m", "base");
    const base = git("rev-parse", "HEAD");
    mkdirSync(dirname(join(dir, path)), { recursive: true });
    writeFileSync(join(dir, path), "fixture\n");
    git("add", ".");
    git("commit", "--quiet", "-m", "change workflow");
    const head = git("rev-parse", "HEAD");
    const result = plan(dir, base, head);
    assert.ok(
      result.fixtureTests.includes("scripts/ci/deploy-workflow.test.mjs"),
      `${path} must select scripts/ci/deploy-workflow.test.mjs`,
    );
  }
});

test(
  "the dispatch revision step rejects any change to a path it checks",
  {
    skip: process.platform === "win32" && "the workflow step is a bash script",
  },
  (t) => {
    const workflow = readYamlFixture(".github/workflows/deploy.yml");
    const script = workflowStepRunScript(
      workflow,
      "plan",
      dispatchRevisionStepName,
    );
    const env = isolateGitEnvironment({ ...process.env });
    const dir = scratch(t);
    const git = (...args) =>
      execFileSync("git", args, { cwd: dir, env, encoding: "utf8" }).trim();
    const commit = (message) => {
      git("add", "-A");
      git(
        "-c",
        "user.name=Test",
        "-c",
        "user.email=test@example.com",
        "commit",
        "--quiet",
        "-m",
        message,
      );
    };
    const runStep = (dispatchSha) =>
      spawnSync("bash", ["-c", script], {
        cwd: dir,
        env: { ...env, DISPATCH_SHA: dispatchSha },
        encoding: "utf8",
      });
    git("init", "--quiet");
    writeFileSync(join(dir, "README.md"), "dispatch revision\n");
    commit("dispatch");
    const dispatchSha = git("rev-parse", "HEAD");
    const changes = new Set([
      "cmds/ownsand-agent/packaging/sign-macos.sh",
      ".github/workflows/installers.yml",
    ]);
    for (const path of dispatchRevisionPaths(workflow)) {
      changes.add(path.endsWith("/") ? `${path}changed.txt` : path);
    }
    for (const changed of changes) {
      mkdirSync(dirname(join(dir, changed)), { recursive: true });
      writeFileSync(join(dir, changed), "changed\n");
      commit(`change ${changed}`);
      const result = runStep(dispatchSha);
      assert.equal(
        result.status,
        1,
        `${changed} must fail the dispatch revision check\n${result.stdout}${result.stderr}`,
      );
      assert.match(
        result.stdout,
        /::error::The deploy workflow or its scripts changed/,
      );
      git("reset", "--hard", dispatchSha);
    }
    mkdirSync(join(dir, "docs"), { recursive: true });
    writeFileSync(join(dir, "docs", "unrelated.md"), "unrelated\n");
    commit("unrelated document");
    const result = runStep(dispatchSha);
    assert.equal(
      result.status,
      0,
      `an unrelated document must pass the dispatch revision check\n${result.stdout}${result.stderr}`,
    );
  },
);
