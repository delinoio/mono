// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdtempSync,
  mkdirSync,
  openSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, posix } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";
import {
  ASCII_CONTROL_NAME,
  tryNamedEntry,
  writeNamedEntry,
} from "./fixture-named-entry.mjs";
import { changedTests } from "./flaky-test.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import {
  WORKSPACE_MANIFEST_NAME,
  WORKSPACE_PACKAGES_KEY,
  workspaceEntries,
} from "./workspace-manifest.mjs";
import {
  declaredReleaseDirectories,
  declaredReleaseInputs,
  namedWorkspaceAlias,
  readWorkspacePackages,
} from "./workspace-packages.mjs";
import {
  isDelidevBuildInput,
  isLinoBuildInput,
  isRustInput,
  MAIN_PUSH_EVENT,
  MAIN_REF,
  OutputReason,
  SCHEDULE_EVENT,
  e2eWorkspacePackages,
  isE2eApiInput,
  e2eExcludedApps,
  isSandflowWorkerTestInput,
  isE2eInput,
  isGoInput,
  isLicenseInput,
  isMainPush,
  isScheduledMain,
  isWorkspaceInput,
  main,
  plan,
  releaseOnlyPackageDirs,
  taskPackageDirs,
  workspaceGoDependencies,
  workspacePackageDirs,
  workspaceRoots,
} from "./plan.mjs";

const root = fileURLToPath(new URL("../..", import.meta.url));

// The exported planner functions and the fixture helpers run git in this
// process, so they inherit its environment. A developer's global or system Git
// configuration (commit.gpgsign, ...) and the GIT_* variables of an enclosing
// Git hook invocation (GIT_DIR, GIT_INDEX_FILE, ...) must not reach them;
// isolate it before any test runs.
isolateGitEnvironment(process.env);

// Environment for a spawned planner CLI: an isolated copy of the current
// environment, taken at spawn time. Load-time isolation alone cannot cover a
// GIT_* variable set after this module loads, and the production planner
// intentionally honors GIT_DIR. Drops inherited GITHUB_* variables: a
// push-to-main runner sets GITHUB_EVENT_NAME and GITHUB_REF, which would force
// go, fixtures and e2e. Drops inherited CI_BASE so a fixture can leave it unset.
// Windows environment names are case-insensitive, but a copy of `process.env`
// keeps their original spelling (`Github_ref`), so both filters ignore case
// there and stay case-sensitive elsewhere. `inherited` and `platform` let a
// test exercise either rule on any host.
function plannerEnvironment(
  extra = {},
  { inherited = process.env, platform = process.platform } = {},
) {
  return {
    ...isolateGitEnvironment(
      Object.fromEntries(
        Object.entries(inherited).filter(([key]) => {
          const name = platform === "win32" ? key.toUpperCase() : key;
          return name !== "CI_BASE" && !name.startsWith("GITHUB_");
        }),
      ),
      platform,
    ),
    ...extra,
  };
}

function fixture(t) {
  const cwd = mkdtempSync(join(tmpdir(), "ci-plan-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  const git = (...args) =>
    execFileSync("git", args, {
      cwd,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  git("init", "--quiet");
  git("config", "user.name", "CI fixture");
  git("config", "user.email", "fixture@example.invalid");
  git("config", "core.hooksPath", ".no-hooks");
  const write = (path, content = "fixture\n") => {
    mkdirSync(dirname(join(cwd, path)), { recursive: true });
    writeFileSync(join(cwd, path), content);
  };
  const commit = () => {
    git("add", ".");
    git("commit", "--quiet", "--allow-empty", "-m", "fixture");
    return git("rev-parse", "HEAD");
  };
  write("LICENSE");
  const base = commit();
  return { cwd, git, write, commit, base };
}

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
    [".github/workflows/ci-rust.yml", [workflows, planner]],
    ["servers/sandflow-api/worker/build.rs", [planner]],
    ["oss-servers/gateway/packaging/dependencies.test.mjs", [planner]],
    [
      "scripts/ci/repository-rules.mjs",
      [planner, "scripts/ci/repository-rules.test.mjs", workspaceNode],
    ],
    ["cmds/ownsand-agent/images/linux/kernelcache_test.go", [planner]],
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
    ["apps/delidev/third-party-licenses.mjs", [planner, workspaceNode]],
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
  ]) {
    f.write(path);
    const head = f.commit();
    assert.equal(plan(f.cwd, base, head).changesets, true, path);
    base = head;
  }
});

test("pull requests run formatting even without formattable files", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: f.base,
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
    },
    f.cwd,
  );
  assert.match(
    readFileSync(output, "utf8"),
    /^format=true\nfixtures=false\nfixtureTests=\nchangesets=false\n/,
  );
});

test("VPS validation selects fixtures for provisioning inputs", async (t) => {
  for (const [path, selected] of [
    ["scripts/vps/provision.sh", true],
    ["scripts/vps/configure-docker-logs.sh", true],
    ["scripts/vps/start-caddy.sh", true],
    ["assets/image.svg", false],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
        format: false,
        fixtures: selected,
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
  }
});

test("only turbo.json files select Turbo configuration fixtures", (t) => {
  const f = fixture(t);
  f.write("apps/example/not-turbo.json");
  f.write("apps/example/turbo.json.example");
  f.write("apps/example/turbo.json/readme.txt");
  f.write("turbo.json/readme.txt");
  const result = plan(f.cwd, f.base, f.commit());
  assert.equal(result.fixtures, false);
});

test("only root and direct workspace package turbo.json select fixtures", async (t) => {
  // Turbo reads a package configuration only directly inside a workspace
  // package, so a `turbo.json` at any other depth is not a fixture input.
  for (const path of [
    "docs/turbo.json",
    "apps/foo/bar/turbo.json",
    "packages/x/src/turbo.json",
    "apps/turbo.json",
    "cmds/example/turbo.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.fixtures, false);
    });
  }
  // Only app packages select e2e suites, so a stray turbo.json elsewhere does
  // not.
  const f = fixture(t);
  f.write("docs/turbo.json");
  assert.equal(plan(f.cwd, f.base, f.commit()).e2e, false);
});

test("deleted and renamed turbo.json files select fixtures", (t) => {
  const f = fixture(t);
  f.write("packages/old-lib/turbo.json");
  f.write("apps/old-app/turbo.json");
  f.write("servers/old-server/turbo.json");
  const base = f.commit();
  f.git("rm", "--quiet", "packages/old-lib/turbo.json");
  // --no-renames reports a moved file as a deletion plus an addition.
  f.git("mv", "apps/old-app/turbo.json", "docs-only.txt");
  const result = plan(f.cwd, base, f.commit());
  assert.equal(result.fixtures, true);

  const g = fixture(t);
  g.write("servers/old-server/turbo.json");
  const renameBase = g.commit();
  g.write("servers/new-server/readme.txt", "kept\n");
  g.git("mv", "servers/old-server/turbo.json", "servers/new-server/turbo.json");
  assert.equal(plan(g.cwd, renameBase, g.commit()).fixtures, true);

  // A deleted turbo.json at an unsupported depth stays unselected.
  const h = fixture(t);
  h.write("packages/x/src/turbo.json");
  const deleteBase = h.commit();
  h.git("rm", "--quiet", "packages/x/src/turbo.json");
  assert.equal(plan(h.cwd, deleteBase, h.commit()).fixtures, false);
});

test("workspace package manifests select fixtures", async (t) => {
  for (const path of [
    "apps/accounts/package.json",
    "apps/delino-docs/package.json",
    "apps/delino-site/package.json",
    "servers/accounts-api/package.json",
    "packages/new-lib/package.json",
    "protos/delino/ownsand/package.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.fixtures, true);
    });
  }
});

test("deleted and renamed workspace manifests select fixtures", (t) => {
  const f = fixture(t);
  f.write("packages/old-lib/package.json");
  f.write("apps/old-app/package.json");
  const base = f.commit();
  f.git("rm", "--quiet", "packages/old-lib/package.json");
  // --no-renames reports a moved manifest as a deletion plus an addition.
  f.git("mv", "apps/old-app/package.json", "docs-only.txt");
  const result = plan(f.cwd, base, f.commit());
  assert.equal(result.fixtures, true);

  const g = fixture(t);
  g.write("apps/old-app/package.json");
  const renameBase = g.commit();
  g.write("apps/new-app/readme.txt", "kept\n");
  g.git("mv", "apps/old-app/package.json", "apps/new-app/package.json");
  assert.equal(plan(g.cwd, renameBase, g.commit()).fixtures, true);
});

test("only direct workspace package manifests select fixtures", (t) => {
  const f = fixture(t);
  f.write("apps/accounts/src/package.json");
  f.write("apps/accounts/src/index.css");
  f.write("apps/package.json");
  f.write("apps/accounts/package.json.example");
  f.write("cmds/example/package.json");
  f.write("docs/package.json");
  f.write("protos/delino/package.json");
  f.write("protos/delino/ownsand/v1/package.json");
  const result = plan(f.cwd, f.base, f.commit());
  assert.equal(result.fixtures, false);
});

// Writes a `github-release` package that declares an entitlements path and
// two license paths, one of them outside its package directory.
function writeReleasePackage(f, deploy = {}) {
  f.write(
    "cmds/ownsand-agent/package.json",
    JSON.stringify({
      name: "ownsand-agent",
      deploy: {
        target: "github-release",
        binary: "ownsand-agent",
        platforms: ["darwin-arm64"],
        entitlements: "./entitlements.plist",
        licenseFiles: ["LICENSE", "cmds/ownsand-agent/NOTICE"],
        ...deploy,
      },
    }),
  );
  f.write("cmds/ownsand-agent/entitlements.plist");
  f.write("cmds/ownsand-agent/NOTICE");
  f.write("cmds/ownsand-agent/assets/logo.png");
}

test("changes to declared release files select changesets", async (t) => {
  const cases = [
    [
      "a deleted entitlements file",
      (f) => f.git("rm", "--quiet", "cmds/ownsand-agent/entitlements.plist"),
    ],
    [
      "a changed entitlements file",
      (f) => f.write("cmds/ownsand-agent/entitlements.plist", "changed\n"),
    ],
    [
      "a renamed repository-relative license file",
      (f) =>
        f.git(
          "mv",
          "cmds/ownsand-agent/NOTICE",
          "cmds/ownsand-agent/NOTICE.txt",
        ),
    ],
    [
      "a deleted repository-root license file",
      (f) => f.git("rm", "--quiet", "LICENSE"),
    ],
    ["a changed license file", (f) => f.write("LICENSE", "changed\n")],
  ];
  for (const [name, change] of cases) {
    await t.test(name, (t) => {
      const f = fixture(t);
      writeReleasePackage(f);
      const base = f.commit();
      change(f);
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.changesets, true);
      assert.equal(result.fixtures, false);
    });
  }
});

test("failed manifest reads preserve other packages' release inputs", async (t) => {
  for (const manifestPath of [
    "apps/unrelated/package.json",
    "cmds/delino/package.json",
  ]) {
    for (const failingPath of [manifestPath, `${manifestPath}/placeholder`]) {
      await t.test(failingPath, (t) => {
        const f = fixture(t);
        writeReleasePackage(f, { licenseFiles: ["NOTICE"] });
        f.write("NOTICE");
        f.write(failingPath, "{ malformed");
        const base = f.commit();

        const entitlements = "cmds/ownsand-agent/entitlements.plist";
        assert.deepEqual(
          declaredReleaseInputs(f.cwd),
          new Set([entitlements, "NOTICE"]),
        );
        for (const path of [entitlements, "NOTICE"]) {
          for (const change of [
            () => f.write(path, "changed\n"),
            () => f.git("rm", "--quiet", path),
            () => f.git("mv", path, `${path}.moved`),
          ]) {
            change();
            const result = plan(f.cwd, base, f.commit());
            assert.equal(result.changesets, true, path);
            f.git("reset", "--hard", base);
          }
        }

        f.write("unrelated.plist");
        const unrelated = plan(f.cwd, base, f.commit());
        assert.equal(unrelated.changesets, false);

        if (failingPath === manifestPath) {
          f.git("reset", "--hard", base);
          f.write(manifestPath, "{ still malformed");
          assert.equal(plan(f.cwd, base, f.commit()).changesets, true);
        }
      });
    }
  }
});

test("entitlements symlink paths select changesets even after a link breaks", async (t) => {
  const dir = "cmds/ownsand-agent";
  const declared = `${dir}/entitlements.plist`;
  const configurations = [
    { name: "direct", entry: "files/real.plist" },
    {
      name: "file chain with an unrelated malformed manifest",
      malformedManifest: true,
      entry: "links/middle.plist",
      middle: "links/middle.plist",
      middleTarget: "../files/real.plist",
    },
    {
      name: "directory link",
      entry: "alias/real.plist",
      middle: "alias",
      middleTarget: "files",
      type: "dir",
    },
  ];
  for (const {
    name,
    entry,
    middle,
    middleTarget,
    type,
    malformedManifest,
  } of configurations) {
    await t.test(name, (t) => {
      const f = fixture(t);
      writeReleasePackage(f);
      const target = `${dir}/files/real.plist`;
      f.write(target);
      const middlePath = middle && `${dir}/${middle}`;
      if (malformedManifest) {
        f.write("apps/unrelated/package.json", "{ malformed");
      }
      rmSync(join(f.cwd, declared));
      try {
        if (middlePath) {
          mkdirSync(dirname(join(f.cwd, middlePath)), { recursive: true });
          symlinkSync(middleTarget, join(f.cwd, middlePath), type);
        }
        symlinkSync(entry, join(f.cwd, declared));
      } catch (error) {
        if (error?.code !== "EPERM") throw error;
        t.skip("cannot create a symlink on this system");
        return;
      }
      f.git("config", "core.symlinks", "true");
      const base = f.commit();
      const paths = [target, ...(middlePath ? [middlePath] : [])];
      for (const path of paths) {
        for (const change of [
          () => {
            rmSync(join(f.cwd, path));
            if (path === target) f.write(path, "changed\n");
            else symlinkSync("missing", join(f.cwd, path), type);
          },
          () => f.git("rm", "--quiet", path),
          () => f.git("mv", path, `${path}.moved`),
        ]) {
          change();
          const result = plan(f.cwd, base, f.commit());
          assert.equal(result.changesets, true, path);
          f.git("reset", "--hard", base);
        }
      }
    });
  }
});

