// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { DeployPlanError, DeployTarget, check, plan } from "./deploy-plan.mjs";
import {
  pkg,
  pages,
  workspace,
  status,
  binaryWorkspace,
  githubRelease,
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
      "cmds",
      githubRelease("shared"),
      githubRelease("shared"),
      /one and two both deploy to github-release:shared/,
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

test("a deploy target outside its workspace root fails", () => {
  const bad = [
    pkg("packages/api", {
      name: "api",
      deploy: pages("api"),
    }),
  ];
  assert.throws(() => plan(status(["api", "1.0.0"]), bad), /only under apps\//);
});

test("a deployable scope must match its workspace directory", () => {
  const scoped = [
    pkg("apps/api", {
      name: "@delino/api",
      deploy: pages("api"),
    }),
  ];
  assert.throws(
    () => plan(status(["@delino/api", "1.0.0"]), scoped),
    /deployable package name/,
  );
});

const invalidTargetMessage =
  /^(web|api): deploy\.target must be one of cloudflare-pages, github-release, npm, native-app$/;

test("an unknown deploy target fails", () => {
  const bad = [pkg("apps/api", { name: "api", deploy: { target: "unknown" } })];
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
  ["npm"],
  ["cloudflare-pages"],
  "",
  null,
  7,
  { toString: () => "npm" },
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
      for (const dir of ["apps/web", "apps/api"]) {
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
    result.staticSites.map((d) => [d.name, d.target]),
    [
      ["api", DeployTarget.CloudflarePages],
      ["web", DeployTarget.CloudflarePages],
    ],
  );
  const wrongRoot = [
    pkg("packages/web", {
      name: "web",
      deploy: pages("web"),
    }),
  ];
  assert.throws(
    () => plan(status(["web", "1.0.0"]), wrongRoot),
    /web: deploy\.target cloudflare-pages is allowed only under apps\//,
  );
});

test("a missing project name fails", () => {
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

test("deploy.needs orders a deployable after the deployables it needs", () => {
  const sites = [
    pkg("apps/a-api", {
      name: "a-api",
      deploy: pages("a-api", { needs: ["z-accounts"] }),
    }),
    pkg("apps/b-api", { name: "b-api", deploy: pages("b-api") }),
    pkg("apps/z-accounts", {
      name: "z-accounts",
      deploy: pages("z-accounts"),
    }),
  ];
  const result = plan(
    status(["a-api", "1.0.0"], ["b-api", "1.0.0"], ["z-accounts", "1.0.0"]),
    sites,
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["b-api", "z-accounts", "a-api"],
  );
  // The plan output does not carry the field.
  assert.equal(result.staticSites[2].needs, undefined);
});

test("deploy.needs orders through deployables that the run does not select", () => {
  const sites = [
    pkg("apps/a", { name: "a", deploy: pages("a", { needs: ["m"] }) }),
    pkg("apps/m", { name: "m", deploy: pages("m", { needs: ["z"] }) }),
    pkg("apps/z", { name: "z", deploy: pages("z") }),
  ];
  const result = plan(status(["a", "1.0.0"], ["z", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["z", "a"],
  );
});

test("deploy.needs does not select an unreleased deployable", () => {
  const sites = [
    pkg("apps/a", { name: "a", deploy: pages("a", { needs: ["z"] }) }),
    pkg("apps/z", { name: "z", deploy: pages("z") }),
  ];
  const result = plan(status(["a", "1.0.0"]), sites);
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["a"],
  );
});

test("invalid deploy.needs fields fail for every deployable", () => {
  const tool = pkg("cmds/tool", {
    name: "tool",
    deploy: githubRelease("tool"),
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
      { needs: ["tool"] },
      /^a: deploy\.needs names tool, a binary that deploys after every static-site$/,
    ],
  ];
  for (const [fields, message] of cases) {
    const packages = [
      pkg("packages/ui", { name: "ui" }),
      tool,
      pkg("apps/a", { name: "a", deploy: pages("a", fields) }),
      pkg("apps/z", { name: "z", deploy: pages("z") }),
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
    pkg("apps/a", { name: "a", deploy: pages("a", { needs: ["b"] }) }),
    pkg("apps/b", { name: "b", deploy: pages("b", { needs: ["a"] }) }),
    pkg("apps/c", { name: "c", deploy: pages("c") }),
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
    ["apps/api", "api", { target: ["npm"], project: "p" }],
    ["apps/api", "api", { target: "__proto__", service: "s" }],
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
