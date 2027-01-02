// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  mkdtempSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, posix } from "node:path";
import test from "node:test";
import {
  namedWorkspaceAlias,
  readWorkspacePackages,
} from "./workspace-packages.mjs";
import {
  isRustInput,
  MAIN_REF,
  delidevFrontendPackages,
  e2eWorkspacePackages,
  e2eExcludedApps,
  e2eExcludedPackages,
  isE2eInput,
  isGoInput,
  isWorkspaceInput,
  linoFrontendPackages,
  main,
  plan,
  planChecksGoPackages,
  workspaceGoDependencies,
} from "./plan.mjs";
import { root, fixture } from "./plan-fixtures.mjs";

test("Go sources, module files and protobuf inputs select Go checks", async (t) => {
  for (const path of [
    "cmds/example/main.go",
    "cmds/example/go.mod",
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
    "protos/delino/accounts/buf.gen.yaml",
    "protos/delino/accounts/package.json",
    "protos/delino/accounts/v1/credit_pb.ts",
    "apps/accounts/package.json",
    "packages/delino-ui/package.json",
    ".github/workflows/ci-go.yml",
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "go/ownsand/relaybinding/testdata/request-digest-vectors.json",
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
    "cmds/ownsand-agent/packaging/macos/postinstall",
    "go/example/testdata/case.golden",
    "cmds/example/internal/testdata/input.json",
    "internal/example/testdata/input.txt",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      assert.equal(plan(f.cwd, f.base, f.commit()).go, true);
    });
  }
  const f = fixture(t);
  f.write("cmds/example/README.md");
  f.write("cmds/example/go.mod.example");
  f.write("protos/AGENTS.md");
  f.write("protos/delino/ownsand/README.md");
  f.write("protos/delino/ownsand/v1/notes_pb.md");
  f.write("docs/buf.yaml");
  f.write("packages/ownsand-sdk/src/client.ts");
  f.write("apps/accounts/src/App.tsx");
  f.write("rstest.config.ts");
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
  f.write("cmds/example/.golangci.yml");
  assert.equal(plan(f.cwd, f.base, f.commit()).go, false);
});

