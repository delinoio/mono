// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import { appendFileSync, readdirSync, readFileSync } from "node:fs";
import { join, posix } from "node:path";
import { changedTests } from "./flaky-test.mjs";
import { ComparisonEvent } from "./comparison.mjs";
import { emptyTreeSha } from "./empty-comparison.mjs";
import {
  changedFormatFiles,
  NonUtf8Policy,
  repositoryRoot,
  UnavailablePathPolicy,
} from "./format-changed.mjs";
import { isTestPath } from "./test-paths.mjs";
import {
  declaredReleaseDirectories,
  declaredReleaseInputs,
  isGatewaySource,
  readWorkspacePackages,
  releaseOnlyPackageDirs,
  taskPackageDirs,
  workspacePackageDirs,
  workspaceRoots,
} from "./workspace-packages.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

// Re-exported for the planner's callers and fixtures.
export {
  releaseOnlyPackageDirs,
  taskPackageDirs,
  workspacePackageDirs,
  workspaceRoots,
};

const fixtureInputs = new Set([
  // The deploy fixtures read the repository Changesets config, and the
  // deploy workflow calls the scripts that they cover.
  ".changeset/config.json",
  ".github/workflows/deploy.yml",
  ".github/workflows/ci-tooling.yml",
  // The deploy fixtures check the single `queue` exception.
  ".github/actionlint.yaml",
  "rstack.config.ts",
  "lefthook.yml",
  "scripts/install-git-hooks.mjs",
  // The VPS fixtures run provisioning with stubbed host commands.
  "scripts/vps/provision.sh",
  // The VPS fixtures run this helper against a stubbed `docker`.
  "scripts/vps/start-caddy.sh",
  // The VPS fixtures run this helper against a stubbed `systemctl`.
  "scripts/vps/configure-docker-logs.sh",
  // `scripts/ci/protos-generate.test.mjs` runs this script against a fake `go`
  // in `test:tooling`. It is also a protobuf input (see `protoInputs`).
  "scripts/protos.sh",
]);

// Inputs of validate-changesets.sh and the deploy planner it invokes.
// Workspace manifests, pending changesets, native version files and declared
// release files are selected separately.
const changesetInputs = new Set([
  ".github/workflows/ci-changesets.yml",
  ".github/workflows/deploy.yml",
  "scripts/ci/validate-changesets.sh",
  "scripts/ci/deploy-plan.mjs",
  "scripts/ci/entitlements-plist.mjs",
  "scripts/ci/native-version.mjs",
  "scripts/ci/workspace-node.mjs",
  "scripts/ci/workspace-packages.mjs",
]);

// Files that select fixed tooling tests in addition to what the rules of
// `planFixtures` select, because those tests read them.
const workspaceNodeTest = "scripts/ci/workspace-node.test.mjs";
const turboEnvTest = "scripts/ci/turbo-env.test.mjs";
// The planner tests compare the hand-written input lists of this module with
// the files that they mirror, so a change to one of those files runs them.
const plannerTest = "scripts/ci/plan.test.mjs";
const checksTest = "scripts/ci/plan-checks.test.mjs";
// Every tracked Go test file is read by these planner tests.
const eventsTest = "scripts/ci/plan-events.test.mjs";
const workspaceTest = "scripts/ci/plan-workspace.test.mjs";
const launcherTests = [plannerTest, workspaceNodeTest];
const fixtureTestInputs = new Map([
  [
    ".github/workflows/lino-desktop.yml",
    ["scripts/ci/deploy-workflow.test.mjs", "scripts/ci/lino-release.test.mjs"],
  ],
  [
    ".github/workflows/ci-lino.yml",
    ["scripts/ci/deploy-workflow.test.mjs", "scripts/ci/lino-release.test.mjs"],
  ],
  [
    ".github/workflows/lino-ios.yml",
    ["scripts/ci/deploy-workflow.test.mjs", "scripts/ci/lino-release.test.mjs"],
  ],
  [".github/workflows/installers.yml", ["scripts/ci/deploy-workflow.test.mjs"]],
  [".github/workflows/nightly-tests.yml", ["scripts/ci/ci-workflows.test.mjs"]],
  [
    ".github/workflows/dependency-audit.yml",
    ["scripts/ci/ci-workflows.test.mjs"],
  ],
  [
    ".github/workflows/ownsand-linux-image.yml",
    ["scripts/ci/deploy-workflow.test.mjs"],
  ],
  [
    ".github/workflows/ci-e2e.yml",
    ["scripts/ci/e2e-summary-cache-outcome.test.mjs"],
  ],
  [
    ".github/workflows/ci-delidev.yml",
    [
      "scripts/ci/delidev-release.test.mjs",
      "scripts/ci/deploy-workflow.test.mjs",
    ],
  ],
  // The Go test command of the SandFlow worker job.
  [".github/workflows/ci-rust.yml", [checksTest]],
  // The Rust formatting assertions on the static workflow jobs.
  [".github/workflows/CI.yml", [checksTest]],
  [".github/workflows/ci-static.yml", [checksTest]],
  // The release tests copy the root license files into their fixtures, and the
  // dependency license test reads the reference Apache text.
  [
    "LICENSE-APACHE",
    [
      "scripts/ci/delidev-release.test.mjs",
      "scripts/ci/dependency-licenses.test.mjs",
    ],
  ],
  ["NOTICE", ["scripts/ci/delidev-release.test.mjs"]],
  // The release binary test assembles the agent with its license file from the
  // repository root.
  ["cmds/ownsand-agent/LICENSE", ["scripts/ci/release-binaries.test.mjs"]],
  // The schemas that the SandFlow worker compiles.
  ["servers/sandflow-api/worker/build.rs", [checksTest]],
  // The modules that the Gateway dependency test imports, directly and through
  // the repository rules. The Node.js version guard test also runs the rules.
  ["oss-servers/gateway/packaging/dependencies.test.mjs", [plannerTest]],
  ["scripts/ci/repository-rules.mjs", launcherTests],
  [
    "apps/delidev/src-tauri/tauri.conf.json",
    [
      "scripts/ci/delidev-release.test.mjs",
      "scripts/ci/deploy-plan-cli.test.mjs",
      "scripts/ci/deploy-plan-packages.test.mjs",
    ],
  ],
  // The Node.js version guard test runs these entry points.
  ["scripts/ci/imported-skills.mjs", [workspaceNodeTest]],
  ["cmds/sandcrew-bridge/scripts/build.mjs", [workspaceNodeTest]],
  ["servers/accounts-api/scripts/dev.mjs", launcherTests],
  ["servers/lino-api/scripts/dev.mjs", launcherTests],
  ["servers/sandflow-api/scripts/dev.mjs", launcherTests],
  // The Node.js version guard test does not run this launcher.
  ["servers/sandcrew-api/scripts/dev.mjs", [plannerTest]],
  ["servers/sandflow-api/scripts/worker.mjs", launcherTests],
  ["apps/delidev/third-party-licenses.mjs", [...launcherTests, turboEnvTest]],
  ["servers/ownsand-api/scripts/dev.mjs", launcherTests],
  ["servers/sandrun-api/scripts/dev.mjs", launcherTests],
  // The modules that the Go server entry points import.
  ["servers/internal/devlauncher/coordinator.mjs", launcherTests],
  ["servers/internal/devlauncher/diagnostics.mjs", launcherTests],
  ["servers/internal/devlauncher/env.mjs", launcherTests],
  ["servers/internal/devlauncher/group.mjs", launcherTests],
  ["servers/internal/devlauncher/launcher.mjs", launcherTests],
  ["servers/internal/devlauncher/phase-supervisor.mjs", launcherTests],
  ["servers/internal/devlauncher/supervised-launcher.mjs", launcherTests],
  // The launcher that the lino-api and sandflow-api entry points import.
  ["oss-servers/gateway/dev/dev.mjs", launcherTests],
  // The DeliDev release tests require this file.
  [
    "apps/delidev/src-tauri/entitlements/helper.plist",
    ["scripts/ci/delidev-release.test.mjs"],
  ],
  // The Turbo fixture checks that these external dependencies are task inputs.
  ["apps/delidev/tauri-arguments.mjs", [turboEnvTest]],
  ["docs/servers-delino-gateway-contract.md", [turboEnvTest]],
  ["oss-servers/gateway/OPERATIONS.md", [turboEnvTest]],
  ["oss-servers/gateway/managed.go", [turboEnvTest]],
  // The Turbo fixture follows the real API suites' relative imports.
  ["apps/console/products/ownsand/e2e/dialog-exit.ts", [turboEnvTest]],
  ["apps/console/products/sandrun/e2e/dialog-exit.ts", [turboEnvTest]],
  // The mobile QA tests import the native command mocks.
  ["apps/console/e2e/mobile/delidev.mjs", ["scripts/dev/qa-mobile.test.mjs"]],
  ["apps/console/e2e/mobile/lino.mjs", ["scripts/dev/qa-mobile.test.mjs"]],
  // Both QA tests import `scripts/dev/qa/run.mjs`, which imports the scenarios.
  [
    "apps/console/e2e/scenarios.json",
    ["scripts/dev/qa-mobile.test.mjs", "scripts/dev/qa.test.mjs"],
  ],
  // The mobile QA test rewrites the bundle identifiers of this Xcode project.
  [
    "apps/lino/src-tauri/gen/apple/lino.xcodeproj/project.pbxproj",
    ["scripts/dev/qa-mobile.test.mjs"],
  ],
]);

