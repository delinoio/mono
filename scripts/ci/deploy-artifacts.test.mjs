// SPDX-License-Identifier: Apache-2.0
//
// Tests for `select-deploy-artifacts.sh` against paginated Actions responses.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { delimiter, join } from "node:path";
import test from "node:test";
import { baseEnv, root, scratch, skip, stubGh } from "./deploy-fixtures.mjs";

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
  return { id, name: `${name}-${plan}-${attempt}`, expired };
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
      HAS_STATIC_SITES: String(hasSites),
      SITE_ARTIFACT_ID: String(siteId),
    },
  });
  return { ...result, output: readFileSync(output, "utf8") };
}

const other = buildArtifact(101, "other-build");

test(
  "deploy selects the site artifact for full and downstream-only reruns",
  { skip },
  async (t) => {
    const oldArtifacts = [other, buildArtifact(103, "static-sites")];
    for (const scenario of [
      {
        title: "first attempt uses the output of the build",
        attempt: 1,
        builds: [],
        siteId: 103,
      },
      {
        title: "full rerun replaces the plan and the build",
        plan: 30,
        builds: [buildArtifact(203, "static-sites", { attempt: 2, plan: 30 })],
        siteId: 203,
      },
      {
        title: "downstream-only rerun reuses the site",
        builds: [],
        siteId: 103,
      },
      {
        title: "a later rerun accepts an earlier producer ID",
        attempt: 3,
        builds: [buildArtifact(203, "static-sites", { attempt: 2 })],
        siteId: 203,
      },
    ]) {
      await t.test(scenario.title, (t) => {
        const result = selectArtifacts(t, "static-sites", {
          plan: scenario.plan,
          attempt: scenario.attempt,
          artifacts: [...oldArtifacts, ...scenario.builds],
          siteId: scenario.siteId,
        });
        assert.equal(result.status, 0, result.stderr);
        assert.equal(result.output, `ids=${scenario.siteId}\n`);
      });
    }
  },
);

test(
  "deploy fails closed when the site artifact or its producer is invalid",
  { skip },
  async (t) => {
    const sites = buildArtifact(103, "static-sites");
    for (const [label, target, data, error] of [
      [
        "same-name replacement of the producer artifact",
        "static-sites",
        { artifacts: [{ ...sites, id: 203 }, other] },
        /static-site artifact with ID 103, found 0/,
      ],
      [
        "expired",
        "static-sites",
        { artifacts: [other, { ...sites, expired: true }] },
        /Unusable artifact static-sites-20-1/,
      ],
      [
        "ambiguous",
        "static-sites",
        { artifacts: [other, sites, sites] },
        /static-site artifact with ID 103, found 2/,
      ],
      [
        "future attempt",
        "static-sites",
        {
          artifacts: [
            other,
            buildArtifact(103, "static-sites", { attempt: 3 }),
          ],
        },
        /does not belong to plan 20/,
      ],
      [
        "incomplete artifact pagination",
        "static-sites",
        { artifactCount: 4 },
        /Incomplete artifacts list/,
      ],
      [
        "empty site ID",
        "static-sites",
        { siteId: "", hasSites: true },
        /No valid static-site build artifact ID/,
      ],
      [
        "malformed site ID",
        "static-sites",
        { siteId: "103,104" },
        /No valid static-site build artifact ID/,
      ],
      [
        "missing site artifact",
        "static-sites",
        { artifacts: [other] },
        /static-site artifact with ID 103, found 0/,
      ],
      [
        "wrong site plan",
        "static-sites",
        {
          artifacts: [other, buildArtifact(103, "static-sites", { plan: 30 })],
        },
        /does not belong to plan 20/,
      ],
      ["unknown target", "other", {}, /No artifact selection for other/],
    ]) {
      await t.test(label, (t) => {
        const result = selectArtifacts(t, target, {
          artifacts: [other, sites],
          siteId: 103,
          ...data,
        });
        assert.ok(result.status > 0, result.stderr);
        assert.match(result.stderr, error);
        assert.equal(result.output, "");
      });
    }
  },
);