test("a directory that an entitlements link needs selects changesets when it disappears", async (t) => {
  const dir = "cmds/ownsand-agent";
  const declared = `${dir}/entitlements.plist`;
  const directory = `${dir}/tmp-dir`;
  // `tmp-dir/../real.plist` resolves only while `tmp-dir` exists. A clean
  // checkout omits it after its last tracked file is deleted.
  const linkFixture = (t, files) => {
    const f = fixture(t);
    writeReleasePackage(f);
    f.write(
      `${dir}/real.plist`,
      '<?xml version="1.0" encoding="UTF-8"?>\n<plist version="1.0"><dict><key>com.apple.security.virtualization</key><true/></dict></plist>\n',
    );
    for (const file of files) f.write(`${directory}/${file}`);
    rmSync(join(f.cwd, declared));
    try {
      symlinkSync("tmp-dir/../real.plist", join(f.cwd, declared));
    } catch (error) {
      if (error?.code !== "EPERM") throw error;
      t.skip("cannot create a symlink on this system");
      return undefined;
    }
    f.git("config", "core.symlinks", "true");
    return f;
  };
  const deployCheck = (cwd) =>
    spawnSync(
      process.execPath,
      [
        join(dirname(fileURLToPath(import.meta.url)), "deploy-plan.mjs"),
        "--check",
        cwd,
      ],
      { encoding: "utf8" },
    );

  await t.test("deleting the last tracked file of the directory", (t) => {
    const f = linkFixture(t, ["presence.txt"]);
    if (!f) return;
    const base = f.commit();
    assert.equal(deployCheck(f.cwd).status, 0, deployCheck(f.cwd).stderr);
    f.git("rm", "--quiet", `${directory}/presence.txt`);
    const head = f.commit();
    assert.equal(existsSync(join(f.cwd, directory)), false);
    assert.deepEqual(declaredReleaseDirectories(f.cwd), new Set([directory]));
    const result = plan(f.cwd, base, head);
    assert.equal(result.changesets, true);
    const check = deployCheck(f.cwd);
    assert.notEqual(check.status, 0);
    assert.match(
      check.stderr,
      /ownsand-agent: cmds\/ownsand-agent\/entitlements\.plist does not exist/,
    );
  });

  await t.test("a second tracked file keeps the link resolving", (t) => {
    const f = linkFixture(t, ["presence.txt", "other.txt"]);
    if (!f) return;
    const base = f.commit();
    assert.deepEqual(declaredReleaseDirectories(f.cwd), new Set());
    f.git("rm", "--quiet", `${directory}/presence.txt`);
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.changesets, false);
    assert.equal(deployCheck(f.cwd).status, 0);
  });

  await t.test("a sibling with a similar name does not match", (t) => {
    const f = linkFixture(t, ["presence.txt"]);
    if (!f) return;
    f.commit();
    f.git("rm", "--quiet", `${directory}/presence.txt`);
    const base = f.commit();
    assert.equal(existsSync(join(f.cwd, directory)), false);
    assert.deepEqual(declaredReleaseDirectories(f.cwd), new Set([directory]));
    f.write(`${dir}/tmp-dir-other/x.txt`);
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.changesets, false);
  });
});

test("entitlements symlink discovery stops at cycles and repository escapes", (t) => {
  const f = fixture(t);
  writeReleasePackage(f, { licenseFiles: [] });
  const link = "cmds/ownsand-agent/entitlements.plist";
  const middle = "cmds/ownsand-agent/middle.plist";
  rmSync(join(f.cwd, link));
  try {
    symlinkSync("middle.plist", join(f.cwd, link));
    symlinkSync("entitlements.plist", join(f.cwd, middle));
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    t.skip("cannot create a symlink on this system");
    return;
  }
  assert.deepEqual(declaredReleaseInputs(f.cwd), new Set([link, middle]));

  rmSync(join(f.cwd, middle));
  symlinkSync("../../../outside.plist", join(f.cwd, middle));
  assert.deepEqual(declaredReleaseInputs(f.cwd), new Set([link, middle]));
});

test("license inputs include parent links and the physical license path", async (t) => {
  const f = fixture(t);
  const declared = "license-alias/NOTICE";
  const destination = "licenses/NOTICE";
  const intermediate = "license-directory";
  writeReleasePackage(f, { licenseFiles: [declared] });
  f.write(destination);
  try {
    symlinkSync(intermediate, join(f.cwd, "license-alias"), "dir");
    symlinkSync("licenses", join(f.cwd, intermediate), "dir");
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    t.skip("cannot create a symlink on this system");
    return;
  }
  f.git("config", "core.symlinks", "true");
  const base = f.commit();
  assert.deepEqual(
    declaredReleaseInputs(f.cwd),
    new Set([
      "cmds/ownsand-agent/entitlements.plist",
      declared,
      "license-alias",
      intermediate,
      destination,
    ]),
  );

  for (const [name, change] of [
    ["edit the physical license", () => f.write(destination, "updated\n")],
    ["delete the physical license", () => f.git("rm", "--quiet", destination)],
    ["rename the physical license", () => f.git("mv", destination, "NOTICE")],
    [
      "retarget the intermediate link",
      () => {
        rmSync(join(f.cwd, intermediate));
        symlinkSync("missing-licenses", join(f.cwd, intermediate), "dir");
      },
    ],
    [
      "remove the intermediate link",
      () => f.git("rm", "--quiet", intermediate),
    ],
    [
      "replace the intermediate link",
      () => {
        rmSync(join(f.cwd, intermediate));
        f.write(intermediate);
      },
    ],
  ]) {
    await t.test(name, () => {
      change();
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.changesets, true);
      f.git("reset", "--hard", base);
    });
  }

  await t.test("stop at a license leaf symlink", () => {
    f.git("mv", destination, "real-notice");
    mkdirSync(join(f.cwd, "licenses"), { recursive: true });
    symlinkSync("../real-notice", join(f.cwd, destination), "file");
    const leafBase = f.commit();
    const inputs = declaredReleaseInputs(f.cwd);
    assert.ok(inputs.has(destination));
    assert.equal(inputs.has("real-notice"), false);

    f.write("real-notice", "updated\n");
    const result = plan(f.cwd, leafBase, f.commit());
    assert.equal(result.changesets, false);
  });
});

test("release file selection ignores files that no release declares", async (t) => {
  await t.test("an unreferenced asset beside the declared files", (t) => {
    const f = fixture(t);
    writeReleasePackage(f);
    const base = f.commit();
    f.write("cmds/ownsand-agent/assets/logo.png", "changed\n");
    f.write("cmds/ownsand-agent/other.plist", "other\n");
    const result = plan(f.cwd, base, f.commit());
    assert.equal(result.changesets, false);
  });
  await t.test("a file that only a non-release package declares", (t) => {
    const f = fixture(t);
    writeReleasePackage(f, { target: "vps" });
    const base = f.commit();
    f.write("cmds/ownsand-agent/entitlements.plist", "changed\n");
    assert.equal(plan(f.cwd, base, f.commit()).changesets, false);
  });
  await t.test("an invalid declaration declares no path", (t) => {
    const f = fixture(t);
    writeReleasePackage(f, {
      entitlements: "../outside.plist",
      licenseFiles: ["../LICENSE", "/LICENSE", 7, ""],
    });
    f.write("outside.plist");
    const base = f.commit();
    f.write("LICENSE", "changed\n");
    f.write("outside.plist", "changed\n");
    assert.equal(plan(f.cwd, base, f.commit()).changesets, false);
  });
  await t.test("an unreadable manifest declares nothing", (t) => {
    const f = fixture(t);
    f.write("cmds/ownsand-agent/package.json", "{ not json");
    const base = f.commit();
    f.write("LICENSE", "changed\n");
    assert.equal(plan(f.cwd, base, f.commit()).changesets, false);
  });
});

test("the repository declares release files that exist and select changesets", (t) => {
  const inputs = declaredReleaseInputs(root);
  assert.ok(inputs.has("cmds/ownsand-agent/entitlements.plist"));
  for (const path of inputs) {
    assert.ok(existsSync(join(root, path)), `${path} must exist`);
  }
});

const WORKSPACE_TRAILING_SETTING = "onlyBuiltDependencies:\n  - esbuild\n";

function workspaceGlobRoots(manifest) {
  return workspaceEntries(manifest).roots;
}

function sortedWorkspaceRootsMatch(manifest) {
  const entries = workspaceEntries(manifest);
  assert.deepEqual([...workspaceRoots].sort(), entries.roots.sort());
  assert.deepEqual([...workspacePackageDirs].sort(), entries.dirs.sort());
}

function workspaceCrossCheckPackages(...extraLines) {
  return [
    WORKSPACE_PACKAGES_KEY,
    ...workspaceRoots.map((root) => `  - ${root}/*`),
    ...workspacePackageDirs.map((dir) => `  - ${dir}`),
    ...extraLines,
    "",
  ].join("\n");
}

test("workspace manifest roots match pnpm-workspace.yaml", () => {
  sortedWorkspaceRootsMatch(
    readFileSync(join(root, WORKSPACE_MANIFEST_NAME), "utf8"),
  );
});

test("workspace glob parser accepts quotes and trailing comments", () => {
  assert.deepEqual(
    workspaceGlobRoots(
      "packages:\n  - apps/*\n  - 'crates/*'\n  - \"tools/*\"\n  - libs/*  # note\n",
    ),
    ["apps", "crates", "tools", "libs"],
  );
});

test("workspace glob parser accepts nested roots", () => {
  assert.deepEqual(
    workspaceGlobRoots("packages:\n  - apps/*\n  - protos/delino/*\n"),
    ["apps", "protos/delino"],
  );
});

test("workspace glob parser fails closed on unsupported entries", async (t) => {
  for (const entry of [
    "packages/**",
    "'!excluded/*'",
    "./apps/*",
    "./cmds/a",
    "cmds/*/a",
    "protos/*/x/*",
    "protos/./x/*",
  ]) {
    await t.test(entry, () => {
      assert.throws(
        () => workspaceGlobRoots(`packages:\n  - apps/*\n  - ${entry}\n`),
        (error) =>
          error.message.includes(entry.replaceAll("'", "")) &&
          error.message.includes(WORKSPACE_MANIFEST_NAME),
      );
    });
  }
});

test("workspace glob parser reads only the packages block", () => {
  const packages = workspaceCrossCheckPackages();
  const manifest = `${packages}${WORKSPACE_TRAILING_SETTING}`;
  assert.deepEqual(workspaceEntries(manifest), workspaceEntries(packages));
  sortedWorkspaceRootsMatch(manifest);
});

test("workspace glob parser skips comment and blank lines inside the packages block", () => {
  assert.deepEqual(
    workspaceGlobRoots(
      "packages:\n  - apps/*\n# column-zero comment\n\n    # indented comment\n  - crates/*\nonlyBuiltDependencies:\n# trailing comment\n  - esbuild\n",
    ),
    ["apps", "crates"],
  );
});

test("workspace roots cross-check detects a root after a column-zero comment", () => {
  const packages = workspaceCrossCheckPackages(
    "# additional workspace roots",
    "  - crates/*",
  );
  assert.throws(
    () => sortedWorkspaceRootsMatch(`${packages}${WORKSPACE_TRAILING_SETTING}`),
    assert.AssertionError,
  );
});

test("workspace parser reads single package directories", () => {
  assert.deepEqual(
    workspaceEntries(
      "packages:\n  - apps/*\n  - cmds/delino\n  - 'cmds/ownsand-agent' # note\n",
    ),
    { roots: ["apps"], dirs: ["cmds/delino", "cmds/ownsand-agent"] },
  );
});

test("workspace cross-check detects an extra single package directory", () => {
  const packages = workspaceCrossCheckPackages("  - cmds/other");
  assert.throws(
    () => sortedWorkspaceRootsMatch(`${packages}${WORKSPACE_TRAILING_SETTING}`),
    assert.AssertionError,
  );
});

test("workspace cross-check accepts split roots and single package directories", () => {
  const inline = workspaceCrossCheckPackages();
  const split = inline
    .replace(
      "  - apps/*",
      "  - # root\n\n# column-zero comment\n    # indented comment\n    'apps/*' # note",
    )
    .replace("  - cmds/delino\n", '  -\n    "cmds/delino"\n');
  const manifest = `${split}${WORKSPACE_TRAILING_SETTING}`;
  assert.deepEqual(workspaceEntries(manifest), workspaceEntries(inline));
  sortedWorkspaceRootsMatch(manifest);
  sortedWorkspaceRootsMatch(manifest.replaceAll("\n", "\r\n"));
});

test("workspace cross-check detects extra split entries", () => {
  for (const entry of ["tools/*", "cmds/other"]) {
    const packages = workspaceCrossCheckPackages("  -", `    ${entry}`);
    assert.throws(
      () =>
        sortedWorkspaceRootsMatch(`${packages}${WORKSPACE_TRAILING_SETTING}`),
      assert.AssertionError,
    );
  }
});

test("workspace cross-check rejects unsupported split entries", () => {
  for (const entry of ["tools/**", "tools:", "-"]) {
    const packages = workspaceCrossCheckPackages("  -", `    ${entry}`);
    assert.throws(
      () =>
        sortedWorkspaceRootsMatch(`${packages}${WORKSPACE_TRAILING_SETTING}`),
      {
        message: `unsupported ${WORKSPACE_MANIFEST_NAME} workspace entry: ${entry}`,
      },
    );
  }
});

test("workspace cross-check rejects split entries without an indented scalar", () => {
  const packages = workspaceCrossCheckPackages("  -", "# no scalar", "");
  for (const following of ["", WORKSPACE_TRAILING_SETTING, "  - tools/*\n"]) {
    assert.throws(() => sortedWorkspaceRootsMatch(`${packages}${following}`), {
      message: /pnpm-workspace\.yaml:\d+ workspace entry has no scalar after -/,
    });
  }
});

test("release-only single workspace packages declare no package tasks", () => {
  // The planner treats only their manifests as workspace inputs, so a
  // package task there would not run when its Go source changes.
  for (const dir of releaseOnlyPackageDirs) {
    const manifest = JSON.parse(
      readFileSync(join(root, dir, "package.json"), "utf8"),
    );
    assert.equal(manifest.private, true, `${dir} must be private`);
    assert.equal(manifest.scripts, undefined, `${dir} must declare no scripts`);
  }
});

test("single workspace package manifests select workspace and fixture checks", (t) => {
  const f = fixture(t);
  f.write("cmds/ownsand-agent/package.json");
  let result = plan(f.cwd, f.base, f.commit());
  assert.equal(result.workspace, true);
  assert.equal(result.fixtures, true);
  f.write("cmds/ownsand-agent/main.go");
  const base = f.commit();
  f.write("cmds/ownsand-agent/main.go", "package main // changed\n");
  result = plan(f.cwd, base, f.commit());
  assert.equal(result.workspace, false);
});

test("sources of single workspace packages with tasks select workspace checks", async (t) => {
  for (const dir of workspacePackageDirs) {
    await t.test(dir, (t) => {
      const f = fixture(t);
      f.write(`${dir}/src/index.ts`);
      const selected =
        !releaseOnlyPackageDirs.includes(dir) || dir === "cmds/delino-gateway";
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.workspace, selected);
    });
  }
});