// The files that native-version.mjs reads and syncs after changeset version.
// The frozen pnpm install already selects the workspace package manifests.
const nativeVersionInput =
  /^(?:Cargo\.lock|apps\/[^/]+\/src-tauri\/(?:Cargo\.toml|tauri\.conf\.json|gen\/apple\/(?:project\.yml|[^/]+\/Info\.plist)))$/;

// The real API suites. A Turbo fixture checks that the TypeScript tasks of
// their package declare the files that they import from outside it.
const realApiSuiteInput =
  /^apps\/[^/]+\/(?:products\/[^/]+\/)?(?:e2e-api\/|e2e-api\.config\.ts$)/;

// The configuration loaders of accounts-api and ownsand-api. The Turbo
// environment test checks that each `dev` task passes every variable that its
// loader reads.
const envLoaderInput =
  /^servers\/(?:accounts|ownsand)-api\/internal\/config\/(?![^/]*_test\.go$)[^/]+\.go$/;

// The Go tests of the OwnSand image scripts. The planner tests check that the
// scripts that they run select the Go checks.
const imageScriptTest = /^cmds\/ownsand-agent\/images\/linux\/[^/]+_test\.go$/;

// `test:tooling` runs every `*.test.mjs` file directly in these two skill
// script directories, so a changed or added test file selects itself.
const skillScriptTest =
  /^\.agents\/skills\/(?:bug-bash|fix-many-issues)\/scripts\/[^/]+\.test\.mjs$/;

const sandflowApiDirectory = "servers/sandflow-api/";

// The commands whose Go import closure `plan-checks.test.mjs` reads to check
// the workspace and real API suite selectors. The workspace command list also
// names the command of every server workspace package, which the test derives
// from the manifests; this is the fixed list of the other commands.
const planChecksGoCommands = [
  "cmds/sandcrew-bridge",
  "cmds/delino-gateway",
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

// The package directories that a Go import scan reaches from `entries`. The
// planner cross-check test follows the Go imports of the checked commands in
// the source text, so it reads these package sources.
function goImportClosure(root, entries, { testsOfEntries = false } = {}) {
  const directories = new Set(entries);
  for (const directory of directories) {
    let names;
    try {
      names = readdirSync(join(root, directory));
    } catch {
      continue;
    }
    for (const name of names) {
      if (!name.endsWith(".go")) continue;
      if (
        name.endsWith("_test.go") &&
        !(testsOfEntries && entries.includes(directory))
      )
        continue;
      let source;
      try {
        source = readFileSync(join(root, directory, name), "utf8");
      } catch {
        continue;
      }
      for (const [, imported] of source.matchAll(
        /^(?:import)?\s*(?:[\w.]+\s+)?"github\.com\/delinoio\/mono\/([^"]+)"$/gm,
      ))
        directories.add(imported);
    }
  }
  return directories;
}

// The Go package directories that `plan-checks.test.mjs` reads: the workspace
// commands, the SandFlow worker test entries and the real API suite commands,
// and every package that their sources import.
export function planChecksGoPackages(root) {
  const sandflowEntries = [];
  try {
    for (const name of readdirSync(join(root, "servers/sandflow-api"), {
      recursive: true,
    })) {
      const path = posix.join("servers/sandflow-api", name);
      if (path.endsWith(".go")) sandflowEntries.push(posix.dirname(path));
    }
  } catch {
    // A fixture checkout can lack the SandFlow API sources.
  }
  let serverCommands = [];
  try {
    serverCommands = readWorkspacePackages(root, {
      skipUnreadableManifests: true,
    })
      .filter(({ dir }) => dir.startsWith("servers/"))
      .map(({ dir }) => `${dir}/cmd/${posix.basename(dir)}`);
  } catch {
    // A checkout without readable workspace directories has no commands.
  }
  return new Set([
    ...goImportClosure(root, [...planChecksGoCommands, ...serverCommands]),
    ...goImportClosure(root, [...new Set(sandflowEntries)], {
      testsOfEntries: true,
    }),
  ]);
}

// The protobuf schemas that `servers/sandflow-api/worker/build.rs` compiles
// and the schemas that they import. `plan-checks.test.mjs` reads them to check
// the Rust selector of every schema that the worker compiles.
export function sandflowWorkerSchemas(root) {
  let build;
  try {
    build = readFileSync(
      join(root, "servers/sandflow-api/worker/build.rs"),
      "utf8",
    );
  } catch {
    return new Set();
  }
  const schemas = new Set(
    [...build.matchAll(/"(delino\/[^"]+\.proto)"/g)].map(
      (match) => `protos/${match[1]}`,
    ),
  );
  for (const schema of schemas) {
    let source;
    try {
      source = readFileSync(join(root, schema), "utf8");
    } catch {
      continue;
    }
    for (const match of source.matchAll(/^import "(delino\/[^"]+\.proto)";/gm))
      schemas.add(`protos/${match[1]}`);
  }
  return schemas;
}

function revisionHasPath(root, revision, path) {
  try {
    execFileSync("git", ["cat-file", "-e", `${revision}:${path}`], {
      cwd: root,
      stdio: "ignore",
    });
    return true;
  } catch {
    return false;
  }
}

