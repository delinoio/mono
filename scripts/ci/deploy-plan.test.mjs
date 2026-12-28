// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  DeployKind,
  DeployPlanError,
  DeployTarget,
  ReleaseType,
  UpstreamProtocol,
  check,
  main,
  plan,
  readWorkspacePackages,
} from "./deploy-plan.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { taskPackageDirs } from "./workspace-packages.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));

const pkg = (dir, manifest) => ({ dir, manifest });

// A complete VPS `deploy` field for the service.
const vps = (service, fields = {}) => ({
  target: DeployTarget.VPS,
  service,
  hostname: `${service}.example.com`,
  port: 8080,
  ...fields,
});

const workspace = [
  pkg("packages/ui", { name: "ui" }),
  pkg("servers/api", {
    name: "api",
    deploy: vps("api-svc"),
  }),
  pkg("servers/billing", {
    name: "billing",
    dependencies: { api: "workspace:*" },
    deploy: vps("billing"),
  }),
  pkg("apps/web", {
    name: "web",
    dependencies: { ui: "workspace:*" },
    deploy: { target: DeployTarget.CloudflarePages, project: "web" },
  }),
  pkg("apps/a-site", {
    name: "a-site",
    devDependencies: { web: "workspace:*" },
    deploy: {
      target: DeployTarget.CloudflarePages,
      project: "a-site",
      output: "doc_build",
    },
  }),
];

const status = (...releases) => ({
  changesets: [{ id: "change", releases: [], summary: "Change." }],
  releases: releases.map(([name, newVersion, type = "patch"]) => ({
    name,
    type,
    newVersion,
    changesets: [],
  })),
});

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

test("two deployables with the same destination fail", () => {
  const cases = [
    [
      "apps",
      { target: DeployTarget.CloudflarePages, project: "shared" },
      { target: DeployTarget.CloudflarePages, project: "shared" },
      /one and two both deploy to cloudflare-pages:shared/,
    ],
    [
      "servers",
      vps("shared", { hostname: "one.example.com" }),
      vps("shared", { hostname: "two.example.com" }),
      /one and two both deploy to vps:shared/,
    ],
    [
      "servers",
      vps("one", { hostname: "api.example.com" }),
      vps("two", { hostname: "api.example.com" }),
      /one and two both deploy to server-hostname:api\.example\.com/,
    ],
    [
      "servers",
      vps("one", { additionalHostnames: ["edge.example.com"] }),
      vps("two", { hostname: "edge.example.com" }),
      /one and two both deploy to server-hostname:edge\.example\.com/,
    ],
    [
      "servers",
      vps("one", { additionalHostnames: ["edge.example.com"] }),
      vps("two", {
        additionalHostnames: ["relay.example.com", "edge.example.com"],
      }),
      /one and two both deploy to server-hostname:edge\.example\.com/,
    ],
    [
      "servers",
      vps("one", { udpPorts: [3478, 3479] }),
      vps("two", { udpPorts: [3479] }),
      /one and two both deploy to vps-udp:3479/,
    ],
  ];
  for (const [root, first, second, message] of cases) {
    const shared = [
      pkg(`${root}/one`, { name: "one", deploy: first }),
      pkg(`${root}/two`, { name: "two", deploy: second }),
    ];
    assert.throws(() => plan(status(["one", "1.0.0"]), shared), message);
  }
});

test("Fly and VPS share server order, hostnames and image destinations", () => {
  const fly = pkg("servers/web-api", {
    name: "web-api",
    deploy: vps("web-api", { target: DeployTarget.Fly, needs: ["worker"] }),
  });
  const worker = (fields) =>
    pkg("servers/worker", {
      name: "worker",
      deploy: vps("worker", fields),
    });
  const result = plan(status(["web-api", "1.0.0"], ["worker", "1.0.0"]), [
    fly,
    worker(),
  ]);
  assert.deepEqual(
    result.servers.map((d) => d.target),
    ["vps", "fly"],
  );
  assert.throws(
    () =>
      plan(status(), [
        fly,
        worker({ additionalHostnames: ["web-api.example.com"] }),
      ]),
    /server-hostname/,
  );
  assert.throws(
    () => plan(status(), [fly, worker({ service: "web-api" })]),
    /registry:web-api/,
  );
  for (const [field, value] of [
    ["udpPorts", [3478]],
    ["additionalHostnames", ["web.example.com"]],
    ["service", "worker"],
  ]) {
    const invalid = structuredClone(fly);
    invalid.manifest.deploy[field] = value;
    assert.throws(
      () => plan(status(), [invalid, worker()]),
      new RegExp("deploy\\." + field),
    );
  }
});

