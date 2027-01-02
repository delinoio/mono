// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import {
  DeployKind,
  DeployPlanError,
  DeployTarget,
  ReleaseType,
  plan,
  readWorkspacePackages,
} from "./deploy-plan.mjs";
import {
  githubRelease,
  root,
  pkg,
  pages,
  workspace,
  status,
} from "./deploy-plan-fixtures.mjs";
import { taskPackageDirs } from "./workspace-packages.mjs";

test("no pending changesets select nothing", () => {
  assert.deepEqual(plan({ changesets: [], releases: [] }, workspace), {
    changesets: [],
    consumedChangesets: [],
    releases: [],
    staticSites: [],
    binaries: [],
    npmPackages: [],
    nativeApps: [],
  });
});

test("releases without a deploy field are versioned but not deployed", () => {
  const result = plan(status(["ui", "0.0.1"]), workspace);
  assert.deepEqual(result.releases, [{ name: "ui", version: "0.0.1" }]);
  assert.deepEqual(result.staticSites, []);
});

const taskWorkspace = [
  ...workspace,
  pkg("cmds/sandcrew-bridge", { name: "sandcrew-bridge", private: true }),
];

test("a release of a task package fails, alone or beside other releases", () => {
  for (const releases of [
    [["sandcrew-bridge", "0.0.1"]],
    [
      ["ui", "0.0.1"],
      ["sandcrew-bridge", "0.0.1"],
    ],
  ]) {
    assert.throws(
      () => plan(status(...releases), taskWorkspace),
      (error) =>
        error instanceof DeployPlanError &&
        /sandcrew-bridge is a task package, which is not released standalone/.test(
          error.message,
        ),
    );
  }
});

test("a release of an ordinary package still plans beside a task package", () => {
  const result = plan(status(["ui", "0.0.1"]), taskWorkspace);
  assert.deepEqual(result.releases, [{ name: "ui", version: "0.0.1" }]);
});

// Shape of `changeset status --output` for a `ui: patch` changeset when `web`
// depends on `ui` only through `devDependencies` (checked with
// @changesets/cli 3.0.3).
const devDependencyStatus = {
  changesets: [
    { releases: [{ name: "ui", type: "patch" }], summary: "Fix.", id: "fix" },
  ],
  releases: [
    {
      name: "ui",
      type: "patch",
      oldVersion: "0.0.0",
      changesets: ["fix"],
      newVersion: "0.0.1",
    },
    {
      name: "web",
      type: ReleaseType.None,
      oldVersion: "0.1.0",
      changesets: [],
      newVersion: "0.1.0",
    },
  ],
};

test("none releases are deployed but not tagged", () => {
  const result = plan(devDependencyStatus, workspace);
  assert.deepEqual(result.changesets, ["fix"]);
  assert.deepEqual(result.consumedChangesets, ["fix"]);
  assert.deepEqual(result.releases, [{ name: "ui", version: "0.0.1" }]);
  assert.deepEqual(
    result.staticSites.map((d) => [d.name, d.version]),
    [["web", "0.1.0"]],
  );
});

test("changesets with only none releases still need the release job", () => {
  const result = plan(status(["api", "0.1.0", ReleaseType.None]), workspace);
  assert.deepEqual(result.changesets, ["change"]);
  assert.deepEqual(result.releases, []);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["api"],
  );
});

test("deployables follow workspace dependency order within each kind", () => {
  const result = plan(
    status(
      ["a-site", "1.0.1"],
      ["billing", "0.2.0"],
      ["web", "0.1.1"],
      ["api", "0.1.0"],
      ["ui", "0.0.1"],
    ),
    workspace,
  );
  assert.deepEqual(
    // `a-site` sorts first alphabetically but depends on `web`.
    result.staticSites.map((d) => d.name),
    ["api", "billing", "web", "a-site"],
  );
  assert.deepEqual(result.staticSites[0], {
    name: "api",
    dir: "apps/api",
    kind: DeployKind.StaticSite,
    target: DeployTarget.CloudflarePages,
    project: "api-svc",
    output: "apps/api/dist",
    buildEnv: {},
    version: "0.1.0",
  });
  assert.equal(result.staticSites[2].output, "apps/web/dist");
  assert.equal(result.staticSites[3].output, "apps/a-site/doc_build");
  assert.deepEqual(
    result.releases.map((r) => r.name),
    ["a-site", "api", "billing", "ui", "web"],
  );
});

test("a changeset id that is not a plain file name fails", () => {
  for (const id of ["../x", "a/b", "", ".hidden"]) {
    assert.throws(
      () => plan({ changesets: [{ id }], releases: [] }, workspace),
      /not a plain file name/,
    );
  }
});