// Publish only fixed test paths. A shared or unknown tooling input selects
// the complete suite, even if another file selected a narrower set.
function planFixtures(paths, existingSkillTests, root) {
  const tests = new Set();
  for (const path of paths) {
    for (const test of fixtureTestInputs.get(path) ?? []) tests.add(test);
    if (nativeVersionInput.test(path))
      tests.add("scripts/ci/native-version.test.mjs");
    if (imageScriptTest.test(path)) tests.add(checksTest);
    if (existingSkillTests.has(path)) tests.add(path);
    // `plan-events.test.mjs` and `plan-workspace.test.mjs` read every tracked
    // Go test file, and `plan-workspace.test.mjs` reads every Go file of the
    // Gateway console.
    if (path.endsWith("_test.go")) {
      tests.add(eventsTest);
      tests.add(workspaceTest);
    }
    if (path.startsWith(gatewayConsoleDir) && path.endsWith(".go"))
      tests.add(workspaceTest);
    // `plan-checks.test.mjs` reads the Go sources of the SandFlow API.
    if (path.startsWith(sandflowApiDirectory) && path.endsWith(".go"))
      tests.add(checksTest);
    if (
      realApiSuiteInput.test(path) ||
      envLoaderInput.test(path) ||
      path.startsWith("apps/delidev/license-texts/") ||
      path.startsWith("apps/console/products/sandcrew/i18n/messages/")
    )
      tests.add(turboEnvTest);
    if (realApiSuiteInput.test(path))
      tests.add("scripts/dev/check-changed.test.mjs");
    if (
      path.startsWith(".agents/skills/") ||
      path === "skills-lock.json" ||
      path === "scripts/ci/imported-skills.manifest.json" ||
      path === "scripts/ci/imported-skills.mjs" ||
      path === "scripts/ci/imported-skills.test.mjs"
    ) {
      tests.add("scripts/ci/imported-skills.test.mjs");
      if (path.startsWith(".agents/skills/setup-infisical-dev/")) {
        tests.add("scripts/dev/setup-infisical-skill.test.mjs");
      }
      // The bug bash skill holds the test of its run ledger.
      if (path.startsWith(".agents/skills/bug-bash/")) {
        tests.add(".agents/skills/bug-bash/scripts/bash-run.test.mjs");
      }
      // The Fix Many Issues skill holds the tests of its scripts.
      if (path.startsWith(".agents/skills/fix-many-issues/")) {
        tests.add(".agents/skills/fix-many-issues/scripts/dispatch.test.mjs");
        tests.add(".agents/skills/fix-many-issues/scripts/merge-plan.test.mjs");
      }
    } else if (
      path === "scripts/ci/repository-rules.mjs" ||
      path === "scripts/ci/repository-rules.test.mjs"
    ) {
      tests.add("scripts/ci/repository-rules.test.mjs");
    } else if (path === "docs/repository-workflow-contract.md") {
      tests.add("scripts/ci/deploy-signing-budget.test.mjs");
      tests.add("scripts/ci/deploy-workflow.test.mjs");
    } else if (isTurboConfigInput(path)) {
      // The planner tests check declared inputs, and the Node.js version
      // guard test runs an unfiltered root dev dry run.
      tests.add(plannerTest);
      tests.add(turboEnvTest);
      tests.add("scripts/ci/turbo-node-pin.test.mjs");
      tests.add(workspaceNodeTest);
    } else if (
      fixtureInputs.has(path) ||
      path.startsWith("scripts/ci/") ||
      path.startsWith("scripts/dev/") ||
      isPnpmJobInput(path)
    ) {
      return { fixtures: true, fixtureTests: [] };
    } else if (
      path === ".github/workflows/CI.yml" ||
      (path.startsWith(".github/workflows/ci-") && path.endsWith(".yml"))
    ) {
      tests.add("scripts/ci/ci-workflows.test.mjs");
    }
  }
  if (paths.some((path) => path.endsWith(".proto"))) {
    const schemas = sandflowWorkerSchemas(root);
    if (paths.some((path) => schemas.has(path))) tests.add(checksTest);
  }
  if (
    paths.some((path) => path.endsWith(".go") && !path.endsWith("_test.go"))
  ) {
    const packages = planChecksGoPackages(root);
    if (
      paths.some(
        (path) =>
          path.endsWith(".go") &&
          !path.endsWith("_test.go") &&
          packages.has(posix.dirname(path)),
      )
    )
      tests.add(checksTest);
  }
  return { fixtures: tests.size > 0, fixtureTests: [...tests].sort() };
}

const e2eInputs = new Set([
  ".github/workflows/ci-e2e.yml",
  "turbo.json",
  "turbo.jsonc",
]);

// The app e2e suites render sources from these workspace dependencies, direct
// and transitive, in a browser. A change inside one of these packages changes
// the app behavior without touching an `apps/<app>/` path. Keep this list equal
// to the directories of the workspace dependencies of the apps outside
// `e2eExcludedApps` and of those dependencies;
// plan-checks.test.mjs cross-checks it against the package manifests, because
// the planner runs without installing dependencies and cannot derive it itself.
// `packages/byoa-tauri/` and `protos/delino/lino/` are dependencies only of the
// native apps in `e2eExcludedApps` and stay out. `packages/ownsand-sdk/` is not
// an app dependency and stays out.
export const e2eWorkspacePackages = [
  "apps/gateway/",
  "packages/byoa-react/",
  "packages/delino-auth/",
  "packages/delino-i18n/",
  "packages/delino-ui/",
  "packages/sandrun-sdk/",
  "protos/delino/accounts/",
  "protos/delino/byoa/",
  "protos/delino/gateway/",
  "protos/delino/ownsand/",
  "protos/delino/sandcrew/",
  "protos/delino/sandflow/",
  "protos/delino/sandrun/",
];

// Every CI job that installs the workspace uses the pinned Node runtime and
// a frozen install. pnpm checks all workspace manifests and the patch files
// against the lockfile, even when the job runs tasks for only some packages.
const pnpmJobInputs = new Set([
  ".nvmrc",
  "package.json",
  "pnpm-lock.yaml",
  "pnpm-workspace.yaml",
]);

function isPnpmJobInput(path) {
  return (
    pnpmJobInputs.has(path) ||
    isWorkspaceManifest(path) ||
    (path.startsWith("patches/") && path.endsWith(".patch"))
  );
}

// The logo files outside every package that the Rspress sites build with and
// that their e2e suites compare with the built files. The `build` inputs of
// their `turbo.json` files name the same files.
const siteLogo = /^assets\/delino-logo[^/]*\.png$/;

function isSiteLogoInput(path) {
  // Git attributes decide whether checkout materializes the LFS image or
  // leaves the pointer that the sites would then copy into their output.
  return (
    siteLogo.test(path) ||
    path === ".gitattributes" ||
    path === "assets/.gitattributes"
  );
}

// The e2e support modules that the two Rspress sites share. Their suites import
// them, and their TypeScript tasks compile them.
const rspressE2eSupport = "scripts/dev/rspress-e2e/";

// The native Tauri apps have no browser suite, and no workspace package
// depends on them, so their sources cannot change a browser test job.
// plan-checks.test.mjs fails when one of them gains a `test:e2e*` script or a
// workspace dependent. Their manifests and Turbo configurations stay inputs:
// every browser job installs the workspace and loads its task graph.
export const e2eExcludedApps = ["apps/delidev/", "apps/lino/"];

function isE2eAppInput(path) {
  return (
    /^apps\/[^/]+\//.test(path) &&
    !e2eExcludedApps.some((app) => path.startsWith(app))
  );
}

// The workspace packages that only the native apps in `e2eExcludedApps` depend
// on have no browser suite consumer, so their sources cannot change a browser
// test job. Like the native apps, their Turbo configurations stay inputs:
// every browser job loads the task graph. Frozen install separately selects
// their manifests. plan-checks.test.mjs fails when one gains a dependent outside
// `e2eExcludedApps` or another workspace package becomes native-only.
export const e2eExcludedPackages = [
  "packages/byoa-tauri/",
  "protos/delino/lino/",
];

// Paths inside an app package (except the sources of an excluded app), inside
// a workspace package that an app depends on, or the workspace task
// configuration select the app e2e suites. The `other` matrix group asks Turbo
// to resolve packages even when they have no browser tasks of their own.
export function isE2eInput(path) {
  return (
    e2eInputs.has(path) ||
    isPnpmJobInput(path) ||
    isTurboConfigInput(path) ||
    isSiteLogoInput(path) ||
    path.startsWith(rspressE2eSupport) ||
    isE2eAppInput(path) ||
    e2eWorkspacePackages.some((prefix) => path.startsWith(prefix))
  );
}