test("a VPS server passes its upstream protocol and UDP ports to the deploy loop", () => {
  const servers = [
    pkg("servers/one", {
      name: "one",
      deploy: vps("one", {
        upstreamProtocol: UpstreamProtocol.H2c,
        udpPorts: [3478, 5349],
      }),
    }),
    pkg("servers/two", { name: "two", deploy: vps("two") }),
  ];
  const result = plan(status(["one", "1.0.0"], ["two", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => [d.name, d.upstreamProtocol, d.udpPorts]),
    [
      ["one", "h2c", "3478,5349"],
      ["two", "http1", "none"],
    ],
  );
});

test("a VPS server passes every host name to the deploy loop, the primary first", () => {
  const servers = [
    pkg("servers/one", {
      name: "one",
      deploy: vps("one", {
        additionalHostnames: ["relay.example.com", "edge.example.com"],
      }),
    }),
    pkg("servers/two", { name: "two", deploy: vps("two") }),
  ];
  const result = plan(status(["one", "1.0.0"], ["two", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => [d.name, d.hostname, d.hostnames]),
    [
      [
        "one",
        "one.example.com",
        "one.example.com,relay.example.com,edge.example.com",
      ],
      ["two", "two.example.com", "two.example.com"],
    ],
  );
});

test("deploy.additionalHostnames is allowed only for the vps target", () => {
  const cases = [
    [
      "apps/web",
      {
        target: DeployTarget.CloudflarePages,
        project: "web",
        additionalHostnames: ["web.example.com"],
      },
    ],
    [
      "cmds/tool",
      {
        target: DeployTarget.GithubRelease,
        additionalHostnames: ["tool.example.com"],
      },
    ],
  ];
  for (const [dir, deploy] of cases) {
    assert.throws(
      () => plan(status(), [pkg(dir, { name: "one", deploy })]),
      /one: deploy\.additionalHostnames is allowed only for the vps target/,
      dir,
    );
  }
});

test("two VPS services may use the same container port", () => {
  const servers = [
    pkg("servers/one", { name: "one", deploy: vps("one") }),
    pkg("servers/two", { name: "two", deploy: vps("two") }),
  ];
  const result = plan(status(["one", "1.0.0"], ["two", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => [d.name, d.port]),
    [
      ["one", "8080"],
      ["two", "8080"],
    ],
  );
});

test("invalid VPS service names, host names and ports fail", () => {
  const cases = [
    [{ service: "Api" }, /deploy\.service must match/],
    [{ service: "api.v2" }, /deploy\.service must match/],
    [{ service: "-api" }, /deploy\.service must match/],
    [{ service: "api;rm" }, /deploy\.service must match/],
    [{ hostname: undefined }, /deploy\.hostname is required/],
    [{ hostname: "" }, /deploy\.hostname is required/],
    [{ hostname: "localhost" }, /deploy\.hostname must be/],
    [{ hostname: "API.example.com" }, /deploy\.hostname must be/],
    [{ hostname: "api.example.com." }, /deploy\.hostname must be/],
    [{ hostname: "*.example.com" }, /deploy\.hostname must be/],
    [{ hostname: "api example.com" }, /deploy\.hostname must be/],
    [{ hostname: ["api.example.com"] }, /deploy\.hostname is required/],
    [
      { additionalHostnames: [] },
      /deploy\.additionalHostnames must be a nonempty list of different lowercase fully qualified host names other than deploy\.hostname/,
    ],
    [
      { additionalHostnames: "edge.example.com" },
      /deploy\.additionalHostnames must be/,
    ],
    [{ additionalHostnames: null }, /deploy\.additionalHostnames must be/],
    [{ additionalHostnames: {} }, /deploy\.additionalHostnames must be/],
    [{ additionalHostnames: [""] }, /deploy\.additionalHostnames must be/],
    [{ additionalHostnames: [42] }, /deploy\.additionalHostnames must be/],
    [
      { additionalHostnames: ["localhost"] },
      /deploy\.additionalHostnames must be/,
    ],
    [
      { additionalHostnames: ["Edge.example.com"] },
      /deploy\.additionalHostnames must be/,
    ],
    [
      { additionalHostnames: ["*.example.com"] },
      /deploy\.additionalHostnames must be/,
    ],
    [
      { additionalHostnames: ["edge.example.com,relay.example.com"] },
      /deploy\.additionalHostnames must be/,
    ],
    [
      { additionalHostnames: ["edge.example.com", "edge.example.com"] },
      /deploy\.additionalHostnames must be/,
    ],
    [
      { additionalHostnames: ["api.example.com"] },
      /deploy\.additionalHostnames must be/,
    ],
    [{ port: undefined }, /deploy\.port must be an integer from 1024 to 65535/],
    [{ port: "8080" }, /deploy\.port must be/],
    [{ port: 80 }, /deploy\.port must be/],
    [{ port: 65536 }, /deploy\.port must be/],
    [{ port: 8080.5 }, /deploy\.port must be/],
    [
      { upstreamProtocol: "h2" },
      /deploy\.upstreamProtocol must be one of http1, h2c/,
    ],
    [{ upstreamProtocol: "" }, /deploy\.upstreamProtocol must be/],
    [
      { upstreamProtocol: null },
      /deploy\.upstreamProtocol must be one of http1, h2c/,
    ],
    [{ upstreamProtocol: ["h2c"] }, /deploy\.upstreamProtocol must be/],
    [{ udpPorts: [] }, /deploy\.udpPorts must be a nonempty list/],
    [{ udpPorts: 3478 }, /deploy\.udpPorts must be/],
    [{ udpPorts: ["3478"] }, /deploy\.udpPorts must be/],
    [{ udpPorts: [443] }, /deploy\.udpPorts must be/],
    [{ udpPorts: [65536] }, /deploy\.udpPorts must be/],
    [{ udpPorts: [3478.5] }, /deploy\.udpPorts must be/],
    [{ udpPorts: [3478, 3478] }, /deploy\.udpPorts must be/],
    [{ udpPorts: null }, /deploy\.udpPorts must be/],
  ];
  for (const [fields, message] of cases) {
    const deploy = vps("api", fields);
    for (const [key, value] of Object.entries(fields)) {
      if (value === undefined) delete deploy[key];
    }
    const label = JSON.stringify(fields);
    assert.throws(
      () => plan(status(), [pkg("servers/api", { name: "api", deploy })]),
      (error) => {
        assert.ok(error instanceof DeployPlanError, label);
        assert.match(error.message, message, label);
        return true;
      },
      label,
    );
  }
  for (const fields of [
    { service: "a" },
    { service: "api-2" },
    { hostname: "a-b.c.example" },
    { additionalHostnames: ["a-b.c.example"] },
    { additionalHostnames: ["edge.example.com", "relay.example.com"] },
    { port: 1024 },
    { port: 65535 },
    { upstreamProtocol: UpstreamProtocol.Http1 },
    { upstreamProtocol: UpstreamProtocol.H2c },
    { udpPorts: [1024, 65535] },
  ]) {
    assert.doesNotThrow(
      () =>
        plan(status(), [
          pkg("servers/api", { name: "api", deploy: vps("api", fields) }),
        ]),
      JSON.stringify(fields),
    );
  }
});

test("an unknown release fails", () => {
  assert.throws(
    () => plan(status(["missing", "1.0.0"]), workspace),
    DeployPlanError,
  );
});

test("a deploy target outside its workspace root fails", () => {
  const bad = [
    pkg("apps/api", {
      name: "api",
      deploy: vps("api"),
    }),
  ];
  assert.throws(
    () => plan(status(["api", "1.0.0"]), bad),
    /only under servers\//,
  );
});

test("a deployable scope must match its workspace directory", () => {
  const scoped = [
    pkg("servers/api", {
      name: "@delino/api",
      deploy: vps("api"),
    }),
  ];
  assert.throws(
    () => plan(status(["@delino/api", "1.0.0"]), scoped),
    /deployable package name/,
  );
});

test("server image names must be unique after removing the scope", () => {
  const packages = [
    pkg("servers/api", { name: "@servers/api", deploy: vps("first") }),
    pkg("servers/other", { name: "api", deploy: vps("second") }),
  ];
  assert.throws(() => plan(status(), packages), /both deploy to image:api/);
});

test("a non-string deployable package name fails with the package directory", () => {
  const targets = [
    ["servers/api", vps("api")],
    ["apps/web", { target: DeployTarget.CloudflarePages, project: "web" }],
  ];
  const names = [undefined, null, 123, true, ["api"]];
  for (const [dir, deploy] of targets) {
    for (const name of names) {
      const manifest = name === undefined ? { deploy } : { name, deploy };
      const label = `${dir} ${JSON.stringify(name)}`;
      assert.throws(
        () => plan(status(), [pkg(dir, manifest)]),
        (error) => {
          assert.ok(error instanceof DeployPlanError, label);
          assert.match(
            error.message,
            /a deployable package name must be a string/,
            label,
          );
          assert.ok(error.message.startsWith(`${dir}: `), label);
          assert.ok(!error.message.includes("undefined: "), label);
          return true;
        },
        label,
      );
    }
  }
});

test("string deployable names that fail the pattern still fail", () => {
  for (const name of ["", "@delino/api", "UPPER"]) {
    assert.throws(
      () =>
        plan(status(), [
          pkg("servers/api", {
            name,
            deploy: vps("api"),
          }),
        ]),
      /a deployable package name must match/,
      JSON.stringify(name),
    );
  }
});

// A complete `github-release` deploy field.
const githubRelease = (binary, fields = {}) => ({
  target: DeployTarget.GithubRelease,
  binary,
  platforms: ["linux-amd64", "darwin-arm64", "windows-arm64"],
  licenseFiles: ["LICENSE"],
  ...fields,
});

// A deployable of each kind with the package name, for the name rule tests.
const namedDeployables = (name) => ({
  [DeployTarget.VPS]: pkg("servers/api", {
    name,
    deploy: vps("api"),
  }),
  [DeployTarget.CloudflarePages]: pkg("apps/web", {
    name,
    deploy: { target: DeployTarget.CloudflarePages, project: "web" },
  }),
  [DeployTarget.GithubRelease]: pkg("cmds/tool", {
    name,
    deploy: githubRelease("tool"),
  }),
});

test("a deployable name with consecutive dots fails for every target", () => {
  const targets = namedDeployables("a..b");
  for (const target of Object.keys(targets)) {
    assert.throws(
      () => plan(status(), [targets[target]]),
      (error) => {
        assert.ok(error instanceof DeployPlanError, target);
        assert.match(
          error.message,
          /^a\.\.b: a deployable package name must match/,
          target,
        );
        return true;
      },
      target,
    );
  }
});

test("a vps deployable name must be a container image repository name", () => {
  for (const name of ["a.", "a-", "a._b", "a_.b", "a___b"]) {
    assert.throws(
      () => plan(status(), [namedDeployables(name)[DeployTarget.VPS]]),
      (error) => {
        assert.ok(error instanceof DeployPlanError, name);
        assert.ok(error.message.startsWith(`${name}: `), name);
        assert.match(error.message, /container image repository name/, name);
        return true;
      },
      name,
    );
  }
});

test("deployable names with single separators are accepted", () => {
  for (const name of ["a.b", "a_b", "a__b", "a-b", "a--b"]) {
    const targets = namedDeployables(name);
    for (const target of Object.keys(targets)) {
      assert.doesNotThrow(
        () => plan(status(), [targets[target]]),
        `${target} ${name}`,
      );
    }
  }
});

test("a static-site deployable name keeps the looser separator rule", () => {
  for (const name of ["a.", "a._b"]) {
    assert.doesNotThrow(
      () =>
        plan(status(), [namedDeployables(name)[DeployTarget.CloudflarePages]]),
      name,
    );
  }
});

test("check and the --check CLI reject a deployable name with consecutive dots", () => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const cases = [
    ["servers/a..b", vps("api")],
    ["apps/a..b", { target: DeployTarget.CloudflarePages, project: "web" }],
    // Workspace discovery reads `cmds/` packages only from fixed directories,
    // so the binary package uses one of them and takes the name `a..b`.
    ["cmds/delino", githubRelease("tool")],
  ];
  for (const [dir, deploy] of cases) {
    const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-dots-"));
    try {
      mkdirSync(join(workDir, ".changeset"));
      writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
      // `check` reads the license file of a binary release, so a regular file
      // keeps the name rule the only failure.
      writeFileSync(join(workDir, "LICENSE"), "license\n");
      mkdirSync(join(workDir, dir), { recursive: true });
      writeFileSync(
        join(workDir, dir, "package.json"),
        JSON.stringify({ name: "a..b", deploy }),
      );
      assert.throws(() => check(workDir), /a\.\.b: a deployable package name/);
      const run = spawnSync(process.execPath, [cli, "--check", workDir], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, dir);
      const event = JSON.parse(run.stderr.trim());
      assert.equal(event.event, "deploy_plan_error", dir);
      assert.match(
        event.message,
        /^a\.\.b: a deployable package name must match/,
        dir,
      );
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }
});

test("check and the --check CLI accept a binary deployable name with a single dot", () => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-dot-"));
  try {
    mkdirSync(join(workDir, ".changeset"));
    writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
    writeFileSync(join(workDir, "LICENSE"), "license\n");
    // Workspace discovery reads `cmds/` packages only from fixed directories.
    mkdirSync(join(workDir, "cmds", "sandrun"), { recursive: true });
    writeFileSync(
      join(workDir, "cmds", "sandrun", "package.json"),
      JSON.stringify({ name: "a.b", deploy: githubRelease("tool") }),
    );
    assert.doesNotThrow(() => check(workDir));
    const run = spawnSync(process.execPath, [cli, "--check", workDir], {
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(JSON.parse(run.stdout.trim()).event, "deploy_plan_check");
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});

// Names that `git check-ref-format refs/tags/<name>@<version>` rejects, plus
// `-a`, which `git tag` reads as an option.
const untaggableNames = [
  "a..b",
  "a b",
  "a~b",
  "a:b",
  "a@{b",
  "a*b",
  "a[b",
  "a\\b",
  "a?b",
  "a^b",
  "a/.b",
  "a//b",
  "a/b.lock/c",
  "-a",
  "/a",
  "a\tb",
];

const taggableNames = [
  "a.b",
  "a.",
  "a-",
  "a.lock",
  "@scope/name",
  "a/b.c/d",
  "a_b",
  "a__b",
  "0a",
];

test("a release whose name cannot form a Git tag fails", () => {
  for (const name of untaggableNames) {
    assert.throws(
      () => plan(status([name, "1.1.0"]), [pkg("packages/x", { name })]),
      (error) => {
        assert.ok(error instanceof DeployPlanError, name);
        assert.match(error.message, /must form a valid Git tag/, name);
        // The diagnostic names the package and the tag it cannot form.
        assert.ok(error.message.startsWith(`${name}: `), name);
        assert.ok(
          error.message.includes(JSON.stringify(`${name}@1.1.0`)),
          name,
        );
        return true;
      },
      name,
    );
  }
});

test("a none release whose name cannot form a Git tag fails", () => {
  assert.throws(
    () =>
      plan(status(["a..b", "1.0.0", ReleaseType.None]), [
        pkg("packages/a..b", { name: "a..b" }),
      ]),
    (error) => {
      assert.ok(error instanceof DeployPlanError);
      assert.match(
        error.message,
        /^a\.\.b: a release name must form a valid Git tag/,
      );
      return true;
    },
  );
});

test("a release whose name can form a Git tag keeps the plan fields", () => {
  for (const name of taggableNames) {
    const result = plan(status([name, "1.1.0"]), [pkg("packages/x", { name })]);
    assert.deepEqual(result.releases, [{ name, version: "1.1.0" }], name);
    assert.deepEqual(result.servers, [], name);
    assert.deepEqual(result.staticSites, [], name);
  }
});

test("a deployable that fails its own name rule keeps that diagnostic", () => {
  const targets = namedDeployables("a..b");
  for (const target of Object.keys(targets)) {
    assert.throws(
      () => plan(status(["a..b", "1.1.0"]), [targets[target]]),
      (error) => {
        assert.ok(error instanceof DeployPlanError, target);
        assert.match(
          error.message,
          /^a\.\.b: a deployable package name must match/,
          target,
        );
        return true;
      },
      target,
    );
  }
});

test("the release name rule does not apply to a package without a release", () => {
  assert.doesNotThrow(() =>
    plan(status(), [pkg("packages/a..b", { name: "a..b" })]),
  );
});

test("check and the --check CLI reject a package name that cannot form a release tag", () => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const setup = (name, version) => {
    const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-tag-"));
    mkdirSync(join(workDir, ".changeset"));
    writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
    mkdirSync(join(workDir, "packages", name), { recursive: true });
    writeFileSync(
      join(workDir, "packages", name, "package.json"),
      JSON.stringify({ name, version, private: true }),
    );
    return workDir;
  };
  const rejected = setup("a..b", "1.0.0");
  try {
    assert.throws(
      () => check(rejected),
      (error) => {
        assert.ok(error instanceof DeployPlanError);
        assert.match(
          error.message,
          /^a\.\.b: a release name must form a valid Git tag/,
        );
        assert.ok(error.message.includes('"a..b@1.0.0"'));
        return true;
      },
    );
    const run = spawnSync(process.execPath, [cli, "--check", rejected], {
      encoding: "utf8",
    });
    assert.equal(run.status, 2);
    const event = JSON.parse(run.stderr.trim());
    assert.equal(event.event, "deploy_plan_error");
    assert.match(
      event.message,
      /^a\.\.b: a release name must form a valid Git tag/,
    );
  } finally {
    rmSync(rejected, { recursive: true, force: true });
  }
  const accepted = setup("a.b", "1.0.0");
  try {
    assert.deepEqual(check(accepted), ["brave-cats"]);
    const run = spawnSync(process.execPath, [cli, "--check", accepted], {
      encoding: "utf8",
    });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(JSON.parse(run.stdout.trim()).event, "deploy_plan_check");
  } finally {
    rmSync(accepted, { recursive: true, force: true });
  }
});

test("check skips a non-deployable package whose name is not a string", () => {
  for (const manifest of [{}, { name: 123 }, { name: null }]) {
    const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-noname-"));
    try {
      mkdirSync(join(workDir, "packages", "x"), { recursive: true });
      writeFileSync(
        join(workDir, "packages", "x", "package.json"),
        JSON.stringify(manifest),
      );
      assert.doesNotThrow(() => check(workDir), JSON.stringify(manifest));
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }
});

test("check and the --check CLI reject a nameless deployable", () => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const cases = [
    [
      "servers/api",
      {
        deploy: {
          target: "vps",
          service: "api",
          hostname: "api.example.com",
          port: 8080,
        },
      },
    ],
    [
      "servers/api",
      {
        name: null,
        deploy: {
          target: "vps",
          service: "api",
          hostname: "api.example.com",
          port: 8080,
        },
      },
    ],
    [
      "apps/web",
      { name: 123, deploy: { target: "cloudflare-pages", project: "web" } },
    ],
    [
      "apps/web",
      { name: true, deploy: { target: "cloudflare-pages", project: "web" } },
    ],
    [
      "servers/api",
      {
        name: ["api"],
        deploy: {
          target: "vps",
          service: "api",
          hostname: "api.example.com",
          port: 8080,
        },
      },
    ],
  ];
  const message =
    /^(servers\/api|apps\/web): a deployable package name must be a string/;
  for (const [dir, manifest] of cases) {
    const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-name-"));
    const label = JSON.stringify(manifest);
    try {
      mkdirSync(join(workDir, ".changeset"));
      writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
      mkdirSync(join(workDir, dir), { recursive: true });
      writeFileSync(
        join(workDir, dir, "package.json"),
        JSON.stringify(manifest),
      );
      assert.throws(
        () => check(workDir),
        (error) => {
          assert.ok(error instanceof DeployPlanError, label);
          assert.match(error.message, message, label);
          return true;
        },
        label,
      );
      const run = spawnSync(process.execPath, [cli, "--check", workDir], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, label);
      const event = JSON.parse(run.stderr.trim());
      assert.equal(event.event, "deploy_plan_error", label);
      assert.match(event.message, message, label);
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }
});

const invalidTargetMessage =
  /^(web|api): deploy\.target must be one of vps, fly, cloudflare-pages, github-release, npm, native-app$/;

test("an unknown deploy target fails", () => {
  const bad = [
    pkg("servers/api", { name: "api", deploy: { target: "unknown" } }),
  ];
  assert.throws(
    () => plan(status(["api", "1.0.0"]), bad),
    (error) => {
      assert.ok(error instanceof DeployPlanError);
      assert.match(error.message, invalidTargetMessage);
      return true;
    },
  );
});

// Every value that is not an own, valid target string must fail with the
// invalid-target diagnostic, whatever other deploy fields the manifest has.
// The values include `Object.prototype` member names, which a plain-object
// lookup would resolve to inherited members, and arrays, which a plain-object
// lookup would coerce to a valid target key.
const invalidTargets = [
  "constructor",
  "toString",
  "valueOf",
  "hasOwnProperty",
  "__proto__",
  ["vps"],
  ["cloudflare-pages"],
  "",
  null,
  7,
  { toString: () => "vps" },
];

test("a non-target deploy.target value fails with the invalid-target diagnostic", () => {
  for (const target of invalidTargets) {
    // `target` is a computed value, so `__proto__` stays an own data value.
    const label = JSON.stringify(target) ?? String(target);
    const deployFields = [
      { target },
      { target, project: "web" },
      { target, service: "svc" },
      { target, service: "svc", project: "web" },
    ];
    for (const deploy of deployFields) {
      for (const dir of ["apps/web", "servers/api"]) {
        const name = dir === "apps/web" ? "web" : "api";
        const bad = [pkg(dir, { name, deploy })];
        assert.throws(
          () => plan(status([name, "1.0.0"]), bad),
          (error) => {
            assert.ok(error instanceof DeployPlanError, label);
            assert.match(error.message, invalidTargetMessage, label);
            assert.doesNotMatch(
              error.message,
              /undefined\/|is required/,
              label,
            );
            return true;
          },
          label,
        );
      }
    }
  }
});

test("valid targets still plan and keep the root restriction", () => {
  const result = plan(status(["api", "1.0.0"], ["web", "1.0.0"]), workspace);
  assert.deepEqual(
    result.servers.map((d) => [d.name, d.target]),
    [["api", DeployTarget.VPS]],
  );
  assert.deepEqual(
    result.staticSites.map((d) => [d.name, d.target]),
    [["web", DeployTarget.CloudflarePages]],
  );
  const wrongRoot = [
    pkg("apps/web", {
      name: "web",
      deploy: vps("web"),
    }),
  ];
  assert.throws(
    () => plan(status(["web", "1.0.0"]), wrongRoot),
    /web: deploy\.target vps is allowed only under servers\//,
  );
});

test("missing service or project names fail", () => {
  const server = [
    pkg("servers/api", {
      name: "api",
      deploy: { target: DeployTarget.VPS },
    }),
  ];
  assert.throws(() => plan(status(["api", "1.0.0"]), server), /deploy.service/);
  const site = [
    pkg("apps/web", {
      name: "web",
      deploy: { target: DeployTarget.CloudflarePages },
    }),
  ];
  assert.throws(() => plan(status(["web", "1.0.0"]), site), /deploy.project/);
});

test("a Pages project name must be one the provider accepts", () => {
  const site = (project) => [
    pkg("apps/web", {
      name: "web",
      deploy: { target: DeployTarget.CloudflarePages, project },
    }),
  ];
  for (const project of [
    "bad name",
    "Bad-Name",
    "bad_name",
    "bad.name",
    "bad/name",
    " bad",
    "bad ",
    "-bad",
    "bad-",
    "a".repeat(59),
  ]) {
    assert.throws(
      () => plan(status(["web", "1.0.0"]), site(project)),
      (error) => {
        assert.ok(error instanceof DeployPlanError, project);
        assert.match(error.message, /^web: deploy\.project/, project);
        return true;
      },
      project,
    );
  }
  for (const project of [
    "web",
    "a",
    "a-site",
    "site2",
    "a-b-c",
    "a".repeat(58),
  ]) {
    const result = plan(status(["web", "1.0.0"]), site(project));
    assert.equal(result.staticSites[0].project, project);
  }
  assert.throws(
    () => plan(status(["web", "1.0.0"]), site("a".repeat(59))),
    /web: deploy\.project .*58 characters/,
  );
});

test("a Pages project name over 58 characters fails for an unselected package", () => {
  assert.throws(
    () =>
      plan(status(["other", "1.0.0"]), [
        pkg("apps/other", {
          name: "other",
          deploy: { target: DeployTarget.CloudflarePages, project: "other" },
        }),
        pkg("apps/web", {
          name: "web",
          deploy: {
            target: DeployTarget.CloudflarePages,
            project: "a".repeat(59),
          },
        }),
      ]),
    (error) => {
      assert.ok(error instanceof DeployPlanError);
      assert.match(error.message, /^web: deploy\.project .*58 characters/);
      return true;
    },
  );
});

test("check rejects an invalid Pages project name before any build", () => {
  const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-project-"));
  try {
    mkdirSync(join(workDir, ".changeset"));
    writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
    mkdirSync(join(workDir, "apps/web"), { recursive: true });
    writeFileSync(
      join(workDir, "apps/web", "package.json"),
      JSON.stringify({
        name: "web",
        deploy: { target: "cloudflare-pages", project: "Bad_Name" },
      }),
    );
    assert.throws(
      () => check(workDir),
      (error) => {
        assert.ok(error instanceof DeployPlanError);
        assert.match(error.message, /^web: deploy\.project/);
        return true;
      },
    );
    writeFileSync(
      join(workDir, "apps/web", "package.json"),
      JSON.stringify({
        name: "web",
        deploy: { target: "cloudflare-pages", project: "a".repeat(59) },
      }),
    );
    assert.throws(
      () => check(workDir),
      (error) => {
        assert.ok(error instanceof DeployPlanError);
        assert.match(error.message, /^web: deploy\.project .*58 characters/);
        return true;
      },
    );
    writeFileSync(
      join(workDir, "apps/web", "package.json"),
      JSON.stringify({
        name: "web",
        deploy: { target: "cloudflare-pages", project: "a".repeat(58) },
      }),
    );
    assert.doesNotThrow(() => check(workDir));
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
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

test("a static site output must be a directory inside the package", () => {
  const site = (output) => [
    pkg("apps/web", {
      name: "web",
      deploy: { target: DeployTarget.CloudflarePages, project: "web", output },
    }),
  ];
  for (const output of [
    "",
    ".",
    "./",
    "/abs",
    "..",
    "../x",
    "dist/../..",
    null,
    {},
    5,
    false,
  ]) {
    assert.throws(
      () => plan(status(["web", "1.0.0"]), site(output)),
      /web: deploy\.output must be a directory inside the package/,
      JSON.stringify(output),
    );
  }
  assert.equal(
    plan(status(["web", "1.0.0"]), site("./build/")).staticSites[0].output,
    "apps/web/build",
  );
  // An omitted output still selects `dist`, with and without the key.
  assert.equal(
    plan(status(["web", "1.0.0"]), site(undefined)).staticSites[0].output,
    "apps/web/dist",
  );
  assert.equal(
    plan(status(["web", "1.0.0"]), [
      pkg("apps/web", {
        name: "web",
        deploy: { target: DeployTarget.CloudflarePages, project: "web" },
      }),
    ]).staticSites[0].output,
    "apps/web/dist",
  );
});

test("a static site output with characters the deploy loops cannot carry fails", () => {
  const site = (output) => [
    pkg("apps/web", {
      name: "web",
      deploy: { target: DeployTarget.CloudflarePages, project: "web", output },
    }),
  ];
  for (const output of [
    "a\tb",
    "a\nb",
    "a\rb",
    "a\u0007b",
    "a\u007fb",
    "a\\b",
  ]) {
    assert.throws(
      () => plan(status(["web", "1.0.0"]), site(output)),
      /web: deploy\.output must not contain/,
      JSON.stringify(output),
    );
  }
  for (const [output, expected] of [
    ["dist", "apps/web/dist"],
    ["./build/", "apps/web/build"],
    ["build/site", "apps/web/build/site"],
  ]) {
    assert.equal(
      plan(status(["web", "1.0.0"]), site(output)).staticSites[0].output,
      expected,
    );
  }
});

test("a static site output outside the package fails", () => {
  const site = [
    pkg("apps/web", {
      name: "web",
      deploy: {
        target: DeployTarget.CloudflarePages,
        project: "web",
        output: "../other",
      },
    }),
  ];
  assert.throws(() => plan(status(["web", "1.0.0"]), site), /deploy.output/);
});

test("a static site carries its deploy.buildEnv map", () => {
  const buildEnv = {
    PUBLIC_LOGTO_ENDPOINT: "LOGTO_ENDPOINT",
    PUBLIC_LOGTO_APP_ID: "WEB_LOGTO_APP_ID",
  };
  const site = [
    pkg("apps/web", {
      name: "web",
      deploy: {
        target: DeployTarget.CloudflarePages,
        project: "web",
        buildEnv,
      },
    }),
  ];
  assert.deepEqual(
    plan(status(["web", "1.0.0"]), site).staticSites[0].buildEnv,
    buildEnv,
  );
  assert.deepEqual(
    plan(status(["web", "1.0.0"]), workspace).staticSites[0].buildEnv,
    {},
  );
});

test("an invalid deploy.buildEnv fails the plan and the check", () => {
  const cases = [
    [null, /nonempty map/],
    [[], /nonempty map/],
    [{}, /nonempty map/],
    ["PUBLIC_A", /nonempty map/],
    [{ NODE_OPTIONS: "OPTIONS" }, /key "NODE_OPTIONS" must match/],
    [{ PUBLIC_: "A" }, /key "PUBLIC_" must match/],
    [{ public_a: "A" }, /key "public_a" must match/],
    [{ PUBLIC_A: "" }, /PUBLIC_A must be a GitHub repository variable name/],
    [{ PUBLIC_A: 1 }, /PUBLIC_A must be a GitHub repository variable name/],
    [{ PUBLIC_A: "lower" }, /PUBLIC_A must be a GitHub repository variable/],
    [{ PUBLIC_A: "1ST" }, /PUBLIC_A must be a GitHub repository variable/],
    [{ PUBLIC_A: "GITHUB_TOKEN" }, /PUBLIC_A must be a GitHub repository/],
    [{ PUBLIC_A: "A-B" }, /PUBLIC_A must be a GitHub repository variable/],
  ];
  for (const [buildEnv, message] of cases) {
    const site = [
      pkg("apps/web", {
        name: "web",
        deploy: {
          target: DeployTarget.CloudflarePages,
          project: "web",
          buildEnv,
        },
      }),
    ];
    assert.throws(
      () => plan(status(["web", "1.0.0"]), site),
      message,
      JSON.stringify(buildEnv),
    );
    const dir = mkdtempSync(join(tmpdir(), "deploy-plan-build-env-"));
    try {
      mkdirSync(join(dir, ".changeset"));
      mkdirSync(join(dir, "apps", "web"), { recursive: true });
      writeFileSync(
        join(dir, "apps", "web", "package.json"),
        JSON.stringify(site[0].manifest),
      );
      assert.throws(() => check(dir), message, JSON.stringify(buildEnv));
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }
});

test("a server with deploy.buildEnv fails", () => {
  const servers = [
    pkg("servers/api", {
      name: "api",
      deploy: vps("api", { buildEnv: { PUBLIC_A: "A" } }),
    }),
  ];
  assert.throws(
    () => plan(status(["api", "1.0.0"]), servers),
    /deploy.buildEnv is allowed only for the cloudflare-pages target/,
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

test("deploy.needs orders a deployable after the deployables it needs", () => {
  const servers = [
    pkg("servers/a-api", {
      name: "a-api",
      deploy: vps("a-api", { needs: ["z-accounts"] }),
    }),
    pkg("servers/b-api", { name: "b-api", deploy: vps("b-api") }),
    pkg("servers/z-accounts", {
      name: "z-accounts",
      deploy: vps("z-accounts"),
    }),
  ];
  const result = plan(
    status(["a-api", "1.0.0"], ["b-api", "1.0.0"], ["z-accounts", "1.0.0"]),
    servers,
  );
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["b-api", "z-accounts", "a-api"],
  );
  // The plan output does not carry the field.
  assert.equal(result.servers[2].needs, undefined);
});

test("deploy.needs orders through deployables that the run does not select", () => {
  const servers = [
    pkg("servers/a", { name: "a", deploy: vps("a", { needs: ["m"] }) }),
    pkg("servers/m", { name: "m", deploy: vps("m", { needs: ["z"] }) }),
    pkg("servers/z", { name: "z", deploy: vps("z") }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["z", "a"],
  );
});

test("deploy.needs does not select an unreleased deployable", () => {
  const servers = [
    pkg("servers/a", { name: "a", deploy: vps("a", { needs: ["z"] }) }),
    pkg("servers/z", { name: "z", deploy: vps("z") }),
  ];
  const result = plan(status(["a", "1.0.0"]), servers);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["a"],
  );
});

test("a static site can need a server", () => {
  const mixed = [
    pkg("servers/z-api", { name: "z-api", deploy: vps("z-api") }),
    pkg("apps/a-site", {
      name: "a-site",
      deploy: {
        target: DeployTarget.CloudflarePages,
        project: "a-site",
        needs: ["z-api"],
      },
    }),
  ];
  const result = plan(status(["a-site", "1.0.0"], ["z-api", "1.0.0"]), mixed);
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["z-api"],
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["a-site"],
  );
});

test("invalid deploy.needs fields fail for every deployable", () => {
  const site = pkg("apps/site", {
    name: "site",
    deploy: { target: DeployTarget.CloudflarePages, project: "site" },
  });
  const cases = [
    [{ needs: "z" }, /^a: deploy\.needs must be a nonempty list/],
    [{ needs: [] }, /^a: deploy\.needs must be a nonempty list/],
    [{ needs: [""] }, /^a: deploy\.needs must be a nonempty list/],
    [{ needs: [1] }, /^a: deploy\.needs must be a nonempty list/],
    [{ needs: ["z", "z"] }, /^a: deploy\.needs must be a nonempty list/],
    [{ needs: ["a"] }, /^a: deploy\.needs must not name itself$/],
    [{ needs: ["missing"] }, /^a: deploy\.needs names missing, which is not/],
    [{ needs: ["ui"] }, /^a: deploy\.needs names ui, which is not/],
    [
      { needs: ["site"] },
      /^a: deploy\.needs names site, a static-site that deploys after every server$/,
    ],
  ];
  for (const [fields, message] of cases) {
    const packages = [
      pkg("packages/ui", { name: "ui" }),
      site,
      pkg("servers/a", { name: "a", deploy: vps("a", fields) }),
      pkg("servers/z", { name: "z", deploy: vps("z") }),
    ];
    // Unselected: the plan checks every deployable of the workspace.
    assert.throws(
      () => plan(status(["z", "1.0.0"]), packages),
      (error) => {
        assert.ok(error instanceof DeployPlanError);
        assert.match(error.message, message, JSON.stringify(fields));
        return true;
      },
    );
  }
});

test("a deploy.needs cycle fails even when no release selects it", () => {
  const packages = [
    pkg("servers/a", { name: "a", deploy: vps("a", { needs: ["b"] }) }),
    pkg("servers/b", { name: "b", deploy: vps("b", { needs: ["a"] }) }),
    pkg("servers/c", { name: "c", deploy: vps("c") }),
  ];
  assert.throws(
    () => plan(status(["c", "1.0.0"]), packages),
    /dependency cycle: a -> b -> a/,
  );
  assert.throws(
    () => plan({ changesets: [], releases: [] }, packages),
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
  // sandcrew-api calls sandrun-api, so sandrun-api deploys first.
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/sandcrew-api").manifest
      .deploy.needs,
    ["@servers/sandrun-api"],
  );
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/lino-api").manifest
      .deploy.needs,
    ["@servers/sandcrew-api"],
  );
  assert.deepEqual(
    packages.find((p) => p.manifest.name === "@servers/sandflow-api").manifest
      .deploy.needs,
    ["@servers/sandrun-api", "@servers/sandcrew-api"],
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
        ["LICENSE-APACHE", "NOTICE"],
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

const binaryWorkspace = (fields = {}, name = "tool") => [
  pkg(`cmds/${name}`, { name, deploy: githubRelease(name, fields) }),
];

test("a binary release plans its build fields after servers and static sites", () => {
  const packages = [
    ...workspace,
    ...binaryWorkspace({
      cgoPlatforms: ["darwin-arm64"],
      versionVariable:
        "github.com/delinoio/mono/cmds/tool/internal/version.Version",
      entitlements: "./entitlements.plist",
      licenseFiles: ["cmds/tool/LICENSE", "NOTICE"],
      updateManifest: {
        objectKey: "tool/manifest.json",
        publicUrl: "https://releases.example.com/tool/manifest.json",
      },
      needs: ["api"],
    }),
  ];
  const result = plan(
    status(["tool", "1.2.3"], ["api", "0.0.2"], ["web", "0.0.3"]),
    packages,
  );
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["api"],
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["web"],
  );
  assert.deepEqual(result.binaries, [
    {
      name: "tool",
      dir: "cmds/tool",
      kind: DeployKind.Binary,
      target: DeployTarget.GithubRelease,
      binary: "tool",
      platforms: ["linux-amd64", "darwin-arm64", "windows-arm64"],
      cgoPlatforms: ["darwin-arm64"],
      versionVariable:
        "github.com/delinoio/mono/cmds/tool/internal/version.Version",
      entitlements: "cmds/tool/entitlements.plist",
      licenseFiles: ["cmds/tool/LICENSE", "NOTICE"],
      manifestObjectKey: "tool/manifest.json",
      manifestPublicUrl: "https://releases.example.com/tool/manifest.json",
      version: "1.2.3",
    },
  ]);
  assert.deepEqual(result.releases.map((r) => r.name).sort(), [
    "api",
    "tool",
    "web",
  ]);
});

test("a none binary release publishes nothing", () => {
  const result = plan(
    status(["tool", "1.0.0", ReleaseType.None]),
    binaryWorkspace(),
  );
  assert.deepEqual(result.binaries, []);
  assert.deepEqual(result.releases, []);
});

test("a binary release version must be MAJOR.MINOR.PATCH", () => {
  for (const version of ["1.0.0-rc.0", "1.0.0-next.1"]) {
    assert.throws(
      () => plan(status(["tool", version]), binaryWorkspace()),
      (error) =>
        error instanceof DeployPlanError &&
        error.message ===
          `tool: a binary release version must be MAJOR.MINOR.PATCH, not ${version}`,
    );
  }
});

test("invalid github-release fields fail", async (t) => {
  const cases = [
    [{ binary: "Tool" }, /deploy\.binary must be an executable name/],
    [{ binary: undefined }, /deploy\.binary must be an executable name/],
    [{ platforms: [] }, /deploy\.platforms must be a nonempty list/],
    [{ platforms: ["linux-386"] }, /deploy\.platforms must be a nonempty list/],
    [
      { platforms: ["linux-amd64", "linux-amd64"] },
      /deploy\.platforms must be a nonempty list/,
    ],
    [{ cgoPlatforms: [] }, /deploy\.cgoPlatforms must be/],
    [{ cgoPlatforms: ["linux-amd64"] }, /deploy\.cgoPlatforms must be/],
    [
      { platforms: ["linux-amd64"], cgoPlatforms: ["darwin-arm64"] },
      /deploy\.cgoPlatforms must be/,
    ],
    [
      { versionVariable: "github.com/other/repo/version.Version" },
      /deploy\.versionVariable must be a Go variable/,
    ],
    [
      { versionVariable: "github.com/delinoio/mono/cmds/tool/version" },
      /deploy\.versionVariable must be a Go variable/,
    ],
    [{ entitlements: "../x.plist" }, /deploy\.entitlements must be a \.plist/],
    [{ entitlements: "x.xml" }, /deploy\.entitlements must be a \.plist/],
    [
      { platforms: ["linux-amd64"], entitlements: "x.plist" },
      /deploy\.entitlements needs a darwin platform/,
    ],
    [{ licenseFiles: [] }, /deploy\.licenseFiles must be a nonempty list/],
    [{ licenseFiles: ["/LICENSE"] }, /deploy\.licenseFiles must be/],
    [{ licenseFiles: ["../LICENSE"] }, /deploy\.licenseFiles must be/],
    [{ licenseFiles: ["a\tb"] }, /deploy\.licenseFiles must be/],
    [
      { licenseFiles: ["LICENSE", "cmds/tool/LICENSE"] },
      /second release asset named LICENSE/,
    ],
    [{ licenseFiles: ["SHA256SUMS"] }, /second release asset named SHA256SUMS/],
    [
      { licenseFiles: ["x/tool-linux-amd64"] },
      /second release asset named tool-linux-amd64/,
    ],
    [
      {
        updateManifest: {
          objectKey: "../m.json",
          publicUrl: "https://x.test/../m.json",
        },
      },
      /deploy\.updateManifest\.objectKey/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "http://x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/other/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json?v=1",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json?",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json#",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://test-user@x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://test-user:secret@x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [{ updateManifest: null }, /deploy\.updateManifest\.objectKey/],
  ];
  for (const [fields, message] of cases) {
    await t.test(JSON.stringify(fields), () => {
      assert.throws(
        () => plan(status(["tool", "1.0.0"]), binaryWorkspace(fields)),
        (error) =>
          error instanceof DeployPlanError && message.test(error.message),
      );
    });
  }
});

test("a github-release deployable must be under cmds/", () => {
  for (const dir of ["apps/tool", "oss-servers/tool/cmd/tool"]) {
    assert.throws(
      () =>
        plan(status(["tool", "1.0.0"]), [
          pkg(dir, { name: "tool", deploy: githubRelease("tool") }),
        ]),
      /deploy\.target github-release is allowed only under cmds\/$/,
    );
  }
});

test("two binaries with the same executable or manifest fail", () => {
  const manifest = {
    objectKey: "m/manifest.json",
    publicUrl: "https://x.test/m/manifest.json",
  };
  assert.throws(
    () =>
      plan({ changesets: [], releases: [] }, [
        pkg("cmds/a", { name: "a", deploy: githubRelease("tool") }),
        pkg("cmds/b", { name: "b", deploy: githubRelease("tool") }),
      ]),
    /a and b both deploy to github-release:tool/,
  );
  assert.throws(
    () =>
      plan({ changesets: [], releases: [] }, [
        pkg("cmds/a", {
          name: "a",
          deploy: githubRelease("a", { updateManifest: manifest }),
        }),
        pkg("cmds/b", {
          name: "b",
          deploy: githubRelease("b", { updateManifest: manifest }),
        }),
      ]),
    /a and b both deploy to github-release-manifest:m\/manifest\.json/,
  );
});

const validEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
\t<!-- comment -->
\t<key>com.apple.security.virtualization</key>
\t<true/>
</dict>
</plist>
`;

test("check rejects a missing license or entitlements file", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  // check() reads the single workspace package directories, so the fixture
  // package sits at one of them.
  mkdirSync(join(dir, "cmds/delino"), { recursive: true });
  writeFileSync(
    join(dir, "cmds/delino/package.json"),
    JSON.stringify({
      name: "tool",
      deploy: githubRelease("tool", {
        licenseFiles: ["LICENSE"],
        entitlements: "entitlements.plist",
      }),
    }),
  );
  assert.throws(() => check(dir), /tool: LICENSE does not exist/);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist does not exist/,
  );
  writeFileSync(join(dir, "cmds/delino/entitlements.plist"), validEntitlements);
  check(dir);
});

// Writes a `tool` package with a license file and optional entitlements under
// a temporary repository root, and returns the root.
function releaseFixture(
  t,
  { entitlements = "entitlements.plist", licenseFiles = ["LICENSE"] } = {},
) {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "cmds/delino"), { recursive: true });
  writeFileSync(
    join(dir, "cmds/delino/package.json"),
    JSON.stringify({
      name: "tool",
      deploy: githubRelease("tool", {
        licenseFiles,
        ...(entitlements ? { entitlements } : {}),
      }),
    }),
  );
  return dir;
}

test("plan and --check validate binary license asset basenames", async (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  for (const { files, message } of [
    {
      files: ["NOTICE", "licenses#upstream/LICENSE", "third party/NOTICE.txt"],
    },
    { files: ["licenses/License-2_0+UPSTREAM@v1.txt"] },
    ...[
      "licenses/NOTICE upstream.txt",
      "licenses/.license",
      "licenses/NOTICE.",
      "licenses/NOTICE..txt",
      "licenses/NOTICE#upstream.txt",
      "licenses/LICENßE.txt",
    ].map((file) => ({
      files: [file],
      message: `tool: deploy.licenseFiles path ${JSON.stringify(file)} has an invalid release asset basename`,
    })),
    {
      files: ["third party/NOTICE.txt", "licenses/NOTICE.txt"],
      message:
        "tool: deploy.licenseFiles has a second release asset named NOTICE.txt",
    },
  ]) {
    await t.test(files.join(", "), (t) => {
      const dir = releaseFixture(t, {
        entitlements: null,
        licenseFiles: files,
      });
      for (const file of files) {
        const path = join(dir, file);
        mkdirSync(dirname(path), { recursive: true });
        writeFileSync(path, "license\n");
      }
      const makePlan = () =>
        plan(status(["tool", "1.2.3"]), readWorkspacePackages(dir));
      const run = spawnSync(process.execPath, [cli, "--check", dir], {
        encoding: "utf8",
      });

      if (message) {
        assert.throws(makePlan, (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.equal(error.message, message);
          return true;
        });
        assert.equal(run.status, 2, run.stderr);
        assert.deepEqual(JSON.parse(run.stderr.trim()), {
          event: "deploy_plan_error",
          message,
        });
      } else {
        assert.deepEqual(makePlan().binaries[0].licenseFiles, files);
        assert.equal(run.status, 0, run.stderr);
        assert.equal(JSON.parse(run.stdout.trim()).event, "deploy_plan_check");
      }
    });
  }
});

test("check names a malformed workspace manifest", (t) => {
  const dir = releaseFixture(t);
  for (const [name, text] of [
    ["first", '{ "name": "@apps/first" }\n'],
    ["second", '{\n  "name": "@apps/second",\n}\n'],
    ["third", '{ "name": "@apps/third" }\n'],
  ]) {
    mkdirSync(join(dir, "apps", name), { recursive: true });
    writeFileSync(join(dir, "apps", name, "package.json"), text);
  }
  const isNamed = (error) => {
    assert.ok(error instanceof SyntaxError);
    assert.match(
      error.message,
      /^apps\/second\/package\.json: .*\(line 3 column 1\)$/,
    );
    return true;
  };
  assert.throws(() => check(dir), isNamed);

  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const run = spawnSync(process.execPath, [cli, "--check", dir], {
    encoding: "utf8",
  });
  assert.equal(run.status, 2, run.stderr);
  const event = JSON.parse(run.stderr.trim());
  assert.equal(event.event, "deploy_plan_error");
  isNamed(new SyntaxError(event.message));

  assert.deepEqual(
    readWorkspacePackages(dir, { skipUnreadableManifests: true }).map(
      (entry) => entry.dir,
    ),
    ["cmds/delino", "apps/first", "apps/third"],
  );
});

test("check rejects a directory at a license or entitlements path", (t) => {
  const dir = releaseFixture(t);
  mkdirSync(join(dir, "LICENSE"));
  writeFileSync(join(dir, "cmds/delino/entitlements.plist"), validEntitlements);
  assert.throws(() => check(dir), /tool: LICENSE is not a regular file/);
  rmSync(join(dir, "LICENSE"), { recursive: true });
  writeFileSync(join(dir, "LICENSE"), "license\n");
  check(dir);
  rmSync(join(dir, "cmds/delino/entitlements.plist"));
  mkdirSync(join(dir, "cmds/delino/entitlements.plist"));
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist is not a regular file/,
  );
});

test("check accepts omitted entitlements with a regular license file", (t) => {
  const dir = releaseFixture(t, { entitlements: null });
  assert.throws(() => check(dir), /tool: LICENSE does not exist/);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  check(dir);
});

test("check accepts a regular license under a directory symlink", (t) => {
  const dir = releaseFixture(t, {
    entitlements: null,
    licenseFiles: ["license-alias/NOTICE"],
  });
  mkdirSync(join(dir, "licenses"));
  writeFileSync(join(dir, "licenses/NOTICE"), "license\n");
  try {
    symlinkSync("licenses", join(dir, "license-alias"), "dir");
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    t.skip("cannot create a symlink on this system");
    return;
  }
  check(dir);

  rmSync(join(dir, "licenses"), { recursive: true });
  assert.throws(() => check(dir), /tool: license-alias\/NOTICE does not exist/);
});

test("check rejects a license symlink, even to a regular file", (t) => {
  const dir = releaseFixture(t, { entitlements: null });
  writeFileSync(join(dir, "real-license"), "license\n");
  try {
    symlinkSync("real-license", join(dir, "LICENSE"));
  } catch (error) {
    // Windows needs a privilege to create a symlink.
    if (error?.code === "EPERM") {
      t.skip("cannot create a symlink on this system");
      return;
    }
    throw error;
  }
  assert.throws(() => check(dir), /tool: LICENSE is not a regular file/);
});

test("check accepts an entitlements symlink to a regular file only", (t) => {
  const dir = releaseFixture(t);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  writeFileSync(join(dir, "cmds/delino/real.plist"), validEntitlements);
  try {
    symlinkSync("real.plist", join(dir, "cmds/delino/entitlements.plist"));
  } catch (error) {
    if (error?.code === "EPERM") {
      t.skip("cannot create a symlink on this system");
      return;
    }
    throw error;
  }
  check(dir);
  rmSync(join(dir, "cmds/delino/real.plist"));
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist does not exist/,
  );
});

test("main writes GitHub outputs and a summary", () => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  try {
    const statusPath = join(dir, "status.json");
    const outputPath = join(dir, "output");
    const idsPath = join(dir, "changeset-ids.json");
    const summaryPath = join(dir, "summary");
    writeFileSync(
      statusPath,
      JSON.stringify(status(["@servers/accounts-api", "0.1.0"])),
    );
    writeFileSync(outputPath, "");
    writeFileSync(summaryPath, "");
    main({
      argv: [statusPath, idsPath],
      env: { GITHUB_OUTPUT: outputPath, GITHUB_STEP_SUMMARY: summaryPath },
      repoRoot: root,
    });
    const outputs = Object.fromEntries(
      readFileSync(outputPath, "utf8")
        .trim()
        .split("\n")
        .map((line) => [
          line.slice(0, line.indexOf("=")),
          line.slice(line.indexOf("=") + 1),
        ]),
    );
    assert.equal(outputs.has_changesets, "true");
    assert.ok(!Object.hasOwn(outputs, "changesets"));
    assert.ok(!Object.hasOwn(outputs, "consumed_changesets"));
    assert.deepEqual(JSON.parse(readFileSync(idsPath, "utf8")), {
      changesets: ["change"],
      consumedChangesets: ["change"],
    });
    assert.equal(outputs.has_servers, "true");
    assert.equal(outputs.has_static_sites, "false");
    assert.equal(outputs.has_binaries, "false");
    assert.equal(outputs.has_cgo_binaries, "false");
    assert.equal(outputs.has_darwin_binaries, "false");
    assert.deepEqual(JSON.parse(outputs.binaries), []);
    assert.deepEqual(JSON.parse(outputs.releases), [
      { name: "@servers/accounts-api", version: "0.1.0" },
    ]);
    assert.equal(JSON.parse(outputs.servers)[0].imageName, "accounts-api");
    assert.equal(JSON.parse(outputs.servers)[0].service, "accounts-api");
    const summary = readFileSync(summaryPath, "utf8");
    assert.match(
      summary,
      /^Planned version bumps and tags: @servers\/accounts-api@0\.1\.0$/m,
    );
    // The plan runs before any deployment, so it must not claim a completed one.
    assert.doesNotMatch(summary, /Versioned and tagged/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

// Returns the shell body of the `Record the planned revision` step of the
// deploy workflow, which the later jobs of the plan read through `steps.revision`.
function revisionStepScript() {
  const workflow = readFileSync(
    join(root, ".github/workflows/deploy.yml"),
    "utf8",
  );
  const match =
    /^      - name: Record the planned revision\n        id: revision\n        run: \|\n((?:          .*\n)+)/m.exec(
      workflow,
    );
  assert.ok(match, "deploy.yml has the revision step");
  return match[1].replaceAll(/^ {10}/gm, "");
}

test(
  "the plan summary records a planned revision, not a completed deployment",
  {
    skip: process.platform === "win32" && "the workflow step is a bash script",
  },
  (t) => {
    const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
    t.after(() => rmSync(dir, { recursive: true, force: true }));
    const env = isolateGitEnvironment({ ...process.env });
    const git = (...args) =>
      execFileSync("git", args, { cwd: dir, env, encoding: "utf8" }).trim();
    git("init", "--quiet");
    git(
      "-c",
      "user.name=Test",
      "-c",
      "user.email=test@example.com",
      "commit",
      "--quiet",
      "--allow-empty",
      "-m",
      "planned revision",
    );
    const sha = git("rev-parse", "HEAD");
    const outputPath = join(dir, "output");
    const summaryPath = join(dir, "summary");
    writeFileSync(outputPath, "");
    writeFileSync(summaryPath, "");
    execFileSync("bash", ["-c", revisionStepScript()], {
      cwd: dir,
      env: {
        ...env,
        GITHUB_OUTPUT: outputPath,
        GITHUB_STEP_SUMMARY: summaryPath,
      },
    });
    // An empty plan, as for a `main` without pending changesets.
    const statusPath = join(dir, "status.json");
    const planOutputPath = join(dir, "plan-output");
    writeFileSync(statusPath, JSON.stringify({ changesets: [], releases: [] }));
    writeFileSync(planOutputPath, "");
    main({
      argv: [statusPath],
      env: { GITHUB_OUTPUT: planOutputPath, GITHUB_STEP_SUMMARY: summaryPath },
      repoRoot: root,
    });

    assert.equal(readFileSync(outputPath, "utf8"), `sha=${sha}\n`);
    const planOutputs = readFileSync(planOutputPath, "utf8");
    for (const output of [
      "has_changesets",
      "has_servers",
      "has_static_sites",
      "has_binaries",
      "has_npm_packages",
      "has_cgo_binaries",
      "has_darwin_binaries",
    ]) {
      assert.match(planOutputs, new RegExp(`^${output}=false$`, "m"));
    }
    const summary = readFileSync(summaryPath, "utf8");
    assert.match(summary, new RegExp(`^Planned revision: ${sha}$`, "m"));
    assert.match(summary, /Nothing to deploy\./);
    assert.doesNotMatch(summary, /Deployed revision/);
  },
);

test("main writes the binary outputs", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const statusPath = join(dir, "status.json");
  const outputPath = join(dir, "output");
  writeFileSync(
    statusPath,
    JSON.stringify(status(["ownsand-agent", "0.1.0"], ["delino-cli", "0.0.1"])),
  );
  writeFileSync(outputPath, "");
  main({
    argv: [statusPath],
    env: { GITHUB_OUTPUT: outputPath },
    repoRoot: root,
  });
  const outputs = Object.fromEntries(
    readFileSync(outputPath, "utf8")
      .trim()
      .split("\n")
      .map((line) => [
        line.slice(0, line.indexOf("=")),
        line.slice(line.indexOf("=") + 1),
      ]),
  );
  assert.equal(outputs.has_binaries, "true");
  assert.equal(outputs.has_cgo_binaries, "true");
  assert.equal(outputs.has_darwin_binaries, "true");
  assert.deepEqual(
    JSON.parse(outputs.binaries).map((d) => [d.name, d.version]),
    [
      ["delino-cli", "0.0.1"],
      ["ownsand-agent", "0.1.0"],
    ],
  );
});

test("check and the --check CLI reject non-target deploy.target values", () => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const cases = [
    ["servers/api", "api", { target: ["vps"], project: "p" }],
    ["servers/api", "api", { target: "__proto__", service: "s" }],
    ["apps/web", "web", { target: "constructor", project: "web" }],
    ["apps/web", "web", { target: ["cloudflare-pages"], project: "web" }],
  ];
  for (const [dir, name, deploy] of cases) {
    const workDir = mkdtempSync(join(tmpdir(), "deploy-plan-target-"));
    try {
      mkdirSync(join(workDir, ".changeset"));
      writeFileSync(join(workDir, ".changeset", "brave-cats.md"), "---\n---\n");
      mkdirSync(join(workDir, dir), { recursive: true });
      writeFileSync(
        join(workDir, dir, "package.json"),
        JSON.stringify({ name, deploy }),
      );
      const label = JSON.stringify(deploy);
      assert.throws(
        () => check(workDir),
        (error) => {
          assert.ok(error instanceof DeployPlanError, label);
          assert.match(error.message, invalidTargetMessage, label);
          return true;
        },
        label,
      );
      const run = spawnSync(process.execPath, [cli, "--check", workDir], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, label);
      const event = JSON.parse(run.stderr.trim());
      assert.equal(event.event, "deploy_plan_error", label);
      assert.match(event.message, invalidTargetMessage, label);
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }
});

test("check accepts the repository and rejects bad changeset file names", () => {
  assert.doesNotThrow(() => check(root));
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-check-"));
  try {
    mkdirSync(join(dir, ".changeset"));
    writeFileSync(join(dir, ".changeset", "README.md"), "# x\n");
    writeFileSync(join(dir, ".changeset", "brave-cats.md"), "---\n---\n");
    assert.deepEqual(check(dir), ["brave-cats"]);
    writeFileSync(join(dir, ".changeset", "release notes.md"), "---\n---\n");
    assert.throws(() => check(dir), /"release notes" is not a plain file name/);
    rmSync(join(dir, ".changeset", "release notes.md"));
    // The Changesets reader also reads `.changeset/pre/*.md` as `pre/<id>`.
    mkdirSync(join(dir, ".changeset", "pre"));
    writeFileSync(join(dir, ".changeset", "pre", "fix-api.md"), "---\n---\n");
    assert.throws(() => check(dir), /"pre\/fix-api" is not a plain file name/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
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

test("a binary release with deploy.buildEnv fails", () => {
  assert.throws(
    () =>
      plan(
        status(["tool", "1.0.0"]),
        binaryWorkspace({ buildEnv: { PUBLIC_A: "A" } }),
      ),
    /tool: deploy.buildEnv is allowed only for the cloudflare-pages target/,
  );
});

test("check and plan mode accept only regular pending changeset files", (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const setup = (dir, make) => {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-regular-"));
    // Remove the directory when the fixture cannot be built (for example, a
    // symlink fails with EPERM); the caller never receives the path then.
    try {
      mkdirSync(join(repo, dir), { recursive: true });
      make(repo);
    } catch (error) {
      rmSync(repo, { recursive: true, force: true });
      throw error;
    }
    return repo;
  };
  const cases = [
    {
      name: "symlink to a regular file",
      dir: ".changeset",
      make: (repo) => {
        writeFileSync(join(repo, "real.txt"), "---\n---\n");
        symlinkSync("../real.txt", join(repo, ".changeset", "x.md"));
      },
    },
    {
      name: "dangling symlink",
      dir: ".changeset",
      make: (repo) =>
        symlinkSync("../missing.txt", join(repo, ".changeset", "x.md")),
    },
    {
      name: "directory named x.md",
      dir: ".changeset",
      make: (repo) => mkdirSync(join(repo, ".changeset", "x.md")),
    },
    {
      // The id `pre/x` already fails the plain file name rule; the file check
      // must not weaken that.
      name: "pre symlink",
      dir: ".changeset/pre",
      message: /pre\/x.* is not a plain file name/,
      make: (repo) => {
        writeFileSync(join(repo, "real.txt"), "---\n---\n");
        symlinkSync("../../real.txt", join(repo, ".changeset", "pre", "x.md"));
      },
    },
  ];
  for (const { name, dir, make, message = /is not a regular file/ } of cases) {
    let repo;
    try {
      repo = setup(dir, make);
    } catch (error) {
      if (error?.code !== "EPERM") throw error;
      t.diagnostic(`skipped ${name}: cannot create a symlink`);
      continue;
    }
    try {
      assert.throws(() => check(repo), message, name);
      const run = spawnSync(process.execPath, [cli, "--check", repo], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, name);
      assert.match(run.stderr, message, name);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }

  // Plan mode rejects before it writes the ids file.
  let repo;
  try {
    repo = setup(".changeset", (r) =>
      symlinkSync("../real.txt", join(r, ".changeset", "x.md")),
    );
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    return;
  }
  try {
    const statusPath = join(repo, "status.json");
    const idsPath = join(repo, "ids.json");
    writeFileSync(
      statusPath,
      JSON.stringify({ changesets: [{ id: "x", releases: [] }], releases: [] }),
    );
    assert.throws(
      () => main({ argv: [statusPath, idsPath], env: {}, repoRoot: repo }),
      /is not a regular file/,
    );
    assert.equal(existsSync(idsPath), false);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check and plan reject a symlinked changeset directory", (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const body = "---\n---\n";
  const build = (kind) => {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-dirlink-"));
    try {
      if (kind === "regular") {
        mkdirSync(join(repo, ".changeset"));
        writeFileSync(join(repo, ".changeset", "x.md"), body);
      } else if (kind === "symlinked") {
        mkdirSync(join(repo, "real-changeset"));
        writeFileSync(join(repo, "real-changeset", "x.md"), body);
        symlinkSync("real-changeset", join(repo, ".changeset"), "dir");
      } else if (kind === "symlinked-empty") {
        mkdirSync(join(repo, "real-changeset"));
        symlinkSync("real-changeset", join(repo, ".changeset"), "dir");
      } else {
        // A symlinked `pre` directory under a regular `.changeset`.
        mkdirSync(join(repo, ".changeset"));
        mkdirSync(join(repo, "real-pre"));
        symlinkSync("../real-pre", join(repo, ".changeset", "pre"), "dir");
      }
    } catch (error) {
      rmSync(repo, { recursive: true, force: true });
      throw error;
    }
    return repo;
  };
  const message = /is not a regular directory/;
  for (const kind of ["symlinked", "symlinked-empty", "symlinked-pre"]) {
    let repo;
    try {
      repo = build(kind);
    } catch (error) {
      if (error?.code !== "EPERM") throw error;
      t.diagnostic(`skipped ${kind}: cannot create a symlink`);
      continue;
    }
    try {
      assert.throws(
        () => check(repo),
        (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.match(error.message, message);
          return true;
        },
        kind,
      );
      const run = spawnSync(process.execPath, [cli, "--check", repo], {
        encoding: "utf8",
      });
      assert.equal(run.status, 2, kind);
      assert.match(run.stderr, message, kind);
      // Plan mode rejects before it reads the status file or writes ids.
      const idsPath = join(repo, "ids.json");
      assert.throws(
        () =>
          main({
            argv: [join(repo, "missing-status.json"), idsPath],
            env: {},
            repoRoot: repo,
          }),
        message,
        kind,
      );
      assert.equal(existsSync(idsPath), false, kind);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }

  // Control: the equivalent regular directory passes the directory rule, and
  // plan mode records the pending changeset.
  const repo = build("regular");
  try {
    const statusPath = join(repo, "status.json");
    const idsPath = join(repo, "ids.json");
    writeFileSync(
      statusPath,
      JSON.stringify({ changesets: [{ id: "x", releases: [] }], releases: [] }),
    );
    main({ argv: [statusPath, idsPath], env: {}, repoRoot: repo });
    assert.deepEqual(JSON.parse(readFileSync(idsPath, "utf8")).changesets, [
      "x",
    ]);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check and plan reject Changesets prerelease mode", () => {
  for (const mode of ["pre", "exit"]) {
    const repo = mkdtempSync(join(tmpdir(), "deploy-plan-prerelease-"));
    try {
      mkdirSync(join(repo, ".changeset"), { recursive: true });
      writeFileSync(
        join(repo, ".changeset", "pre.json"),
        JSON.stringify({ mode, tag: "next", initialVersions: {} }),
      );
      const message =
        /Changesets prerelease mode is not supported: \.changeset\/pre\.json exists/;
      assert.throws(
        () => check(repo),
        (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.match(error.message, message);
          return true;
        },
      );
      // Plan mode rejects before it reads the status file or writes ids.
      const idsPath = join(repo, "ids.json");
      assert.throws(
        () =>
          main({
            argv: [join(repo, "missing-status.json"), idsPath],
            env: {},
            repoRoot: repo,
          }),
        message,
      );
      assert.equal(existsSync(idsPath), false);
    } finally {
      rmSync(repo, { recursive: true, force: true });
    }
  }
});

test("check keeps the nested prerelease changeset id diagnostic", () => {
  const repo = mkdtempSync(join(tmpdir(), "deploy-plan-nested-pre-"));
  try {
    mkdirSync(join(repo, ".changeset", "pre"), { recursive: true });
    writeFileSync(join(repo, ".changeset", "pre", "a.md"), "---\n---\n");
    assert.throws(
      () => check(repo),
      /changeset id "pre\/a" is not a plain file name/,
    );
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check accepts a regular pending changeset file", () => {
  const repo = mkdtempSync(join(tmpdir(), "deploy-plan-regular-"));
  try {
    mkdirSync(join(repo, ".changeset"), { recursive: true });
    writeFileSync(join(repo, ".changeset", "x.md"), "---\n---\n");
    assert.deepEqual(check(repo), ["x"]);
  } finally {
    rmSync(repo, { recursive: true, force: true });
  }
});

test("check validates the content of the entitlements plist", async (t) => {
  const key = "<key>com.apple.security.virtualization</key>";
  const date = "2020-01-01T00:00:00Z";
  const wrap = (body) =>
    `<?xml version="1.0"?>\n<plist version="1.0">${body}</plist>\n`;
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const prefix = "tool: cmds/delino/entitlements.plist ";
  for (const { name, content, message } of [
    { name: "valid", content: validEntitlements },
    {
      name: "valid with other keys",
      content: wrap(
        `<dict><key>a</key><dict><key>b</key><true/></dict>${key}<true/><key>c</key><array><string>x</string></array></dict>`,
      ),
    },
    {
      name: "false",
      content: wrap(`<dict>${key}<false/></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "missing key",
      content: wrap("<dict><key>other</key><true/></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "empty dict",
      content: wrap("<dict/>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "string",
      content: wrap(`<dict>${key}<string>true</string></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <string>`,
    },
    {
      name: "number",
      content: wrap(`<dict>${key}<integer>1</integer></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <integer>`,
    },
    {
      name: "nested dict",
      content: wrap(`<dict>${key}<dict><key>x</key><true/></dict></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <dict>`,
    },
    {
      name: "nested key only",
      content: wrap(`<dict><key>n</key><dict>${key}<true/></dict></dict>`),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "array top level",
      content: wrap("<array><true/></array>"),
      message: `${prefix}must have a <dict> at the top level, not <array>`,
    },
    {
      name: "malformed unclosed",
      content: wrap(`<dict>${key}<true/>`),
      message: `${prefix}is not a well-formed XML property list (expected </dict>)`,
    },
    {
      name: "malformed value",
      content: wrap(`<dict>${key}</dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </dict>)`,
    },
    {
      name: "not xml",
      content: "not a plist\n",
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "empty file",
      content: "",
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "valid single-quoted attribute and scalar forms",
      content: `<?xml version="1.0" encoding="UTF-8"?>\n<plist version='1.0'><dict>${key}<true/><key>n</key><integer>+4</integer><key>r</key><real>-1.5e3</real><key>d</key><date>2026-12-07T10:20:30Z</date><key>b</key><data>\n  AAEC\n  Aw==\n</data><key>e</key><data/><key>s</key><string/></dict></plist>\n`,
    },
    ...["0001-01-01", "0099-12-31", "0100-01-01"].map((day) => ({
      name: `valid date ${day}`,
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${day}T00:00:00Z</date></dict>`,
      ),
    })),
    {
      name: "valid whitespace in scalar values",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${date} \n</date><key>n</key><integer> 5 </integer><key>r</key><real> 1.5 </real><key>b</key><data> Q Q== </data></dict>`,
      ),
    },
    ...[
      { name: "space", xml: " ", decoded: " " },
      { name: "newline", xml: "\n", decoded: "\n" },
      { name: "space character reference", xml: "&#32;", decoded: " " },
    ].map(({ name, xml, decoded }) => ({
      name: `invalid date with leading ${name}`,
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>${xml}${date}</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value ${JSON.stringify(decoded + date)})`,
    })),
    {
      name: "unquoted attribute",
      content: `<plist version=1.0><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version=1.0>)`,
    },
    {
      name: "attribute without value",
      content: `<plist version><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version>)`,
    },
    {
      name: "repeated attribute",
      content: `<plist version="1.0" version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <plist version="1.0" version="1.0">)`,
    },
    {
      name: "attribute on a closing tag",
      content: `<plist version="1.0"><dict>${key}<true/></dict foo="1"></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag </dict foo="1">)`,
    },
    {
      name: "junk after the tag name",
      content: `<plist version="1.0"><dict>${key}<true$x/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid attributes in tag <true$x/>)`,
    },
    {
      name: "invalid integer with the entitlement set",
      content: wrap(
        `<dict>${key}<true/><key>n</key><integer>four</integer></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "four")`,
    },
    {
      name: "empty integer",
      content: wrap(`<dict>${key}<true/><key>n</key><integer/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "")`,
    },
    {
      name: "invalid real",
      content: wrap(`<dict>${key}<true/><key>r</key><real>1.2.3</real></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <real> value "1.2.3")`,
    },
    {
      name: "invalid date",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>2026-02-30T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "2026-02-30T00:00:00Z")`,
    },
    {
      name: "invalid date in year 0000",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>0000-01-01T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "0000-01-01T00:00:00Z")`,
    },
    {
      name: "invalid date in a non-leap year before 0100",
      content: wrap(
        `<dict>${key}<true/><key>d</key><date>0099-02-29T00:00:00Z</date></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <date> value "0099-02-29T00:00:00Z")`,
    },
    {
      name: "invalid data",
      content: wrap(`<dict>${key}<true/><key>b</key><data>AAE</data></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid <data> value "AAE")`,
    },
    {
      name: "valid escaped text, entities and character references",
      content: wrap(
        `<dict>${key}<true/><key>a &amp; b &lt;&gt;&quot;&apos;</key><string>A &amp; B &#65;&#x42;&#x1F600;&#9;</string></dict>`,
      ),
    },
    {
      name: "escaped text without the entitlement",
      content: wrap("<dict><key>other</key><string>A &amp; B</string></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "valid CDATA string with an ampersand",
      content: wrap(
        `<dict>${key}<true/><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA with markup and an undeclared entity as literal text",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[<b>&author; &#0; & ]]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA mixed with escaped text and a comment",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>A &amp; <![CDATA[B & C]]><!-- c --> &#65;<![CDATA[]]></string></dict>`,
      ),
    },
    {
      name: "valid CDATA in a key and a scalar",
      content: wrap(
        `<dict><key><![CDATA[com.apple.security.virtualization]]></key><true/><key><![CDATA[a & b]]></key><integer><![CDATA[42]]></integer></dict>`,
      ),
    },
    {
      name: "CDATA string without the entitlement",
      content: wrap(
        "<dict><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>",
      ),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "CDATA string with the entitlement set to false",
      content: wrap(
        `<dict>${key}<false/><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "CDATA string with the entitlement set to a string",
      content: wrap(
        `<dict>${key}<string>true</string><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <string>`,
    },
    {
      name: "CDATA string with the entitlement nested",
      content: wrap(
        `<dict><key>nested</key><dict>${key}<true/></dict><key>fixture</key><string><![CDATA[VM & guest]]></string></dict>`,
      ),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "unterminated CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[VM & guest</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unterminated CDATA section)`,
    },
    {
      name: "CDATA section closed by a partial terminator",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string><![CDATA[x]]</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unterminated CDATA section)`,
    },
    {
      name: "invalid scalar value in CDATA",
      content: wrap(
        `<dict>${key}<true/><key>n</key><integer><![CDATA[four]]></integer></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (invalid <integer> value "four")`,
    },
    {
      name: "entity reference split by CDATA",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&am<![CDATA[p;]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "entity reference split by a comment",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&am<!-- c -->p;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "CDATA between dictionary entries",
      content: wrap(`<dict>${key}<true/><![CDATA[ ]]></dict>`),
      message: `${prefix}is not a well-formed XML property list (expected <key> in <dict>)`,
    },
    {
      name: "CDATA outside the root element",
      content: `<?xml version="1.0"?>\n<![CDATA[ ]]><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (expected a <plist> root element)`,
    },
    {
      name: "bare ampersand in a string",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>A & B</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "bare ampersand in a key",
      content: wrap(
        `<dict>${key}<true/><key>a & b</key><string>x</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "ampersand without a terminating semicolon",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&amp B</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (bare ampersand; write &amp;)`,
    },
    {
      name: "undeclared entity",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&author;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &author;)`,
    },
    {
      name: "entity name that is a property of Object",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&constructor;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &constructor;)`,
    },
    {
      name: "predefined entity in the wrong case",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&AMP;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (undeclared entity &AMP;)`,
    },
    {
      name: "character reference to NUL",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#0;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#0; is not an XML character)`,
    },
    {
      name: "hexadecimal character reference to a control character",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#x1F;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#x1F; is not an XML character)`,
    },
    {
      name: "character reference to a surrogate",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#xD800;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#xD800; is not an XML character)`,
    },
    {
      name: "character reference past the last code point",
      content: wrap(
        `<dict>${key}<true/><key>s</key><string>&#x110000;</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character reference &#x110000; is not an XML character)`,
    },
    {
      name: "valid comments with single hyphens",
      content: wrap(
        `<dict><!-- line with a single - hyphen --><!----><!--- leading hyphen --><!-->-->${key}<true/></dict>`,
      ),
    },
    {
      name: "comment with a double hyphen",
      content: wrap(`<dict><!-- invalid -- interior -->${key}<true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid comment: "--" is not allowed in a comment)`,
    },
    {
      name: "comment ending in a hyphen",
      content: wrap(`<dict><!-- invalid --->${key}<true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (invalid comment: "--" is not allowed in a comment)`,
    },
    {
      name: "valid comment without the entitlement",
      content: wrap("<dict><!-- line with a single - hyphen --></dict>"),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "full XML declaration and another processing instruction",
      content: `\uFEFF<?xml version = '1.0' encoding="UTF-8" standalone="no" ?>\n<?xml-stylesheet href="a"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "XML declaration with an unquoted version",
      content: `<?xml version=1.0?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with mismatched quotes",
      content: `<?xml version="1.0'?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration without a version",
      content: `<?xml encoding="UTF-8"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with misordered attributes",
      content: `<?xml version="1.0" standalone="yes" encoding="UTF-8"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with an invalid standalone value",
      content: `<?xml version="1.0" standalone="true"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration with an uppercase target",
      content: `<?XML version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "XML declaration after whitespace",
      content: ` <?xml version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "repeated XML declaration",
      content: `<?xml version="1.0"?><?xml version="1.0"?><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (invalid or misplaced XML declaration)`,
    },
    {
      name: "self-closing empty key",
      content: wrap(`<dict><key/><string>value</string>${key}<true/></dict>`),
    },
    {
      name: "expanded empty key",
      content: wrap(
        `<dict><key></key><string>value</string>${key}<true/></dict>`,
      ),
    },
    {
      name: "self-closing empty key without a value",
      content: wrap(`<dict>${key}<true/><key/></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </dict>)`,
    },
    {
      name: "self-closing empty key without the entitlement",
      content: wrap(`<dict><key/><true/></dict>`),
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "self-closing empty key with the entitlement set to false",
      content: wrap(`<dict><key/><true/>${key}<false/></dict>`),
      message: `${prefix}must set com.apple.security.virtualization to <true/>, not <false/>`,
    },
    {
      name: "no doctype",
      content: `<?xml version="1.0"?>\n<plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "doctype with a name only",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "doctype with a system identifier that contains >",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist SYSTEM "a>b"><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
    },
    {
      name: "unrecognized markup declaration",
      content: `<?xml version="1.0"?>\n<!unknown><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "lowercase doctype",
      content: `<?xml version="1.0"?>\n<!doctype plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "element declaration",
      content: `<?xml version="1.0"?>\n<!ELEMENT plist ANY><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unrecognized markup declaration)`,
    },
    {
      name: "doctype without a name",
      content: `<?xml version="1.0"?>\n<!DOCTYPE><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "doctype with an unquoted identifier",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist SYSTEM plist.dtd><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "doctype with an internal subset",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist [ ]><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (unsupported or unterminated doctype)`,
    },
    {
      name: "repeated doctype",
      content: `<?xml version="1.0"?>\n<!DOCTYPE plist><!DOCTYPE plist><plist version="1.0"><dict>${key}<true/></dict></plist>\n`,
      message: `${prefix}is not a well-formed XML property list (repeated or misplaced doctype)`,
    },
    {
      name: "doctype after the root element",
      content: `<?xml version="1.0"?>\n<plist version="1.0"><dict>${key}<true/></dict></plist><!DOCTYPE plist>\n`,
      message: `${prefix}is not a well-formed XML property list (repeated or misplaced doctype)`,
    },
    {
      name: "doctype without the entitlement",
      content: `<!DOCTYPE plist><plist version="1.0"><dict/></plist>`,
      message: `${prefix}does not set com.apple.security.virtualization`,
    },
    {
      name: "expanded boolean elements",
      content: wrap(
        `<dict>${key}<true></true><key>f</key><false></false></dict>`,
      ),
    },
    {
      name: "stray closing true tags",
      content: wrap(`<dict>${key}</true></true></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing false tags",
      content: wrap(`<dict>${key}</false></false></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </false>)`,
    },
    {
      name: "stray closing true tags after the entitlement",
      content: wrap(`<dict>${key}<true/><key>a</key></true></true></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing true tags in an array",
      content: wrap(
        `<dict>${key}<true/><key>a</key><array></true></true></array></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (unexpected </true>)`,
    },
    {
      name: "stray closing string tags",
      content: wrap(`<dict>${key}</string></string></dict>`),
      message: `${prefix}is not a well-formed XML property list (unexpected </string>)`,
    },
    {
      name: "literal ]]> in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a]]>b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "literal ]]> in a key",
      content: wrap(`<dict>${key}<true/><key>a]]>b</key><true/></dict>`),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "literal ]]> after a CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string><![CDATA[a]]>]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list ("]]>" is not allowed in text; write ]]&gt;)`,
    },
    {
      name: "escaped ]]> in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a]]&gt;b</string></dict>`,
      ),
    },
    {
      name: "text that only resembles ]]>",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>]] > ]]<!---->> ]]<![CDATA[>]]></string></dict>`,
      ),
    },
    {
      name: "]]> in a comment",
      content: wrap(
        `<dict>${key}<true/><!-- ]]> --><key>note</key><string>x</string></dict>`,
      ),
    },
    {
      name: "literal U+0000 in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\u0000b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0000 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\u0001b</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+000C in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\fb</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+000C is not an XML character)`,
    },
    {
      name: "literal U+FFFE in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\uFFFEb</string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+FFFE is not an XML character)`,
    },
    {
      name: "literal U+0001 in a key",
      content: wrap(`<dict>${key}<true/><key>a\u0001b</key><true/></dict>`),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a comment",
      content: wrap(`<dict>${key}<true/><!--\u0001--></dict>`),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal U+0001 in a CDATA section",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string><![CDATA[\u0001]]></string></dict>`,
      ),
      message: `${prefix}is not a well-formed XML property list (character U+0001 is not an XML character)`,
    },
    {
      name: "literal tab, line breaks and U+007F in a string",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>a\tb\nc\rd\u007Fe</string></dict>`,
      ),
    },
    {
      name: "literal character outside the basic plane",
      content: wrap(
        `<dict>${key}<true/><key>note</key><string>\u{1F600}</string></dict>`,
      ),
    },
    {
      name: "binary",
      content: "bplist00\u0000",
      message: `${prefix}a binary property list is not supported; use an XML property list`,
    },
  ]) {
    await t.test(name, (t) => {
      const dir = releaseFixture(t);
      writeFileSync(join(dir, "LICENSE"), "license\n");
      writeFileSync(join(dir, "cmds/delino/entitlements.plist"), content);
      const run = spawnSync(process.execPath, [cli, "--check", dir], {
        encoding: "utf8",
      });
      if (message) {
        assert.throws(
          () => check(dir),
          (error) => {
            assert.ok(error instanceof DeployPlanError);
            assert.equal(error.message, message);
            return true;
          },
        );
        assert.equal(run.status, 2, run.stderr);
        assert.equal(JSON.parse(run.stderr.trim()).message, message);
      } else {
        check(dir);
        assert.equal(run.status, 0, run.stderr);
      }
    });
  }
});

test("check does not read an entitlements plist for a deployable without one", (t) => {
  const dir = releaseFixture(t, { entitlements: null });
  writeFileSync(join(dir, "LICENSE"), "license\n");
  check(dir);
});

test("only a Lino version bump selects its builds independently of DeliDev", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "lino-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const input = join(dir, "status.json");
  const output = join(dir, "output");
  const lino = ["@apps/lino", "0.1.3"];
  const delidev = ["@apps/delidev", "0.3.4"];
  for (const [changes, linoVersion, delidevVersion] of [
    [status(lino), "0.1.3", ""],
    [status([...lino, "none"]), "", ""],
    [status(delidev), "", "0.3.4"],
    [status(delidev, lino), "0.1.3", "0.3.4"],
  ]) {
    writeFileSync(input, JSON.stringify(changes));
    writeFileSync(output, "");
    main({ argv: [input], env: { GITHUB_OUTPUT: output }, repoRoot: root });
    const result = readFileSync(output, "utf8").split("\n");
    assert.ok(result.includes(`lino_version=${linoVersion}`));
    for (const [app, version] of [
      ["lino", linoVersion],
      ["delidev", delidevVersion],
    ]) {
      const manifest = JSON.parse(
        readFileSync(join(root, "apps", app, "package.json"), "utf8"),
      );
      assert.ok(
        result.includes(
          `${app}_google_play=${Boolean(version && manifest.deploy.googlePlay)}`,
        ),
      );
    }
    assert.ok(result.includes(`delidev_version=${delidevVersion}`));
  }
});

test("only a Gateway version bump selects image publication", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "gateway-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const input = join(dir, "status.json");
  const output = join(dir, "output");
  for (const [name, type, version] of [
    ["delino-gateway", "patch", "1.2.3"],
    ["delino-gateway", "none", ""],
    ["@apps/gateway", "patch", ""],
    ["delino-cli", "patch", ""],
  ]) {
    writeFileSync(input, JSON.stringify(status([name, "1.2.3", type])));
    writeFileSync(output, "");
    main({ argv: [input], env: { GITHUB_OUTPUT: output }, repoRoot: root });
    const result = readFileSync(output, "utf8").split("\n");
    assert.ok(result.includes(`gateway_version=${version}`));
    assert.ok(result.includes("has_servers=false"));
    assert.ok(result.includes("has_static_sites=false"));
  }
});

test("the Gateway release plan must match its packager", () => {
  const gateway = readWorkspacePackages(root).find(
    (p) => p.dir === "cmds/delino-gateway",
  );
  for (const changes of [
    { platforms: ["linux-amd64"] },
    { binary: "other" },
    { licenseFiles: ["LICENSE-APACHE", "NOTICE"] },
  ]) {
    const manifest = {
      ...gateway.manifest,
      deploy: { ...gateway.manifest.deploy, ...changes },
    };
    assert.throws(
      () =>
        plan(status(["delino-gateway", "1.2.3"]), [pkg(gateway.dir, manifest)]),
      /must match the Gateway/,
    );
  }
});

const npmManifest = (dir, name, fields = {}) =>
  pkg(dir, {
    name,
    repository: {
      type: "git",
      url: "git+https://github.com/delinoio/mono.git",
      directory: dir,
    },
    publishConfig: { access: "public" },
    deploy: { target: DeployTarget.Npm },
    ...fields,
  });
const npmWorkspace = (fields) => [
  npmManifest("oss-servers/x/client", "@delino/client", {
    dependencies: { "@delino/proto": "workspace:*" },
    ...fields,
  }),
  npmManifest("protos/delino/x", "@delino/proto"),
];

test("npm packages are planned in dependency order", () => {
  const result = plan(
    status(["@delino/client", "1.2.0"], ["@delino/proto", "1.2.0"]),
    npmWorkspace(),
  );
  const fields = { kind: DeployKind.NpmPackage, target: DeployTarget.Npm };
  assert.deepEqual(result.npmPackages, [
    {
      name: "@delino/proto",
      dir: "protos/delino/x",
      ...fields,
      version: "1.2.0",
    },
    {
      name: "@delino/client",
      dir: "oss-servers/x/client",
      ...fields,
      version: "1.2.0",
    },
  ]);
  assert.deepEqual(result.binaries, []);
});

test("an npm package without a stable new version is not published", () => {
  assert.deepEqual(
    plan(status(["@delino/proto", "1.2.0", ReleaseType.None]), npmWorkspace())
      .npmPackages,
    [],
  );
  assert.throws(
    () => plan(status(["@delino/proto", "1.2.0-rc.0"]), npmWorkspace()),
    /an npm package release version must be MAJOR\.MINOR\.PATCH/,
  );
});

test("invalid npm packages fail", () => {
  for (const [fields, message] of [
    [{ name: "client" }, /npm package name must match/],
    [{ private: true }, /must not set private/],
    [{ publishConfig: {} }, /publishConfig\.access must be public/],
    [{ repository: undefined }, /repository must have the url/],
    [
      { deploy: { target: DeployTarget.Npm, needs: ["@delino/proto"] } },
      /allows no other deploy field/,
    ],
    [
      { peerDependencies: { ui: "workspace:*" } },
      /peerDependencies names ui, which is not an npm deployable/,
    ],
  ]) {
    assert.throws(
      () =>
        plan({ changesets: [], releases: [] }, [
          ...npmWorkspace(fields),
          pkg("packages/ui", { name: "ui" }),
        ]),
      (error) =>
        error instanceof DeployPlanError && message.test(error.message),
    );
  }
});

test("the BYOA npm packages are released together", () => {
  const names = readWorkspacePackages(root)
    .filter((p) => p.manifest.deploy?.target === DeployTarget.Npm)
    .map((p) => p.manifest.name)
    .sort();
  const { fixed } = JSON.parse(
    readFileSync(join(root, ".changeset/config.json"), "utf8"),
  );
  assert.deepEqual(names, [
    "@delino/byoa-protocol",
    "@delino/byoa-react",
    "@delino/byoa-tauri",
  ]);
  assert.deepEqual(fixed, [names]);
});

const nativeAppManifest = (fields = {}) =>
  pkg("apps/delidev", {
    name: "@apps/delidev",
    private: true,
    deploy: { target: DeployTarget.NativeApp, googlePlay: true },
    ...fields,
  });

test("the native app is planned with its new version", () => {
  const release = (type) =>
    plan(status(["@apps/delidev", "0.1.0", type]), [nativeAppManifest()]);
  assert.deepEqual(release("minor").nativeApps, [
    {
      name: "@apps/delidev",
      dir: "apps/delidev",
      kind: DeployKind.NativeApp,
      target: DeployTarget.NativeApp,
      googlePlay: true,
      version: "0.1.0",
    },
  ]);
  assert.deepEqual(release(ReleaseType.None).nativeApps, []);
  assert.throws(
    () => plan(status(["@apps/delidev", "0.1.0-rc.0"]), [nativeAppManifest()]),
    /a native app release version must be MAJOR\.MINOR\.PATCH/,
  );
  for (const fields of [
    { name: "@apps/other" },
    { deploy: { target: DeployTarget.NativeApp, project: "x" } },
  ])
    assert.throws(
      () => plan(status(), [nativeAppManifest(fields)]),
      /is allowed only for @apps\/delidev/,
    );
  for (const googlePlay of [undefined, "false"])
    assert.throws(
      () =>
        plan(status(), [
          nativeAppManifest({
            deploy: { target: DeployTarget.NativeApp, googlePlay },
          }),
        ]),
      /deploy\.googlePlay must be a boolean/,
    );
});

test("Changesets cannot release the app without an update public key", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-native-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const write = (path, value) => {
    mkdirSync(join(dir, path, ".."), { recursive: true });
    writeFileSync(join(dir, path), JSON.stringify(value));
  };
  const configure = (ignore, pubkey) => {
    write(".changeset/config.json", { ignore });
    write("apps/delidev/package.json", nativeAppManifest().manifest);
    write("apps/delidev/src-tauri/tauri.conf.json", {
      plugins: { updater: { pubkey } },
    });
  };
  configure(["@apps/delidev"], "");
  check(dir);
  configure([], "key");
  check(dir);
  configure([], "");
  assert.throws(() => check(dir), /pubkey in .*tauri\.conf\.json is empty/);
});

test("native apps select the Google Play track independently", () => {
  const lino = pkg("apps/lino", {
    name: "@apps/lino",
    private: true,
    deploy: { target: DeployTarget.NativeApp, googlePlay: false },
  });
  const packages = [lino, nativeAppManifest()];
  const result = plan(
    status(["@apps/lino", "0.1.3"], ["@apps/delidev", "0.3.4"]),
    packages,
  );
  assert.deepEqual(
    result.nativeApps.map(({ name, googlePlay }) => [name, googlePlay]),
    [
      ["@apps/delidev", true],
      ["@apps/lino", false],
    ],
  );
  assert.throws(
    () => plan(status(), [nativeAppManifest({ name: "@apps/lino" })]),
    /app directories/,
  );
});