for (const [path, selectsWorkspace] of [
  ["scripts/ci/workspace-node.mjs", true],
  ["scripts/ci/deploy-signing-budget.test.mjs", false],
]) {
  test(`affected checks for ${path}`, (t) => {
    const f = fixture(t);
    f.write(path);
    const selected = plan(f.cwd, f.base, f.commit());
    assert.equal(selected.go, false);
    assert.equal(selected.workspace, selectsWorkspace);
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

test("the device agent package manifest selects Go and the jobs that install the workspace", (t) => {
  const f = fixture(t);
  f.write("cmds/ownsand-agent/package.json");
  const selected = plan(f.cwd, f.base, f.commit());
  assert.equal(selected.go, true);
  assert.equal(selected.workspace, true);
  assert.equal(selected.fixtures, true);
  assert.equal(selected.e2e, true);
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
  f.write("protos/delino/ownsand/v1/relay.proto");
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
  f.write("cmds/example/main.go");
  // The OwnSand SDK is not a dependency of an app, and a sibling directory
  // that only shares a package prefix is not the shared UI package.
  f.write("packages/ownsand-sdk/src/client.ts");
  f.write("packages/delino-ui-example/src/button.tsx");
  f.write("protos/delino/example/v1/example_pb.ts");
  f.write("protos/buf.yaml");
  assert.equal(plan(f.cwd, f.base, f.commit()).e2e, false);
});

test("Turbo configuration selects jobs that resolve the full package scope", (t) => {
  const f = fixture(t);
  const paths = [
    "packages/ownsand-sdk/turbo.json",
    "packages/ownsand-sdk/turbo.jsonc",
    "cmds/delino/turbo.json",
    "turbo.jsonc",
  ];
  let base = f.base;
  for (const path of paths) {
    f.write(path);
    const head = f.commit();
    const result = plan(f.cwd, base, head);
    assert.equal(result.e2e, true, path);
    assert.equal(result.workspace, true, path);
    base = head;
  }
  f.git("rm", paths[0]);
  assert.equal(plan(f.cwd, base, f.commit()).e2e, true);
});

// The repository directories of the Go packages that `entries` and their
// imports use. The scan reads the source text, so it also follows the imports
// of files for other platforms and needs no Go toolchain.
function goImportClosure(entries) {
  const directories = new Set(entries);
  for (const directory of directories) {
    for (const name of readdirSync(join(root, directory))) {
      if (!name.endsWith(".go") || name.endsWith("_test.go")) continue;
      const source = readFileSync(join(root, directory, name), "utf8");
      for (const [, imported] of source.matchAll(
        /^(?:import)?\s*(?:[\w.]+\s+)?"github\.com\/delinoio\/mono\/([^"]+)"$/gm,
      ))
        directories.add(imported);
    }
  }
  return [...directories];
}

test("the workspace selection covers the Go packages that its job reads", () => {
  // The Gateway dependency test of `workspace-packages` lists the imports of
  // the Gateway command.
  const directories = goImportClosure(["cmds/delino-gateway"]);
  const plannerPackages = planChecksGoPackages(root);
  for (const directory of directories) {
    assert.ok(isWorkspaceInput(`${directory}/example.go`), directory);
    assert.ok(plannerPackages.has(directory), directory);
  }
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
  // The apps outside `e2eExcludedApps`, followed by each workspace package that
  // they reach.
  const pending = packages.filter(
    ({ dir }) =>
      dir.startsWith("apps/") && !e2eExcludedApps.includes(`${dir}/`),
  );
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

test("each native build covers its transitive workspace frontend dependencies", () => {
  const packages = readWorkspacePackages(root);
  const byDir = new Map(packages.map((pkg) => [pkg.dir, pkg]));
  for (const [app, inputs] of [
    ["apps/delidev", delidevFrontendPackages],
    ["apps/lino", linoFrontendPackages],
  ]) {
    const dirs = new Set([app]);
    for (const dir of dirs) {
      for (const dependency of workspaceDependencyDirs(
        packages,
        dir,
        byDir.get(dir).manifest,
        [
          "dependencies",
          "devDependencies",
          "optionalDependencies",
          "peerDependencies",
        ],
      )) {
        dirs.add(dependency);
      }
    }
    dirs.delete(app);
    assert.deepEqual(
      [...inputs].sort(),
      [...dirs].map((dir) => `${dir}/`).sort(),
      app,
    );
  }
});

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

test("the native-only workspace packages are the dependencies of the excluded apps alone", () => {
  const packages = readWorkspacePackages(root);
  const manifests = new Map(
    packages.map(({ dir, manifest }) => [dir, manifest]),
  );
  const apps = packages.filter(({ dir }) => dir.startsWith("apps/"));
  const isExcludedApp = ({ dir }) => e2eExcludedApps.includes(`${dir}/`);
  const reached = (roots) => {
    const targets = new Set();
    const pending = [...roots];
    const visited = new Set(roots.map(({ dir }) => dir));
    for (const { dir, manifest } of pending) {
      for (const targetDir of workspaceDependencyDirs(packages, dir, manifest, [
        "dependencies",
        "devDependencies",
        "optionalDependencies",
        "peerDependencies",
      ])) {
        targets.add(targetDir);
        if (visited.has(targetDir)) continue;
        visited.add(targetDir);
        pending.push({ dir: targetDir, manifest: manifests.get(targetDir) });
      }
    }
    return targets;
  };
  const browser = reached(apps.filter((app) => !isExcludedApp(app)));
  const nativeOnly = [...reached(apps.filter(isExcludedApp))]
    .filter((dir) => !dir.startsWith("apps/") && !browser.has(dir))
    .map((dir) => `${dir}/`)
    .sort();
  assert.deepEqual(nativeOnly, [...e2eExcludedPackages].sort());
  for (const prefix of e2eExcludedPackages) {
    const dir = prefix.replace(/\/$/, "");
    const excluded = packages.find((pkg) => pkg.dir === dir);
    assert.ok(excluded, `${dir} is not a workspace package`);
    // A browser suite reads the package, so it has to select the browser jobs.
    assert.deepEqual(
      Object.keys(excluded.manifest.scripts ?? {}).filter((script) =>
        script.startsWith("test:e2e"),
      ),
      [],
      `${dir} has a browser suite: remove it from e2eExcludedPackages`,
    );
  }
});

test("native-only workspace package sources do not select the e2e suites", () => {
  for (const path of [
    "packages/byoa-tauri/src/index.ts",
    "packages/byoa-tauri/src/package.json",
    "protos/delino/lino/v1/lino_pb.ts",
    "protos/delino/lino/nested/package.json",
  ]) {
    assert.equal(isE2eInput(path), false, path);
  }
  for (const path of [
    "packages/byoa-tauri/package.json",
    "packages/byoa-tauri/turbo.json",
    "protos/delino/lino/package.json",
    "protos/delino/lino/turbo.jsonc",
    "packages/delino-ui/src/button.tsx",
    "packages/byoa-react/src/index.ts",
    "protos/delino/accounts/v1/credit_pb.ts",
  ]) {
    assert.equal(isE2eInput(path), true, path);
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