const e2eApiDirectories = [
  "apps/accounts/",
  "apps/console/",
  "apps/gateway/",
  "cmds/internal/",
  "cmds/ownsand-agent/",
  "cmds/ownsand-guest/",
  "go/byoa/",
  "go/ownsand/",
  "go/uuidv7/",
  "internal/",
  "packages/byoa-react/",
  "packages/delino-auth/",
  "packages/delino-i18n/",
  "packages/delino-ui/",
  "packages/sandrun-sdk/",
  "protos/delino/accounts/",
  "protos/delino/byoa/",
  "protos/delino/gateway/",
  "protos/delino/ownsand/",
  "protos/delino/sandcrew/",
  "protos/delino/sandflow/",
  "protos/delino/sandrun/",
  "scripts/dev/e2e-api/",
  "servers/accounts-api/",
  "servers/internal/",
  "servers/ownsand-api/",
  "servers/sandcrew-api/",
  "servers/sandrun-api/",
];

export function isE2eApiInput(path) {
  return (
    e2eInputs.has(path) ||
    isPnpmJobInput(path) ||
    path === "go.mod" ||
    path === "go.sum" ||
    e2eApiDirectories.some((directory) => path.startsWith(directory))
  );
}

function isWorkspacePackageFile(path, file) {
  return workspacePackageDirs.some((dir) => path === `${dir}/${file}`);
}

// Turbo reads task configuration at the root and directly inside workspace
// packages. A configuration at any other depth has no effect on the graph.
export function isTurboConfigInput(path) {
  const file = posix.basename(path);
  return (
    /^turbo\.jsonc?$/.test(file) &&
    (path === file ||
      isWorkspacePackageFile(path, file) ||
      workspaceRoots.includes(posix.dirname(posix.dirname(path))))
  );
}

// A package manifest directly inside a workspace package selects the Turbo
// fixtures, which resolve every workspace package.
export function isWorkspaceManifest(path) {
  return (
    isWorkspacePackageFile(path, "package.json") ||
    new RegExp(`^(${workspaceRoots.join("|")})/[^/]+/package\\.json$`).test(
      path,
    )
  );
}

// The server launcher tests and the OwnSand Go SIGTERM test start launchers
// that share this CLI entry check.
const workspaceNodeHelper = "scripts/ci/workspace-node.mjs";

// Root inputs of every workspace package task: the runtime selector, the
// workspace manifests and lockfile, the Turbo task configuration, the root Go
// module that the server packages build, and this workflow.
const workspaceTaskInputs = new Set([
  ".github/workflows/ci-workspace.yml",
  "go.mod",
  "go.sum",
]);

// Files outside every workspace package that the tasks of a package read.
const workspaceExternalInputs = new Set([
  // The Gateway test runs `oss-servers/gateway/packaging/dependencies.test.mjs`, which
  // imports the repository rules and their modules.
  "scripts/ci/git-paths.mjs",
  "scripts/ci/markdown-links.mjs",
  "scripts/ci/native-version.mjs",
  "scripts/ci/repository-rules.mjs",
  "scripts/ci/source-comments.mjs",
  "scripts/ci/workspace-packages.mjs",
  // The `servers/sandcrew-api` build copies these license files and collects
  // the third-party notices with these scripts.
  "LICENSE-APACHE",
  "NOTICE",
  "scripts/ci/nested-license-files.sh",
  "scripts/ci/server-notices.sh",
  // `apps/delino-docs/gateway-webhook-deduplication.test.mjs` reads the webhook
  // guidance of this contract.
  "docs/servers-delino-gateway-contract.md",
]);

// Go packages outside the directories that select the workspace jobs anyway,
// whose non-test sources those jobs read: `workspace-servers` compiles the
// server binaries and cross-compiles `cmds/sandcrew-bridge` for every release
// target (no Go job builds or vets linux/arm64), and the Gateway dependency
// test lists the imports of `cmds/delino-gateway`. The planner test derives
// this list from the Go imports of those commands.
export const workspaceGoDependencies = new Set([
  "cmds/internal/credstore",
  "cmds/ownsand-agent/internal/releasekeys",
  "cmds/ownsand-agent/releasemanifest",
  "go/byoa/acp",
  "go/byoa/acp/wire",
  "go/byoa/agent",
  "go/ownsand",
  "go/ownsand/datapath",
  "go/ownsand/relaybinding",
  "go/ownsand/validate",
  "go/sandrun",
  "go/uuidv7",
  "internal/backoff",
  "internal/filelock",
  "internal/fsutil",
  "internal/loglevel",
  "internal/procgroup",
  "internal/redaction",
  "internal/semver",
]);

function isWorkspaceGoDependency(path) {
  return (
    path.endsWith(".go") &&
    !path.endsWith("_test.go") &&
    workspaceGoDependencies.has(posix.dirname(path))
  );
}

// Any path inside a workspace package (under a workspace root or a single
// package directory with tasks), or a root input of its tasks, selects the
// `workspace-packages` and `workspace-servers` jobs. Together they run the
// tasks of every workspace package (except the Go checks of the server
// packages, which the `go` output selects), because `turbo run --affected`
// selects no package when only a root input such as `package.json`, `turbo.json` or `go.mod`
// changes (checked with turbo 2.11.11). Turbo still resolves the task
// configuration of release-only packages.
export function isWorkspaceInput(path) {
  return (
    workspaceTaskInputs.has(path) ||
    isTurboConfigInput(path) ||
    // The `servers/sandflow-api` build runs `cargo build --locked -p
    // sandflow-worker` through `scripts/worker.mjs`, so the shared provider and
    // the Rust workspace manifests, lockfile and toolchain are build inputs.
    /(^|\/)Cargo\.(toml|lock)$/.test(path) ||
    path === "rust-toolchain" ||
    (path.startsWith("crates/rustls-provider/") && isNativeBuildSource(path)) ||
    // The Gateway workspace test inspects the CLI's transitive Linux imports.
    isGatewaySource(path) ||
    path.startsWith("internal/atomicfile/") ||
    path.startsWith("internal/logto/") ||
    isWorkspaceGoDependency(path) ||
    isPnpmJobInput(path) ||
    path === workspaceNodeHelper ||
    path === relayDigestVectors ||
    isSiteLogoInput(path) ||
    workspaceExternalInputs.has(path) ||
    // The real API suites of the consoles import the shared runner, so the app
    // TypeScript tasks compile it.
    path.startsWith("scripts/dev/e2e-api/") ||
    path.startsWith(rspressE2eSupport) ||
    new RegExp(`^(${workspaceRoots.join("|")})/[^/]+/`).test(path) ||
    workspacePackageDirs.some(
      (dir) =>
        !releaseOnlyPackageDirs.includes(dir) && path.startsWith(`${dir}/`),
    )
  );
}

// GitHub Actions workflows and local actions select the `workflows` job, which
// lints them with actionlint and audits them with zizmor.
export function isWorkflowInput(path) {
  return (
    path.startsWith(".github/workflows/") ||
    path.startsWith(".github/actions/") ||
    // The actionlint step configures its Go toolchain from go.mod.
    path === "go.mod" ||
    // The actionlint configuration changes which diagnostics fail the lint.
    path === ".github/actionlint.yaml"
  );
}

// Protobuf schema inputs: the schemas, the buf configuration, the generation
// script and the production removal list of the breaking-change check. The
// protos job, which the `go` output selects, lints them, checks breaking
// changes and fails when the committed Go or TypeScript bindings differ from
// the generated output.
const protoInputs = new Set([
  "protos/buf.yaml",
  "protos/buf.gen.yaml",
  "protos/buf.lock",
  "protos/production-v1-removals.txt",
  "scripts/protos.sh",
]);

// The `protos` job step runs this module inline to recognize Git's empty tree
// as the comparison base, so a change to it alone must select the Go checks.
const protosEmptyComparison = "scripts/ci/empty-comparison.mjs";

// The TypeScript binding packages in `protos/delino/<name>/`: the committed
// `*_pb.ts` bindings that the drift check compares, and the package manifest,
// TypeScript configuration and generation template that pin the plugin and
// define how the OwnSand SDK end-to-end test resolves the bindings.
const protoTypeScriptPackageInput =
  /^protos\/delino\/[^/]+\/(?:.+_pb\.ts|package\.json|buf\.gen\.yaml|tsconfig(?:\.[^/]+)?\.json)$/;

