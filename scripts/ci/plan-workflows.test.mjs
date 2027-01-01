// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { main, plan } from "./plan.mjs";
import { root, fixture } from "./plan-fixtures.mjs";

test("workspace package paths and root task inputs select workspace tasks", async (t) => {
  for (const path of [
    "apps/accounts/src/App.tsx",
    "packages/delino-ui/src/slider.tsx",
    "packages/ownsand-sdk/rstest.config.ts",
    "servers/accounts-api/scripts/dev.test.mjs",
    "servers/ownsand-api/internal/api/server.go",
    ".github/workflows/ci-workspace.yml",
    ".nvmrc",
    "go.mod",
    "go.sum",
    "Cargo.toml",
    "Cargo.lock",
    "rust-toolchain",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "turbo.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).workspace, true);
    });
  }
  // Files directly inside a workspace root are not inside a package, and
  // paths outside the workspace roots are not workspace task inputs.
  const f = fixture(t);
  f.write("apps/AGENTS.md");
  f.write("packages/README.md");
  f.write("servers/LICENSE");
  f.write("docs/packages-delino-ui-foundation.md");
  f.write("patches/README.md");
  f.write("crates/example/src/lib.rs");
  f.write("cmds/tool/main.go");
  f.write("scripts/ci/example.mjs");
  f.write(".github/workflows/deploy.yml");
  assert.equal(plan(f.cwd, f.base, f.commit()).workspace, false);
});

test("pnpm patch edits, deletions and renames select jobs with frozen installs", async (t) => {
  const patch = "patches/@logto__react@4.1.3.patch";
  for (const [change, apply] of [
    ["edit", (f) => f.write(patch, "updated patch\n")],
    ["delete", (f) => f.git("rm", "--quiet", patch)],
    ["rename", (f) => f.git("mv", patch, "archived.patch")],
  ]) {
    await t.test(change, (t) => {
      const f = fixture(t);
      f.write(
        "pnpm-workspace.yaml",
        `patchedDependencies:\n  "@logto/react@4.1.3": ${patch}\n`,
      );
      f.write(patch);
      const base = f.commit();
      apply(f);
      const selected = plan(f.cwd, base, f.commit());
      for (const job of [
        "format",
        "fixtures",
        "changesets",
        "go",
        "e2e",
        "e2eApi",
        "workspace",
        "delidev",
        "lino",
        "licenses",
      ])
        assert.equal(selected[job], true, job);
      assert.deepEqual(selected.fixtureTests, []);
      assert.equal(selected.rust, false);
    });
  }
});

test("frozen installs read the shared Node and workspace inputs", async (t) => {
  for (const path of [
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "packages/ownsand-sdk/package.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path, path.endsWith("package.json") ? "{}\n" : "\n");
      const selected = plan(f.cwd, f.base, f.commit());
      for (const job of [
        "format",
        "fixtures",
        "changesets",
        "go",
        "e2e",
        "e2eApi",
        "workspace",
        "delidev",
        "lino",
        "licenses",
      ])
        assert.equal(selected[job], true, job);
    });
  }
});

test("native bundles select the workspace sources they build", async (t) => {
  for (const [path, delidev, lino] of [
    ["packages/delino-ui/src/button.tsx", true, true],
    ["packages/byoa-tauri/src/index.ts", true, false],
    ["protos/delino/lino/v1/lino_pb.ts", false, true],
    ["protos/delino/lino/v1/lino.proto", false, false],
    ["packages/delino-ui/src/button.test.tsx", false, false],
    ["packages/ownsand-sdk/src/client.ts", false, false],
    ["NOTICE", true, true],
    ["LICENSE-APACHE", true, true],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const selected = plan(f.cwd, f.base, f.commit());
      assert.equal(selected.delidev, delidev);
      assert.equal(selected.lino, lino);
    });
  }
});

