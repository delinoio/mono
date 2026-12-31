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