// The OwnSand SDK package. The OwnSand end-to-end suite
// (servers/ownsand-api/e2e) runs its `src/e2e.test.ts` with rstest against
// the real components, so every path of the package (sources, tests, rstest
// and TypeScript configuration) selects the Go checks.
const ownsandSdkPackage = "packages/ownsand-sdk/";

// The schema migrations, embedded into each service and applied by the
// Postgres-backed tests (and the OwnSand end-to-end suite) that the go-test
// job runs.
const goMigrations = /^servers\/[^/]+\/internal\/db\/migrations\//;

// The relay request digest vectors are read by the Go relaybinding tests and by
// the TypeScript SDK digest test of `packages/ownsand-sdk`, so a change selects
// both the Go checks and the workspace jobs.
const relayDigestVectors =
  "go/ownsand/relaybinding/testdata/request-digest-vectors.json";

// Fixture data under a `testdata` directory of a Go tree is read by Go tests
// (the Go tool ignores such directories as packages, so it holds no `.go`
// package sources that the `.go` selector would catch).
const goTestdata = /^(?:go|cmds|internal|servers)\/(?:.+\/)?testdata\//;

// The golangci-lint configuration that the go-vet job runs.
const golangciConfig = ".golangci.yml";

// The development launcher of ownsand-api. Its test
// TestLauncherForwardsSIGTERMToServerOnGeneratedDatabase in
// `servers/ownsand-api/cmd/ownsand-api` runs the launcher against a Go-built
// server, so a change to the launcher alone must select the Go checks. The
// launcher test (`dev.test.mjs`) and the accounts-api launcher run no Go test.
const ownsandApiLauncher = "servers/ownsand-api/scripts/dev.mjs";

// The modules that the development launchers import. The ownsand-api launcher
// tests above run them.
const devLauncherModules = "servers/internal/devlauncher/";

// The shell scripts and the package manifest of the device agent that Go tests
// read. Each script of `cmds/ownsand-agent/images/linux` is executed with Bash
// (or read and patched) by a test of that package: `build-rootfs.sh` by
// `build-rootfs_test.go`, `fetch-kernel-source.sh` by `kernelcache_test.go`,
// `fetch-kernel.sh` by `fetchkernel_test.go`, `build-kernel.sh` by
// `buildkernel_test.go` and `build-image.sh` by `build-image_test.go`. These
// two build wrappers both source `build-worker.sh`. `release-upload.sh` is run
// by `release_upload_test.go` and `release-check.sh` by
// `release_check_test.go`. The package manifest is read by
// `TestDefaultReleaseManifestURLMatchesThePackageManifest` in
// `cmds/ownsand-agent/internal/config`. A change to one of them alone must
// select the Go checks. `kernel.config` and the scripts of other image
// directories are read by no Go test and stay unselected. The `.gitattributes`
// file of that directory (`* text eol=lf`) decides the line endings of every
// script above in a checkout, and the Go tests execute the checked-out
// scripts with Bash, which rejects CRLF; `checkoutnewline_test.go` and the
// script tests therefore depend on it, so a change to it alone must select the
// Go checks. The package manifest
// also stays a workspace and fixtures input through `isWorkspaceManifest`,
// because the package declares no scripts that the workspace jobs would run.
// The guest helper license and the copy that the `imagebuild` package embeds
// with `go:embed` are read by `TestGuestLicenseCopyMatchesTheSource`, which
// pins the copy to the source, so a change to either file alone must select
// the Go checks. The license of any other command stays unselected.
// Two documents under `docs/` have Go tests that read only a part of them:
// `TestClassifyPublishedTable` in `servers/ownsand-api/internal/billing` reads
// the RPC classification table under the `### Billing` heading of the OwnSand
// protos contract, and `TestExecUnconfirmedDiagnosticMatchesContract` in
// `cmds/delino/internal/ownsandcmd` checks that the OwnSand CLI contract
// quotes one diagnostic. A change to one of these documents selects the Go
// checks only when the part that the test reads changes; a deleted, renamed
// or unreadable document still selects them. Every other document under
// `docs/` stays unselected, and plan-events.test.mjs fails when a Go test
// names a document that is neither a Go input nor one of these documents.
const goDocumentInputs = new Set([
  "docs/cmds-ownsand-cli-foundation.md",
  "docs/protos-ownsand-api-contract.md",
]);

// `dockerfile_test.go` in `servers/ownsand-api/internal/config` reads the
// Dockerfile of the service. `install_darwin_test.go` in
// `cmds/ownsand-agent/packaging` runs the macOS `postinstall` script. The
// OwnSand virtualization Go test reads `cmds/ownsand-agent/entitlements.plist`
// to sign the agent on macOS.
const goTestInputs = new Set([
  "cmds/ownsand-agent/internal/imagebuild/ownsand-guest-license.txt",
  "cmds/ownsand-guest/LICENSE",
  "cmds/ownsand-agent/images/linux/.gitattributes",
  "cmds/ownsand-agent/images/linux/build-image.sh",
  "cmds/ownsand-agent/images/linux/build-kernel.sh",
  "cmds/ownsand-agent/images/linux/build-rootfs.sh",
  "cmds/ownsand-agent/images/linux/build-worker.sh",
  "cmds/ownsand-agent/images/linux/fetch-kernel-source.sh",
  "cmds/ownsand-agent/images/linux/fetch-kernel.sh",
  "cmds/ownsand-agent/images/linux/release-check.sh",
  "cmds/ownsand-agent/images/linux/release-upload.sh",
  "cmds/ownsand-agent/entitlements.plist",
  "cmds/ownsand-agent/package.json",
  "cmds/ownsand-agent/packaging/macos/postinstall",
  "servers/ownsand-api/Dockerfile",
]);

// The TypeScript runtime that the SandFlow replay package embeds with
// `go:embed`. It is inside a server directory without a package manifest, so no
// other selector makes a change to it run the Go checks.
const sandflowRuntime = "servers/sandflow-api/internal/sje/runtime.ts";

// The web share pages that the Lino share package embeds with `go:embed` and
// serves in its tests. The other selectors treat them as server package files,
// which run no Go check.
const linoShareAssets = "servers/lino-api/internal/share/assets/";

// The OwnSand macOS installer compiles and includes these files through cgo
// on Darwin arm64.
const goNativeInputs = new Set([
  "cmds/ownsand-agent/internal/imagebuild/macos_install_darwin_arm64.m",
  "cmds/ownsand-agent/internal/imagebuild/macos_install.h",
]);

// The Gateway console directory holds one small Go package beside its
// TypeScript sources. The Go jobs read its `.go` files, which the suffix
// selects, and its manifest, which a release test of the Gateway packager
// reads. They build without the `gateway_console` tag, so they embed no
// console file; the `workspace` jobs build the console and test the tagged
// package. Every path of the other Gateway source directories selects the Go
// checks.
const gatewayConsoleDir = "apps/gateway/";
const gatewayConsoleManifest = "apps/gateway/package.json";

function isGatewayGoInput(path) {
  return (
    isGatewaySource(path) &&
    (!path.startsWith(gatewayConsoleDir) || path === gatewayConsoleManifest)
  );
}

export function isGoDocumentInput(path) {
  return goDocumentInputs.has(path);
}

function revisionContent(root, revision, path) {
  try {
    return execFileSync("git", ["show", `${revision}:${path}`], {
      cwd: root,
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
      stdio: ["ignore", "pipe", "ignore"],
    });
  } catch {
    return null;
  }
}

