// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdtempSync,
  mkdirSync,
  openSync,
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
  entryPath,
  tryNamedEntry,
  writeNamedEntry,
} from "./fixture-named-entry.mjs";
import { changedTests } from "./flaky-test.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import {
  declaredReleaseInputs,
  namedWorkspaceAlias,
  readWorkspacePackages,
} from "./workspace-packages.mjs";
import {
  MAIN_PUSH_EVENT,
  MAIN_REF,
  OutputReason,
  SCHEDULE_EVENT,
  e2eWorkspacePackages,
  isMainPush,
  isScheduledMain,
  main,
  plan,
  releaseOnlyPackageDirs,
  taskPackageDirs,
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
function plannerEnvironment(extra = {}) {
  return {
    ...isolateGitEnvironment(
      Object.fromEntries(
        Object.entries(process.env).filter(
          ([key]) => key !== "CI_BASE" && !key.startsWith("GITHUB_"),
        ),
      ),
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
  f.write("src/one_test.go");
  f.write("src/unit.rs", "#[test] fn example() {}");
  f.write("packages/ownsand-sdk/src/e2e.test.ts");
  const head = f.commit();
  assert.deepEqual(Object.fromEntries(changedTests(f.cwd, base, head)), {
    node: ["new name.test.js"],
    rstest: ["apps/a/src/page.test.tsx"],
    e2e: ["apps/a/e2e/page.e2e.ts"],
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
    quality: false,
    format: false,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
  });
  f.write("assets/image.svg");
  assert.deepEqual(plan(f.cwd, f.base, f.commit()), {
    quality: false,
    format: false,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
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
    quality: true,
    format: true,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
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
      quality: true,
      format: true,
      fixtures: false,
      go: false,
      rust: false,
      e2e: false,
      workspace: false,
      workflows: false,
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
    ".changeset/brave-cats-run.md",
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
    "apps/delino-accounts/turbo.json",
    "servers/accounts-api/turbo.json",
    "packages/delino-ui/turbo.json",
  ]) {
    await t.test(path, (t) => {
      const f = fixture(t);
      f.write(path);
      const result = plan(f.cwd, f.base, f.commit());
      assert.equal(result.quality, true);
      assert.equal(result.fixtures, true);
    });
  }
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
        quality: selected,
        format: false,
        fixtures: selected,
        go: false,
        rust: false,
        e2e: false,
        workspace: false,
        workflows: false,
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
  assert.equal(result.quality, true);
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
    "apps/delino-accounts/package.json",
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
      assert.equal(result.quality, true);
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
  assert.equal(result.quality, true);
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
  f.write("apps/delino-accounts/src/package.json");
  f.write("apps/delino-accounts/src/index.css");
  f.write("apps/package.json");
  f.write("apps/delino-accounts/package.json.example");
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

test("changes to declared release files select fixtures", async (t) => {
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
      assert.equal(result.fixtures, true);
      assert.equal(result.quality, true);
    });
  }
});

test("failed manifest reads preserve other packages' release inputs", async (t) => {
  for (const manifestPath of [
    "apps/unrelated/package.json",
    "cmds/ownsand/package.json",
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
            assert.equal(result.fixtures, true, path);
            assert.equal(result.quality, true, path);
            f.git("reset", "--hard", base);
          }
        }

        f.write("unrelated.plist");
        const unrelated = plan(f.cwd, base, f.commit());
        assert.equal(unrelated.fixtures, false);
        assert.equal(unrelated.quality, false);

        if (failingPath === manifestPath) {
          f.git("reset", "--hard", base);
          f.write(manifestPath, "{ still malformed");
          assert.equal(plan(f.cwd, base, f.commit()).fixtures, true);
        }
      });
    }
  }
});

test("entitlements symlink paths select fixtures even after a link breaks", async (t) => {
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
          assert.equal(result.fixtures, true, path);
          assert.equal(result.quality, true, path);
          f.git("reset", "--hard", base);
        }
      }
    });
  }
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
      assert.equal(result.fixtures, true);
      assert.equal(result.quality, true);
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
    assert.equal(result.fixtures, false);
    assert.equal(result.quality, false);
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
    assert.equal(result.fixtures, false);
    assert.equal(result.quality, false);
  });
  await t.test("a file that only a non-release package declares", (t) => {
    const f = fixture(t);
    writeReleasePackage(f, { target: "vps" });
    const base = f.commit();
    f.write("cmds/ownsand-agent/entitlements.plist", "changed\n");
    assert.equal(plan(f.cwd, base, f.commit()).fixtures, false);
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
    assert.equal(plan(f.cwd, base, f.commit()).fixtures, false);
  });
  await t.test("an unreadable manifest declares nothing", (t) => {
    const f = fixture(t);
    f.write("cmds/ownsand-agent/package.json", "{ not json");
    const base = f.commit();
    f.write("LICENSE", "changed\n");
    assert.equal(plan(f.cwd, base, f.commit()).fixtures, false);
  });
});

test("the repository declares release files that exist and select fixtures", (t) => {
  const inputs = declaredReleaseInputs(root);
  assert.ok(inputs.has("cmds/ownsand-agent/entitlements.plist"));
  for (const path of inputs) {
    assert.ok(existsSync(join(root, path)), `${path} must exist`);
  }
});

const WORKSPACE_MANIFEST_NAME = "pnpm-workspace.yaml";
const WORKSPACE_PACKAGES_KEY = "packages:";
const WORKSPACE_TRAILING_SETTING = "onlyBuiltDependencies:\n  - esbuild\n";
// A planner-supported workspace glob is exactly "<root>/*": a plain directory
// path of one or more segments (such as "apps" or "protos/delino") followed by
// a single-level wildcard. Anything else (negation, "**", relative prefixes,
// bare directories) is not understood by the planner's workspace manifest
// selector.
const WORKSPACE_GLOB_PATTERN =
  /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)\/\*$/;
