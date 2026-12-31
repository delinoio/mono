// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import {
  DeployKind,
  DeployPlanError,
  DeployTarget,
  ReleaseType,
  UpstreamProtocol,
  plan,
  readWorkspacePackages,
} from "./deploy-plan.mjs";
import { root, pkg, vps, workspace, status } from "./deploy-plan-fixtures.mjs";
import { taskPackageDirs } from "./workspace-packages.mjs";

test("no pending changesets select nothing", () => {
  assert.deepEqual(plan({ changesets: [], releases: [] }, workspace), {
    changesets: [],
    consumedChangesets: [],
    releases: [],
    servers: [],
    staticSites: [],
    binaries: [],
    npmPackages: [],
    nativeApps: [],
  });
});

test("releases without a deploy field are versioned but not deployed", () => {
  const result = plan(status(["ui", "0.0.1"]), workspace);
  assert.deepEqual(result.releases, [{ name: "ui", version: "0.0.1" }]);
  assert.deepEqual(result.servers, []);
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
    result.servers.map((d) => d.name),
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
    result.servers.map((d) => d.name),
    ["api", "billing"],
  );
  // `a-site` sorts first alphabetically but depends on `web`.
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["web", "a-site"],
  );
  assert.deepEqual(result.servers[0], {
    name: "api",
    dir: "servers/api",
    kind: DeployKind.Server,
    target: DeployTarget.VPS,
    imageName: "api",
    service: "api-svc",
    hostname: "api-svc.example.com",
    hostnames: "api-svc.example.com",
    port: "8080",
    upstreamProtocol: UpstreamProtocol.Http1,
    udpPorts: "none",
    version: "0.1.0",
  });
  assert.equal(result.staticSites[0].output, "apps/web/dist");
  assert.equal(result.staticSites[1].output, "apps/a-site/doc_build");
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
    pkg("servers/z-api", {
      name: "z-api",
      deploy: vps("z-api"),
    }),
    pkg("apps/a-site", {
      name: "a-site",
      dependencies: { "z-api": "workspace:*" },
      deploy: { target: DeployTarget.CloudflarePages, project: "a-site" },
    }),
    pkg("apps/b-site", {
      name: "b-site",
      deploy: { target: DeployTarget.CloudflarePages, project: "b-site" },
    }),
  ];
  const result = plan(
    status(["a-site", "1.0.0"], ["b-site", "1.0.0"], ["z-api", "1.0.0"]),
    mixed,
  );
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["z-api"],
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["a-site", "b-site"],
  );
});