test("task single workspace packages declare tasks and select workspace checks", async (t) => {
  for (const dir of taskPackageDirs) {
    const manifest = JSON.parse(
      readFileSync(join(root, dir, "package.json"), "utf8"),
    );
    assert.equal(manifest.private, true, `${dir} must be private`);
    assert.ok(manifest.scripts?.test, `${dir} must declare a test script`);
    // The go-vet, go-test and go-platforms jobs check the Go source of the
    // root module. A `build` or `lint` script would repeat that work in the
    // workspace jobs, and a release build there has no consumer.
    for (const name of ["build", "lint"]) {
      assert.equal(
        manifest.scripts?.[name],
        undefined,
        `${dir} must not declare a ${name} script`,
      );
    }
    assert.ok(!releaseOnlyPackageDirs.includes(dir));
  }
  // Embedded assets and schemas select the Go checks as well as workspace tests.
  for (const path of [
    "cmds/delino-gateway/main.go",
    "oss-servers/gateway/catalog/providers.csv",
    "protos/delino/gateway/v1/hybrid_pb.ts",
    "internal/atomicfile/atomicfile.go",
    "internal/logto/logto.go",
    "protos/delino/gateway/v1/management.proto",
    "cmds/sandcrew-bridge/main.go",
    "cmds/sandcrew-bridge/internal/pins/pins.json",
    "cmds/sandcrew-bridge/internal/pins/npm/openai-codex/package-lock.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const base = f.commit();
      f.write(path, "changed\n");
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.workspace, true);
      assert.equal(result.go, true);
    });
  }
});

test("Gateway console files select the Go checks only when a Go job reads them", async (t) => {
  for (const [path, go] of [
    ["apps/gateway/console.go", true],
    ["apps/gateway/package.json", true],
    ["apps/gateway/src/main.tsx", false],
    ["apps/gateway/rsbuild.config.ts", false],
    ["apps/gateway/public/icon.svg", false],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const base = f.commit();
      f.write(path, "changed\n");
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.go, go);
      assert.equal(result.workspace, true);
      assert.equal(result.e2e, true);
    });
  }
  const tracked = (...patterns) =>
    execFileSync("git", ["ls-files", "-z", "--", ...patterns], {
      cwd: root,
      encoding: "utf8",
    })
      .split("\0")
      .filter(Boolean)
      .map((file) => [file, readFileSync(join(root, file), "utf8")]);
  // A Go job that reads a console file must select it, and an untagged
  // `go:embed` would make every Go job read one.
  await t.test("files that Go tests name", () => {
    for (const [, source] of tracked("*_test.go"))
      for (const [, path] of source.matchAll(
        /"(?:\.\.\/)+(apps\/gateway\/[^"]+)"/g,
      ))
        assert.ok(isGoInput(path), path);
  });
  await t.test("embedded files need the gateway_console tag", () => {
    for (const [file, source] of tracked("apps/gateway/*.go"))
      if (/^\/\/go:embed /m.test(source))
        assert.match(source, /^\/\/go:build gateway_console$/m, file);
  });
});

test("workspace glob parser rejects an empty packages block", () => {
  assert.throws(() => workspaceGlobRoots("packages:\n"));
});

test("workspace roots cross-check detects extra roots in any spelling", async (t) => {
  for (const entry of [
    "crates/*",
    "'crates/*'",
    '"crates/*"',
    "crates/*  # note",
  ]) {
    await t.test(entry, () => {
      const packages = workspaceCrossCheckPackages(`  - ${entry}`);
      assert.throws(
        () =>
          sortedWorkspaceRootsMatch(`${packages}${WORKSPACE_TRAILING_SETTING}`),
        assert.AssertionError,
      );
    });
  }
});

test("Go sources, module files, protobuf inputs and OwnSand end-to-end inputs select Go checks", async (t) => {
  for (const path of [
    "servers/example/main.go",
    "servers/example/go.mod",
    "cmds/example/go.sum",
    "go.mod",
    "protos/delino/example/v1/example.proto",
    "protos/buf.yaml",
    "protos/buf.gen.yaml",
    "protos/buf.lock",
    "protos/production-v1-removals.txt",
    "scripts/protos.sh",
    "scripts/ci/empty-comparison.mjs",
    "protos/delino/ownsand/buf.gen.yaml",
    "protos/delino/ownsand/package.json",
    "protos/delino/ownsand/tsconfig.json",
    "protos/delino/ownsand/tsconfig.build.json",
    "protos/delino/ownsand/v1/common_pb.ts",
    "packages/ownsand-sdk/package.json",
    "packages/ownsand-sdk/src/client.ts",
    "packages/ownsand-sdk/src/e2e.test.ts",
    "packages/ownsand-sdk/rstest.config.ts",
    "packages/ownsand-sdk/tsconfig.json",
    "protos/delino/accounts/buf.gen.yaml",
    "protos/delino/accounts/package.json",
    "protos/delino/accounts/v1/credit_pb.ts",
    ".github/workflows/ci-go.yml",
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "servers/ownsand-api/internal/db/migrations/0001_initial.sql",
    "servers/accounts-api/internal/db/migrations/00001_billing_accounts.sql",
    "servers/gateway-api/internal/db/migrations/00001_hybrid.sql",
    "servers/sandcrew-api/internal/db/migrations/00001_initial.sql",
    "servers/sandrun-api/internal/db/migrations/00001_core.sql",
    "servers/ownsand-api/Dockerfile",
    "go/ownsand/relaybinding/testdata/request-digest-vectors.json",
    "servers/ownsand-api/scripts/dev.mjs",
    ".golangci.yml",
    "cmds/ownsand-agent/images/linux/build-rootfs.sh",
    "cmds/ownsand-agent/images/linux/fetch-kernel-source.sh",
    "cmds/ownsand-agent/images/linux/fetch-kernel.sh",
    "cmds/ownsand-agent/images/linux/build-kernel.sh",
    "cmds/ownsand-agent/images/linux/build-image.sh",
    "cmds/ownsand-agent/images/linux/release-check.sh",
    "cmds/ownsand-agent/images/linux/release-upload.sh",
    "cmds/ownsand-agent/images/linux/.gitattributes",
    "cmds/ownsand-agent/package.json",
    "cmds/ownsand-agent/entitlements.plist",
    "servers/sandflow-api/internal/sje/runtime.ts",
    "servers/lino-api/internal/share/assets/sw.js",
    "cmds/ownsand-agent/packaging/macos/postinstall",
    "go/example/testdata/case.golden",
    "cmds/example/internal/testdata/input.json",
    "internal/example/testdata/input.txt",
    "servers/example/testdata/fixture.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).go, true);
    });
  }
  const f = fixture(t);
  f.write("servers/example/README.md");
  f.write("servers/example/go.mod.example");
  f.write("protos/AGENTS.md");
  f.write("protos/delino/ownsand/README.md");
  f.write("protos/delino/ownsand/v1/notes_pb.md");
  f.write("apps/accounts/package.json");
  f.write("docs/buf.yaml");
  f.write("packages/ownsand-sdk-example/src/client.ts");
  f.write("packages/delino-ui/package.json");
  f.write("apps/accounts/src/App.tsx");
  f.write("rstest.config.ts");
  f.write("servers/ownsand-api/README.md");
  // Only the ownsand-api launcher is a Go input: its test runs against a
  // Go-built server. The launcher test and the accounts-api launcher are not.
  f.write("servers/ownsand-api/scripts/dev.test.mjs");
  f.write("servers/accounts-api/scripts/dev.mjs");
  // The image scripts that a Go test runs are Go inputs; the kernel
  // configuration, which no Go test reads, and the builder of another image
  // directory are not.
  f.write("cmds/ownsand-agent/images/linux/kernel.config");
  f.write("cmds/ownsand-agent/images/linux/release-build.sh");
  f.write("cmds/ownsand-agent/images/linux/release-userland.sh");
  f.write("cmds/ownsand-agent/packaging/macos/uninstall");
  f.write("cmds/ownsand-agent/images/other/build-rootfs.sh");
  f.write("cmds/ownsand-agent/images/other/fetch-kernel-source.sh");
  f.write("cmds/ownsand-agent/images/other/.gitattributes");
  f.write(".github/workflows/deploy.yml");
  f.write("docs/testdata/example.json");
  f.write("go/example/mytestdata/example.json");
  f.write("go/example/testdata.json");
  // Only the root golangci-lint configuration is read.
  f.write("servers/example/.golangci.yml");
  assert.equal(plan(f.cwd, f.base, f.commit()).go, false);
});

for (const path of [
  "servers/ownsand-api/scripts/dev.mjs",
  // The launchers import them.
  "servers/internal/devlauncher/coordinator.mjs",
  "servers/internal/devlauncher/env.mjs",
  "servers/internal/devlauncher/group.mjs",
  "servers/internal/devlauncher/launcher.mjs",
  "servers/internal/devlauncher/phase-supervisor.mjs",
  "servers/internal/devlauncher/supervised-launcher.mjs",
  // The launcher tests import them.
  "servers/internal/devlauncher/common-test-fixtures.mjs",
  "servers/internal/devlauncher/launcher-test-fixtures.mjs",
  "servers/internal/devlauncher/supervised-launcher-test-fixtures.mjs",
]) {
  test(`${path} selects the Go checks and the workspace jobs`, (t) => {
    const f = fixture(t);
    f.write(path);
    const selected = plan(f.cwd, f.base, f.commit());
    assert.equal(selected.go, true);
    assert.equal(selected.workspace, true);
    assert.equal(selected.e2e, false);
  });
}

for (const [path, selectsLauncherChecks] of [
  ["scripts/ci/workspace-node.mjs", true],
  ["scripts/ci/deploy-signing-budget.test.mjs", false],
]) {
  test(`affected checks for ${path}`, (t) => {
    const f = fixture(t);
    f.write(path);
    const selected = plan(f.cwd, f.base, f.commit());
    assert.equal(selected.go, selectsLauncherChecks);
    assert.equal(selected.workspace, selectsLauncherChecks);
    assert.equal(selected.fixtures, true);
  });
}

test("the image scripts that Go tests run select the Go checks", () => {
  const directory = "cmds/ownsand-agent/images/linux";
  const names = readdirSync(join(root, directory));
  const sources = names
    .filter((name) => name.endsWith("_test.go"))
    .map((name) => readFileSync(join(root, directory, name), "utf8"))
    .join("\n");
  const run = names.filter(
    (name) => name.endsWith(".sh") && sources.includes(`"${name}"`),
  );
  assert.ok(run.includes("release-check.sh"));
  for (const name of run)
    assert.equal(isGoInput(`${directory}/${name}`), true, name);
});

for (const script of [
  "build-image.sh",
  "build-kernel.sh",
  "build-rootfs.sh",
  "build-worker.sh",
  "fetch-kernel-source.sh",
  "fetch-kernel.sh",
  "release-check.sh",
  "release-upload.sh",
]) {
  test(`the image script ${script} selects only the Go checks`, (t) => {
    const f = fixture(t);
    f.write(`cmds/ownsand-agent/images/linux/${script}`);
    const selected = plan(f.cwd, f.base, f.commit());
    assert.equal(selected.go, true);
    assert.equal(selected.workspace, false);
    assert.equal(selected.rust, false);
    assert.equal(selected.e2e, false);
    assert.equal(selected.workflows, false);
    assert.equal(selected.fixtures, false);
    assert.equal(selected.format, false);
  });
}

for (const operation of ["edit", "delete"]) {
  test(`the image line-ending attributes select only the Go checks on ${operation}`, (t) => {
    const path = "cmds/ownsand-agent/images/linux/.gitattributes";
    const f = fixture(t);
    f.write(path, "* text eol=lf\n");
    const base = f.commit();
    if (operation === "delete") {
      f.git("rm", "--quiet", path);
    } else {
      f.write(path, "* text eol=crlf\n");
    }
    const head = f.commit();
    const selected = plan(f.cwd, base, head);
    assert.equal(selected.go, true);
    assert.equal(selected.workspace, false);
    assert.equal(selected.rust, false);
    assert.equal(selected.e2e, false);
    assert.equal(selected.workflows, false);
    assert.equal(selected.fixtures, false);
    assert.equal(selected.format, false);
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    for (const [event, ref] of [
      ["pull_request", "refs/pull/1/merge"],
      ["workflow_dispatch", MAIN_REF],
    ]) {
      const output = join(f.cwd, `output-${event}`);
      main(
        {
          CI_BASE: base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
          GITHUB_EVENT_NAME: event,
          GITHUB_REF: ref,
        },
        f.cwd,
      );
      const outputs = readFileSync(output, "utf8").split("\n");
      assert.ok(outputs.includes("go=true"), event);
      assert.ok(outputs.includes("goPlatforms=true"), event);
      assert.ok(outputs.includes("workspace=false"), event);
    }
  });
}

test("the device agent package manifest selects the Go checks with the workspace and fixtures", (t) => {
  const f = fixture(t);
  f.write("cmds/ownsand-agent/package.json");
  const selected = plan(f.cwd, f.base, f.commit());
  assert.equal(selected.go, true);
  assert.equal(selected.workspace, true);
  assert.equal(selected.fixtures, true);
  assert.equal(selected.e2e, false);
});

test("the kernel configuration selects no check", (t) => {
  const f = fixture(t);
  f.write("cmds/ownsand-agent/images/linux/kernel.config");
  const selected = plan(f.cwd, f.base, f.commit());
  assert.equal(selected.go, false);
  assert.equal(selected.workspace, false);
  assert.equal(selected.fixtures, false);
});

test("The relay request digest vectors select Go checks and workspace jobs", (t) => {
  const f = fixture(t);
  f.write("go/ownsand/relaybinding/testdata/request-digest-vectors.json");
  const result = plan(f.cwd, f.base, f.commit());
  assert.equal(result.go, true);
  assert.equal(result.workspace, true);
  assert.equal(result.rust, false);
  assert.equal(result.workflows, false);
});

test("Other Go testdata selects Go checks but not workspace jobs", (t) => {
  const f = fixture(t);
  f.write("go/example/testdata/case.golden");
  const result = plan(f.cwd, f.base, f.commit());
  assert.equal(result.go, true);
  assert.equal(result.workspace, false);
});

test("Rust sources, Cargo files, toolchain files and Tauri crates select Rust checks", async (t) => {
  for (const path of [
    "apps/example/src-tauri/src/lib.rs",
    "apps/example/src-tauri/tauri.conf.json",
    "apps/example/src-tauri/capabilities/default.json",
    "apps/example/src-tauri/Cargo.toml",
    "crates/tauri-plugin-example/permissions/default.toml",
    "crates/example/src/lib.rs",
    "crates/example/build.rs",
    "Cargo.toml",
    "Cargo.lock",
    "rust-toolchain",
    ".github/workflows/ci-rust.yml",
    "servers/sandflow-api/internal/sje/runtime.ts",
    "servers/sandflow-api/worker/src/manager.txt",
    "servers/sandflow-api/worker/testdata/continuation.txt",
    "protos/delino/ownsand/v1/relay.proto",
    "protos/delino/sandflow/v1/sandflow.proto",
    "protos/delino/accounts/v1/organization.proto",
    "protos/delino/sandrun/v1/dev_session.proto",
    "protos/delino/sandcrew/v1/bridge.proto",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).rust, true);
    });
  }
  const f = fixture(t);
  f.write("apps/example/src/App.tsx");
  f.write("apps/example/src-tauri.md");
  f.write("crates/example/README.md");
  f.write("docs/Cargo.toml.example");
  f.write("crates/rust-toolchain.md");
  assert.equal(plan(f.cwd, f.base, f.commit()).rust, false);
});