// A planner-supported single package entry is a plain directory path of one
// or more segments without a wildcard (such as "cmds/ownsand"). The planner
// lists these directories in `workspacePackageDirs`.
const WORKSPACE_DIR_PATTERN = /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)$/;

function workspaceGlobRoots(manifest) {
  return workspaceEntries(manifest).roots;
}

// Reads the supported "<root>/*" globs and single package directories from the
// `packages:` block. Entries can use quotes, trailing comments, or a split line.
function workspaceEntries(manifest) {
  const lines = manifest.split(/\r?\n/);
  const start = lines.findIndex(
    (line) => line.trimEnd() === WORKSPACE_PACKAGES_KEY,
  );
  assert.notEqual(
    start,
    -1,
    `${WORKSPACE_MANIFEST_NAME} has no packages block`,
  );
  const roots = [];
  const dirs = [];
  const blankOrComment = /^\s*(#.*)?$/;
  for (let index = start + 1; index < lines.length; index++) {
    const line = lines[index];
    // Blank and comment-only lines, at any indentation, do not end the block.
    if (blankOrComment.test(line)) {
      continue;
    }
    if (/^\S/.test(line)) {
      break;
    }
    const entryMatch = line.match(/^(\s*)-(?=\s|$)(.*)$/);
    if (!entryMatch) {
      continue;
    }
    const [, indent, inlineValue] = entryMatch;
    const split = blankOrComment.test(inlineValue);
    let value = inlineValue;
    if (split) {
      const markerLine = index + 1;
      do {
        index++;
      } while (index < lines.length && blankOrComment.test(lines[index]));
      value = lines[index] ?? "";
      if (value.search(/\S/) <= indent.length) {
        throw new Error(
          `${WORKSPACE_MANIFEST_NAME}:${markerLine} workspace entry has no scalar after -`,
        );
      }
    }
    let entry = value.replace(/\s+#.*$/, "").trim();
    const quoted = entry.match(/^(['"])(.*)\1$/);
    if (quoted) {
      entry = quoted[2];
    }
    const globMatch = entry.match(WORKSPACE_GLOB_PATTERN);
    const dirMatch = entry.match(WORKSPACE_DIR_PATTERN);
    // Reject YAML structure that the path patterns could accept as a string.
    const unsupportedSplitValue =
      split && !quoted && /^[-?:](?:\s|$)|^[\[\]{}&|>]|:(?:\s|$)/.test(entry);
    if ((!globMatch && !dirMatch) || unsupportedSplitValue) {
      throw new Error(
        `unsupported ${WORKSPACE_MANIFEST_NAME} workspace entry: ${entry}`,
      );
    }
    if (globMatch) {
      roots.push(globMatch[1]);
    } else {
      dirs.push(dirMatch[1]);
    }
  }
  if (roots.length === 0) {
    throw new Error(`${WORKSPACE_MANIFEST_NAME} packages block has no entries`);
  }
  return { roots, dirs };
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
      "packages:\n  - apps/*\n  - cmds/ownsand\n  - 'cmds/ownsand-agent' # note\n",
    ),
    { roots: ["apps"], dirs: ["cmds/ownsand", "cmds/ownsand-agent"] },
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
    .replace("  - cmds/ownsand\n", '  -\n    "cmds/ownsand"\n');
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
    "gateway/catalog/providers.csv",
    "apps/delino-gateway/console.js",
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
    "scripts/protos.sh",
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
    ".github/workflows/CI.yml",
    ".nvmrc",
    "package.json",
    "pnpm-lock.yaml",
    "pnpm-workspace.yaml",
    "servers/ownsand-api/internal/db/migrations/0001_initial.sql",
    "servers/accounts-api/internal/db/migrations/00001_billing_accounts.sql",
    "servers/sandrun-api/internal/db/migrations/00001_core.sql",
    "go/ownsand/relaybinding/testdata/request-digest-vectors.json",
    "servers/ownsand-api/scripts/dev.mjs",
    ".golangci.yml",
    "cmds/ownsand-agent/images/linux/build-rootfs.sh",
    "cmds/ownsand-agent/images/linux/fetch-kernel-source.sh",
    "cmds/ownsand-agent/images/linux/fetch-kernel.sh",
    "cmds/ownsand-agent/images/linux/build-kernel.sh",
    "cmds/ownsand-agent/images/linux/build-image.sh",
    "cmds/ownsand-agent/images/linux/.gitattributes",
    "cmds/ownsand-agent/package.json",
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
  f.write("apps/delino-accounts/package.json");
  f.write("docs/buf.yaml");
  f.write("packages/ownsand-sdk-example/src/client.ts");
  f.write("packages/delino-ui/package.json");
  f.write("apps/delino-accounts/src/App.tsx");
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

test("the ownsand-api launcher selects the Go checks and the workspace jobs", (t) => {
  const f = fixture(t);
  f.write("servers/ownsand-api/scripts/dev.mjs");
  const selected = plan(f.cwd, f.base, f.commit());
  assert.equal(selected.go, true);
  assert.equal(selected.workspace, true);
  assert.equal(selected.e2e, false);
});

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
    assert.equal(selected.quality, true);
    assert.equal(selected.fixtures, true);
  });
}

for (const script of [
  "build-image.sh",
  "build-kernel.sh",
  "build-rootfs.sh",
  "build-worker.sh",
  "fetch-kernel-source.sh",
  "fetch-kernel.sh",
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
    "crates/example/src/lib.rs",
    "crates/example/build.rs",
    "Cargo.toml",
    "Cargo.lock",
    "rust-toolchain",
    ".rustfmt.toml",
    ".github/workflows/CI.yml",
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

test("deleted Rust files still select Rust checks", (t) => {
  const f = fixture(t);
  f.write("crates/example/src/old.rs");
  const base = f.commit();
  f.git("rm", "--quiet", "crates/example/src/old.rs");
  assert.equal(plan(f.cwd, base, f.commit()).rust, true);
});

test("app paths and shared workspace inputs select e2e suites", async (t) => {
  for (const path of [
    "apps/delino-accounts/src/App.tsx",
    "apps/delino-docs/docs/guide/introduction.md",
    "apps/delino-site/e2e.config.ts",
    "packages/delino-ui/src/dialog.tsx",
    "packages/delino-ui/package.json",
    "protos/delino/ownsand/v1/common_pb.ts",
    "protos/delino/ownsand/package.json",
    "protos/delino/accounts/v1/credit_pb.ts",
    "protos/delino/accounts/package.json",
    ".github/workflows/CI.yml",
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

function assertE2eWorkspacePackages(packages, plannerPackages) {
  const packageDirs = new Map(
    packages.map(({ dir, manifest }) => [manifest.name, dir]),
  );
  const workspaceDirs = new Set(packages.map(({ dir }) => dir));
  const expected = new Set();
  for (const { dir, manifest: app } of packages) {
    if (!dir.startsWith("apps/")) continue;
    for (const dependencies of [app.dependencies, app.devDependencies]) {
      for (const [key, spec] of Object.entries(dependencies ?? {})) {
        if (typeof spec !== "string" || !spec.startsWith("workspace:"))
          continue;
        const target = spec.slice("workspace:".length);
        if (target.startsWith("./") || target.startsWith("../")) {
          const targetDir = posix.join(dir, target).replace(/\/+$/, "");
          assert.ok(
            workspaceDirs.has(targetDir),
            `${targetDir} is not a workspace package`,
          );
          expected.add(`${targetDir}/`);
          continue;
        }
        const name = namedWorkspaceAlias(target) ?? key;
        assert.ok(packageDirs.has(name), `${name} is not a workspace package`);
        expected.add(`${packageDirs.get(name)}/`);
      }
    }
  }
  assert.deepEqual([...plannerPackages].sort(), [...expected].sort());
}

test("the e2e workspace packages equal the workspace dependencies of the apps", () => {
  // The planner lists these paths so it can run without installed dependencies.
  assertE2eWorkspacePackages(readWorkspacePackages(root), e2eWorkspacePackages);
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
    "apps/delino-accounts/src/App.tsx",
    "packages/delino-ui/src/slider.tsx",
    "packages/ownsand-sdk/rstest.config.ts",
    "servers/accounts-api/scripts/dev.test.mjs",
    "servers/ownsand-api/internal/api/server.go",
    ".github/workflows/CI.yml",
    ".nvmrc",
    "go.mod",
    "go.sum",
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

test("workflows and local actions select the workflow lint", async (t) => {
  for (const path of [
    ".github/workflows/CI.yml",
    ".github/workflows/deploy.yml",
    ".github/workflows/new.yaml",
    ".github/actions/setup/action.yml",
    ".github/actionlint.yaml",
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
        quality: true,
        format: true,
        fixtures: selected,
        go: false,
        rust: false,
        e2e: false,
        workspace: false,
        workflows: selected,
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
        quality: true,
        format: true,
        fixtures: selected,
        go: false,
        rust: false,
        e2e: false,
        workspace: false,
        workflows: false,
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
    quality: true,
    format: true,
    fixtures: true,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
  });
});

test("deleted documentation has no remaining formatting input", (t) => {
  const f = fixture(t);
  f.write("docs/old.md");
  const base = f.commit();
  f.git("rm", "docs/old.md");
  assert.deepEqual(plan(f.cwd, base, f.commit()), {
    quality: false,
    format: false,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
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
    "quality=true\nformat=true\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
    quality: false,
    format: false,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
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
      "quality=true\nformat=true\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
    // Only a push to main forces fixtures, go and e2e (and so quality), and
    // only the scheduled main run forces the platform jobs; format still
    // follows the comparison for every event.
    const mainPush = row.main === true;
    const scheduled = row.schedule === true;
    assert.equal(
      readFileSync(output, "utf8"),
      `quality=true\nformat=true\nfixtures=${mainPush}\ngo=${mainPush}\nrust=${mainPush}\ne2e=${mainPush}\nworkspace=${mainPush}\nworkflows=${mainPush}\ngoPlatforms=${scheduled}\nrustPlatforms=${scheduled}\nflakyTest=false\nflakyRunners=\n`,
    );
    const record = JSON.parse(logged.join(""));
    assert.equal(record.go, mainPush);
    assert.equal(record.rust, mainPush);
    assert.equal(record.fixtures, mainPush);
    assert.equal(record.e2e, mainPush);
    assert.equal(record.workspace, mainPush);
    assert.equal(record.workflows, mainPush);
    const reason = mainPush ? OutputReason.MainPush : OutputReason.Diff;
    assert.equal(record.goReason, reason);
    assert.equal(record.rustReason, reason);
    assert.equal(record.fixturesReason, reason);
    assert.equal(record.e2eReason, reason);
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
    quality: true,
    format: true,
    fixtures: false,
    go: false,
    rust: false,
    e2e: false,
    workspace: false,
    workflows: false,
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
    "quality=true\nformat=true\nfixtures=true\ngo=true\nrust=true\ne2e=true\nworkspace=true\nworkflows=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
  assert.equal(
    run("pull_request", "refs/pull/1/merge"),
    "quality=true\nformat=true\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
    "quality=true\nformat=false\nfixtures=true\ngo=true\nrust=true\ne2e=true\nworkspace=true\nworkflows=true\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
    "quality=false\nformat=false\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=true\nrustPlatforms=true\nflakyTest=false\nflakyRunners=\n",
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
      `quality=true\nformat=true\nfixtures=${forced}\ngo=${forced}\nrust=${forced}\ne2e=${forced}\nworkspace=${forced}\nworkflows=${forced}\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n`,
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
    "quality=true\nformat=true\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
  );
});

// Splits CI.yml into its jobs, keyed by job ID, in file order. A job body is
// every following line that is empty, indented by at least four spaces, or a
// standalone comment at job-key indentation (two or more spaces, then `#`). A
// header may carry trailing whitespace or an inline comment after the colon.
// A job ID may be a plain, double-quoted or single-quoted YAML key; the map
// key is always the unquoted ID.
function workflowJobs(
  workflowText = readFileSync(join(root, ".github/workflows/CI.yml"), "utf8"),
) {
  const workflow = workflowText.replaceAll("\r\n", "\n");
  const jobsStart = workflow.indexOf("\njobs:\n");
  assert.notEqual(jobsStart, -1, "CI.yml has no jobs section");
  const jobs = new Map();
  for (const match of workflow
    .slice(jobsStart)
    .matchAll(
      /^ {2}(["']?)([a-z][a-z0-9-]*)\1:[ \t]*(?:#.*)?\n((?:(?: {4}.*| {2,}#.*)?\n)*)/gm,
    )) {
    jobs.set(match[2], match[3]);
  }
  return jobs;
}

test("CI workflow preserves job order and bodies with LF and CRLF", () => {
  const workflow = [
    "name: CI",
    "jobs:",
    "  z-job:",
    "    runs-on: ubuntu-latest",
    "  a-job:",
    "    needs: z-job",
    "",
  ];
  const expected = [
    ["z-job", "    runs-on: ubuntu-latest\n"],
    ["a-job", "    needs: z-job\n"],
  ];
  for (const lineEnding of ["\n", "\r\n"]) {
    assert.deepEqual([...workflowJobs(workflow.join(lineEnding))], expected);
    // Headers with trailing whitespace or an inline comment keep their body,
    // and standalone comments inside a body stay part of it.
    const decorated = [
      "name: CI",
      "jobs:",
      "  z-job: # first job",
      "    # standalone comment",
      "    runs-on: ubuntu-latest",
      "  a-job:  ",
      "    needs: z-job",
      "  b-job:\t#tight",
      "    needs: a-job",
      "",
    ];
    assert.deepEqual(
      [...workflowJobs(decorated.join(lineEnding))],
      [
        ["z-job", "    # standalone comment\n    runs-on: ubuntu-latest\n"],
        ["a-job", "    needs: z-job\n"],
        ["b-job", "    needs: a-job\n"],
      ],
    );
    assert.throws(() => workflowJobs(`name: CI${lineEnding}`), {
      code: "ERR_ASSERTION",
      message: "CI.yml has no jobs section",
    });
  }
});

test("CI workflow parses plain, double-quoted and single-quoted job keys with LF and CRLF", () => {
  const workflow = [
    "name: CI",
    "jobs:",
    "  plain-job:",
    "    runs-on: ubuntu-latest",
    '  "double-job": # quoted',
    "    needs: plain-job",
    "  'single-job':  ",
    "    needs: double-job",
    "",
  ];
  const expected = [
    ["plain-job", "    runs-on: ubuntu-latest\n"],
    ["double-job", "    needs: plain-job\n"],
    ["single-job", "    needs: double-job\n"],
  ];
  for (const lineEnding of ["\n", "\r\n"]) {
    assert.deepEqual([...workflowJobs(workflow.join(lineEnding))], expected);
  }
  // A key whose opening and closing quotes differ is not a job header, so it
  // registers no job ID.
  assert.deepEqual(
    [
      ...workflowJobs(
        [
          "name: CI",
          "jobs:",
          "  a-job:",
          "    needs: x",
          "  \"bad':",
          "    needs: y",
          "",
        ].join("\n"),
      ),
    ],
    [["a-job", "    needs: x\n"]],
  );
});

test("CI workflow keeps a job body across two-space standalone comments with LF and CRLF", () => {
  const withoutComment = [
    "name: CI",
    "jobs:",
    "  first-job:",
    "    runs-on: ubuntu-latest",
    "    needs: setup",
    "  second-job:",
    "    runs-on: macos-latest",
    "top-level: value",
    "",
  ];
  // Two-space comments sit at job-key indentation. They must not end the job
  // body, neither before the first field, between fields nor after the last
  // one. A real job header and a top-level line still end the body.
  const withComment = [
    "name: CI",
    "jobs:",
    "  first-job:",
    "  # leading comment",
    "    runs-on: ubuntu-latest",
    "  # middle comment",
    "",
    "    needs: setup",
    "  # trailing comment",
    "  second-job:",
    "    runs-on: macos-latest",
    "  # last comment",
    "top-level: value",
    "",
  ];
  const isStandaloneComment = (line) => /^ {2,}#/.test(line);
  for (const lineEnding of ["\n", "\r\n"]) {
    const expected = [...workflowJobs(withoutComment.join(lineEnding))];
    assert.deepEqual(expected, [
      ["first-job", "    runs-on: ubuntu-latest\n    needs: setup\n"],
      ["second-job", "    runs-on: macos-latest\n"],
    ]);
    const actual = [...workflowJobs(withComment.join(lineEnding))];
    assert.deepEqual(
      actual.map(([id]) => id),
      expected.map(([id]) => id),
    );
    // Dropping the comment and blank lines leaves the parsed fields identical.
    const fields = actual.map(([id, body]) => [
      id,
      body
        .split("\n")
        .filter((line) => line !== "" && !isStandaloneComment(line))
        .join("\n") + "\n",
    ]);
    assert.deepEqual(fields, expected);
    assert.ok(actual[0][1].includes("  # leading comment\n"));
    assert.ok(actual[0][1].includes("  # trailing comment\n"));
    assert.ok(actual[1][1].includes("  # last comment\n"));
  }
});

// The table value of a job that runs for every event without the planner.
const ALWAYS_RUN = "always";

// The planner output that selects each validation job, as the `job_outputs`
// table of `ci-result` records it.
const expectedJobOutputs = {
  "repository-rules": ALWAYS_RUN,
  quality: "quality",
  "go-fmt": ALWAYS_RUN,
  "go-vet": "go",
  "go-test": "go",
  protos: "go",
  "go-platforms": "goPlatforms",
  "rust-fmt": ALWAYS_RUN,
  "rust-clippy": "rust",
  "rust-test": "rust",
  "rust-platforms": "rustPlatforms",
  e2e: "e2e",
  "workspace-packages": "workspace",
  "workspace-servers": "workspace",
  "flaky-test": "flakyTest",
  workflows: "workflows",
};

function ciResultTable(jobs) {
  const match = /job_outputs='(\{[^']*\})'/.exec(jobs.get("ci-result"));
  assert.ok(match, "ci-result has no job_outputs table");
  return JSON.parse(match[1]);
}

// Read-only text check: each validation job runs only when the planner output
// in the ci-result table selects it, and ci-result needs every validation
// job. The planner's main-push selection is therefore enforced by ci-result
// without a workflow edit.
test("CI workflow aggregates every validation job by the planner output that selects it", () => {
  assertWorkflowAggregates(undefined, expectedJobOutputs);
});

function assertWorkflowAggregates(workflowText, outputs) {
  const jobs = workflowJobs(workflowText);
  const changes = jobs.get("changes");
  const ciResult = jobs.get("ci-result");
  const validationJobs = [...jobs.keys()].filter(
    (id) => id !== "changes" && id !== "ci-result",
  );
  const table = ciResultTable(jobs);
  assert.deepEqual(table, outputs);
  assert.deepEqual(Object.keys(table).sort(), [...validationJobs].sort());
  const needs = /^ {4}needs:\s*\[([a-z0-9,\s-]+)\]/m.exec(ciResult);
  assert.ok(needs, "ci-result has no needs list");
  assert.deepEqual(needs[1].split(/[\s,]+/).filter(Boolean), [
    "changes",
    ...validationJobs,
  ]);
  assert.match(ciResult, /^ {4}if: always\(\)$/m);
  for (const [id, job] of jobs) {
    assert.match(job, /^ {4}timeout-minutes: \d+$/m, id);
  }
  // The planner must never publish the marker as an output name.
  assert.doesNotMatch(changes, new RegExp(`^ {6}${ALWAYS_RUN}:`, "m"));
  for (const id of validationJobs) {
    const output = table[id];
    const job = jobs.get(id);
    if (output === ALWAYS_RUN) {
      assert.doesNotMatch(job, /^ {4}(needs|if):/m, id);
      continue;
    }
    assert.match(job, /^ {4}needs: changes$/m, id);
    assert.match(
      job,
      new RegExp(
        `^ {4}if: needs\\.changes\\.outputs\\.${output} == 'true'$`,
        "m",
      ),
      id,
    );
    assert.match(
      changes,
      new RegExp(
        `^ {6}${output}: \\$\\{\\{ steps\\.plan\\.outputs\\.${output} \\}\\}$`,
        "m",
      ),
      id,
    );
  }
}

// Appends a validation job that the planner selects through the `go` output.
// `header` is the text after the job ID colon. When `wired`, the job also
// joins the ci-result needs list and job_outputs table.
// `quote` spells the job key plain (empty), double-quoted or single-quoted.
// `timeout` omits the `timeout-minutes` line when false.
function withInjectedJob(header, wired, { quote = "", timeout = true } = {}) {
  let text = readFileSync(join(root, ".github/workflows/CI.yml"), "utf8");
  if (wired) {
    const needsEnd = "        workflows,\n      ]";
    const tableEnd = '            "workflows": "workflows"\n';
    assert.ok(text.includes(needsEnd) && text.includes(tableEnd));
    text = text
      .replace(needsEnd, "        workflows,\n        extra-job,\n      ]")
      .replace(
        tableEnd,
        '            "workflows": "workflows",\n            "extra-job": "go"\n',
      );
  }
  const timeoutLine = timeout ? "    timeout-minutes: 5\n" : "";
  return `${text.trimEnd()}\n  ${quote}extra-job${quote}:${header}\n    needs: changes\n    if: needs.changes.outputs.go == 'true'\n${timeoutLine}`;
}

test("CI aggregate assertions reject an unwired job with any header form", () => {
  for (const header of ["", " # unwired", "  "]) {
    assert.throws(
      () =>
        assertWorkflowAggregates(withInjectedJob(header, false), {
          ...expectedJobOutputs,
        }),
      { code: "ERR_ASSERTION" },
      JSON.stringify(header),
    );
  }
});

test("CI aggregate assertions accept a wired job with any header form", () => {
  for (const header of ["", " # wired", "  "]) {
    assertWorkflowAggregates(withInjectedJob(header, true), {
      ...expectedJobOutputs,
      "extra-job": "go",
    });
  }
});

test("CI aggregate assertions reject an unwired job with a plain or quoted key", () => {
  for (const quote of ["", '"', "'"]) {
    assert.throws(
      () =>
        assertWorkflowAggregates(withInjectedJob("", false, { quote }), {
          ...expectedJobOutputs,
        }),
      { code: "ERR_ASSERTION" },
      `quote ${JSON.stringify(quote)}`,
    );
  }
});

test("CI aggregate assertions accept a wired job with a plain or quoted key and a timeout", () => {
  for (const quote of ["", '"', "'"]) {
    assertWorkflowAggregates(withInjectedJob("", true, { quote }), {
      ...expectedJobOutputs,
      "extra-job": "go",
    });
  }
});

test("CI aggregate assertions reject a wired job with a plain or quoted key and no timeout", () => {
  for (const quote of ["", '"', "'"]) {
    assert.throws(
      () =>
        assertWorkflowAggregates(
          withInjectedJob("", true, { quote, timeout: false }),
          { ...expectedJobOutputs, "extra-job": "go" },
        ),
      { code: "ERR_ASSERTION" },
      `quote ${JSON.stringify(quote)}`,
    );
  }
});

function ciResultScript(jobs) {
  const step =
    /^ {6}- name: Check validation results\n((?: {8}.*\n|\n)*)/m.exec(
      jobs.get("ci-result"),
    );
  assert.ok(step, "ci-result has no Check validation results step");
  const run = /^ {8}run: \|\n((?: {10}.*\n|\n)+)/m.exec(step[1]);
  assert.ok(run, "Check validation results has no run block");
  return run[1].replace(/^ {10}/gm, "");
}

function assertCiResult(script, needs, status, label) {
  const dir = mkdtempSync(join(tmpdir(), "ci-result-"));
  try {
    const summary = join(dir, "summary.md");
    const result = spawnSync(
      "bash",
      ["--noprofile", "--norc", "-eo", "pipefail", "-c", script],
      {
        cwd: dir,
        encoding: "utf8",
        env: {
          ...process.env,
          BASH_ENV: "",
          NEEDS_RESULTS: JSON.stringify(needs),
          VALIDATION_REVISION: "fixture-revision",
          GITHUB_STEP_SUMMARY: summary,
        },
      },
    );
    if (result.error) {
      throw result.error;
    }
    assert.equal(
      result.status,
      status,
      `${label}\n${result.stdout}${result.stderr}`,
    );
    assert.equal(
      readFileSync(summary, "utf8").trimEnd().split("\n").at(-1),
      status === 0 ? "CI result: success" : "CI result: failure",
      label,
    );
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

// The GitHub-hosted Ubuntu runner provides Bash and jq.
test("CI aggregate passes only successful or unselected skipped jobs", (t) => {
  for (const command of ["bash", "jq"]) {
    const { error } = spawnSync(command, ["--version"]);
    if (error?.code === "ENOENT") {
      t.skip(`${command} is not installed`);
      return;
    }
    if (error) {
      throw error;
    }
  }
  const jobs = workflowJobs();
  const script = ciResultScript(jobs);
  const table = ciResultTable(jobs);
  // Planner outputs, plus the marker as an output: a skipped job that runs
  // without the planner must fail even if the planner published the marker.
  const outputs = [...new Set(Object.values(table))];
  const needsOf = (results, planned, changes = "success") => ({
    changes: { result: changes, outputs: planned },
    ...Object.fromEntries(
      Object.entries(results).map(([id, result]) => [
        id,
        { result, outputs: {} },
      ]),
    ),
  });
  const allSelected = Object.fromEntries(outputs.map((o) => [o, "true"]));
  const noneSelected = Object.fromEntries(outputs.map((o) => [o, "false"]));
  const allSucceeded = Object.fromEntries(
    Object.keys(table).map((id) => [id, "success"]),
  );
  const allSkipped = Object.fromEntries(
    Object.keys(table).map((id) => [id, "skipped"]),
  );
  assertCiResult(
    script,
    needsOf(allSucceeded, allSelected),
    0,
    "all jobs succeeded",
  );
  for (const [id, output] of Object.entries(table)) {
    if (output === ALWAYS_RUN) {
      // A job that runs without the planner must succeed even when the
      // planner selects nothing.
      assertCiResult(
        script,
        needsOf({ ...allSucceeded, [id]: "skipped" }, noneSelected),
        1,
        `${id} skipped`,
      );
    } else {
      assertCiResult(
        script,
        needsOf(
          { ...allSucceeded, [id]: "skipped" },
          { ...allSelected, [output]: "false" },
        ),
        0,
        `${id} skipped without selection`,
      );
    }
    for (const result of ["skipped", "failure", "cancelled"]) {
      assertCiResult(
        script,
        needsOf({ ...allSucceeded, [id]: result }, allSelected),
        1,
        `${id} ${result} with selection`,
      );
    }
  }
  assertCiResult(
    script,
    needsOf({ ...allSucceeded, extra: "success" }, allSelected),
    1,
    "a needed job without a table entry",
  );
  const [firstJob] = Object.keys(table);
  const { [firstJob]: _omitted, ...missingOne } = allSucceeded;
  assertCiResult(
    script,
    needsOf(missingOne, allSelected),
    1,
    "a table entry without a needed job",
  );
  assertCiResult(
    script,
    needsOf(allSkipped, {}, "failure"),
    1,
    "a failed planner",
  );
});

// The protos job runs the protobuf drift and breaking-change checks with the
// planner's comparison base, so it needs the full history.
test("CI workflow checks protobuf schemas in the protos job", () => {
  const jobs = workflowJobs();
  assert.doesNotMatch(jobs.get("go-test"), /scripts\/protos\.sh/);
  const protosJob = jobs.get("protos");
  assert.match(protosJob, /fetch-depth: 0/);
  assert.match(protosJob, /scripts\/protos\.sh check/);
  assert.match(protosJob, /scripts\/protos\.sh breaking "\$COMPARISON_BASE"/);
  assert.match(
    protosJob,
    /COMPARISON_BASE: \$\{\{ needs\.changes\.outputs\.base \}\}/,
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

// Read-only text check: each Rust check runs in its own job. The formatting
// job installs only rustfmt and no build packages; the clippy and test jobs
// build the workspace with the Rust cache.
test("CI workflow runs each Rust check in its own job", () => {
  const jobs = workflowJobs();
  const fmtJob = jobs.get("rust-fmt");
  assert.match(fmtJob, /^\s+run: cargo fmt --all --check$/m);
  assert.match(fmtJob, /--profile minimal --component rustfmt$/m);
  assert.doesNotMatch(fmtJob, /libgtk-4-dev|rust-cache|cargo (clippy|test)/);
  const clippyJob = jobs.get("rust-clippy");
  assert.match(
    clippyJob,
    /^\s+run: cargo clippy --workspace --all-targets --locked -- -D warnings$/m,
  );
  const testJob = jobs.get("rust-test");
  assert.match(testJob, /^\s+run: cargo test --workspace --locked$/m);
  for (const job of [clippyJob, testJob]) {
    assert.match(job, /libgtk-4-dev/);
    assert.match(job, /Swatinem\/rust-cache@[0-9a-f]{40}/);
    assert.match(job, /CEF_PATH=\$HOME\/\.cache\/cef/);
  }
});

// Read-only text check: each Go check runs in its own job. The test job and
// the PR repetition job share the Postgres service configuration.
test("CI workflow runs each Go check in its own job", () => {
  const jobs = workflowJobs();
  const fmtJob = jobs.get("go-fmt");
  assert.match(fmtJob, /gofmt -l/);
  assert.match(fmtJob, /^\s+cache: false$/m);
  const vetJob = jobs.get("go-vet");
  assert.match(vetJob, /^\s+run: go vet \.\/\.\.\.$/m);
  assert.match(vetJob, /^\s+cache: false$/m);
  assert.match(vetJob, /golangci\/golangci-lint-action@[0-9a-f]{40} # v/);
  assert.match(vetJob, /^\s+skip-cache: true$/m);
  const testJob = jobs.get("go-test");
  assert.match(testJob, /^\s+run: go test -count=1 \.\/\.\.\.$/m);
  assert.match(testJob, /^\s+cache: false$/m);
  assert.match(testJob, /prefix="go-test-\$RUNNER_OS-/);
  assert.match(testJob, /^ {4}services: &test-services\n {6}postgres:$/m);
  assert.match(testJob, /^\s+OWNSAND_E2E: "1"$/m);
  assert.match(testJob, /pnpm install --frozen-lockfile --ignore-scripts/);
  for (const job of [fmtJob, vetJob]) {
    assert.doesNotMatch(job, /services:|go test|pnpm install/);
  }
});

test("the repeat job runs both test groups against the planned comparison", () => {
  const jobs = workflowJobs();
  const job = jobs.get("flaky-test");
  assert.match(job, /^    services: \*test-services$/m);
  assert.match(job, /fetch-depth: 0/);
  for (const name of ["base", "head"]) {
    assert.ok(
      job.includes(
        `CI_${name.toUpperCase()}: \${{ needs.changes.outputs.${name} }}`,
      ),
    );
  }
  assert.match(job, /^ +run: node scripts\/ci\/flaky-test\.mjs$/m);
  assert.match(job, /^ +run: node scripts\/ci\/flaky-test\.mjs --browser$/m);
  assert.doesNotMatch(job, /continue-on-error:/);
});

// Read-only text check: setup-go saves its cache from every ref, so no job
// enables it. Each job that uses the Go cache restores it in every run and
// saves it only on main, like the Rust jobs, so pull requests do not save
// entries that evict the main caches.
test("CI workflow saves the Go cache only on main", () => {
  const jobs = workflowJobs();
  for (const [name, job] of jobs) {
    if (job.includes("actions/setup-go@")) {
      assert.doesNotMatch(job, /^\s+cache: true$/m, name);
    }
  }
  for (const name of ["go-test", "protos", "go-platforms"]) {
    const job = jobs.get(name);
    assert.match(job, /actions\/cache\/restore@[0-9a-f]{40} # v/, name);
    assert.match(job, /^\s+go env GOCACHE GOMODCACHE$/m, name);
    const save = job.indexOf("actions/cache/save@");
    assert.notEqual(save, -1, name);
    assert.match(job, /actions\/cache\/save@[0-9a-f]{40} # v/, name);
    const condition = job
      .slice(0, save)
      .match(/^\s+if: (.*)$/gm)
      .at(-1);
    assert.match(
      condition,
      /if: github\.ref == 'refs\/heads\/main' && steps\.go-cache\.outputs\.cache-hit != 'true'$/,
      name,
    );
  }
});

// Read-only text check: the platform jobs run the Go and Rust checks on macOS
// and Windows runners, check out the repository line endings on Windows and
// keep the Go suite without the Linux-only Postgres service.
test("CI workflow runs the Go and Rust checks on macOS and Windows", () => {
  const jobs = workflowJobs();
  const goJob = jobs.get("go-platforms");
  const rustJob = jobs.get("rust-platforms");
  for (const job of [goJob, rustJob]) {
    assert.match(job, /^ {6}fail-fast: false$/m);
    assert.match(job, /^\s+runner: macos-latest$/m);
    assert.match(job, /^\s+runner: windows-latest$/m);
    assert.match(job, /^ {4}runs-on: \$\{\{ matrix\.runner \}\}$/m);
    assert.match(job, /^\s+run: git config --global core\.autocrlf false$/m);
    const lineEndings = job.indexOf("core.autocrlf false");
    assert.ok(lineEndings < job.indexOf("actions/checkout@"));
  }
  assert.match(goJob, /^\s+run: go vet \.\/\.\.\.$/m);
  assert.match(
    goJob,
    /GOARCH="\$other_arch" CGO_ENABLED=1 go vet \.\/\.\.\.$/m,
  );
  // Known failing packages leave only the blocking run; the job still tests
  // them without blocking, and it fails when a listed package is gone.
  assert.match(
    goJob,
    /^\s+go test -count=1 "\$\{tested\[@\]\}" \|\| status=\$\?$/m,
  );
  assert.match(goJob, /^\s+if go test -count=1 "\$package"; then$/m);
  assert.match(goJob, /does not exist; remove it from the list/);
  // bash 3.2 on macOS runners fails on an empty array expansion under
  // `set -u`, so an empty list is expanded with the `+` form and skips the
  // non-blocking run.
  assert.match(
    goJob,
    /^\s+for package in \$\{known_failures\[@\]\+"\$\{known_failures\[@\]\}"\}; do$/m,
  );
  assert.match(goJob, /^\s+if \(\(\$\{#skipped\[@\]\} == 0\)\); then$/m);
  assert.doesNotMatch(goJob, /services:|OWNSAND_E2E: "1"/);
  assert.match(
    rustJob,
    /^\s+run: cargo clippy --workspace --all-targets --locked -- -D warnings$/m,
  );
  assert.match(rustJob, /^\s+run: cargo test --workspace --locked$/m);
  assert.match(rustJob, /Swatinem\/rust-cache@[0-9a-f]{40}/);
  assert.match(rustJob, /^\s+key: \$\{\{ matrix\.runner \}\}$/m);
  assert.match(rustJob, /cygpath -w "\$cef_path"/);
});

// Read-only text check: the fixtures step runs only when the planner selects
// fixtures, and it does not repeat the workspace package tests that the
// workspace-packages and workspace-servers jobs run.
test("CI workflow runs the fixtures in the quality job", () => {
  assertQualityRunsFixtures(
    readFileSync(join(root, ".github/workflows/CI.yml"), "utf8"),
  );
});

// The quality job has other fixtures-gated steps (for example the pending
// changeset validation), so the `if` condition must belong to the step that
// runs `pnpm test:tooling`, not merely appear somewhere in the job.
function assertQualityRunsFixtures(workflowText) {
  const jobs = workflowJobs(workflowText);
  assert.match(
    jobs.get("changes"),
    /^ {6}fixtures: \$\{\{ steps\.plan\.outputs\.fixtures \}\}$/m,
  );
  const qualityJob = jobs.get("quality");
  const steps = qualityJob
    .split(/^(?= {6}- )/m)
    .filter((step) => /^(?: {6}- | {8})run: pnpm test:tooling$/m.test(step));
  assert.equal(steps.length, 1, "quality has not exactly one tooling step");
  assert.match(
    steps[0],
    /^(?: {6}- | {8})if: needs\.changes\.outputs\.fixtures == 'true'$/m,
  );
  assert.doesNotMatch(qualityJob, /run: pnpm test$/m);
}

test("CI fixtures guard rejects a tooling step gated on another output", () => {
  const text = readFileSync(join(root, ".github/workflows/CI.yml"), "utf8");
  const toolingStep =
    "        if: needs.changes.outputs.fixtures == 'true'\n        run: pnpm test:tooling\n";
  assert.ok(text.includes(toolingStep));
  // The changeset step keeps its fixtures condition, so only the tooling step
  // condition differs from the checked-in workflow.
  const mutated = text.replace(
    toolingStep,
    toolingStep.replace("outputs.fixtures", "outputs.format"),
  );
  assert.notEqual(mutated, text);
  assert.match(
    mutated,
    /if: needs\.changes\.outputs\.fixtures == 'true'\n {8}run: scripts\/ci\/validate-changesets\.sh/,
  );
  assert.throws(() => assertQualityRunsFixtures(mutated), {
    code: "ERR_ASSERTION",
  });
  // A condition that only a following step carries is not enough either.
  const ungated = text.replace(toolingStep, "        run: pnpm test:tooling\n");
  assert.throws(() => assertQualityRunsFixtures(ungated), {
    code: "ERR_ASSERTION",
  });
});

// Read-only text check: the workspace-packages and workspace-servers filters
// are complements, so together they select every workspace package.
test("CI workflow runs every workspace package in the workspace jobs", () => {
  const jobs = workflowJobs();
  const command = "pnpm exec turbo run build lint typecheck test --continue";
  assert.match(
    jobs.get("workspace-packages"),
    new RegExp(`^\\s+run: ${command} '--filter=!\\./servers/\\*'$`, "m"),
  );
  assert.match(
    jobs.get("workspace-servers"),
    new RegExp(`^\\s+run: ${command} '--filter=\\./servers/\\*'$`, "m"),
  );
});

// Read-only text check: the workflows job lints and audits the workflows with
// pinned tools.
test("CI workflow lints and audits the workflows", () => {
  const workflowsJob = workflowJobs().get("workflows");
  assert.match(workflowsJob, /actionlint@v\d+\.\d+\.\d+/);
  assert.match(workflowsJob, /zizmorcore\/zizmor-action@[0-9a-f]{40}/);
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
  // shared exclusions without Rstack, so the `quality` job's formatter gives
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
      quality: true,
      format: true,
      fixtures: false,
      go: false,
      rust: false,
      e2e: false,
      workspace: false,
      workflows: false,
    });
  }
});

function dependencyFreePlannerArgs(t) {
  const bare = mkdtempSync(join(tmpdir(), "ci-plan-bare-"));
  t.after(() => rmSync(bare, { recursive: true, force: true }));
  for (const file of [
    "plan.mjs",
    "flaky-test.mjs",
    "empty-comparison.mjs",
    "format-changed.mjs",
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
  // paths, excluded or not, to the `quality` job's formatter.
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
    "quality=true\nformat=true\nfixtures=false\ngo=false\nrust=false\ne2e=false\nworkspace=false\nworkflows=false\ngoPlatforms=false\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
        expected: { go: true, fixtures: false, e2e: false, quality: false },
      },
      {
        name: "shared runtime file at the root",
        change: () => f.write(".nvmrc", "22\n"),
        expected: { go: true, fixtures: true, e2e: true, quality: true },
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
      "quality=true\nformat=false\nfixtures=true\ngo=true\nrust=false\ne2e=true\nworkspace=true\nworkflows=false\ngoPlatforms=true\nrustPlatforms=false\nflakyTest=false\nflakyRunners=\n",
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