test("an unknown release fails", () => {
  assert.throws(
    () => plan(status(["missing", "1.0.0"]), workspace),
    DeployPlanError,
  );
});

test("ties break alphabetically among packages that are ready", () => {
  const sites = [
    pkg("apps/a", {
      name: "a",
      dependencies: { z: "workspace:*" },
      deploy: { target: DeployTarget.CloudflarePages, project: "a" },
    }),
    pkg("apps/b", {
      name: "b",
      deploy: { target: DeployTarget.CloudflarePages, project: "b" },
    }),
    pkg("apps/z", {
      name: "z",
      deploy: { target: DeployTarget.CloudflarePages, project: "z" },
    }),
  ];
  const result = plan(
    status(["a", "1.0.0"], ["b", "1.0.0"], ["z", "1.0.0"]),
    sites,
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["b", "z", "a"],
  );
});

test("ties break alphabetically within a stage after an earlier stage", () => {
  const mixed = [
    pkg("apps/z-site", { name: "z-site", deploy: pages("z-site") }),
    pkg("cmds/a-tool", {
      name: "a-tool",
      dependencies: { "z-site": "workspace:*" },
      deploy: githubRelease("a-tool"),
    }),
    pkg("cmds/b-tool", { name: "b-tool", deploy: githubRelease("b-tool") }),
  ];
  const result = plan(
    status(["a-tool", "1.0.0"], ["b-tool", "1.0.0"], ["z-site", "1.0.0"]),
    mixed,
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["z-site"],
  );
  assert.deepEqual(
    result.binaries.map((d) => d.name),
    ["a-tool", "b-tool"],
  );
});