test("the Rust formatter configuration does not select the Rust build jobs", (t) => {
  const f = fixture(t);
  f.write(".rustfmt.toml");
  const head = f.commit();
  assert.equal(isRustInput(".rustfmt.toml"), false);
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  const published = readFileSync(output, "utf8");
  assert.ok(published.includes("\nrust=false\n"), published);
  assert.ok(published.includes("\nrustPlatforms=false\n"), published);
  // Rust formatting is owned by the static job, which runs for every event.
  const staticWorkflow = readFileSync(
    join(root, ".github/workflows/ci-static.yml"),
    "utf8",
  );
  assert.match(staticWorkflow, /^  rust-fmt:/m);
  assert.match(staticWorkflow, /cargo fmt --all --check/);
  assert.match(
    readFileSync(join(root, ".github/workflows/CI.yml"), "utf8"),
    /^  static:\n    uses: \.\/\.github\/workflows\/ci-static\.yml/m,
  );
});

test("the schemas that the SandFlow worker compiles select Rust checks", () => {
  const build = readFileSync(
    join(root, "servers/sandflow-api/worker/build.rs"),
    "utf8",
  );
  const schemas = new Set(
    [...build.matchAll(/"(delino\/[^"]+\.proto)"/g)].map((match) => match[1]),
  );
  assert.notEqual(schemas.size, 0);
  // A Set iterator also visits the imports that the loop adds.
  for (const schema of schemas) {
    const path = `protos/${schema}`;
    assert.equal(isRustInput(path), true, path);
    for (const match of readFileSync(join(root, path), "utf8").matchAll(
      /^import "(delino\/[^"]+\.proto)";/gm,
    ))
      schemas.add(match[1]);
  }
});

test("deleted Rust files still select Rust checks", (t) => {
  const f = fixture(t);
  f.write("crates/example/src/old.rs");
  const base = f.commit();
  f.git("rm", "--quiet", "crates/example/src/old.rs");
  assert.equal(plan(f.cwd, base, f.commit()).rust, true);
});

test("app paths and shared workspace inputs select e2e suites", async (t) => {
  for (const path of [
    "apps/accounts/src/App.tsx",
    "apps/delino-docs/docs/guide/introduction.md",
    "apps/delino-site/e2e.config.ts",
    "packages/delino-auth/src/index.ts",
    "packages/delino-ui/src/dialog.tsx",
    "packages/delino-ui/package.json",
    "protos/delino/ownsand/v1/common_pb.ts",
    "protos/delino/ownsand/package.json",
    "protos/delino/accounts/v1/credit_pb.ts",
    "protos/delino/accounts/package.json",
    ".github/workflows/ci-e2e.yml",
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "turbo.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).e2e, true);
    });
  }
  const f = fixture(t);
  f.write("apps/AGENTS.md");
  f.write("docs/apps-delino-site-foundation.md");
  f.write("patches/README.md");
  f.write("servers/accounts-api/main.go");
  // The OwnSand SDK is not a dependency of an app, and a sibling directory
  // that only shares a package prefix is not the shared UI package.
  f.write("packages/ownsand-sdk/src/client.ts");
  f.write("packages/delino-ui-example/src/button.tsx");
  f.write("protos/delino/example/v1/example_pb.ts");
  f.write("protos/buf.yaml");
  assert.equal(plan(f.cwd, f.base, f.commit()).e2e, false);
});

test("console, control plane and agent paths select the real API suite", () => {
  for (const path of [
    "apps/console/products/ownsand/src/App.tsx",
    "apps/console/products/ownsand/e2e-api/console.e2e.ts",
    "packages/delino-ui/src/dialog.tsx",
    "protos/delino/ownsand/v1/common_pb.ts",
    "servers/ownsand-api/internal/api/sandboxes.go",
    "servers/ownsand-api/internal/db/migrations/00001_init.sql",
    "servers/internal/weborigin/weborigin.go",
    "cmds/ownsand-agent/main.go",
    "cmds/ownsand-guest/guest/exec.go",
    "go/ownsand/client.go",
    "go/uuidv7/uuidv7.go",
    "go/byoa/agent/find.go",
    "apps/accounts/e2e-api.config.ts",
    "apps/console/products/sandrun/src/App.tsx",
    "apps/console/products/sandcrew/e2e-api/organizations.e2e.ts",
    "scripts/dev/e2e-api/run.ts",
    "servers/sandrun-api/internal/api/work.go",
    "protos/delino/sandrun/v1/work.pb.go",
    "internal/procgroup/procgroup.go",
    ".github/workflows/ci-e2e.yml",
    "go.mod",
    "pnpm-lock.yaml",
    "patches/example.patch",
  ]) {
    assert.equal(isE2eApiInput(path), true, path);
  }
  for (const path of [
    "cmds/delino/main.go",
    "go/sandrun/client.go",
    "cmds/ownsandbox/main.go",
    "docs/project-ownsand.md",
    "patches/README.md",
  ]) {
    assert.equal(isE2eApiInput(path), false, path);
  }
});

test("the real API suites cover all console dependencies", () => {
  const packages = readWorkspacePackages(root);
  const directories = new Set(["apps/accounts", "apps/console"]);
  for (const directory of directories) {
    const { manifest } = packages.find(({ dir }) => dir === directory);
    assert.ok(isE2eApiInput(`${directory}/package.json`), directory);
    for (const [name, spec] of Object.entries(manifest.dependencies ?? {})) {
      if (!spec.startsWith("workspace:")) continue;
      const dependency = packages.find((entry) => entry.manifest.name === name);
      directories.add(dependency.dir);
    }
  }
});

// The repository directories of the Go packages that `entries` and their
// imports use. The scan reads the source text, so it also follows the imports
// of files for other platforms and needs no Go toolchain.
function goImportClosure(entries, { testsOfEntries = false } = {}) {
  const directories = new Set(entries);
  for (const directory of directories) {
    for (const name of readdirSync(join(root, directory))) {
      if (!name.endsWith(".go")) continue;
      if (
        name.endsWith("_test.go") &&
        !(testsOfEntries && entries.includes(directory))
      )
        continue;
      const source = readFileSync(join(root, directory, name), "utf8");
      for (const [, imported] of source.matchAll(
        /^(?:import)?\s*(?:[\w.]+\s+)?"github\.com\/delinoio\/mono\/([^"]+)"$/gm,
      ))
        directories.add(imported);
    }
  }
  return [...directories];
}

test("the workspace selection covers the Go packages that its jobs read", () => {
  // `workspace-servers` builds the command of each server package and
  // cross-compiles the SandCrew bridge, and the Gateway dependency test of
  // `workspace-packages` lists the imports of the `delino` Gateway CLI.
  const commands = [
    "cmds/sandcrew-bridge",
    "cmds/delino-gateway",
    ...readWorkspacePackages(root)
      .filter(({ dir }) => dir.startsWith("servers/"))
      .map(({ dir }) => `${dir}/cmd/${posix.basename(dir)}`),
  ];
  const directories = goImportClosure(commands);
  for (const directory of directories)
    assert.ok(isWorkspaceInput(`${directory}/example.go`), directory);
  for (const directory of workspaceGoDependencies)
    assert.ok(directories.includes(directory), `${directory} is not imported`);
  for (const path of [
    "go/uuidv7/uuidv7_test.go",
    "go/byoa/claude/claude.go",
    "go/sandrun/sandruntest/server.go",
    "cmds/ownsand-agent/main.go",
  ])
    assert.equal(isWorkspaceInput(path), false, path);
});

test("the SandFlow worker test selection covers the Go inputs of those tests", () => {
  const rustWorkflow = readFileSync(
    join(root, ".github/workflows/ci-rust.yml"),
    "utf8",
  );
  assert.match(
    rustWorkflow,
    /SANDFLOW_TEST_WORKER=.* go test -count=1 \.\/servers\/sandflow-api\/\.\.\./,
  );
  const server = "servers/sandflow-api";
  const entries = readdirSync(join(root, server), { recursive: true })
    .map((name) => posix.join(server, name))
    .filter((path) => path.endsWith(".go"))
    .map((path) => posix.dirname(path));
  assert.ok(entries.includes(`${server}/internal/api`));
  const directories = goImportClosure([...new Set(entries)], {
    testsOfEntries: true,
  });
  for (const directory of directories)
    assert.ok(isSandflowWorkerTestInput(`${directory}/example.go`), directory);
});

test("SandFlow worker Go inputs select the Linux Rust jobs only", async (t) => {
  for (const [path, selected] of [
    ["servers/sandflow-api/cmd/sandflow-api/main.go", true],
    ["servers/sandflow-api/internal/api/worker_integration_test.go", true],
    ["servers/sandflow-api/internal/db/migrations/00003_example.sql", true],
    ["servers/internal/productaccess/client.go", true],
    ["protos/delino/sandflow/v1/sandflow.pb.go", true],
    ["protos/delino/ownsand/v1/relay.pb.go", true],
    ["go/ownsand/relaybinding/request.go", true],
    ["go/sandrun/client.go", true],
    ["internal/redaction/redaction.go", true],
    ["go.mod", true],
    ["go.sum", true],
    ["servers/sandflow-api/Dockerfile", false],
    ["servers/sandrun-api/internal/api/service.go", false],
    ["go/ownsand/client.go", false],
    ["cmds/delino/main.go", false],
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const head = f.commit();
      const output = join(f.cwd, "outputs");
      t.mock.method(console, "log", () => {});
      main(
        {
          CI_BASE: f.base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
          GITHUB_EVENT_NAME: "pull_request",
          GITHUB_REF: "refs/pull/1/merge",
        },
        f.cwd,
      );
      t.mock.restoreAll();
      const outputs = readFileSync(output, "utf8");
      assert.ok(outputs.includes(`\nrust=${selected}\n`), outputs);
      assert.ok(outputs.includes("\nrustPlatforms=false\n"), outputs);
      assert.ok(!outputs.includes("sandflowWorker"), outputs);
    });
  }
});

test("the real API suite selection covers the Go packages that it builds", () => {
  const commands = [
    "servers/accounts-api/cmd/accounts-api",
    "servers/ownsand-api/cmd/ownsand-api",
    "servers/sandrun-api/cmd/sandrun-api",
    "servers/sandcrew-api/cmd/sandcrew-api",
    "servers/ownsand-api/e2e/fixtures/accounts",
    "servers/sandcrew-api/e2e/fixtures/sandrun",
    "servers/internal/dbfixture/cmd/e2e-db",
    "cmds/ownsand-agent",
    "cmds/ownsand-guest",
  ];
  const directories = goImportClosure(commands);
  for (const directory of directories)
    assert.ok(isE2eApiInput(`${directory}/example.go`), directory);
});

// The directories of the workspace packages that one manifest names with
// `workspace:` in the given dependency fields.
function workspaceDependencyDirs(packages, dir, manifest, fields) {
  const packageDirs = new Map(
    packages.map(({ dir, manifest }) => [manifest.name, dir]),
  );
  const workspaceDirs = new Set(packages.map(({ dir }) => dir));
  const targets = [];
  for (const field of fields) {
    for (const [key, spec] of Object.entries(manifest[field] ?? {})) {
      if (typeof spec !== "string" || !spec.startsWith("workspace:")) continue;
      const target = spec.slice("workspace:".length);
      if (target.startsWith("./") || target.startsWith("../")) {
        const targetDir = posix.join(dir, target).replace(/\/+$/, "");
        assert.ok(
          workspaceDirs.has(targetDir),
          `${targetDir} is not a workspace package`,
        );
        targets.push(targetDir);
        continue;
      }
      const name = namedWorkspaceAlias(target) ?? key;
      assert.ok(packageDirs.has(name), `${name} is not a workspace package`);
      targets.push(packageDirs.get(name));
    }
  }
  return targets;
}

function assertE2eWorkspacePackages(packages, plannerPackages) {
  const manifests = new Map(
    packages.map(({ dir, manifest }) => [dir, manifest]),
  );
  const expected = new Set();
  // The apps, followed by each workspace package that they reach.
  const pending = packages.filter(({ dir }) => dir.startsWith("apps/"));
  const visited = new Set(pending.map(({ dir }) => dir));
  for (const { dir, manifest } of pending) {
    for (const targetDir of workspaceDependencyDirs(packages, dir, manifest, [
      "dependencies",
      "devDependencies",
    ])) {
      expected.add(`${targetDir}/`);
      if (visited.has(targetDir)) continue;
      visited.add(targetDir);
      pending.push({ dir: targetDir, manifest: manifests.get(targetDir) });
    }
  }
  assert.deepEqual([...plannerPackages].sort(), [...expected].sort());
}

test("the e2e workspace packages equal the workspace dependencies of the apps", () => {
  // The planner lists these paths so it can run without installed dependencies.
  assertE2eWorkspacePackages(readWorkspacePackages(root), e2eWorkspacePackages);
});

test("the apps outside the e2e selection have no suite and no dependent", () => {
  const packages = readWorkspacePackages(root);
  // The root manifest is not a workspace package but can depend on one.
  const dependents = [
    ...packages,
    {
      dir: ".",
      manifest: JSON.parse(readFileSync(join(root, "package.json"), "utf8")),
    },
  ];
  for (const app of e2eExcludedApps) {
    const appDir = app.replace(/\/$/, "");
    const excluded = packages.find(({ dir }) => dir === appDir);
    assert.ok(excluded, `${appDir} is not a workspace package`);
    // A browser suite reads the app, so it has to select the browser jobs.
    assert.deepEqual(
      Object.keys(excluded.manifest.scripts ?? {}).filter((script) =>
        script.startsWith("test:e2e"),
      ),
      [],
      `${appDir} has a browser suite: remove it from e2eExcludedApps`,
    );
    // A dependent can render the app in its own browser suite.
    for (const { dir, manifest } of dependents) {
      const targets = workspaceDependencyDirs(packages, dir, manifest, [
        "dependencies",
        "devDependencies",
        "optionalDependencies",
        "peerDependencies",
      ]);
      assert.ok(
        !targets.includes(appDir),
        `${dir} depends on ${appDir}: remove it from e2eExcludedApps`,
      );
    }
  }
});

test("native app sources do not select the e2e suites", () => {
  for (const path of [
    "apps/delidev/src/App.tsx",
    "apps/delidev/src-tauri/src/main.rs",
    "apps/delidev/third-party-licenses.mjs",
    "apps/lino/src/App.tsx",
    "apps/lino/src-tauri/tauri.conf.json",
    "apps/lino/nested/package.json",
  ]) {
    assert.equal(isE2eInput(path), false, path);
  }
  for (const path of [
    "apps/delidev/package.json",
    "apps/delidev/turbo.json",
    "apps/lino/package.json",
    "apps/lino/turbo.jsonc",
    "apps/accounts/src/App.tsx",
    // An app that is not listed selects the suites, so a new one is not missed.
    "apps/example/src/App.tsx",
  ]) {
    assert.equal(isE2eInput(path), true, path);
  }
});

