// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import {
  WORKSPACE_MANIFEST_NAME,
  WORKSPACE_PACKAGES_KEY,
  workspaceEntries,
} from "./workspace-manifest.mjs";
import {
  isGoInput,
  main,
  plan,
  releaseOnlyPackageDirs,
  taskPackageDirs,
  workspacePackageDirs,
  workspaceRoots,
} from "./plan.mjs";
import { root, fixture } from "./plan-fixtures.mjs";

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