test("workspace aliases order the aliased package first", () => {
  const sites = [
    pkg("apps/a", {
      name: "a",
      dependencies: { provider: "workspace:z@*" },
      deploy: pages("a"),
    }),
    pkg("apps/z", {
      name: "z",
      deploy: pages("z"),
    }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["z", "a"],
  );
});

test("workspace aliases fall back to the dependency key for missing targets", () => {
  const sites = [
    pkg("apps/a", {
      name: "a",
      dependencies: { z: "workspace:@scope/missing@*" },
      deploy: pages("a"),
    }),
    pkg("apps/z", {
      name: "z",
      deploy: pages("z"),
    }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["z", "a"],
  );
});

test("relative workspace aliases order the linked package first", () => {
  const sites = [
    pkg("apps/accounts", {
      name: "accounts",
      dependencies: { "docs-client": "workspace:../docs" },
      deploy: { target: DeployTarget.CloudflarePages, project: "accounts" },
    }),
    pkg("apps/docs", {
      name: "docs",
      deploy: { target: DeployTarget.CloudflarePages, project: "docs" },
    }),
  ];
  const result = plan(status(["accounts", "1.0.0"], ["docs", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["docs", "accounts"],
  );
});

test("only workspace: specs link workspace packages", () => {
  const sites = [
    pkg("apps/a", {
      name: "a",
      // A registry alias and a plain range under a workspace package name do
      // not link the workspace package (linkWorkspacePackages is off).
      dependencies: { b: "npm:lodash@4.17.21", c: "^1.0.0" },
      deploy: pages("a"),
    }),
    pkg("apps/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: pages("b"),
    }),
    pkg("apps/c", {
      name: "c",
      dependencies: { a: "workspace:^" },
      deploy: pages("c"),
    }),
  ];
  const result = plan(
    status(["a", "1.0.0"], ["b", "1.0.0"], ["c", "1.0.0"]),
    sites,
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["a", "b", "c"],
  );
});

test("dependencies through unselected packages keep their order", () => {
  const sites = [
    pkg("apps/a", {
      name: "a",
      dependencies: { mid: "workspace:*" },
      deploy: { target: DeployTarget.CloudflarePages, project: "a" },
    }),
    pkg("packages/mid", { name: "mid", dependencies: { z: "workspace:*" } }),
    pkg("apps/z", {
      name: "z",
      deploy: { target: DeployTarget.CloudflarePages, project: "z" },
    }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["z", "a"],
  );
});

test("a workspace dependency cycle fails", () => {
  const cyclic = [
    pkg("apps/a", {
      name: "a",
      dependencies: { b: "workspace:*" },
      deploy: pages("a"),
    }),
    pkg("apps/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: pages("b"),
    }),
  ];
  assert.throws(
    () => plan(status(["a", "1.0.0"]), cyclic),
    /dependency cycle: a -> b -> a/,
  );
});

test("repository deployables use the documented targets", () => {
  const packages = readWorkspacePackages(root);
  // A task package is never released, so the planner rejects it.
  const all = packages
    .filter((p) => !taskPackageDirs.includes(p.dir))
    .map((p) => [p.manifest.name, "1.0.0"]);
  const result = plan(status(...all), packages);
  assert.deepEqual(
    result.staticSites.map((d) => [d.name, d.project, d.output]),
    [
      ["@apps/accounts", "delino-accounts", "apps/accounts/dist"],
      ["@apps/console", "console", "apps/console/dist"],
      ["@apps/delino-docs", "delino-docs", "apps/delino-docs/dist"],
      ["@apps/delino-site", "delino-site", "apps/delino-site/dist"],
    ],
  );
  assert.deepEqual(
    result.binaries.map((d) => [
      d.name,
      d.dir,
      d.binary,
      d.platforms,
      d.cgoPlatforms,
      d.entitlements,
      d.licenseFiles,
      d.manifestObjectKey,
    ]),
    [
      [
        "byoa",
        "cmds/byoa",
        "byoa",
        [
          "linux-amd64",
          "linux-arm64",
          "darwin-amd64",
          "darwin-arm64",
          "windows-amd64",
          "windows-arm64",
        ],
        [],
        "",
        ["cmds/byoa/LICENSE", "cmds/byoa/NOTICE"],
        "",
      ],
      [
        "delino-cli",
        "cmds/delino",
        "delino",
        [
          "linux-amd64",
          "linux-arm64",
          "darwin-amd64",
          "darwin-arm64",
          "windows-amd64",
          "windows-arm64",
        ],
        [],
        "",
        ["LICENSE-APACHE", "NOTICE", "cmds/delino/LICENSE-QUICKJS"],
        "",
      ],
      [
        "delino-gateway",
        "cmds/delino-gateway",
        "delino-gateway",
        ["linux-amd64", "linux-arm64"],
        [],
        "",
        ["oss-servers/gateway/LICENSE", "oss-servers/gateway/NOTICE"],
        "",
      ],
      [
        "ownsand-agent",
        "cmds/ownsand-agent",
        "ownsand-agent",
        [
          "linux-amd64",
          "linux-arm64",
          "darwin-arm64",
          "windows-amd64",
          "windows-arm64",
        ],
        ["darwin-arm64"],
        "cmds/ownsand-agent/entitlements.plist",
        ["cmds/ownsand-agent/LICENSE"],
        "ownsand-agent/manifest.json",
      ],
    ],
  );
});

test("unnamed non-deployable packages do not break dependency ordering", () => {
  const packages = [
    pkg("tools/unnamed", {
      private: true,
      dependencies: { self: "workspace:../unnamed" },
    }),
    pkg("apps/api", {
      name: "api",
      dependencies: {
        lodash: "^4.0.0",
        helper: "workspace:../../tools/unnamed",
      },
      deploy: pages("api-svc"),
    }),
    pkg("apps/billing", {
      name: "billing",
      dependencies: { api: "workspace:*" },
      deploy: pages("billing"),
    }),
  ];
  const result = plan(status(["api", "1.0.1"], ["billing", "1.0.1"]), packages);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["api", "billing"],
  );
});

test("an unnamed package with a relative workspace link is ignored", () => {
  const packages = [
    pkg("tools/unnamed", {
      private: true,
      dependencies: { self: "workspace:../unnamed" },
    }),
    pkg("apps/api", {
      name: "api",
      dependencies: { helper: "workspace:../../tools/unnamed" },
      deploy: pages("api-svc"),
    }),
  ];
  const result = plan(status(["api", "1.0.1"]), packages);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["api"],
  );
});

test("real workspace cycles still fail next to unnamed packages", () => {
  const packages = [
    pkg("tools/unnamed", { private: true }),
    pkg("apps/a", {
      name: "a",
      dependencies: { b: "workspace:*" },
      deploy: pages("a-svc"),
    }),
    pkg("apps/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: pages("b-svc"),
    }),
  ];
  assert.throws(
    () => plan(status(["a", "1.0.1"], ["b", "1.0.1"]), packages),
    /dependency cycle: a -> b -> a/,
  );
});

test("an unnamed deployable still fails beside named packages", () => {
  const packages = [
    pkg("apps/api", { name: "api", deploy: pages("api-svc") }),
    pkg("apps/nameless", { deploy: pages("other") }),
  ];
  assert.throws(
    () => plan(status(["api", "1.0.1"]), packages),
    /apps\/nameless: a deployable package name must be a string/,
  );
});