test("the e2e workspace comparison follows transitive dependencies", () => {
  const packages = [
    {
      dir: "apps/example",
      manifest: { name: "app", dependencies: { ui: "workspace:*" } },
    },
    {
      dir: "packages/ui",
      manifest: { name: "ui", dependencies: { protocol: "workspace:*" } },
    },
    { dir: "protos/delino/protocol", manifest: { name: "protocol" } },
  ];
  assertE2eWorkspacePackages(packages, [
    "packages/ui/",
    "protos/delino/protocol/",
  ]);
  assert.throws(() => assertE2eWorkspacePackages(packages, ["packages/ui/"]), {
    name: "AssertionError",
  });
});

test("workspace discovery skips the directories that pnpm ignores", (t) => {
  const repoRoot = mkdtempSync(join(tmpdir(), "ci-plan-discovery-"));
  t.after(() => rmSync(repoRoot, { recursive: true, force: true }));
  const writeManifest = (dir, content) => {
    mkdirSync(join(repoRoot, dir), { recursive: true });
    writeFileSync(join(repoRoot, dir, "package.json"), content);
  };
  writeManifest("packages/ok", JSON.stringify({ name: "ok" }));
  // pnpm ignores these children, so they contribute nothing and an invalid
  // manifest in them cannot make discovery throw.
  writeManifest("packages/node_modules", JSON.stringify({ name: "ignored" }));
  writeManifest("packages/bower_components", "{ not json");
  writeManifest("apps/node_modules", "{ not json");

  assert.deepEqual(
    readWorkspacePackages(repoRoot).map(({ dir }) => dir),
    ["packages/ok"],
  );
});

test("the e2e workspace alias comparison uses target directories", () => {
  const app = {
    name: "app",
    dependencies: {
      "ui-compat": "workspace:delino-ui@*",
      "runtime-tools": "workspace:*",
      "relative-runtime": "workspace:../../packages/relative-runtime-tools",
      "registry-package": "npm:other-package@1.0.0",
    },
    devDependencies: {
      "accounts-client": "workspace:@delino/accounts-protos@^",
      "test-tools": "workspace:^",
      "relative-testing": "workspace:./../../packages/relative-test-tools/",
      "registry-range": "^1.0.0",
    },
  };
  const packages = [
    { dir: "apps/example", manifest: app },
    { dir: "packages/delino-ui", manifest: { name: "delino-ui" } },
    { dir: "packages/runtime", manifest: { name: "runtime-tools" } },
    { dir: "packages/testing", manifest: { name: "test-tools" } },
    {
      dir: "packages/relative-runtime-tools",
      manifest: { name: "relative-runtime-tools" },
    },
    {
      dir: "packages/relative-test-tools",
      manifest: { name: "relative-test-tools" },
    },
    {
      dir: "protos/delino/accounts",
      manifest: { name: "@delino/accounts-protos" },
    },
  ];
  const plannerPackages = [
    "packages/delino-ui/",
    "packages/relative-runtime-tools/",
    "packages/relative-test-tools/",
    "packages/runtime/",
    "packages/testing/",
    "protos/delino/accounts/",
  ];
  assertE2eWorkspacePackages(packages, plannerPackages);

  assert.throws(
    () => assertE2eWorkspacePackages(packages.slice(0, -1), plannerPackages),
    /@delino\/accounts-protos is not a workspace package/,
  );
  assert.throws(
    () =>
      assertE2eWorkspacePackages(
        packages.filter(({ dir }) => dir !== "packages/relative-test-tools"),
        plannerPackages,
      ),
    /packages\/relative-test-tools is not a workspace package/,
  );
  assert.throws(
    () =>
      assertE2eWorkspacePackages(
        packages,
        plannerPackages.filter(
          (dir) => dir !== "packages/relative-runtime-tools/",
        ),
      ),
    { name: "AssertionError", expected: plannerPackages },
  );
});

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