// The RPC classification table under the `### Billing` heading of the OwnSand
// protos contract, as `TestClassifyPublishedTable` reads it. Cell padding is
// removed so that re-aligning the Markdown table alone does not differ.
export function billingContractTable(document) {
  const lines = document.split("\n").map((line) => line.trim());
  const heading = lines.indexOf("### Billing");
  if (heading < 0) return null;
  const nextHeading = lines.findIndex(
    (line, index) => index > heading && line.startsWith("#"),
  );
  const section = lines.slice(
    heading,
    nextHeading < 0 ? undefined : nextHeading,
  );
  const cells = (line) =>
    line
      .replace(/^\|+|\|+$/g, "")
      .split("|")
      .map((cell) => cell.trim());
  const header = section.findIndex((line) => {
    const parts = cells(line);
    return (
      parts.length === 4 &&
      parts[0] === "Service" &&
      parts[1].startsWith("Class A") &&
      parts[2].startsWith("Class B") &&
      parts[3] === "Not billed"
    );
  });
  if (header < 0 || section.length < header + 2) return null;
  const rows = [];
  for (const line of section.slice(header + 2)) {
    if (!line.startsWith("|")) break;
    rows.push(cells(line).join("|"));
  }
  return [cells(section[header]).join("|"), ...rows].join("\n");
}

const cliDiagnosticTest =
  "cmds/delino/internal/ownsandcmd/exec_interrupt_diagnostics_test.go";

function decodeGoStringLiteral(literal) {
  let value = "";
  for (let index = 0; index < literal.length; index += 1) {
    const char = literal[index];
    if (char !== "\\") {
      value += char;
      continue;
    }
    index += 1;
    const escaped = literal[index];
    if (escaped === "n") value += "\n";
    else if (escaped === "r") value += "\r";
    else if (escaped === "t") value += "\t";
    else if (escaped === '"' || escaped === "'" || escaped === "\\")
      value += escaped;
    else return null;
  }
  return value;
}

// The diagnostic that TestExecUnconfirmedDiagnosticMatchesContract requires
// docs/cmds-ownsand-cli-foundation.md to quote. Returns null when the test
// source cannot be read or does not hold the constant.
function cliContractDiagnostic(root, revision) {
  const source = revisionContent(root, revision, cliDiagnosticTest);
  if (source === null) return null;
  const match = source.match(
    /\bexecUnconfirmedDiagnostic\s*=\s*"((?:[^"\\]|\\.)*)"/,
  );
  if (match === null) return null;
  const literal = decodeGoStringLiteral(match[1]);
  if (literal === null) return null;
  return literal.replace(/^error: /, "").replace(/\n$/, "");
}

function goDocumentInputChanged(root, base, head, path) {
  const baseDocument = revisionContent(root, base, path);
  const headDocument = revisionContent(root, head, path);
  // Deleting, renaming or making the document unreadable can fail the Go
  // test, and missing content leaves nothing to compare.
  if (baseDocument === null || headDocument === null) return true;
  if (path === "docs/protos-ownsand-api-contract.md") {
    return (
      billingContractTable(baseDocument) !== billingContractTable(headDocument)
    );
  }
  const diagnostic = cliContractDiagnostic(root, head);
  if (diagnostic === null) return true;
  const quote = `\`${diagnostic}\``;
  return baseDocument.includes(quote) !== headDocument.includes(quote);
}

// Go sources, module files, protobuf schema inputs and the inputs of the
// OwnSand end-to-end suite select the repository Go checks. The documents in
// `goDocumentInputs` are selected separately by their changed content.
export function isGoInput(path) {
  return (
    path.endsWith(".go") ||
    /(^|\/)go\.(mod|sum)$/.test(path) ||
    path.endsWith(".proto") ||
    protoInputs.has(path) ||
    protoTypeScriptPackageInput.test(path) ||
    path === ".github/workflows/ci-go.yml" ||
    // The OwnSand SDK e2e and protobuf generation jobs install the workspace.
    isPnpmJobInput(path) ||
    path.startsWith(ownsandSdkPackage) ||
    goMigrations.test(path) ||
    isGatewayGoInput(path) ||
    path === relayDigestVectors ||
    path === ownsandApiLauncher ||
    path.startsWith(devLauncherModules) ||
    path === workspaceNodeHelper ||
    path === protosEmptyComparison ||
    path === golangciConfig ||
    path === sandflowRuntime ||
    path.startsWith(linoShareAssets) ||
    goNativeInputs.has(path) ||
    goTestInputs.has(path) ||
    goTestdata.test(path) ||
    // The Go tests of a task package read its embedded data files (for
    // example the pinned agent components and npm lockfiles of the SandCrew
    // guest bridge), and its package tasks do not run Go, so every path
    // inside it selects the Go checks.
    taskPackageDirs.some((dir) => path.startsWith(`${dir}/`))
  );
}

// Root Rust toolchain, worker fixtures, and the workflow that defines the
// Rust job's packages, toolchain installation and caches. `.rustfmt.toml` is
// not here: the independent `rust-fmt` job checks formatting for every event.
const rustInputs = new Set([
  ".github/workflows/ci-rust.yml",
  sandflowRuntime,
  "servers/sandflow-api/worker/src/manager.txt",
  "servers/sandflow-api/worker/testdata/continuation.txt",
  "rust-toolchain",
]);

// Rust sources, Cargo manifests and lockfiles, the root toolchain files and
// every path of a Tauri app or plugin crate select the Rust checks. A Tauri
// crate also compiles its `tauri.conf.json`, capabilities, permissions and
// icons into the binary.
export function isRustInput(path) {
  return (
    rustInputs.has(path) ||
    // The SandFlow worker builds its RPC types from these schemas and from
    // the schemas that they import; plan-checks.test.mjs reads the list in
    // `worker/build.rs`. It compiles only some of the Accounts schemas.
    /^protos\/delino\/(ownsand|sandflow|sandrun|sandcrew)\/v1\/.*\.proto$/.test(
      path,
    ) ||
    /^protos\/delino\/accounts\/v1\/(billing_account|organization|usage)\.proto$/.test(
      path,
    ) ||
    path.endsWith(".rs") ||
    /(^|\/)Cargo\.(toml|lock)$/.test(path) ||
    /(^|\/)src-tauri\/|^crates\/tauri-plugin-[^/]+\//.test(path)
  );
}

// The `rust-test` job also runs the Go tests of the SandFlow API with the built
// worker (`SANDFLOW_TEST_WORKER`). The worker tests skip in every other job, so
// a change to a Go input of those tests must run that job too: the server, the
// shared server packages, the shared root internal packages that they import
// and their schema migrations. It selects no macOS or Windows Rust job, because
// those run no Go.
const sandflowWorkerTestInput =
  /^(?:(?:servers\/(?:sandflow-api|internal)|go\/(?:ownsand\/relaybinding|sandrun|uuidv7)|internal\/redaction|protos\/delino\/(?:accounts|ownsand|sandcrew|sandflow|sandrun))\/.+\.go|servers\/(?:sandflow-api|internal)\/.+\.sql)$/;

export function isSandflowWorkerTestInput(path) {
  return (
    path === "go.mod" || path === "go.sum" || sandflowWorkerTestInput.test(path)
  );
}

// Tauri builds each app's frontend through its beforeBuildCommand. The
// frontend bundler follows source exports in these workspace dependencies.
// plan-checks.test.mjs cross-checks the package lists against the manifests.
export const delidevFrontendPackages = [
  "packages/byoa-react/",
  "packages/byoa-tauri/",
  "packages/delino-i18n/",
  "packages/delino-ui/",
  "protos/delino/accounts/",
  "protos/delino/byoa/",
  "protos/delino/ownsand/",
  "protos/delino/sandcrew/",
  "protos/delino/sandflow/",
  "protos/delino/sandrun/",
];

export const linoFrontendPackages = [
  "packages/delino-i18n/",
  "packages/delino-ui/",
  "protos/delino/lino/",
  "protos/delino/ownsand/",
  "protos/delino/sandcrew/",
  "protos/delino/sandrun/",
];

function isNativeBuildSource(path) {
  return !path.endsWith(".md") && !isTestPath(path);
}