test("workspace aliases order the aliased package first", () => {
  const servers = [
    pkg("servers/a", {
      name: "a",
      dependencies: { provider: "workspace:z@*" },
      deploy: vps("a"),
    }),
    pkg("servers/z", {
      name: "z",
      deploy: vps("z"),
    }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["z", "a"],
  );
});

test("workspace aliases fall back to the dependency key for missing targets", () => {
  const servers = [
    pkg("servers/a", {
      name: "a",
      dependencies: { z: "workspace:@scope/missing@*" },
      deploy: vps("a"),
    }),
    pkg("servers/z", {
      name: "z",
      deploy: vps("z"),
    }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => d.name),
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
  const servers = [
    pkg("servers/a", {
      name: "a",
      // A registry alias and a plain range under a workspace package name do
      // not link the workspace package (linkWorkspacePackages is off).
      dependencies: { b: "npm:lodash@4.17.21", c: "^1.0.0" },
      deploy: vps("a"),
    }),
    pkg("servers/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: vps("b"),
    }),
    pkg("servers/c", {
      name: "c",
      dependencies: { a: "workspace:^" },
      deploy: vps("c"),
    }),
  ];
  const result = plan(
    status(["a", "1.0.0"], ["b", "1.0.0"], ["c", "1.0.0"]),
    servers,
  );
  assert.deepEqual(
    result.servers.map((d) => d.name),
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
    pkg("servers/a", {
      name: "a",
      dependencies: { b: "workspace:*" },
      deploy: vps("a"),
    }),
    pkg("servers/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: vps("b"),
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
    result.servers.map((d) => d.target),
    ["fly", "fly", "vps", "fly", "fly", "vps", "vps"],
  );
  assert.deepEqual(
    result.servers.map((d) => [
      d.name,
      d.service,
      d.hostnames,
      d.port,
      d.upstreamProtocol,
      d.udpPorts,
    ]),
    [
      [
        "@servers/accounts-api",
        "accounts-api",
        "accounts.api.delino.io",
        "8080",
        "http1",
        "none",
      ],
      [
        "@servers/gateway-api",
        "gateway-api",
        "gateway.api.delino.io",
        "8080",
        "http1",
        "none",
      ],
      [
        "@servers/ownsand-api",
        "ownsand-api",
        // The relay host stays DNS-only, so the API host can use a proxy.
        "ownsand.api.delino.io,ownsand-relay.api.delino.io",
        "8080",
        "h2c",
        "3478",
      ],
      [
        "@servers/sandrun-api",
        "sandrun-api",
        "sandrun.api.delino.io",
        "8080",
        "h2c",
        "none",
      ],
      [
        "@servers/sandcrew-api",
        "sandcrew-api",
        "sandcrew.api.delino.io",
        "8080",
        "h2c",
        "none",
      ],
      [
        "@servers/lino-api",
        "lino-api",
        "lino.api.delino.io",
        "8080",
        "h2c",
        "none",
      ],
      [
        "@servers/sandflow-api",
        "sandflow-api",
        "sandflow.api.delino.io",
        "8080",
        "h2c",
        "none",
      ],
    ],
  );
  // The billing rollout deploys accounts-api before ownsand-api.
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/ownsand-api").manifest
      .deploy.needs,
    ["@servers/accounts-api"],
  );
  // sandrun-api calls ownsand-api, so ownsand-api deploys first.
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/sandrun-api").manifest
      .deploy.needs,
    ["@servers/ownsand-api"],
  );
  // SandCrew calls both executors directly and needs both deployed first.
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/sandcrew-api").manifest
      .deploy.needs,
    ["@servers/ownsand-api", "@servers/sandrun-api"],
  );
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/lino-api").manifest
      .deploy.needs,
    ["@servers/sandcrew-api"],
  );
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/sandflow-api").manifest
      .deploy.needs,
    ["@servers/ownsand-api", "@servers/sandrun-api", "@servers/sandcrew-api"],
  );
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
    pkg("servers/api", {
      name: "api",
      dependencies: {
        lodash: "^4.0.0",
        helper: "workspace:../../tools/unnamed",
      },
      deploy: vps("api-svc"),
    }),
    pkg("servers/billing", {
      name: "billing",
      dependencies: { api: "workspace:*" },
      deploy: vps("billing"),
    }),
  ];
  const result = plan(status(["api", "1.0.1"], ["billing", "1.0.1"]), packages);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["api", "billing"],
  );
});

test("an unnamed package with a relative workspace link is ignored", () => {
  const packages = [
    pkg("tools/unnamed", {
      private: true,
      dependencies: { self: "workspace:../unnamed" },
    }),
    pkg("servers/api", {
      name: "api",
      dependencies: { helper: "workspace:../../tools/unnamed" },
      deploy: vps("api-svc"),
    }),
  ];
  const result = plan(status(["api", "1.0.1"]), packages);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["api"],
  );
});

test("real workspace cycles still fail next to unnamed packages", () => {
  const packages = [
    pkg("tools/unnamed", { private: true }),
    pkg("servers/a", {
      name: "a",
      dependencies: { b: "workspace:*" },
      deploy: vps("a-svc"),
    }),
    pkg("servers/b", {
      name: "b",
      dependencies: { a: "workspace:*" },
      deploy: vps("b-svc"),
    }),
  ];
  assert.throws(
    () => plan(status(["a", "1.0.1"], ["b", "1.0.1"]), packages),
    /dependency cycle: a -> b -> a/,
  );
});

test("an unnamed deployable still fails beside named packages", () => {
  const packages = [
    pkg("servers/api", { name: "api", deploy: vps("api-svc") }),
    pkg("servers/nameless", { deploy: vps("other") }),
  ];
  assert.throws(
    () => plan(status(["api", "1.0.1"]), packages),
    /servers\/nameless: a deployable package name must be a string/,
  );
});