test("pnpm patch edits, deletions and renames select workspace tasks and e2e", async (t) => {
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
      const { workspace, e2e } = plan(f.cwd, base, f.commit());
      assert.deepEqual({ workspace, e2e }, { workspace: true, e2e: true });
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
      // The planner tests check the Go test command of this workflow.
      if (suite === "rust")
        expected.fixtureTests.push("scripts/ci/plan.test.mjs");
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

test("planner rejects invalid comparisons instead of emitting a skip plan", (t) => {
  const f = fixture(t);
  for (const base of [undefined, "main", "0".repeat(40), "a".repeat(40)]) {
    assert.throws(() => plan(f.cwd, base, f.base));
  }
});

test("planner publishes booleans and records exact comparison and checkout", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const output = join(f.cwd, "output");
  const summary = join(f.cwd, "summary");
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
  const record = JSON.parse(
    readFileSync(summary, "utf8").slice("CI plan: ".length),
  );
  assert.equal(record.base, f.base);
  assert.equal(record.head, head);
  assert.equal(record.validationRevision, head);
});

test("planner accepts more than 1 MiB of changed paths", (t) => {
  const f = fixture(t);
  // Build the head tree directly in the object database so that no files are
  // written to disk. The .txt names keep the formatter selection empty.
  const blob = execFileSync("git", ["hash-object", "-w", "--stdin"], {
    cwd: f.cwd,
    encoding: "utf8",
    input: "",
  }).trim();
  const entries = Array.from(
    { length: 5300 },
    (_, index) =>
      `100644 ${blob}\tbulk/${String(index).padStart(5, "0")}-${"x".repeat(190)}.txt\n`,
  ).join("");
  f.git("read-tree", f.base);
  execFileSync("git", ["update-index", "--index-info"], {
    cwd: f.cwd,
    input: entries,
  });
  const tree = f.git("write-tree");
  const head = f.git("commit-tree", tree, "-p", f.base, "-m", "bulk");
  // Guard the fixture so it cannot silently shrink below Node's 1 MiB default.
  const listed = execFileSync(
    "git",
    ["diff", "--name-only", "--no-renames", "-z", f.base, head, "--"],
    { cwd: f.cwd, maxBuffer: 32 * 1024 * 1024 },
  );
  assert.ok(listed.length > 1024 * 1024);
  assert.deepEqual(plan(f.cwd, f.base, head), {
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

test("planner CLI runs through physical and symlinked script paths", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const links = mkdtempSync(join(tmpdir(), "ci-plan-link-"));
  t.after(() => rmSync(links, { recursive: true, force: true }));
  symlinkSync(
    join(root, "scripts/ci"),
    join(links, "ci"),
    process.platform === "win32" ? "junction" : "dir",
  );
  for (const script of [
    join(root, "scripts/ci/plan.mjs"),
    join(links, "ci/plan.mjs"),
  ]) {
    const output = join(f.cwd, "cli-output");
    const summary = join(f.cwd, "cli-summary");
    rmSync(output, { force: true });
    const result = spawnSync(process.execPath, [script], {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /"event":"ci_plan"/, script);
    assert.equal(
      readFileSync(output, "utf8"),
      "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
      script,
    );
  }
});

const eventMatrix = [
  { name: "push to main", event: "push", ref: "refs/heads/main", main: true },
  { name: "push to another branch", event: "push", ref: "refs/heads/dev" },
  {
    name: "push to a main-like branch",
    event: "push",
    ref: "refs/heads/main2",
  },
  { name: "pull request", event: "pull_request", ref: "refs/pull/1/merge" },
  { name: "manual dispatch", event: "workflow_dispatch", ref: MAIN_REF },
  { name: "main tag-like ref on push", event: "push", ref: "refs/tags/main" },
  {
    name: "scheduled main run",
    event: "schedule",
    ref: MAIN_REF,
    schedule: true,
  },
  {
    name: "schedule on another ref",
    event: "schedule",
    ref: "refs/heads/dev",
  },
  { name: "missing event context" },
];

test("main-push event constants and detection are exact", () => {
  assert.equal(MAIN_PUSH_EVENT, "push");
  assert.equal(MAIN_REF, "refs/heads/main");
  for (const row of eventMatrix) {
    assert.equal(
      isMainPush({ GITHUB_EVENT_NAME: row.event, GITHUB_REF: row.ref }),
      row.main === true,
      row.name,
    );
  }
});

// The reason that the planner records for a platform output of an eventMatrix
// row whose comparison selects (or does not select) the matching Linux output.
function platformReasonFor(row, selectedByDiff) {
  if (row.schedule === true) return OutputReason.Schedule;
  if (row.main === true && selectedByDiff) return OutputReason.MainPush;
  return OutputReason.Diff;
}

test("scheduled-run event constant and detection are exact", () => {
  assert.equal(SCHEDULE_EVENT, "schedule");
  for (const row of eventMatrix) {
    assert.equal(
      isScheduledMain({ GITHUB_EVENT_NAME: row.event, GITHUB_REF: row.ref }),
      row.schedule === true,
      row.name,
    );
  }
});

for (const row of eventMatrix) {
  test(`planner outputs for ${row.name} with a documentation-only range`, (t) => {
    const f = fixture(t);
    f.write("docs/guide.md");
    const head = f.commit();
    const output = join(f.cwd, "output");
    const summary = join(f.cwd, "summary");
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    // Only a push to main forces the whole suites. Only the scheduled
    // main run forces the platform jobs.
    const mainPush = row.main === true;
    const scheduled = row.schedule === true;
    assert.equal(
      readFileSync(output, "utf8"),
      `format=true\nfixtures=${mainPush}\nfixtureTests=\nchangesets=${mainPush}\ngo=${mainPush}\nrust=${mainPush}\ne2e=${mainPush}\ne2eApi=${mainPush}\nworkspace=${mainPush}\nworkflows=${mainPush}\ndelidev=${scheduled}\nlino=${scheduled}\nlicenses=${mainPush}\ngoPlatforms=${scheduled}\nrustPlatforms=${scheduled}\nflakyTest=false\nflakyRunners=\n`,
    );
    const record = JSON.parse(logged.join(""));
    assert.equal(record.go, mainPush);
    assert.equal(record.rust, mainPush);
    assert.equal(record.fixtures, mainPush);
    assert.equal(record.e2e, mainPush);
    assert.equal(record.e2eApi, mainPush);
    assert.equal(record.workspace, mainPush);
    assert.equal(record.workflows, mainPush);
    const reason = mainPush ? OutputReason.MainPush : OutputReason.Diff;
    assert.equal(record.goReason, reason);
    assert.equal(record.rustReason, reason);
    assert.equal(record.fixturesReason, reason);
    assert.equal(record.changesetsReason, reason);
    assert.equal(record.e2eReason, reason);
    assert.equal(record.e2eApiReason, reason);
    assert.equal(record.workspaceReason, reason);
    assert.equal(record.workflowsReason, reason);
    const platformReason = scheduled
      ? OutputReason.Schedule
      : OutputReason.Diff;
    assert.equal(record.goPlatformsReason, platformReason);
    assert.equal(record.rustPlatformsReason, platformReason);
    assert.deepEqual(
      JSON.parse(readFileSync(summary, "utf8").slice("CI plan: ".length)),
      record,
    );
  });
}

test("a later documentation-only main push still selects the fixtures and e2e of a cancelled predecessor", (t) => {
  const f = fixture(t);
  // Push A selects fixtures (package.json) and e2e (an app path).
  f.write("package.json", "{}\n");
  f.write("apps/example/src/index.ts");
  const first = f.commit();
  // Push B, which cancelled A's run, only changes documentation and compares
  // from A's head only.
  f.write("docs/example.md");
  const second = f.commit();
  assert.deepEqual(plan(f.cwd, first, second), {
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
  const run = (event, ref) => {
    const output = join(f.cwd, `output-${event}`.replaceAll("/", "_"));
    rmSync(output, { force: true });
    t.mock.method(console, "log", () => {});
    main(
      {
        CI_BASE: first,
        CI_HEAD: second,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: event,
        GITHUB_REF: ref,
      },
      f.cwd,
    );
    t.mock.restoreAll();
    return readFileSync(output, "utf8");
  };
  assert.equal(
    run(MAIN_PUSH_EVENT, MAIN_REF),
    "format=true\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=true\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=true\ndelidev=false\nlino=false\nlicenses=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
  assert.equal(
    run("pull_request", "refs/pull/1/merge"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("Go changes select go for every event and keep the diff reason", (t) => {
  const f = fixture(t);
  f.write("servers/example/main.go");
  const head = f.commit();
  for (const row of eventMatrix) {
    const output = join(
      f.cwd,
      `output-${row.event}-${row.ref}`.replaceAll("/", "_"),
    );
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    assert.match(readFileSync(output, "utf8"), /\ngo=true\n/, row.name);
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.goReason, OutputReason.Diff, row.name);
    // Every event except a main push runs the Go platform job for Go changes.
    assert.equal(record.goPlatforms, row.main !== true, row.name);
    assert.equal(
      record.goPlatformsReason,
      platformReasonFor(row, true),
      row.name,
    );
    // A Go-only range does not select fixtures or e2e, so only a main push
    // forces them.
    assert.equal(
      record.fixturesReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    assert.equal(
      record.e2eReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    t.mock.restoreAll();
  }
});

const macOSInstallerSources = [
  "cmds/ownsand-agent/internal/imagebuild/macos_install_darwin_arm64.m",
  "cmds/ownsand-agent/internal/imagebuild/macos_install.h",
];

for (const [path, operations, selected] of [
  ...macOSInstallerSources.map((path) => [path, ["edit", "delete"], true]),
  [
    "cmds/ownsand-agent/internal/imagebuild/macos_install_darwin.go",
    ["edit"],
    true,
  ],
  ["cmds/example/macos_install_darwin_arm64.m", ["edit"], false],
  ["cmds/example/macos_install.h", ["edit"], false],
]) {
  for (const operation of operations) {
    test(`macOS installer Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      for (const source of new Set([...macOSInstallerSources, path]))
        f.write(source);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else {
        f.write(path, "changed fixture\n");
      }
      const head = f.commit();
      const logged = [];
      t.mock.method(console, "log", (line) => logged.push(line));
      for (const [event, ref] of [
        ["pull_request", "refs/pull/1/merge"],
        ["workflow_dispatch", MAIN_REF],
      ]) {
        const output = join(f.cwd, `output-${event}`);
        main(
          {
            CI_BASE: base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
            GITHUB_EVENT_NAME: event,
            GITHUB_REF: ref,
          },
          f.cwd,
        );
        const outputs = readFileSync(output, "utf8").split("\n");
        assert.ok(outputs.includes(`go=${selected}`), event);
        assert.ok(outputs.includes(`goPlatforms=${selected}`), event);
        const record = JSON.parse(logged.at(-1));
        assert.equal(record.goReason, OutputReason.Diff, event);
        assert.equal(record.goPlatformsReason, OutputReason.Diff, event);
      }
    });
  }
}

// `TestClassifyPublishedTable` of ownsand-api reads the RPC table of the
// OwnSand protos contract, and a test of the `delino` command reads a
// diagnostic that the OwnSand CLI contract quotes, so a change to either
// document alone selects the Go checks. Another document stays unselected.
for (const [path, selected] of [
  ["docs/cmds-ownsand-cli-foundation.md", true],
  ["docs/protos-ownsand-api-contract.md", true],
  ["docs/protos-accounts-api-contract.md", false],
]) {
  for (const operation of ["edit", "delete", "rename"]) {
    test(`Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      f.write(path);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else if (operation === "rename") {
        f.git("mv", path, `${path}.moved`);
      } else {
        f.write(path, "changed fixture\n");
      }
      const result = plan(f.cwd, base, f.commit());
      assert.equal(result.go, selected);
      assert.equal(result.changesets, false);
      assert.equal(result.e2e, false);
      assert.equal(result.fixtures, false);
      assert.equal(result.rust, false);
      assert.equal(result.workflows, false);
      assert.equal(result.workspace, false);
    });
  }
}

// The list of documents above is hand-written, so this check derives it from
// the Go tests that name a document by a relative path.
test("every document that a Go test names selects the Go checks", () => {
  const listing = execFileSync("git", ["ls-files", "-z", "--", "*_test.go"], {
    cwd: root,
    encoding: "utf8",
  });
  const documents = new Set();
  for (const file of listing.split("\0").filter(Boolean)) {
    const source = readFileSync(join(root, file), "utf8");
    for (const [, document] of source.matchAll(
      /"(?:\.\.\/)+(docs\/[^"]+\.mdx?)"/g,
    ))
      documents.add(document);
  }
  assert.notEqual(documents.size, 0);
  for (const document of documents) assert.ok(isGoInput(document), document);
});

const guestLicenseSources = [
  "cmds/ownsand-guest/LICENSE",
  "cmds/ownsand-agent/internal/imagebuild/ownsand-guest-license.txt",
];

// `TestGuestLicenseCopyMatchesTheSource` reads both guest license files, so a
// change to either file alone selects the Go checks; the planner diffs without
// rename detection, which lists both sides of a rename. The controls show that
// the license of another command and documentation stay unselected.
for (const [path, operations, selected] of [
  ...guestLicenseSources.map((path) => [
    path,
    ["edit", "delete", "rename"],
    true,
  ]),
  ["cmds/ownsand-agent/LICENSE", ["edit"], false],
  ["cmds/example/LICENSE", ["edit", "delete"], false],
  ["docs/example.md", ["edit"], false],
]) {
  for (const operation of operations) {
    test(`guest license Go selection for ${operation} of ${path}`, (t) => {
      const f = fixture(t);
      for (const source of new Set([...guestLicenseSources, path]))
        f.write(source);
      const base = f.commit();
      if (operation === "delete") {
        f.git("rm", "--quiet", path);
      } else if (operation === "rename") {
        f.git("mv", path, `${path}.moved`);
      } else {
        f.write(path, "changed fixture\n");
      }
      const head = f.commit();
      const logged = [];
      t.mock.method(console, "log", (line) => logged.push(line));
      for (const [event, ref] of [
        ["pull_request", "refs/pull/1/merge"],
        ["workflow_dispatch", MAIN_REF],
      ]) {
        const output = join(f.cwd, `output-${event}`);
        main(
          {
            CI_BASE: base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
            GITHUB_EVENT_NAME: event,
            GITHUB_REF: ref,
          },
          f.cwd,
        );
        const outputs = readFileSync(output, "utf8").split("\n");
        assert.ok(outputs.includes(`go=${selected}`), event);
        assert.ok(outputs.includes(`goPlatforms=${selected}`), event);
        const record = JSON.parse(logged.at(-1));
        assert.equal(record.goReason, OutputReason.Diff, event);
        assert.equal(record.goPlatformsReason, OutputReason.Diff, event);
      }
    });
  }
}

test("fixture and e2e changes keep the diff reason on a main push", (t) => {
  const f = fixture(t);
  // lefthook.yml selects fixtures without selecting the Go checks.
  f.write("lefthook.yml");
  f.write("apps/example/src/index.ts");
  const head = f.commit();
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: join(f.cwd, "output"),
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  const record = JSON.parse(logged.at(-1));
  // The diff selects fixtures, e2e and the workspace tasks on its own; only go
  // and rust are forced.
  assert.equal(record.fixturesReason, OutputReason.Diff);
  assert.equal(record.e2eReason, OutputReason.Diff);
  assert.equal(record.workspace, true);
  assert.equal(record.workspaceReason, OutputReason.Diff);
  assert.equal(record.goReason, OutputReason.MainPush);
  assert.equal(record.rustReason, OutputReason.MainPush);
});

test("main push selects every whole-suite check for an empty comparison", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: f.base,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=false\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=true\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=true\ndelidev=false\nlino=false\nlicenses=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("scheduled main run selects only the platform jobs for an empty comparison", (t) => {
  const f = fixture(t);
  const output = join(f.cwd, "output");
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: f.base,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: SCHEDULE_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  assert.equal(
    readFileSync(output, "utf8"),
    "format=false\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=true\nlino=true\nlicenses=false\ngoPlatforms=true\nrustPlatforms=true\nflakyTest=false\nflakyRunners=\n",
  );
  const record = JSON.parse(logged.at(-1));
  assert.equal(record.goPlatformsReason, OutputReason.Schedule);
  assert.equal(record.rustPlatformsReason, OutputReason.Schedule);
});

test("main push deselects the platform jobs that its Go and Rust changes select", (t) => {
  const f = fixture(t);
  f.write("cmds/example/main_windows.go");
  f.write("crates/example/src/lib.rs");
  const head = f.commit();
  const logged = [];
  t.mock.method(console, "log", (line) => logged.push(line));
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: join(f.cwd, "output"),
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: MAIN_PUSH_EVENT,
      GITHUB_REF: MAIN_REF,
    },
    f.cwd,
  );
  const record = JSON.parse(logged.at(-1));
  assert.equal(record.go, true);
  assert.equal(record.rust, true);
  assert.equal(record.goPlatforms, false);
  assert.equal(record.rustPlatforms, false);
  assert.equal(record.goPlatformsReason, OutputReason.MainPush);
  assert.equal(record.rustPlatformsReason, OutputReason.MainPush);
});

test("planner CLI forces whole-suite checks for a main push and keeps pull request selection", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  for (const [event, ref, forced] of [
    [MAIN_PUSH_EVENT, MAIN_REF, "true"],
    ["pull_request", "refs/pull/1/merge", "false"],
    ["workflow_dispatch", MAIN_REF, "false"],
  ]) {
    const output = join(f.cwd, `cli-${event}`);
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts/ci/plan.mjs")],
      {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment({
          CI_BASE: f.base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
          GITHUB_EVENT_NAME: event,
          GITHUB_REF: ref,
        }),
      },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.equal(
      readFileSync(output, "utf8"),
      `format=true\nfixtures=${forced}\nfixtureTests=\nchangesets=${forced}\ngo=${forced}\nrust=${forced}\ne2e=${forced}\ne2eApi=${forced}\nworkspace=${forced}\nworkflows=${forced}\ndelidev=false\nlino=false\nlicenses=${forced}\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n`,
      event,
    );
  }
});

test("planner CLI ignores GIT_* variables set after the suite loaded", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Set after module load, so only the explicit environment copy handed to the
  // spawned planner can keep it out of the child. The production planner
  // honors GIT_DIR, so a leaked value would fail the comparison.
  const hostile = {
    GIT_DIR: join(f.cwd, "no-such-git-dir"),
    GIT_INDEX_FILE: join(f.cwd, "no-such-index"),
    GIT_CONFIG_GLOBAL: join(f.cwd, "no-such-config"),
  };
  const saved = Object.fromEntries(
    Object.keys(hostile).map((key) => [key, process.env[key]]),
  );
  t.after(() => {
    for (const [key, value] of Object.entries(saved)) {
      if (value === undefined) {
        delete process.env[key];
      } else {
        process.env[key] = value;
      }
    }
  });
  Object.assign(process.env, hostile);
  const output = join(f.cwd, "cli-output");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
      }),
    },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("planner fixture environment matches runner variable names by platform", () => {
  const inherited = {
    Github_event_name: "push",
    github_ref: MAIN_REF,
    Ci_Base: "inherited",
  };
  const explicit = { GITHUB_EVENT_NAME: "pull_request", CI_BASE: "explicit" };
  for (const [platform, kept] of [
    ["win32", []],
    ["linux", Object.keys(inherited)],
  ]) {
    const env = plannerEnvironment(explicit, { inherited, platform });
    assert.deepEqual(
      Object.keys(inherited).filter((name) => name in env),
      kept,
      platform,
    );
    for (const [name, value] of Object.entries(explicit)) {
      assert.equal(env[name], value, `${platform}: ${name}`);
    }
  }
});

test("planner CLI fixtures ignore inherited mixed-case runner variables", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // A Windows child reads these as the uppercase names, so a leaked event would
  // force whole-suite checks and a leaked base would supply the comparison.
  // Other platforms treat them as unrelated variables.
  const inherited = {
    ...process.env,
    Github_event_name: "push",
    Github_ref: MAIN_REF,
    Ci_Base: f.base,
  };
  const run = (extra) => {
    const output = join(f.cwd, "cli-output");
    rmSync(output, { force: true });
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts/ci/plan.mjs")],
      {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment(
          {
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
            ...extra,
          },
          { inherited },
        ),
      },
    );
    return { result, output };
  };

  const documentation = run({ CI_BASE: f.base });
  assert.equal(documentation.result.status, 0, documentation.result.stderr);
  assert.equal(
    readFileSync(documentation.output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );

  const missingBase = run({});
  assert.equal(missingBase.result.status, 2, missingBase.result.stderr);
  assert.match(
    lastStderrRecord(missingBase.result).message,
    /nonzero 40-character comparison SHA/u,
  );
});

test("Rust changes select rust for every event and keep the diff reason", (t) => {
  const f = fixture(t);
  f.write("apps/example/src-tauri/src/lib.rs");
  const head = f.commit();
  for (const row of eventMatrix) {
    const output = join(
      f.cwd,
      `output-${row.event}-${row.ref}`.replaceAll("/", "_"),
    );
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    assert.match(readFileSync(output, "utf8"), /\nrust=true\n/, row.name);
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.rustReason, OutputReason.Diff, row.name);
    // Every event except a main push runs the Rust platform job for Rust
    // changes.
    assert.equal(record.rustPlatforms, row.main !== true, row.name);
    assert.equal(
      record.rustPlatformsReason,
      platformReasonFor(row, true),
      row.name,
    );
    // A Rust-only range does not select Go, so only a main push forces it.
    assert.equal(
      record.goReason,
      row.main ? OutputReason.MainPush : OutputReason.Diff,
      row.name,
    );
    t.mock.restoreAll();
  }
});

test("DeliDev bundle inputs select the app builds except on a main push", (t) => {
  for (const path of [
    "apps/delidev/src-tauri/gen/android/app/build.gradle.kts",
    "apps/delidev/tauri.mjs",
    "apps/delidev/src/index.tsx",
    "cmds/byoa/main.go",
    "crates/native-session/src/lib.rs",
    "crates/tauri-plugin-byoa/src/lib.rs",
    "crates/tauri-plugin-byoa/permissions/default.toml",
    "go/byoa/agent/find.go",
    "protos/delino/byoa/v1/byoa.pb.go",
    "internal/procgroup/procgroup.go",
    "go.mod",
    "go.sum",
    "Cargo.lock",
    "Cargo.toml",
    "rust-toolchain",
    ".github/workflows/ci-delidev.yml",
    ".nvmrc",
    "scripts/ci/delidev-release.mjs",
    "scripts/ci/workspace-node.mjs",
  ]) {
    assert.equal(isDelidevBuildInput(path), true, path);
  }
  for (const path of [
    "apps/delidev/README.md",
    "apps/delidev/tauri.test.mjs",
    "apps/delidev-other/main.ts",
    "docs/apps-delidev-foundation.md",
    "cmds/byoa/README.md",
    "go/byoa/agent/find_test.go",
    "go/ownsand/client.go",
    "internal/procgroup/procgroup_test.go",
    "protos/delino/ownsand/v1/ownsand.pb.go",
    "cmds/byoa/main_test.go",
    "crates/tauri-plugin-byoa/tests/connection.rs",
    "apps/delidev/src-tauri/tests/launch.rs",
    "apps/delidev/src-tauri/src/sand/tests/session.rs",
    "crates/native-session/src/login/tests.rs",
    "apps/delidev/src-tauri/src/sand/tests.rs",
    "apps/delidev/src/app.test.tsx",
    "apps/delidev/src/logo.test.ts",
    "packages/byoa-react/src/index.ts",
    "packages/byoa-tauri/src/index.ts",
    "pnpm-lock.yaml",
  ]) {
    assert.equal(isDelidevBuildInput(path), false, path);
  }
  const f = fixture(t);
  f.write("apps/delidev/src/index.tsx");
  const head = f.commit();
  for (const row of eventMatrix) {
    const logged = [];
    t.mock.method(console, "log", (line) => logged.push(line));
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: join(f.cwd, "output"),
        GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
        GITHUB_EVENT_NAME: row.event,
        GITHUB_REF: row.ref,
      },
      f.cwd,
    );
    const record = JSON.parse(logged.at(-1));
    assert.equal(record.delidev, row.main !== true, row.name);
    assert.equal(record.delidevReason, platformReasonFor(row, true), row.name);
    t.mock.restoreAll();
  }
});

test("a test-only change does not select the DeliDev builds", (t) => {
  const f = fixture(t);
  f.write("crates/tauri-plugin-byoa/tests/connection.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  assert.match(readFileSync(output, "utf8"), /\ndelidev=false\n/);
});

test("a test-only change does not select the Lino builds", (t) => {
  const f = fixture(t);
  f.write("apps/lino/src-tauri/src/desktop/tests/service.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  const published = readFileSync(output, "utf8");
  assert.match(published, /\nlino=false\n/);
  assert.match(published, /\nrust=true\n/);
});

test("a Rust test module selects only the Rust checks", (t) => {
  const f = fixture(t);
  f.write("crates/native-session/src/login/tests.rs");
  const head = f.commit();
  const output = join(f.cwd, "output");
  t.mock.method(console, "log", () => {});
  main(
    {
      CI_BASE: f.base,
      CI_HEAD: head,
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: join(f.cwd, "summary"),
      GITHUB_EVENT_NAME: "pull_request",
      GITHUB_REF: "refs/pull/1/merge",
    },
    f.cwd,
  );
  t.mock.restoreAll();
  const published = readFileSync(output, "utf8");
  assert.match(published, /\ndelidev=false\n/);
  assert.match(published, /\nlino=false\n/);
  assert.match(published, /\nrust=true\n/);
});

test("manifests, lockfiles and the policy select the license check", (t) => {
  for (const path of [
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "package.json",
    "apps/console/package.json",
    "go.mod",
    "go.sum",
    "Cargo.lock",
    "Cargo.toml",
    "apps/delidev/src-tauri/Cargo.toml",
    "scripts/ci/dependency-licenses.mjs",
    "scripts/ci/dependency-licenses.json",
    ".github/workflows/ci-licenses.yml",
    ".nvmrc",
    "rust-toolchain",
    "scripts/ci/workspace-node.mjs",
    "scripts/dev/check-changed.mjs",
  ]) {
    const f = fixture(t);
    f.write(path, path.endsWith("package.json") ? "{}\n" : undefined);
    assert.equal(plan(f.cwd, f.base, f.commit()).licenses, true, path);
  }
  for (const path of [
    "apps/console/src/index.tsx",
    "servers/accounts-api/main.go",
    "apps/delidev/src-tauri/src/lib.rs",
    "scripts/ci/dependency-licenses.test.mjs",
    "docs/repository-workflow-contract.md",
  ]) {
    assert.equal(isLicenseInput(path), false, path);
  }
});

test("planner skips a non-UTF-8 gitlink instead of failing", (t) => {
  const raw = Buffer.concat([
    Buffer.from([0x63, 0x61, 0x66, 0xe9]),
    Buffer.from(".md"),
  ]);
  const f = fixture(t);
  // A gitlink is a directory in the worktree and has no blob to format.
  if (!makeRawDirectory(f.cwd, raw)) return t.skip(unsupportedFileSystem);
  execFileSync("git", ["update-index", "-z", "--add", "--index-info"], {
    cwd: f.cwd,
    env: isolateGitEnvironment({ ...process.env }),
    input: Buffer.concat([
      Buffer.from(`160000 ${"1".repeat(40)}\t`),
      raw,
      Buffer.alloc(1),
    ]),
  });
  const listing = execFileSync("git", ["ls-files", "-z"], {
    cwd: f.cwd,
    encoding: "buffer",
  });
  if (!listing.includes(raw)) return t.skip(unsupportedFileSystem);
  f.git("commit", "--quiet", "-m", "add a non-UTF-8 gitlink");
  const head = f.git("rev-parse", "HEAD");
  assert.equal(plan(f.cwd, f.base, head).format, false);
  const output = join(f.cwd, "cli-output");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, "cli-summary"),
      }),
    },
  );
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /"event":"ci_plan"/u);
});