function isNativeFrontendInput(path, packages) {
  return (
    /\.(?:[cm]?[jt]sx?|css)$/.test(path) &&
    packages.some((prefix) => path.startsWith(prefix))
  );
}

// The DeliDev app builds compile the complete app and bundle the Go sidecar,
// plugin and licenses for their supported targets.
const delidevBuildInputs = new Set([
  ".github/workflows/ci-delidev.yml",
  "Cargo.lock",
  "Cargo.toml",
  "go.mod",
  "go.sum",
  "rust-toolchain",
  // The staging script copies these files into the bundle artifacts.
  "LICENSE-APACHE",
  "NOTICE",
  "scripts/ci/delidev-release.mjs",
  "scripts/ci/workspace-node.mjs",
]);

export function isDelidevBuildInput(path) {
  return (
    delidevBuildInputs.has(path) ||
    isPnpmJobInput(path) ||
    // The Go packages and the generated protocol of the `byoa` command.
    (/^(?:go\/byoa|internal|protos\/delino\/byoa\/v1)\/.+\.go$/.test(path) &&
      !path.endsWith("_test.go")) ||
    (isNativeBuildSource(path) &&
      (/^(?:apps\/delidev|cmds\/byoa|crates\/(?:native-session|rustls-provider|tauri-plugin-byoa))\//.test(
        path,
      ) ||
        isNativeFrontendInput(path, delidevFrontendPackages)))
  );
}

const linoBuildInputs = new Set([
  ".github/workflows/ci-lino.yml",
  "Cargo.lock",
  "Cargo.toml",
  "rust-toolchain",
  "LICENSE-APACHE",
  "NOTICE",
  "apps/delidev/appimage-licenses.mjs",
  "apps/delidev/tauri-arguments.mjs",
  "apps/delidev/third-party-licenses.mjs",
  "apps/delidev/cef-notices.mjs",
  "apps/delidev/notice-destinations.mjs",
]);

export function isLinoBuildInput(path) {
  return (
    linoBuildInputs.has(path) ||
    isPnpmJobInput(path) ||
    (isNativeBuildSource(path) &&
      (/^(?:apps\/lino|apps\/delidev\/license-texts|crates\/(?:native-session|rustls-provider))\//.test(
        path,
      ) ||
        isNativeFrontendInput(path, linoFrontendPackages)))
  );
}

// The caller and all local modules loaded by the comparison and planner steps
// determine which revisions and jobs CI validates.
const ciPlannerModules = [
  "scripts/ci/comparison.mjs",
  "scripts/ci/empty-comparison.mjs",
  "scripts/ci/flaky-test.mjs",
  "scripts/ci/format-changed.mjs",
  "scripts/ci/git-paths.mjs",
  "scripts/ci/plan.mjs",
  "scripts/ci/test-paths.mjs",
  "scripts/ci/workspace-node.mjs",
  "scripts/ci/workspace-packages.mjs",
];

const ciOrchestrationInputs = new Set([
  ".github/workflows/CI.yml",
  ".nvmrc",
  ...ciPlannerModules,
]);

export function isCiOrchestrationInput(path) {
  return ciOrchestrationInputs.has(path);
}

// The dependency license check: the manifests and lockfiles that select the
// dependencies of the npm workspace, the root Go module and the Cargo workspace,
// the toolchain files of its workflow, and the check with its policy, its
// Apache-2.0 reference text, its workflow and every module that it imports
// (plan.test.mjs cross-checks the imports).
const licenseInputs = new Set([
  ".github/workflows/ci-licenses.yml",
  "LICENSE-APACHE",
  "go.mod",
  "go.sum",
  "scripts/ci/dependency-licenses.json",
  "scripts/ci/dependency-licenses.mjs",
  "rust-toolchain",
  // The check imports `scripts/dev/check-changed.mjs`, which loads the planner.
  "scripts/dev/check-changed.mjs",
  ...ciPlannerModules,
]);

export function isLicenseInput(path) {
  return (
    licenseInputs.has(path) ||
    isPnpmJobInput(path) ||
    /(^|\/)Cargo\.(toml|lock)$/.test(path)
  );
}

// A two-dot diff from a base that is not an ancestor of the head also lists the
// reverse of every change that only the base contains, so the selectors would
// run checks for changes that the head never made. Git's built-in empty
// tree is the sole exception. Its diff lists every path of the head when
// a push has no usable prior tip.
function assertAncestorComparison(root, base, head) {
  if (base === emptyTreeSha(root)) return;
  try {
    execFileSync("git", ["merge-base", "--is-ancestor", base, head], {
      cwd: root,
      stdio: "ignore",
    });
    return;
  } catch (error) {
    if (error.status !== 1) throw error;
  }
  throw new Error(
    `Comparison base ${base} is not an ancestor of head ${head}; ` +
      "a two-dot diff would also select the reverse of the base's own changes",
  );
}

// `includeUntracked` is for `pnpm check:changed`, whose head is a snapshot
// commit that contains the untracked files of the working tree: the format
// selection then treats them as present although the index lacks them.
export function plan(
  cwd,
  base,
  head,
  { includeUntracked = false, validateCiOrchestration = false } = {},
) {
  // Reuse the formatter's revision validation and literal-path selection. The
  // planner runs without installed dependencies and cannot evaluate the Rstack
  // exclusions. A formattable path with a non-UTF-8 name or a missing or
  // non-regular working-tree entry selects formatting. The `format`
  // job's formatter checks the exclusions and gives the verdict. Both Defer
  // policies let this selection finish synchronously without an Rstack child.
  const changedFormatting =
    changedFormatFiles(
      cwd,
      base,
      head,
      false,
      NonUtf8Policy.Defer,
      UnavailablePathPolicy.Defer,
      includeUntracked,
    ).length > 0;
  // The formatter selection above validated both revisions.
  const root = repositoryRoot(cwd);
  assertAncestorComparison(root, base, head);
  const paths = execFileSync(
    "git",
    ["diff", "--name-only", "--no-renames", "-z", base, head, "--"],
    // Run from the repository root, like the formatter selectors: with
    // `diff.relative=true`, `git diff --name-only` prints paths relative to
    // (and limited to) its working directory, so a run from a subdirectory
    // would otherwise drop every change outside it and strip the prefix that
    // the selectors below match. Match the formatter's buffer limit so large
    // comparisons do not hit ENOBUFS.
    {
      cwd: root,
      encoding: "utf8",
      maxBuffer: 32 * 1024 * 1024,
    },
  ).split("\0");
  // Exercise the callers and jobs together when CI wiring or the planner
  // changes. Local check:changed continues to run the diff-based checks.
  const fullValidation =
    validateCiOrchestration && paths.some(isCiOrchestrationInput);
  const selects = (input) => fullValidation || paths.some(input);
  const format = changedFormatting || selects(isPnpmJobInput);
  // A deleted or renamed skill test has no file at head, and `node --test`
  // fails on a path that does not exist.
  const existingSkillTests = new Set(
    paths.filter(
      (path) => skillScriptTest.test(path) && revisionHasPath(root, head, path),
    ),
  );
  // The release files that the `github-release` packages of the validation
  // checkout declare. `deploy-plan.mjs --check` verifies them in the changesets
  // job, so a change, deletion or rename of one must run it. The diff lists
  // both sides of a rename (`--no-renames`).
  const releaseInputs = declaredReleaseInputs(root);
  // Directories that a release symlink needs to resolve a later `..`. Deleting
  // the last tracked file of one removes the directory from a clean checkout
  // and the diff lists only that file, so match descendants on a slash boundary.
  const releaseDirectories = [...declaredReleaseDirectories(root)];
  const changesets = selects(
    (path) =>
      changesetInputs.has(path) ||
      nativeVersionInput.test(path) ||
      path.startsWith(".changeset/") ||
      isPnpmJobInput(path) ||
      releaseInputs.has(path) ||
      releaseDirectories.some(
        (directory) => path === directory || path.startsWith(`${directory}/`),
      ),
  );
  const fixtures = fullValidation
    ? { fixtures: true, fixtureTests: [] }
    : planFixtures(paths, existingSkillTests, root);
  const go =
    fullValidation ||
    paths.some((path) =>
      isGoDocumentInput(path)
        ? goDocumentInputChanged(root, base, head, path)
        : isGoInput(path),
    );
  return {
    format,
    ...fixtures,
    changesets,
    go,
    rust: selects(isRustInput),
    sandflowWorker: paths.some(isSandflowWorkerTestInput),
    e2e: selects(isE2eInput),
    e2eApi: selects(isE2eApiInput),
    workspace: selects(isWorkspaceInput),
    workflows: selects(isWorkflowInput),
    delidev: selects(isDelidevBuildInput),
    lino: selects(isLinoBuildInput),
    licenses: selects(isLicenseInput),
  };
}

