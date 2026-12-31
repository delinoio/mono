// SPDX-License-Identifier: Apache-2.0
//
// Tests for `.github/workflows/deploy.yml` and `.github/workflows/ownsand-linux-image.yml`.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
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
import { join } from "node:path";
import test from "node:test";
import {
  baseEnv,
  deployJob,
  readYamlFixture,
  recordingStepName,
  scratch,
  skip,
  workflowStep,
  workflowStepRunScript,
} from "./deploy-fixtures.mjs";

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