// A path name that is not valid UTF-8 (the Latin-1 name `caf\xe9<suffix>`).
// Linux file systems hold any byte; APFS and Windows reject or normalize it,
// so the tests below attempt the write and skip when the exact bytes are not
// listed back by Git.
const latin1Name = (suffix, prefix = "") =>
  Buffer.concat([
    Buffer.from(prefix),
    Buffer.from([0x63, 0x61, 0x66, 0xe9]),
    Buffer.from(suffix),
  ]);
const unsupportedFileSystem = "file system cannot hold a non-UTF-8 name";

// A raw-name fixture skips only when the file system rejects the name
// (`tryNamedEntry` returns null for EILSEQ, or for EINVAL that an ASCII control
// entry does not share). Every other error, such as ENOSPC or EXDEV, is a real
// fault and propagates with its original diagnostic.

// Creates the directory `raw` (a Buffer) inside `directory`. Returns false
// when the file system cannot hold the name.
function makeRawDirectory(directory, raw, mkdir = mkdirSync) {
  return tryNamedEntry(directory, raw, (path) => mkdir(path)) !== null;
}

// Moves `from` to the entry `raw` (a Buffer) inside `parent`. Returns false
// when the file system cannot hold the name.
function moveToRawName(from, parent, raw, rename = renameSync) {
  return tryNamedEntry(parent, raw, (path) => rename(from, path)) !== null;
}

// Writes each raw name (a Buffer, possibly under a valid directory prefix) in
// the fixture. Returns false when the file system cannot hold them.
function writeRawNamesWith(f, operations, ...names) {
  const { mkdir = mkdirSync, exec = execFileSync } = operations;
  for (const raw of names) {
    const slash = raw.lastIndexOf(0x2f);
    const directory =
      slash === -1 ? f.cwd : join(f.cwd, raw.subarray(0, slash).toString());
    if (slash !== -1) mkdir(directory, { recursive: true });
    if (!writeNamedEntry(directory, raw.subarray(slash + 1), "x\n", operations))
      return false;
  }
  const listing = exec("git", ["ls-files", "--others", "-z"], {
    cwd: f.cwd,
    encoding: "buffer",
  });
  return names.every((raw) => listing.includes(raw));
}

const writeRawNames = (f, ...names) => writeRawNamesWith(f, {}, ...names);

function failWith(code) {
  const error = Object.assign(new Error(`fixture failure: ${code}`), { code });
  const fail = () => {
    throw error;
  };
  return { error, fail };
}

// Opens an ASCII stand-in, so a later fault injection also runs on file
// systems that reject the raw name before the operation under test.
function openAsciiStandIn(path, flags) {
  return openSync(join(dirname(path.toString()), "opened.txt"), flags);
}

// Fails an operation with `code` for the raw name only. The ASCII control that
// `tryNamedEntry` creates to classify EINVAL goes to the real operation.
function rejectRawName(code, real) {
  const { fail } = failWith(code);
  return (...args) => {
    if (args.some((arg) => String(arg).endsWith(ASCII_CONTROL_NAME)))
      return real(...args);
    return fail();
  };
}

// Runs every raw-name setup with an injected operation. `asRename` and
// `asMkdir` adapt the failing operation to each setup's signature.
const rawNameSetups = [
  [
    "raw names",
    (f, inject) =>
      writeRawNamesWith(f, { open: inject.open }, latin1Name(".ts")),
  ],
  [
    "gitlink directory",
    (f, inject) => makeRawDirectory(f.cwd, latin1Name(".md"), inject.mkdir),
  ],
  [
    "checkout rename",
    (f, inject) => {
      const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
      try {
        return moveToRawName(f.cwd, parent, latin1Name(""), inject.rename);
      } finally {
        rmSync(parent, { recursive: true, force: true });
      }
    },
  ],
];

test("raw-name fixtures skip only when the file system rejects the name", (t) => {
  const real = {
    open: openSync,
    mkdir: mkdirSync,
    rename: renameSync,
  };
  for (const [label, setup] of rawNameSetups) {
    for (const code of ["EILSEQ", "EINVAL"]) {
      const f = fixture(t);
      const inject = {
        open: rejectRawName(code, real.open),
        mkdir: rejectRawName(code, real.mkdir),
        rename: rejectRawName(code, real.rename),
      };
      assert.equal(setup(f, inject), false, `${label}: ${code}`);
    }
  }
});

test("raw-name fixtures rethrow an EINVAL that the ASCII control shares", (t) => {
  for (const [label, setup] of rawNameSetups) {
    const f = fixture(t);
    const invalid = failWith("EINVAL");
    const inject = {
      open: invalid.fail,
      mkdir: invalid.fail,
      rename: invalid.fail,
    };
    assert.throws(
      () => setup(f, inject),
      (error) => error === invalid.error,
      label,
    );
  }
});

test("raw-name fixtures rethrow ENOSPC and EXDEV with the original diagnostic", (t) => {
  const f = fixture(t);
  const full = failWith("ENOSPC");
  const nested = Buffer.concat([Buffer.from("nested/"), latin1Name(".ts")]);
  for (const operation of ["mkdir", "open", "write"]) {
    assert.throws(
      () =>
        writeRawNamesWith(
          fixture(t),
          { open: openAsciiStandIn, [operation]: full.fail },
          nested,
        ),
      (error) => error === full.error,
      `ENOSPC ${operation}`,
    );
  }
  assert.throws(
    () => makeRawDirectory(f.cwd, latin1Name(".md"), full.fail),
    (error) => error === full.error,
    "ENOSPC mkdir of a gitlink directory",
  );
  const crossDevice = failWith("EXDEV");
  assert.throws(
    () => moveToRawName(f.cwd, tmpdir(), latin1Name(""), crossDevice.fail),
    (error) => error === crossDevice.error,
    "EXDEV rename",
  );
});

test("raw-name fixtures without a fault hold the name or skip", (t) => {
  // Linux holds any byte. APFS and Windows may reject the name, and a
  // fixture then reports that instead of failing.
  const f = fixture(t);
  const written = writeRawNames(f, latin1Name(".ts"));
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  const directory = makeRawDirectory(parent, latin1Name(".md"));
  const moved = moveToRawName(f.cwd, parent, latin1Name("-moved"));
  if (process.platform === "linux") {
    assert.deepEqual([written, directory, moved], [true, true, true]);
  }
});

test("planner defers the verdict for a non-UTF-8 path and skips unsupported ones", (t) => {
  const f = fixture(t);
  if (!writeRawNames(f, latin1Name(".txt"), latin1Name(".ts")))
    return t.skip(unsupportedFileSystem);
  // The unsupported extension alone selects nothing.
  rmSync(Buffer.concat([Buffer.from(`${f.cwd}/`), latin1Name(".ts")]));
  const unsupported = plan(f.cwd, f.base, f.commit());
  assert.equal(unsupported.format, false);
  // A formattable name selects formatting: the planner cannot evaluate the
  // shared exclusions without Rstack, so the `format` job's formatter gives
  // the verdict. It neither throws nor reports a missing path.
  assert.ok(writeRawNames(f, latin1Name(".ts")));
  const head = f.commit();
  assert.equal(plan(f.cwd, f.base, head).format, true);
});

test("planner selects formatting for non-UTF-8 names whether or not Rstack excludes them", (t) => {
  for (const raw of [latin1Name(".ts", "vendor/"), latin1Name(".ts", "src_")]) {
    const f = fixture(t);
    if (!writeRawNames(f, raw)) return t.skip(unsupportedFileSystem);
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
});

function dependencyFreePlannerArgs(t) {
  const bare = mkdtempSync(join(tmpdir(), "ci-plan-bare-"));
  t.after(() => rmSync(bare, { recursive: true, force: true }));
  for (const file of [
    "plan.mjs",
    "flaky-test.mjs",
    "comparison.mjs",
    "empty-comparison.mjs",
    "format-changed.mjs",
    "git-paths.mjs",
    "test-paths.mjs",
    "workspace-packages.mjs",
    "workspace-node.mjs",
  ]) {
    copyFileSync(join(root, "scripts/ci", file), join(bare, file));
  }

  // TMPDIR can sit under a checkout with installed dependencies. Deny only
  // the copied formatter's Rstack lookup, and verify the hook in each child.
  const preload = join(bare, "without-rstack.mjs");
  writeFileSync(
    preload,
    `import assert from "node:assert/strict";
import { createRequire, registerHooks } from "node:module";

const formatterUrl = new URL("./format-changed.mjs", import.meta.url);
const rstackManifest = "rstack/package.json";
const message = "Rstack is unavailable to the planner fixture";
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === rstackManifest && context.parentURL === formatterUrl.href) {
      throw Object.assign(new Error(message), { code: "MODULE_NOT_FOUND" });
    }
    return nextResolve(specifier, context);
  },
});
assert.throws(() => createRequire(formatterUrl).resolve(rstackManifest), {
  code: "MODULE_NOT_FOUND",
  message,
});
`,
  );
  return ["--import", pathToFileURL(preload).href, join(bare, "plan.mjs")];
}

test("planner without installed dependencies defers missing and non-regular entries", (t) => {
  // The planner cannot evaluate the shared exclusions, so it defers these
  // paths, excluded or not, to the `format` job's formatter.
  const plannerArgs = dependencyFreePlannerArgs(t);
  for (const name of ["vendor/lib.ts", "src/lib.ts"]) {
    for (const kind of ["missing", "directory", "symbolic link"]) {
      if (kind === "symbolic link" && process.platform === "win32") continue;
      const f = fixture(t);
      f.write(name, "const value = 1;\n");
      const base = f.commit();
      f.write(name, "const value = 2;\n");
      const head = f.commit();
      f.git("update-index", "--skip-worktree", name);
      const path = join(f.cwd, name);
      rmSync(path);
      if (kind === "directory") mkdirSync(path);
      if (kind === "symbolic link") {
        f.write("target.txt");
        symlinkSync(join(f.cwd, "target.txt"), path);
      }
      const output = join(f.cwd, "cli-output");
      const summary = join(f.cwd, "cli-summary");
      const result = spawnSync(process.execPath, plannerArgs, {
        cwd: f.cwd,
        encoding: "utf8",
        env: plannerEnvironment({
          CI_BASE: base,
          CI_HEAD: head,
          GITHUB_OUTPUT: output,
          GITHUB_STEP_SUMMARY: summary,
        }),
      });
      assert.equal(result.status, 0, result.stderr);
      const records = result.stdout.split("\n").filter(Boolean);
      assert.equal(records.length, 1, result.stdout);
      assert.equal(JSON.parse(records[0]).event, "ci_plan");
      assert.match(
        readFileSync(output, "utf8"),
        /^format=true$/mu,
        `${name}: ${kind}`,
      );
    }
  }
});

test("planner skips index-recorded symlinks and gitlinks even when replaced by directories", (t) => {
  const f = fixture(t);
  f.write("target.txt");
  const blob = f.git("hash-object", "-w", "target.txt");
  f.git("update-index", "--add", "--cacheinfo", `120000,${blob},link.ts`);
  f.git("update-index", "--add", "--cacheinfo", `160000,${f.base},sub.ts`);
  f.git("commit", "--quiet", "-m", "record symlink and gitlink");
  const head = f.git("rev-parse", "HEAD");
  mkdirSync(join(f.cwd, "link.ts"));
  mkdirSync(join(f.cwd, "sub.ts"));
  assert.equal(plan(f.cwd, f.base, head).format, false);
});

test("planner without installed dependencies publishes format=true for non-UTF-8 names", (t) => {
  const plannerArgs = dependencyFreePlannerArgs(t);
  for (const raw of [latin1Name(".ts", "vendor/"), latin1Name(".ts", "src_")]) {
    const f = fixture(t);
    if (!writeRawNames(f, raw)) return t.skip(unsupportedFileSystem);
    const head = f.commit();
    const output = join(f.cwd, "cli-output");
    const summary = join(f.cwd, "cli-summary");
    const result = spawnSync(process.execPath, plannerArgs, {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
      }),
    });
    assert.equal(result.status, 0, result.stderr);
    const records = result.stdout.split("\n").filter(Boolean);
    assert.equal(records.length, 1, result.stdout);
    assert.equal(JSON.parse(records[0]).event, "ci_plan");
    assert.match(readFileSync(output, "utf8"), /^format=true$/mu);
    assert.match(readFileSync(summary, "utf8"), /^CI plan: /u);
  }
});

// Runs the planner CLI with `extra` as its comparison and output variables.
function runPlannerCli(f, extra) {
  const output = join(f.cwd, "cli-output");
  const summary = join(f.cwd, "cli-summary");
  const result = spawnSync(
    process.execPath,
    [join(root, "scripts/ci/plan.mjs")],
    {
      cwd: f.cwd,
      encoding: "utf8",
      env: plannerEnvironment({
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
        ...extra,
      }),
    },
  );
  return { result, output, summary };
}

