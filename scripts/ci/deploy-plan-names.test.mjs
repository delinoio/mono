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
  ReleaseType,
  check,
  plan,
} from "./deploy-plan.mjs";
import { pkg, vps, status, githubRelease } from "./deploy-plan-fixtures.mjs";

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
