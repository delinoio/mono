// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { dirname, join, posix } from "node:path";
import test from "node:test";
import { changedTests } from "./flaky-test.mjs";
import { readWorkspacePackages } from "./workspace-packages.mjs";
import {
  isCiOrchestrationInput,
  isDelidevBuildInput,
  MAIN_PUSH_EVENT,
  MAIN_REF,
  isE2eApiInput,
  isE2eInput,
  isLicenseInput,
  isWorkspaceInput,
  main,
  plan,
} from "./plan.mjs";
import { root, fixture } from "./plan-fixtures.mjs";

test("only pull requests with changed test files select the repeat job", (t) => {
  const f = fixture(t);
  f.write("old.test.js");
  f.write("removed_test.go");
  f.write("apps/a/src/page.test.tsx");
  const base = f.commit();
  f.git("rm", "removed_test.go");
  f.write("src/lib.rs", "fn unrelated() {}");
  f.write("src/testdata/example_test.go");
  const deleted = f.commit();
  assert.equal(changedTests(f.cwd, base, deleted).size, 0);
  f.git("mv", "old.test.js", "new name.test.js");
  f.write("apps/a/src/page.test.tsx", "modified");
  f.write("apps/a/e2e/page.e2e.ts");
  f.write("apps/console/e2e/sandrun/profiles.e2e.ts");
  f.write("src/one_test.go");
  f.write("src/unit.rs", "#[test] fn example() {}");
  f.write("packages/ownsand-sdk/src/e2e.test.ts");
  const head = f.commit();
  assert.deepEqual(Object.fromEntries(changedTests(f.cwd, base, head)), {
    node: ["new name.test.js"],
    rstest: ["apps/a/src/page.test.tsx"],
    e2e: ["apps/a/e2e/page.e2e.ts", "apps/console/e2e/sandrun/profiles.e2e.ts"],
    go: ["packages/ownsand-sdk/src/e2e.test.ts", "src/one_test.go"],
    rust: ["src/unit.rs"],
  });
  t.mock.method(console, "log", () => {});
  for (const event of [
    "pull_request",
    "push",
    "workflow_dispatch",
    "schedule",
  ]) {
    const output = join(f.cwd, event);
    main(
      {
        CI_BASE: base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: event,
        GITHUB_REF: MAIN_REF,
      },
      f.cwd,
    );
    const selected = event === "pull_request";
    const published = readFileSync(output, "utf8");
    assert.ok(published.includes(`flakyTest=${selected}\n`));
    assert.ok(
      published.includes(
        `flakyRunners=${selected ? "e2e,rstest,node,go,rust" : ""}\n`,
      ),
    );
  }
});

