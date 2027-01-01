// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  rmSync,
  symlinkSync,
} from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  declaredReleaseDirectories,
  declaredReleaseInputs,
} from "./workspace-packages.mjs";
import { main, plan } from "./plan.mjs";
import { root, fixture } from "./plan-fixtures.mjs";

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