test("attributes that control the Rspress logos select workspace and site suites", async (t) => {
  for (const [path, contents] of [
    [".gitattributes", "/assets/delino-logo.png filter=lfs\n"],
    ["assets/.gitattributes", "/delino-logo.png filter=lfs\n"],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path, contents);
      const selected = plan(f.cwd, f.base, f.commit());
      assert.deepEqual(
        [selected.workspace, selected.e2e, selected.e2eApi],
        [true, true, false],
      );
    });
  }
  const f = fixture(t);
  f.write("cmds/.gitattributes", "* text eol=lf\n");
  const selected = plan(f.cwd, f.base, f.commit());
  assert.equal(selected.workspace, false);
  assert.equal(selected.e2e, false);
});

test("changes to CI orchestration select the full validation in GitHub Actions", async (t) => {
  for (const [path, event] of [
    [".github/workflows/CI.yml", "pull_request"],
    ["scripts/ci/plan.mjs", "pull_request"],
    ["scripts/ci/comparison.mjs", "workflow_dispatch"],
    [".nvmrc", "pull_request"],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const log = t.mock.method(console, "log", () => {});
      main(
        {
          CI_BASE: f.base,
          CI_HEAD: f.commit(),
          GITHUB_OUTPUT: `${f.cwd}/outputs`,
          GITHUB_STEP_SUMMARY: `${f.cwd}/summary`,
          GITHUB_EVENT_NAME: event,
          GITHUB_REF:
            event === "pull_request" ? "refs/pull/1/merge" : "refs/heads/main",
        },
        f.cwd,
      );
      const selected = JSON.parse(log.mock.calls[0].arguments[0]);
      for (const job of [
        "format",
        "fixtures",
        "changesets",
        "go",
        "goPlatforms",
        "rust",
        "rustPlatforms",
        "e2e",
        "e2eApi",
        "workspace",
        "workflows",
        "delidev",
        "lino",
        "licenses",
      ])
        assert.equal(selected[job], true, job);
      assert.deepEqual(selected.fixtureTests, []);
      assert.equal(selected.flakyTest, false);
    });
  }
});

test("CI workflow changes select only their own suites and wiring tests", (t) => {
  const f = fixture(t);
  let base = f.base;
  for (const [name, suite] of [
    ["CI"],
    ["ci-static"],
    ["ci-format"],
    ["ci-workflows"],
    ["ci-tooling"],
    ["ci-changesets", "changesets"],
    ["ci-go", "go"],
    ["ci-rust", "rust"],
    ["ci-e2e", "e2e"],
    ["ci-workspace", "workspace"],
    ["dependency-audit"],
  ]) {
    const path = `.github/workflows/${name}.yml`;
    for (const contents of ["added", "modified"]) {
      f.write(path, contents);
      const head = f.commit();
      const expected = {
        format: true,
        fixtures: true,
        fixtureTests: ["scripts/ci/ci-workflows.test.mjs"],
        changesets: false,
        go: false,
        rust: false,
        sandflowWorker: false,
        e2e: false,
        e2eApi: false,
        workspace: false,
        workflows: true,
        delidev: false,
        lino: false,
        licenses: false,
      };
      if (suite) expected[suite] = true;
      if (suite === "e2e") {
        expected.e2eApi = true;
        expected.fixtureTests.push(
          "scripts/ci/e2e-summary-cache-outcome.test.mjs",
        );
      }
      // The planner tests check the static workflow structure and the Go test
      // command of these workflows.
      if (name === "CI" || name === "ci-static" || suite === "rust")
        expected.fixtureTests.push("scripts/ci/plan-checks.test.mjs");
      if (name === "ci-tooling") expected.fixtureTests = [];
      assert.deepEqual(plan(f.cwd, base, head), expected, path);
      base = head;
    }
  }
});

test("CI workflow renames, deletions and source changes combine by path", (t) => {
  const f = fixture(t);
  const go = ".github/workflows/ci-go.yml";
  const rust = ".github/workflows/ci-rust.yml";
  f.write(go);
  const base = f.commit();
  f.git("mv", go, rust);
  const moved = f.commit();
  const both = plan(f.cwd, base, moved);
  assert.ok(both.go && both.rust);
  f.git("rm", rust);
  const removed = f.commit();
  assert.equal(plan(f.cwd, moved, removed).rust, true);
  f.write(".github/workflows/CI.yml");
  f.write("example.go");
  const mixed = plan(f.cwd, removed, f.commit());
  assert.equal(mixed.go, true);
  assert.equal(mixed.rust, false);
});