test("planner skips empty comparisons and non-validation paths", (t) => {
  const f = fixture(t);
  assert.deepEqual(plan(f.cwd, f.base, f.base), {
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
  f.write("assets/image.svg");
  assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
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

test("documentation changes select formatting without fixtures", (t) => {
  const f = fixture(t);
  // Windows rejects control characters such as a line feed in filenames, so it
  // keeps the space and Unicode coverage; other platforms also cover a newline.
  f.write(
    process.platform === "win32"
      ? "docs/space name 한국어.md"
      : "docs/space name\n한국어.md",
  );
  assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
    format: true,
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

test("documentation and source paths select formatting in any extension case", (t) => {
  for (const path of [
    "notes.MD",
    "Component.TSX",
    "data.JSON",
    "docs/Guide.Md",
  ]) {
    const f = fixture(t);
    f.write(path);
    assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
      format: true,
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
  }
  // An unsupported extension stays unformatted whatever its case.
  const f = fixture(t);
  f.write("NOTES.TXT");
  assert.equal(plan(f.cwd, f.base, f.commit()).format, false);
});

test("every shared fixture input selects tests", async (t) => {
  for (const path of [
    ".changeset/config.json",
    ".github/actionlint.yaml",
    ".github/workflows/CI.yml",
    ".github/workflows/deploy.yml",
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "rstack.config.ts",
    "lefthook.yml",
    "scripts/install-git-hooks.mjs",
    "scripts/vps/start-caddy.sh",
    "scripts/vps/configure-docker-logs.sh",
    "scripts/protos.sh",
    "skills-lock.json",
    ".agents/skills/postgres/SKILL.md",
    ".agents/skills/vercel-react-best-practices/rules/example.md",
    "scripts/dev/start-portless-proxy.mjs",
    "scripts/ci/plan.mjs",
    "scripts/ci/format-changed.test.mjs",
    "scripts/dev/with-infisical.mjs",
    "scripts/dev/with-infisical.test.mjs",
    "turbo.json",
    "apps/accounts/turbo.json",
    "servers/accounts-api/turbo.json",
    "packages/delino-ui/turbo.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.fixtures, true);
    });
  }
});

test("skill and rule changes select only their tooling tests", (t) => {
  const f = fixture(t);
  for (const path of [
    ".agents/skills/example/SKILL.md",
    "AGENTS.md",
    "docs/repository-issue-tracker-contract.md",
    "scripts/ci/repository-rules.mjs",
    "scripts/ci/repository-rules.test.mjs",
  ])
    f.write(path);
  const head = f.commit();
  const selected = plan(f.cwd, f.base, head);
  assert.equal(selected.format, true);
  assert.equal(selected.changesets, false);
  assert.equal(selected.fixtures, true);
  assert.deepEqual(selected.fixtureTests, [
    "scripts/ci/imported-skills.test.mjs",
    "scripts/ci/plan.test.mjs",
    "scripts/ci/repository-rules.test.mjs",
    "scripts/ci/workspace-node.test.mjs",
  ]);
  t.mock.method(console, "log", () => {});
  for (const event of ["pull_request", MAIN_PUSH_EVENT]) {
    const output = join(f.cwd, event);
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_EVENT_NAME: event,
        GITHUB_REF: MAIN_REF,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      },
      f.cwd,
    );
    const expected =
      event === MAIN_PUSH_EVENT ? "" : selected.fixtureTests.join(" ");
    assert.ok(
      readFileSync(output, "utf8").includes(`fixtureTests=${expected}\n`),
    );
  }
  f.write(".agents/skills/setup-infisical-dev/SKILL.md");
  assert.deepEqual(plan(f.cwd, head, f.commit()).fixtureTests, [
    "scripts/ci/imported-skills.test.mjs",
    "scripts/dev/setup-infisical-skill.test.mjs",
  ]);
  f.write("scripts/ci/new-helper.mjs");
  const shared = plan(f.cwd, f.base, f.commit());
  assert.equal(shared.fixtures, true);
  assert.deepEqual(shared.fixtureTests, []);
});

test("files that tooling tests read select those tests", async (t) => {
  const workflows = "scripts/ci/ci-workflows.test.mjs";
  const delidevRelease = "scripts/ci/delidev-release.test.mjs";
  const deployWorkflow = "scripts/ci/deploy-workflow.test.mjs";
  const dependencyLicenses = "scripts/ci/dependency-licenses.test.mjs";
  const releaseBinaries = "scripts/ci/release-binaries.test.mjs";
  const workspaceNode = "scripts/ci/workspace-node.test.mjs";
  const qaMobile = "scripts/dev/qa-mobile.test.mjs";
  const planner = "scripts/ci/plan.test.mjs";
  const turboEnv = "scripts/ci/turbo-env.test.mjs";
  const checks = "scripts/ci/plan-checks.test.mjs";
  const events = "scripts/ci/plan-events.test.mjs";
  const workspace = "scripts/ci/plan-workspace.test.mjs";
  for (const [path, expected] of [
    [
      ".github/workflows/lino-desktop.yml",
      [deployWorkflow, "scripts/ci/lino-release.test.mjs"],
    ],
    [
      ".github/workflows/ci-lino.yml",
      [workflows, deployWorkflow, "scripts/ci/lino-release.test.mjs"],
    ],
    [
      ".github/workflows/lino-ios.yml",
      [deployWorkflow, "scripts/ci/lino-release.test.mjs"],
    ],
    [".github/workflows/installers.yml", [deployWorkflow]],
    [".github/workflows/nightly-tests.yml", [workflows]],
    [".github/workflows/dependency-audit.yml", [workflows]],
    [
      ".github/workflows/ci-e2e.yml",
      [workflows, "scripts/ci/e2e-summary-cache-outcome.test.mjs"],
    ],
    [
      ".github/workflows/ci-delidev.yml",
      [workflows, delidevRelease, deployWorkflow],
    ],
    [".github/workflows/CI.yml", [workflows, checks]],
    [".github/workflows/ci-static.yml", [workflows, checks]],
    [".github/workflows/ci-rust.yml", [workflows, checks]],
    ["servers/sandflow-api/worker/build.rs", [checks]],
    ["servers/sandflow-api/internal/api/worker.go", [checks]],
    [
      "servers/sandflow-api/internal/api/worker_integration_test.go",
      [checks, events, workspace],
    ],
    ["go/uuidv7/uuidv7_test.go", [events, workspace]],
    ["apps/gateway/console.go", [workspace]],
    ["apps/gateway/console_test.go", [events, workspace]],
    ["oss-servers/gateway/packaging/dependencies.test.mjs", [planner]],
    [
      "scripts/ci/repository-rules.mjs",
      [planner, "scripts/ci/repository-rules.test.mjs", workspaceNode],
    ],
    [
      "cmds/ownsand-agent/images/linux/kernelcache_test.go",
      [checks, events, workspace],
    ],
    [
      "apps/delidev/src-tauri/tauri.conf.json",
      [
        delidevRelease,
        "scripts/ci/deploy-plan-cli.test.mjs",
        "scripts/ci/deploy-plan-packages.test.mjs",
        "scripts/ci/native-version.test.mjs",
      ],
    ],
    [
      "scripts/ci/imported-skills.mjs",
      ["scripts/ci/imported-skills.test.mjs", workspaceNode],
    ],
    [
      "apps/lino/src-tauri/tauri.conf.json",
      ["scripts/ci/native-version.test.mjs"],
    ],
    ["servers/accounts-api/scripts/dev.mjs", [planner, workspaceNode]],
    ["servers/lino-api/scripts/dev.mjs", [planner, workspaceNode]],
    ["servers/sandflow-api/scripts/dev.mjs", [planner, workspaceNode]],
    ["servers/sandcrew-api/scripts/dev.mjs", [planner]],
    ["servers/sandflow-api/scripts/worker.mjs", [planner, workspaceNode]],
    [
      "apps/delidev/third-party-licenses.mjs",
      [planner, turboEnv, workspaceNode],
    ],
    ...[
      "apps/delidev/tauri-arguments.mjs",
      "apps/delidev/license-texts/Apache-2.0.txt",
      "apps/console/products/ownsand/e2e/dialog-exit.ts",
      "apps/console/products/sandrun/e2e/dialog-exit.ts",
      "apps/console/products/sandcrew/i18n/messages/en.json",
      "docs/servers-delino-gateway-contract.md",
      "oss-servers/gateway/OPERATIONS.md",
      "oss-servers/gateway/managed.go",
    ].map((path) => [path, [turboEnv]]),
    ["servers/ownsand-api/scripts/dev.mjs", [planner, workspaceNode]],
    ["servers/sandrun-api/scripts/dev.mjs", [planner, workspaceNode]],
    ["oss-servers/gateway/dev/dev.mjs", [planner, workspaceNode]],
    ["servers/internal/devlauncher/launcher.mjs", [planner, workspaceNode]],
    ["apps/delidev/src-tauri/entitlements/helper.plist", [delidevRelease]],
    ["apps/console/e2e/mobile/delidev.mjs", [qaMobile]],
    ["apps/console/e2e/mobile/lino.mjs", [qaMobile]],
    ["apps/console/e2e/scenarios.json", [qaMobile, "scripts/dev/qa.test.mjs"]],
    [
      "apps/lino/src-tauri/gen/apple/lino.xcodeproj/project.pbxproj",
      [qaMobile],
    ],
    ...[
      ".agents/skills/bug-bash/SKILL.md",
      ".agents/skills/bug-bash/scripts/bash-run.mjs",
      ".agents/skills/bug-bash/scripts/bash-run.test.mjs",
    ].map((path) => [
      path,
      [
        ".agents/skills/bug-bash/scripts/bash-run.test.mjs",
        "scripts/ci/imported-skills.test.mjs",
      ],
    ]),
    ...[
      ".agents/skills/fix-many-issues/SKILL.md",
      ".agents/skills/fix-many-issues/scripts/dispatch.mjs",
      ".agents/skills/fix-many-issues/scripts/dispatch.test.mjs",
      ".agents/skills/fix-many-issues/scripts/merge-plan.mjs",
      ".agents/skills/fix-many-issues/scripts/merge-plan.test.mjs",
    ].map((path) => [
      path,
      [
        ".agents/skills/fix-many-issues/scripts/dispatch.test.mjs",
        ".agents/skills/fix-many-issues/scripts/merge-plan.test.mjs",
        "scripts/ci/imported-skills.test.mjs",
      ],
    ]),
    [
      ".github/workflows/ownsand-linux-image.yml",
      ["scripts/ci/deploy-workflow.test.mjs"],
    ],
    ["LICENSE-APACHE", [delidevRelease, dependencyLicenses]],
    ["NOTICE", [delidevRelease]],
    ["cmds/ownsand-agent/LICENSE", [releaseBinaries]],
    ...[
      "Cargo.lock",
      "apps/delidev/src-tauri/Cargo.toml",
      "apps/lino/src-tauri/gen/apple/project.yml",
      "apps/lino/src-tauri/gen/apple/lino_iOS/Info.plist",
    ].map((path) => [path, ["scripts/ci/native-version.test.mjs"]]),
    ...[
      "apps/accounts/e2e-api/billing.e2e.ts",
      "apps/accounts/e2e-api.config.ts",
      "apps/console/products/ownsand/e2e-api.config.ts",
    ].map((path) => [
      path,
      ["scripts/ci/turbo-env.test.mjs", "scripts/dev/check-changed.test.mjs"],
    ]),
    ...[
      "servers/accounts-api/internal/config/config.go",
      "servers/ownsand-api/internal/config/config.go",
    ].map((path) => [path, ["scripts/ci/turbo-env.test.mjs"]]),
    [
      "apps/accounts/turbo.json",
      [
        "scripts/ci/plan.test.mjs",
        "scripts/ci/turbo-env.test.mjs",
        "scripts/ci/turbo-node-pin.test.mjs",
        workspaceNode,
      ],
    ],
  ]) {
    await t.test(path, (t) => {
      for (const selected of expected)
        assert.ok(existsSync(join(root, selected)), selected);
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.fixtures, true);
      assert.deepEqual(result.fixtureTests, expected);
    });
  }
});

test("the schemas and Go packages that the planner check test reads select it", async (t) => {
  const checks = "scripts/ci/plan-checks.test.mjs";
  const f = fixture(t);
  // The SandFlow worker compiles the schemas that `build.rs` names and the
  // schemas that they import.
  f.write(
    "servers/sandflow-api/worker/build.rs",
    'fn main() { protox::compile(["delino/accounts/v1/usage.proto", "delino/sandflow/v1/sandflow.proto"], ["../../../protos"])?; }\n',
  );
  f.write(
    "protos/delino/accounts/v1/usage.proto",
    'import "delino/accounts/v1/billing_account.proto";\n',
  );
  f.write(
    "protos/delino/accounts/v1/billing_account.proto",
    'syntax = "proto3";\n',
  );
  f.write("protos/delino/sandflow/v1/sandflow.proto", 'syntax = "proto3";\n');
  f.write("protos/delino/lino/v1/lino.proto", 'syntax = "proto3";\n');
  // The workspace and real API commands, the packages that they import, and a
  // Go package outside every import closure.
  f.write("servers/accounts-api/package.json", '{"name":"accounts-api"}\n');
  f.write(
    "servers/accounts-api/cmd/accounts-api/main.go",
    'package main\nimport _ "github.com/delinoio/mono/servers/internal/telemetry"\n',
  );
  f.write("servers/internal/telemetry/telemetry.go", "package telemetry\n");
  f.write(
    "servers/sandflow-api/internal/api/serve.go",
    'package api\nimport _ "github.com/delinoio/mono/servers/internal/consolehttp"\n',
  );
  f.write("servers/internal/consolehttp/http.go", "package consolehttp\n");
  f.write(
    "cmds/ownsand-guest/main.go",
    'package main\nimport _ "github.com/delinoio/mono/cmds/ownsand-guest/guest"\n',
  );
  f.write("cmds/ownsand-guest/guest/exec.go", "package guest\n");
  f.write(
    "servers/lino-api/internal/assistant/prompt.go",
    "package assistant\n",
  );
  const base = f.commit();
  for (const [path, expected] of [
    ["protos/delino/sandflow/v1/sandflow.proto", [checks]],
    ["protos/delino/accounts/v1/billing_account.proto", [checks]],
    ["protos/delino/lino/v1/lino.proto", []],
    ["servers/internal/telemetry/telemetry.go", [checks]],
    ["servers/internal/consolehttp/http.go", [checks]],
    ["cmds/ownsand-guest/guest/exec.go", [checks]],
    ["servers/lino-api/internal/assistant/prompt.go", []],
  ]) {
    await t.test(path, (t) => {
      f.write(path, `${readFileSync(join(f.cwd, path), "utf8")}// changed\n`);
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.fixtures, expected.length > 0, path);
      assert.deepEqual(result.fixtureTests, expected, path);
      f.git("reset", "--hard", base);
    });
  }
});

test("new skill script test files select themselves", async (t) => {
  const imported = "scripts/ci/imported-skills.test.mjs";
  const bugBash = ".agents/skills/bug-bash/scripts/bash-run.test.mjs";
  const fixMany = [
    ".agents/skills/fix-many-issues/scripts/dispatch.test.mjs",
    ".agents/skills/fix-many-issues/scripts/merge-plan.test.mjs",
  ];
  for (const [path, expected] of [
    [
      ".agents/skills/bug-bash/scripts/new.test.mjs",
      [bugBash, ".agents/skills/bug-bash/scripts/new.test.mjs", imported],
    ],
    [
      ".agents/skills/fix-many-issues/scripts/new.test.mjs",
      [
        ...fixMany,
        ".agents/skills/fix-many-issues/scripts/new.test.mjs",
        imported,
      ],
    ],
    // Only direct `*.test.mjs` files of these two script directories select
    // themselves.
    ...[
      ".agents/skills/bug-bash/scripts/nested/new.test.mjs",
      ".agents/skills/bug-bash/new.test.mjs",
    ].map((path) => [path, [bugBash, imported]]),
    ...[
      ".agents/skills/fix-many-issues/scripts/nested/new.test.mjs",
      ".agents/skills/fix-many-issues/new.test.mjs",
    ].map((path) => [path, [...fixMany, imported]]),
    [".agents/skills/other/scripts/new.test.mjs", [imported]],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.fixtures, true);
      assert.deepEqual(result.fixtureTests, expected);
    });
  }
  await t.test(
    "deleted skill script test files do not select themselves",
    (t) => {
      const f = fixture(t);
      const removed = ".agents/skills/bug-bash/scripts/old.test.mjs";
      f.write(removed);
      const base = f.commit();
      f.git("rm", removed);
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.fixtures, true);
      assert.deepEqual(result.fixtureTests, [bugBash, imported]);
    },
  );
  await t.test(
    "renamed skill script test files select only the new path",
    (t) => {
      const f = fixture(t);
      const oldPath = ".agents/skills/fix-many-issues/scripts/old.test.mjs";
      const newPath = ".agents/skills/fix-many-issues/scripts/new.test.mjs";
      f.write(oldPath);
      const base = f.commit();
      f.git("mv", oldPath, newPath);
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.fixtures, true);
      assert.deepEqual(
        result.fixtureTests,
        [...fixMany, newPath, imported].sort(),
      );
    },
  );
});