// Why a forced output has its value. Logged in the ci_plan record only.
export const OutputReason = Object.freeze({
  Diff: "diff",
  MainPush: "main-push",
  Schedule: "schedule",
});

// Runner-provided event context that identifies a push to the main branch.
export const MAIN_PUSH_EVENT = "push";
export const MAIN_REF = "refs/heads/main";

export function isMainPush(env) {
  return (
    env.GITHUB_EVENT_NAME === MAIN_PUSH_EVENT && env.GITHUB_REF === MAIN_REF
  );
}

// Runner-provided event context that identifies the scheduled run. GitHub
// starts scheduled workflows only on the default branch.
export const SCHEDULE_EVENT = "schedule";

export function isScheduledMain(env) {
  return (
    env.GITHUB_EVENT_NAME === SCHEDULE_EVENT && env.GITHUB_REF === MAIN_REF
  );
}

// The planner publishes its selections through these runner-provided files.
const PUBLICATION_VARIABLES = Object.freeze([
  "GITHUB_OUTPUT",
  "GITHUB_STEP_SUMMARY",
]);

// Without `cwd`, Git inherits the OS working directory and the verified root
// is used for the whole run. `process.cwd()` would hold U+FFFD for each invalid
// byte of a non-UTF-8 checkout path and could name a decoded sibling directory
// instead of the checkout.
export function main(env = process.env, cwd) {
  // Check the publication targets before any selection or logging so a missing
  // variable fails closed with nothing printed or written.
  for (const name of PUBLICATION_VARIABLES) {
    if (typeof env[name] !== "string" || env[name] === "") {
      throw new Error(
        `${name} is not set; the planner publishes its selections through it`,
      );
    }
  }
  const diffPlan = plan(cwd ?? repositoryRoot(), env.CI_BASE, env.CI_HEAD, {
    validateCiOrchestration: true,
  });
  // A main push compares only its own changes (its predecessor may have
  // failed or been rewritten), so validate the whole head, including all
  // tooling and releases.
  // Formatting still checks only the resolved range, even on a pull request
  // where the job runs unconditionally.
  const mainPush = isMainPush(env);
  const pullRequest = env.GITHUB_EVENT_NAME === ComparisonEvent.PullRequest;
  // The macOS and Windows jobs (`go-platforms` and `rust-platforms`) are the
  // most expensive CI jobs, and a main push repeats the platform validation
  // that its pull request already passed. They therefore follow their own
  // outputs: a pull request or manual comparison selects them with `go` and
  // `rust`, a main push never selects them, and the scheduled run on main
  // always selects both. The scheduled run validates each platform against
  // the main head, so a platform break that two merged pull requests make
  // together surfaces within a day, and it saves the main-scoped platform
  // caches that pull requests restore.
  const scheduled = isScheduledMain(env);
  const runners = pullRequest
    ? [...changedTests(repositoryRoot(cwd), env.CI_BASE, env.CI_HEAD).keys()]
    : [];
  // `sandflowWorker` is not an output. It selects the Linux Rust jobs through
  // `rust`, but not `rustPlatforms`.
  const { sandflowWorker, ...selections } = diffPlan;
  const rust = diffPlan.rust || sandflowWorker;
  const result = {
    ...selections,
    format: diffPlan.format || pullRequest,
    fixtures: diffPlan.fixtures || mainPush,
    fixtureTests: mainPush ? [] : diffPlan.fixtureTests,
    changesets: diffPlan.changesets || mainPush,
    go: diffPlan.go || mainPush,
    rust: rust || mainPush,
    e2e: diffPlan.e2e || mainPush,
    e2eApi: diffPlan.e2eApi || mainPush,
    workspace: diffPlan.workspace || mainPush,
    workflows: diffPlan.workflows || mainPush,
    // The app builds use macOS and Windows runners, so they follow the rule of
    // the platform jobs below.
    delidev: scheduled || (diffPlan.delidev && !mainPush),
    lino: scheduled || (diffPlan.lino && !mainPush),
    licenses: diffPlan.licenses || mainPush,
    goPlatforms: scheduled || (diffPlan.go && !mainPush),
    rustPlatforms: scheduled || (diffPlan.rust && !mainPush),
    flakyTest: runners.length > 0,
    flakyRunners: runners.join(","),
  };
  const reasonOf = (selectedByDiff) =>
    mainPush && !selectedByDiff ? OutputReason.MainPush : OutputReason.Diff;
  // `main-push` on a platform output means that the main push deselected it;
  // `schedule` means that the scheduled run selected it.
  const platformReasonOf = (selectedByDiff) => {
    if (scheduled) return OutputReason.Schedule;
    if (mainPush && selectedByDiff) return OutputReason.MainPush;
    return OutputReason.Diff;
  };
  const record = {
    event: "ci_plan",
    validationRevision: execFileSync("git", ["rev-parse", "HEAD"], {
      cwd,
      encoding: "utf8",
    }).trim(),
    base: env.CI_BASE,
    head: env.CI_HEAD,
    ...result,
    goReason: reasonOf(diffPlan.go),
    rustReason: reasonOf(rust),
    fixturesReason: reasonOf(diffPlan.fixtures),
    changesetsReason: reasonOf(diffPlan.changesets),
    e2eReason: reasonOf(diffPlan.e2e),
    e2eApiReason: reasonOf(diffPlan.e2eApi),
    workspaceReason: reasonOf(diffPlan.workspace),
    workflowsReason: reasonOf(diffPlan.workflows),
    delidevReason: platformReasonOf(diffPlan.delidev),
    linoReason: platformReasonOf(diffPlan.lino),
    licensesReason: reasonOf(diffPlan.licenses),
    goPlatformsReason: platformReasonOf(diffPlan.go),
    rustPlatformsReason: platformReasonOf(diffPlan.rust),
  };
  appendFileSync(
    env.GITHUB_OUTPUT,
    Object.entries(result)
      .map(
        ([key, value]) =>
          `${key}=${Array.isArray(value) ? value.join(" ") : value}\n`,
      )
      .join(""),
  );
  appendFileSync(
    env.GITHUB_STEP_SUMMARY,
    `CI plan: ${JSON.stringify(record)}\n`,
  );
  // Logged last so a failed publication never leaves a success record behind.
  console.log(JSON.stringify(record));
}

// A selection failure (a comparison revision that does not exist, an unset or
// malformed comparison, an unreadable checkout) must reach the log as one
// parseable record, like the formatter's, not as a stack trace. Exit code 2 is
// the formatter's handled-failure code and tells it apart from a crash (1).
// `main()` checks both publication variables first, then writes the outputs and
// the summary only after `plan()` succeeds, and logs the ci_plan record last, so
// a selection or configuration failure publishes and prints nothing and the
// `changes` job still fails closed. Residual limit: a real I/O failure on the
// second write (the summary) can still leave the outputs file written; atomic
// publishing is out of scope.
if (isWorkspaceCli(import.meta)) {
  try {
    main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "ci_format_error", message: error.message }),
    );
    process.exitCode = 2;
  }
}