// Git's own `fatal:` line can precede the record, as it does for the
// formatter, so parse the last stderr line.
function lastStderrRecord(result) {
  const lines = result.stderr.split("\n").filter(Boolean);
  return JSON.parse(lines.at(-1));
}

test("planner CLI reports a missing comparison revision as a ci_format_error record", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Well-formed 40-hex SHA that names no object: `git cat-file -e` fails.
  const { result, output, summary } = runPlannerCli(f, {
    CI_BASE: "de".repeat(20),
    CI_HEAD: head,
  });
  assert.equal(result.status, 2, result.stderr);
  assert.equal(result.stdout, "", "no ci_plan record on failure");
  const record = lastStderrRecord(result);
  assert.equal(record.event, "ci_format_error");
  assert.equal(typeof record.message, "string");
  assert.doesNotMatch(result.stderr, /\n\s+at /u, "no stack trace");
  assert.equal(existsSync(output), false, "no outputs on failure");
  assert.equal(existsSync(summary), false, "no summary on failure");
});

test("planner CLI reports an unset or malformed comparison as a ci_format_error record", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  function assertInvalidComparison(comparison, label) {
    const { result, output, summary } = runPlannerCli(f, comparison);
    assert.equal(result.status, 2, `${label}: ${result.stderr}`);
    assert.equal(result.stdout, "", label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, `${label}: ${result.stderr}`);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /nonzero 40-character comparison SHA/u, label);
    assert.equal(existsSync(output), false, label);
    assert.equal(existsSync(summary), false, label);
  }

  assertInvalidComparison({ CI_HEAD: head }, "unset base");
  assertInvalidComparison(
    { CI_BASE: "not-a-sha", CI_HEAD: head },
    "malformed base",
  );
  assertInvalidComparison(
    { CI_BASE: "0".repeat(40), CI_HEAD: head },
    "zero base",
  );

  const originalBase = process.env.CI_BASE;
  t.after(() => {
    if (originalBase === undefined) {
      delete process.env.CI_BASE;
    } else {
      process.env.CI_BASE = originalBase;
    }
  });
  process.env.CI_BASE = "deadbeef".repeat(5);
  assertInvalidComparison({ CI_HEAD: head }, "unset base with inherited SHA");
});

test("planner CLI fails with one ci_format_error and publishes nothing when a publication target is unusable", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const comparison = { CI_BASE: f.base, CI_HEAD: head };
  const directory = join(f.cwd, "a-directory");
  mkdirSync(directory);
  const cases = [
    // `undefined` overrides the default and spawnSync leaves the variable out.
    { env: { GITHUB_OUTPUT: undefined }, message: /GITHUB_OUTPUT/u },
    {
      env: { GITHUB_STEP_SUMMARY: undefined },
      message: /GITHUB_STEP_SUMMARY/u,
    },
    { env: { GITHUB_OUTPUT: directory }, message: /EISDIR|directory/iu },
  ];
  for (const { env, message } of cases) {
    const label = JSON.stringify(Object.keys(env));
    const { result, output, summary } = runPlannerCli(f, {
      ...comparison,
      ...env,
    });
    assert.equal(result.status, 2, `${label}: ${result.stderr}`);
    assert.equal(result.stdout, "", `${label}: no ci_plan record`);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, `${label}: ${result.stderr}`);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, message, label);
    if (!("GITHUB_OUTPUT" in env && env.GITHUB_OUTPUT !== undefined)) {
      assert.equal(existsSync(output), false, `${label}: no outputs`);
    }
    assert.equal(existsSync(summary), false, `${label}: no summary`);
  }
});

test("planner CLI still exits 0 with one ci_plan record and no error record on success", (t) => {
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const { result, output } = runPlannerCli(f, {
    CI_BASE: f.base,
    CI_HEAD: head,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, "");
  assert.equal(result.stdout.split("\n").filter(Boolean).length, 1);
  assert.match(result.stdout, /"event":"ci_plan"/u);
  assert.equal(
    readFileSync(output, "utf8"),
    "format=true\nfixtures=false\nfixtureTests=\nchangesets=false\ngo=false\nrust=false\ne2e=false\ne2eApi=false\nworkspace=false\nworkflows=false\ndelidev=false\nlino=false\nlicenses=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

test("planner CLI reports a non-UTF-8 checkout path accurately", (t) => {
  if (process.platform === "win32") return t.skip(unsupportedFileSystem);
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  // Move the checkout to `<parent>/caf\xe9`; the test process cannot address
  // it with a string, so the planner is started through `/bin/sh` with a glob.
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  if (!moveToRawName(f.cwd, parent, latin1Name("")))
    return t.skip(unsupportedFileSystem);
  const env = plannerEnvironment({
    CI_BASE: f.base,
    CI_HEAD: head,
    GITHUB_OUTPUT: join(parent, "output"),
    GITHUB_STEP_SUMMARY: join(parent, "summary"),
  });
  const result = spawnSync(
    "/bin/sh",
    [
      "-c",
      'cd -- caf* && exec "$@"',
      "sh",
      process.execPath,
      join(root, "scripts/ci/plan.mjs"),
    ],
    { cwd: parent, env, encoding: "utf8" },
  );
  assert.equal(result.status, 2, result.stderr);
  assert.equal(result.stdout, "");
  const lines = result.stderr.split("\n").filter(Boolean);
  assert.equal(lines.length, 1, result.stderr);
  const record = JSON.parse(lines[0]);
  assert.equal(record.event, "ci_format_error");
  assert.match(record.message, /checkout path is not valid UTF-8/u);
  assert.match(record.message, /caf\\xe9/u);
  assert.match(record.message, /Move or rename the checkout/u);
  assert.doesNotMatch(record.message, /ENOENT/u);
  assert.equal(existsSync(join(parent, "output")), false);
  assert.equal(existsSync(join(parent, "summary")), false);
});

test("planner CLI rejects a non-UTF-8 checkout path even when its decoded sibling exists", (t) => {
  if (process.platform === "win32") return t.skip(unsupportedFileSystem);
  const f = fixture(t);
  f.write("docs/guide.md");
  const head = f.commit();
  const parent = mkdtempSync(join(tmpdir(), "ci-plan-root-"));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  if (!moveToRawName(f.cwd, parent, latin1Name("")))
    return t.skip(unsupportedFileSystem);
  const env = plannerEnvironment({
    CI_BASE: f.base,
    CI_HEAD: head,
    GITHUB_OUTPUT: join(parent, "output"),
    GITHUB_STEP_SUMMARY: join(parent, "summary"),
  });
  // `process.cwd()` of a process in the raw checkout names this directory, so
  // a planner that reopens that string would run Git in the sibling. The
  // sibling holds the same history plus one commit, so its HEAD differs.
  const sibling = join(parent, "caf\ufffd");
  // Enter the exact directory through its octal-escaped name.
  const inRawCheckout = (subdirectory, command, args) =>
    spawnSync(
      "/bin/sh",
      [
        "-c",
        'cd -- "$(printf \'caf\\351\')" && cd -- "$1" && shift && exec "$@"',
        "sh",
        subdirectory,
        command,
        ...args,
      ],
      { cwd: parent, env, encoding: "utf8" },
    );
  const clone = inRawCheckout(".", "git", ["clone", "--quiet", ".", sibling]);
  assert.equal(clone.status, 0, clone.stderr);
  const siblingGit = (...args) =>
    execFileSync("git", args, {
      cwd: sibling,
      encoding: "utf8",
      env: isolateGitEnvironment({ ...process.env }),
    }).trim();
  siblingGit("config", "user.name", "CI fixture");
  siblingGit("config", "user.email", "fixture@example.invalid");
  siblingGit("config", "core.hooksPath", ".no-hooks");
  writeFileSync(join(sibling, "sibling.md"), "sibling\n");
  siblingGit("add", ".");
  siblingGit("commit", "--quiet", "-m", "sibling");

  const script = join(root, "scripts/ci/plan.mjs");
  for (const subdirectory of [".", "docs"]) {
    const result = inRawCheckout(subdirectory, process.execPath, [script]);
    const label = `${subdirectory}\n${result.stdout}${result.stderr}`;
    assert.equal(result.status, 2, label);
    assert.equal(result.stdout, "", label);
    const lines = result.stderr.split("\n").filter(Boolean);
    assert.equal(lines.length, 1, label);
    const record = JSON.parse(lines[0]);
    assert.equal(record.event, "ci_format_error", label);
    assert.match(record.message, /checkout path is not valid UTF-8/u, label);
    assert.match(record.message, /caf\\xe9/u, label);
    assert.equal(existsSync(join(parent, "output")), false, label);
    assert.equal(existsSync(join(parent, "summary")), false, label);
  }

  // The decoded sibling is a valid checkout that the planner still accepts.
  const ok = spawnSync(process.execPath, [script], {
    cwd: sibling,
    env,
    encoding: "utf8",
  });
  assert.equal(ok.status, 0, ok.stderr);
  assert.match(ok.stdout, /"event":"ci_plan"/u);
});

// Fixture for the subdirectory tests: the base commit holds a file in every
// start directory, so each directory exists in the working tree and in the
// base. `diff.relative` is set by the repository-local configuration, which
// `isolateGitEnvironment` does not disable.
function subdirectoryFixture(t, relative) {
  const f = fixture(t);
  f.write("servers/x/main.go", "package main\n");
  f.write("crates/foo/src/lib.rs", "// base\n");
  f.write("cmds/tool/main.go", "package main\n");
  f.write(".nvmrc", "20\n");
  f.base = f.commit();
  if (relative) f.git("config", "diff.relative", "true");
  return f;
}

const startDirectories = ["servers", "crates", "cmds/tool"];

for (const relative of [true, false]) {
  const mode = relative ? "with" : "without";

  test(`planner selects the same paths from a subdirectory ${mode} diff.relative`, (t) => {
    const f = subdirectoryFixture(t, relative);
    const comparisons = [
      {
        name: "go file under servers",
        change: () => f.write("servers/x/main.go", "package main\n// change\n"),
        expected: { go: true, fixtures: false, e2e: false, changesets: false },
      },
      {
        name: "shared runtime file at the root",
        change: () => f.write(".nvmrc", "22\n"),
        expected: { go: true, fixtures: true, e2e: true, changesets: true },
      },
      {
        name: "rust and go files in sibling directories",
        change: () => {
          f.write("crates/foo/src/lib.rs", "// change\n");
          f.write("cmds/tool/main.go", "package main\n// change\n");
        },
        expected: { go: true, rust: true },
      },
    ];
    for (const { name, change, expected } of comparisons) {
      const previous = f.git("rev-parse", "HEAD");
      change();
      const head = f.commit();
      const fromRoot = plan(f.cwd, previous, head);
      for (const [key, value] of Object.entries(expected)) {
        assert.equal(fromRoot[key], value, `${name}: root ${key}`);
      }
      for (const directory of startDirectories) {
        assert.deepEqual(
          plan(join(f.cwd, directory), previous, head),
          fromRoot,
          `${name}: from ${directory}`,
        );
      }
    }
  });

  test(`planner CLI publishes the same outputs from a subdirectory ${mode} diff.relative`, (t) => {
    const f = subdirectoryFixture(t, relative);
    f.write(".nvmrc", "22\n");
    f.write("servers/x/main.go", "package main\n// change\n");
    const head = f.commit();
    const run = (directory, name) => {
      const output = join(f.cwd, `${name}-output`);
      const summary = join(f.cwd, `${name}-summary`);
      const result = spawnSync(
        process.execPath,
        [join(root, "scripts/ci/plan.mjs")],
        {
          cwd: directory,
          env: plannerEnvironment({
            CI_BASE: f.base,
            CI_HEAD: head,
            GITHUB_OUTPUT: output,
            GITHUB_STEP_SUMMARY: summary,
          }),
          encoding: "utf8",
        },
      );
      assert.equal(result.status, 0, result.stderr);
      return {
        output: readFileSync(output, "utf8"),
        record: JSON.parse(result.stdout),
      };
    };
    const fromRoot = run(f.cwd, "root");
    assert.equal(
      fromRoot.output,
      "format=false\nfixtures=true\nfixtureTests=\nchangesets=true\ngo=true\nrust=false\ne2e=true\ne2eApi=true\nworkspace=true\nworkflows=false\ndelidev=true\nlino=true\nlicenses=true\ngoPlatforms=true\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
    );
    for (const directory of startDirectories) {
      assert.deepEqual(
        run(join(f.cwd, directory), directory.replaceAll("/", "-")),
        fromRoot,
        `from ${directory}`,
      );
    }
  });
}

test("planner main() publishes the same outputs from a subdirectory with diff.relative", (t) => {
  const f = subdirectoryFixture(t, true);
  f.write(".nvmrc", "22\n");
  const head = f.commit();
  const publish = (directory, name) => {
    const output = join(f.cwd, `${name}-output`);
    main(
      {
        CI_BASE: f.base,
        CI_HEAD: head,
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: join(f.cwd, `${name}-summary`),
      },
      directory,
    );
    return readFileSync(output, "utf8");
  };
  assert.equal(
    publish(join(f.cwd, "servers"), "subdirectory"),
    publish(f.cwd, "root"),
  );
});

test("Lino builds follow the app, shared packaging and native session inputs", () => {
  for (const path of [
    "apps/lino/src/App.tsx",
    "apps/lino/src-tauri/gen/android/app/build.gradle.kts",
    "apps/lino/src-tauri/gen/apple/project.yml",
    "apps/delidev/cef-notices.mjs",
    "apps/delidev/license-texts/Apache-2.0.txt",
    "apps/delidev/appimage-licenses.mjs",
    "apps/delidev/tauri-arguments.mjs",
    "crates/native-session/src/lib.rs",
    "Cargo.lock",
    ".github/workflows/ci-lino.yml",
  ])
    assert.equal(isLinoBuildInput(path), true, path);
  for (const path of [
    "apps/delidev/src/App.tsx",
    "apps/lino/src/App.test.tsx",
    "apps/lino/README.md",
    "apps/lino/src-tauri/src/desktop/tests/service.rs",
    "apps/lino/src-tauri/src/desktop/tests/windows.rs",
    "apps/lino/src-tauri/src/main_window/tests/mod.rs",
    "apps/lino/src-tauri/src/share/tests/mod.rs",
    "apps/lino/src-tauri/gen/android/buildSrc/src/test/kotlin/io/delino/lino/kotlin/BuildTaskTest.kt",
    "crates/native-session/src/login/tests.rs",
    "servers/sandflow-api/worker/src/tests.rs",
    "servers/lino-api/main.go",
  ]) {
    assert.equal(isLinoBuildInput(path), false, path);
  }
  for (const path of [
    "crates/native-session/src/login/tests.rs",
    "servers/sandflow-api/worker/src/tests.rs",
  ]) {
    assert.equal(isDelidevBuildInput(path), false, path);
    assert.equal(isRustInput(path), true, path);
  }
});