// The repository modules that `entry` loads through static relative imports,
// with `entry` itself.
function importClosure(entry) {
  const modules = new Set([entry]);
  for (const path of modules) {
    const source = readFileSync(join(root, path), "utf8");
    for (const [, specifier] of source.matchAll(
      /^(?:import|export)\s(?:[^;"']*?\sfrom\s*)?["'](\.{1,2}\/[^"']+)["']/gm,
    ))
      modules.add(posix.join(posix.dirname(path), specifier));
  }
  return [...modules];
}

test("the modules that the server launchers import select their tests", (t) => {
  const launchers = readdirSync(join(root, "servers"))
    .map((name) => `servers/${name}/scripts/dev.mjs`)
    .filter((path) => existsSync(join(root, path)));
  const shared = launchers
    .flatMap((launcher) => importClosure(launcher))
    .filter(
      (path) => !path.startsWith("scripts/") && !launchers.includes(path),
    );
  assert.ok(shared.includes("oss-servers/gateway/dev/dev.mjs"));
  for (const path of new Set(shared)) {
    const f = fixture(t);
    f.write(path);
    const selected = plan(f.cwd, f.base, f.commit()).fixtureTests;
    for (const test of [
      "scripts/ci/plan.test.mjs",
      "scripts/ci/workspace-node.test.mjs",
    ])
      assert.ok(selected.includes(test), `${path}: ${test}`);
  }
});

test("the modules that a selected job imports select that job", () => {
  for (const [entry, selects] of [
    ["scripts/ci/comparison.mjs", isCiOrchestrationInput],
    ["scripts/ci/plan.mjs", isCiOrchestrationInput],
    ["scripts/ci/dependency-licenses.mjs", isLicenseInput],
    ["scripts/ci/delidev-release.mjs", isDelidevBuildInput],
    ["oss-servers/gateway/packaging/dependencies.test.mjs", isWorkspaceInput],
    ["oss-servers/gateway/dev/dev.mjs", isWorkspaceInput],
  ]) {
    const modules = importClosure(entry);
    assert.ok(modules.length > 1, entry);
    for (const path of modules)
      assert.equal(selects(path), true, `${entry}: ${path}`);
  }
});

test("files that package tasks read outside their package select workspace tasks", () => {
  for (const path of [
    "scripts/ci/markdown-links.mjs",
    "scripts/ci/native-version.mjs",
    "scripts/ci/repository-rules.mjs",
    "scripts/ci/source-comments.mjs",
    "scripts/ci/workspace-packages.mjs",
    "scripts/ci/nested-license-files.sh",
    "scripts/ci/server-notices.sh",
    // The `servers/sandflow-api` build runs `cargo build -p sandflow-worker`.
    "Cargo.toml",
    "Cargo.lock",
    "rust-toolchain",
    "crates/native-session/Cargo.toml",
    "crates/rustls-provider/src/lib.rs",
    "scripts/dev/e2e-api/config.ts",
    "scripts/dev/e2e-api/session.ts",
    "scripts/dev/rspress-e2e/rspress-bin.ts",
    "docs/servers-delino-gateway-contract.md",
    "LICENSE-APACHE",
    "NOTICE",
  ]) {
    assert.ok(existsSync(join(root, path)), path);
    assert.equal(isWorkspaceInput(path), true, path);
  }
  for (const path of ["scripts/ci/release-binaries.sh", "LICENSE-FSL"]) {
    assert.equal(isWorkspaceInput(path), false, path);
  }
});

test("the files that turbo.json names outside a package select workspace tasks", () => {
  const prefix = "$TURBO_ROOT$/";
  const named = new Set();
  for (const { dir } of readWorkspacePackages(root)) {
    const config = join(root, dir, "turbo.json");
    if (!existsSync(config)) continue;
    const { tasks = {} } = JSON.parse(readFileSync(config, "utf8"));
    for (const { inputs = [] } of Object.values(tasks))
      for (const input of inputs)
        if (input.startsWith(prefix)) named.add(input.slice(prefix.length));
  }
  assert.ok(named.has("assets/delino-logo*.png"));
  const tracked = execFileSync("git", ["ls-files", "-z"], {
    cwd: root,
    encoding: "utf8",
  })
    .split("\0")
    .filter(Boolean);
  for (const pattern of named) {
    const matches = tracked.filter((path) => posix.matchesGlob(path, pattern));
    assert.ok(matches.length > 0, pattern);
    for (const path of matches)
      assert.equal(isWorkspaceInput(path), true, `${pattern}: ${path}`);
  }
});

test("the logo files of the Rspress sites select their e2e suites", () => {
  for (const path of ["assets/delino-logo.png", "assets/delino-logo-96.png"]) {
    assert.ok(existsSync(join(root, path)), path);
    assert.equal(isE2eInput(path), true, path);
  }
  assert.equal(isE2eInput("assets/image.svg"), false);
});

test("the shared support of the Rspress sites selects their e2e suites", () => {
  for (const name of [
    "not-found-references.ts",
    "pages-fallback.ts",
    "rspress-bin.ts",
  ]) {
    const path = `scripts/dev/rspress-e2e/${name}`;
    assert.ok(existsSync(join(root, path)), path);
    assert.equal(isE2eInput(path), true, path);
    assert.equal(isE2eApiInput(path), false, path);
  }
});

test("changesets run independently on adds, renames and deletions", (t) => {
  const f = fixture(t);
  f.write(".changeset/first.md");
  const added = f.commit();
  f.git("mv", ".changeset/first.md", "first.md");
  const moved = f.commit();
  f.git("rm", "first.md");
  const removed = f.commit();
  for (const [base, head] of [
    [added, removed],
    [f.base, added],
    [added, moved],
  ]) {
    const result = plan(f.cwd, base, head);
    assert.equal(result.changesets, true);
    assert.equal(result.fixtures, false);
  }
});

test("release validator inputs select pending changeset validation", (t) => {
  const f = fixture(t);
  let base = f.base;
  for (const path of [
    ".changeset/config.json",
    ".github/workflows/ci-changesets.yml",
    ".github/workflows/deploy.yml",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "servers/example/package.json",
    "scripts/ci/validate-changesets.sh",
    "scripts/ci/deploy-plan.mjs",
    "scripts/ci/workspace-packages.mjs",
    "scripts/ci/entitlements-plist.mjs",
    "scripts/ci/workspace-node.mjs",
    "apps/delidev/src-tauri/tauri.conf.json",
    "apps/lino/src-tauri/tauri.conf.json",
    "apps/delidev/src-tauri/Cargo.toml",
    "apps/lino/src-tauri/gen/apple/project.yml",
    "apps/lino/src-tauri/gen/apple/lino_iOS/Info.plist",
    "Cargo.lock",
  ]) {
    f.write(path);
    const head = f.commit();
    assert.equal(plan(f.cwd, base, head).changesets, true, path);
    base = head;
  }
});

test("deleting a native version file still selects pending changeset validation", (t) => {
  const f = fixture(t);
  const path = "apps/lino/src-tauri/gen/apple/lino_iOS/Info.plist";
  f.write(path);
  const base = f.commit();
  f.git("rm", path);
  assert.equal(plan(f.cwd, base, f.commit()).changesets, true);
});
