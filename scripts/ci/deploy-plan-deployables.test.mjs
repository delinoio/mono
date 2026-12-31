// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  DeployPlanError,
  DeployTarget,
  UpstreamProtocol,
  check,
  plan,
} from "./deploy-plan.mjs";
import {
  pkg,
  vps,
  workspace,
  status,
  binaryWorkspace,
} from "./deploy-plan-fixtures.mjs";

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