test("workflows and local actions select the workflow lint", async (t) => {
  for (const path of [
    ".github/workflows/CI.yml",
    ".github/workflows/deploy.yml",
    ".github/workflows/new.yaml",
    ".github/actions/setup/action.yml",
    ".github/actionlint.yaml",
    "go.mod",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).workflows, true);
    });
  }
  const f = fixture(t);
  f.write(".github/AGENTS.md");
  f.write("docs/repository-workflow-contract.md");
  f.write("scripts/ci/plan.mjs");
  f.write("workflows/example.yml");
  assert.equal(plan(f.cwd, f.base, f.commit()).workflows, false);
});

test("the actionlint config selects fixtures and workflow lint", async (t) => {
  for (const [path, selected] of [
    [".github/actionlint.yaml", true],
    [".github/AGENTS.md", false],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
        format: true,
        fixtures: selected,
        fixtureTests: [],
        changesets: false,
        go: false,
        rust: false,
        sandflowWorker: false,
        e2e: false,
        e2eApi: false,
        workspace: false,
        workflows: selected,
        delidev: false,
        lino: false,
        licenses: false,
      });
    });
  }
});

test("the workflow contract selects fixtures but not the workflow lint", async (t) => {
  for (const [path, selected] of [
    ["docs/repository-workflow-contract.md", true],
    ["docs/Guide.md", false],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
        format: true,
        fixtures: selected,
        fixtureTests: selected
          ? [
              "scripts/ci/deploy-signing-budget.test.mjs",
              "scripts/ci/deploy-workflow.test.mjs",
            ]
          : [],
        changesets: false,
        go: false,
        rust: false,
        sandflowWorker: false,
        e2e: false,
        e2eApi: false,
        workspace: false,
        workflows: false,
        delidev: false,
        lino: false,
        licenses: false,
      });
    });
  }
});

test("deleted workflows still select the workflow lint", (t) => {
  const f = fixture(t);
  f.write(".github/workflows/old.yml");
  const base = f.commit();
  f.git("rm", "--quiet", ".github/workflows/old.yml");
  assert.equal(plan(f.cwd, base, f.commit()).workflows, true);
});

test("deleted workspace package files still select workspace tasks", (t) => {
  const f = fixture(t);
  f.write("packages/delino-ui/src/old.tsx");
  const base = f.commit();
  f.git("rm", "--quiet", "packages/delino-ui/src/old.tsx");
  assert.equal(plan(f.cwd, base, f.commit()).workspace, true);
});

test("deleted Go files still select Go checks", (t) => {
  const f = fixture(t);
  f.write("servers/example/old.go");
  const base = f.commit();
  f.git("rm", "--quiet", "servers/example/old.go");
  assert.equal(plan(f.cwd, base, f.commit()).go, true);
});

test("deleted inputs and renamed paths still select affected fixtures", (t) => {
  const f = fixture(t);
  f.write("scripts/ci/old.mjs");
  f.write("old.txt");
  const base = f.commit();
  f.git("rm", "scripts/ci/old.mjs");
  f.git("mv", "old.txt", "new.md");
  assert.deepEqual(plan(f.cwd, base, f.commit()), {
    format: true,
    fixtures: true,
    fixtureTests: [],
    changesets: false,
    go: false,
    rust: false,
    sandflowWorker: false,
    e2e: false,
    e2eApi: false,
    workspace: false,
    workflows: false,
    delidev: false,
    lino: false,
    licenses: false,
  });
});

test("deleted documentation has no remaining formatting input", (t) => {
  const f = fixture(t);
  f.write("docs/old.md");
  const base = f.commit();
  f.git("rm", "docs/old.md");
  assert.deepEqual(plan(f.cwd, base, f.commit()), {
    format: false,
    fixtures: false,
    fixtureTests: [],
    changesets: false,
    go: false,
    rust: false,
    sandflowWorker: false,
    e2e: false,
    e2eApi: false,
    workspace: false,
    workflows: false,
    delidev: false,
    lino: false,
    licenses: false,
  });
});
