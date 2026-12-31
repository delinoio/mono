// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  DeployKind,
  DeployPlanError,
  DeployTarget,
  ReleaseType,
  check,
  plan,
  readWorkspacePackages,
} from "./deploy-plan.mjs";
import {
  pkg,
  workspace,
  status,
  githubRelease,
  binaryWorkspace,
  validEntitlements,
  releaseFixture,
} from "./deploy-plan-fixtures.mjs";

test("a binary release plans its build fields after servers and static sites", () => {
  const packages = [
    ...workspace,
    ...binaryWorkspace({
      cgoPlatforms: ["darwin-arm64"],
      versionVariable:
        "github.com/delinoio/mono/cmds/tool/internal/version.Version",
      entitlements: "./entitlements.plist",
      licenseFiles: ["cmds/tool/LICENSE", "NOTICE"],
      updateManifest: {
        objectKey: "tool/manifest.json",
        publicUrl: "https://releases.example.com/tool/manifest.json",
      },
      needs: ["api"],
    }),
  ];
  const result = plan(
    status(["tool", "1.2.3"], ["api", "0.0.2"], ["web", "0.0.3"]),
    packages,
  );
  assert.deepEqual(
    result.servers.map((d) => d.name),
    ["api"],
  );
  assert.deepEqual(
    result.staticSites.map((d) => d.name),
    ["web"],
  );
  assert.deepEqual(result.binaries, [
    {
      name: "tool",
      dir: "cmds/tool",
      kind: DeployKind.Binary,
      target: DeployTarget.GithubRelease,
      binary: "tool",
      platforms: ["linux-amd64", "darwin-arm64", "windows-arm64"],
      cgoPlatforms: ["darwin-arm64"],
      versionVariable:
        "github.com/delinoio/mono/cmds/tool/internal/version.Version",
      entitlements: "cmds/tool/entitlements.plist",
      licenseFiles: ["cmds/tool/LICENSE", "NOTICE"],
      manifestObjectKey: "tool/manifest.json",
      manifestPublicUrl: "https://releases.example.com/tool/manifest.json",
      version: "1.2.3",
    },
  ]);
  assert.deepEqual(result.releases.map((r) => r.name).sort(), [
    "api",
    "tool",
    "web",
  ]);
});

test("a none binary release publishes nothing", () => {
  const result = plan(
    status(["tool", "1.0.0", ReleaseType.None]),
    binaryWorkspace(),
  );
  assert.deepEqual(result.binaries, []);
  assert.deepEqual(result.releases, []);
});

test("a binary release version must be MAJOR.MINOR.PATCH", () => {
  for (const version of ["1.0.0-rc.0", "1.0.0-next.1"]) {
    assert.throws(
      () => plan(status(["tool", version]), binaryWorkspace()),
      (error) =>
        error instanceof DeployPlanError &&
        error.message ===
          `tool: a binary release version must be MAJOR.MINOR.PATCH, not ${version}`,
    );
  }
});

test("invalid github-release fields fail", async (t) => {
  const cases = [
    [{ binary: "Tool" }, /deploy\.binary must be an executable name/],
    [{ binary: undefined }, /deploy\.binary must be an executable name/],
    [{ platforms: [] }, /deploy\.platforms must be a nonempty list/],
    [{ platforms: ["linux-386"] }, /deploy\.platforms must be a nonempty list/],
    [
      { platforms: ["linux-amd64", "linux-amd64"] },
      /deploy\.platforms must be a nonempty list/,
    ],
    [{ cgoPlatforms: [] }, /deploy\.cgoPlatforms must be/],
    [{ cgoPlatforms: ["linux-amd64"] }, /deploy\.cgoPlatforms must be/],
    [
      { platforms: ["linux-amd64"], cgoPlatforms: ["darwin-arm64"] },
      /deploy\.cgoPlatforms must be/,
    ],
    [
      { versionVariable: "github.com/other/repo/version.Version" },
      /deploy\.versionVariable must be a Go variable/,
    ],
    [
      { versionVariable: "github.com/delinoio/mono/cmds/tool/version" },
      /deploy\.versionVariable must be a Go variable/,
    ],
    [{ entitlements: "../x.plist" }, /deploy\.entitlements must be a \.plist/],
    [{ entitlements: "x.xml" }, /deploy\.entitlements must be a \.plist/],
    [
      { platforms: ["linux-amd64"], entitlements: "x.plist" },
      /deploy\.entitlements needs a darwin platform/,
    ],
    [{ licenseFiles: [] }, /deploy\.licenseFiles must be a nonempty list/],
    [{ licenseFiles: ["/LICENSE"] }, /deploy\.licenseFiles must be/],
    [{ licenseFiles: ["../LICENSE"] }, /deploy\.licenseFiles must be/],
    [{ licenseFiles: ["a\tb"] }, /deploy\.licenseFiles must be/],
    [
      { licenseFiles: ["LICENSE", "cmds/tool/LICENSE"] },
      /second release asset named LICENSE/,
    ],
    [{ licenseFiles: ["SHA256SUMS"] }, /second release asset named SHA256SUMS/],
    [
      { licenseFiles: ["x/tool-linux-amd64"] },
      /second release asset named tool-linux-amd64/,
    ],
    [
      {
        updateManifest: {
          objectKey: "../m.json",
          publicUrl: "https://x.test/../m.json",
        },
      },
      /deploy\.updateManifest\.objectKey/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "http://x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/other/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json?v=1",
        },
      },
      /deploy\.updateManifest\.publicUrl/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json?",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://x.test/tool/m.json#",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://test-user@x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [
      {
        updateManifest: {
          objectKey: "tool/m.json",
          publicUrl: "https://test-user:secret@x.test/tool/m.json",
        },
      },
      /deploy\.updateManifest\.publicUrl must be https:\/\/<host>\/tool\/m\.json/,
    ],
    [{ updateManifest: null }, /deploy\.updateManifest\.objectKey/],
  ];
  for (const [fields, message] of cases) {
    await t.test(JSON.stringify(fields), () => {
      assert.throws(
        () => plan(status(["tool", "1.0.0"]), binaryWorkspace(fields)),
        (error) =>
          error instanceof DeployPlanError && message.test(error.message),
      );
    });
  }
});

test("a github-release deployable must be under cmds/", () => {
  for (const dir of ["apps/tool", "oss-servers/tool/cmd/tool"]) {
    assert.throws(
      () =>
        plan(status(["tool", "1.0.0"]), [
          pkg(dir, { name: "tool", deploy: githubRelease("tool") }),
        ]),
      /deploy\.target github-release is allowed only under cmds\/$/,
    );
  }
});

test("two binaries with the same executable or manifest fail", () => {
  const manifest = {
    objectKey: "m/manifest.json",
    publicUrl: "https://x.test/m/manifest.json",
  };
  assert.throws(
    () =>
      plan({ changesets: [], releases: [] }, [
        pkg("cmds/a", { name: "a", deploy: githubRelease("tool") }),
        pkg("cmds/b", { name: "b", deploy: githubRelease("tool") }),
      ]),
    /a and b both deploy to github-release:tool/,
  );
  assert.throws(
    () =>
      plan({ changesets: [], releases: [] }, [
        pkg("cmds/a", {
          name: "a",
          deploy: githubRelease("a", { updateManifest: manifest }),
        }),
        pkg("cmds/b", {
          name: "b",
          deploy: githubRelease("b", { updateManifest: manifest }),
        }),
      ]),
    /a and b both deploy to github-release-manifest:m\/manifest\.json/,
  );
});

test("check rejects a missing license or entitlements file", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  // check() reads the single workspace package directories, so the fixture
  // package sits at one of them.
  mkdirSync(join(dir, "cmds/delino"), { recursive: true });
  writeFileSync(
    join(dir, "cmds/delino/package.json"),
    JSON.stringify({
      name: "tool",
      deploy: githubRelease("tool", {
        licenseFiles: ["LICENSE"],
        entitlements: "entitlements.plist",
      }),
    }),
  );
  assert.throws(() => check(dir), /tool: LICENSE does not exist/);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist does not exist/,
  );
  writeFileSync(join(dir, "cmds/delino/entitlements.plist"), validEntitlements);
  check(dir);
});

test("plan and --check validate binary license asset basenames", async (t) => {
  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  for (const { files, message } of [
    {
      files: ["NOTICE", "licenses#upstream/LICENSE", "third party/NOTICE.txt"],
    },
    { files: ["licenses/License-2_0+UPSTREAM@v1.txt"] },
    ...[
      "licenses/NOTICE upstream.txt",
      "licenses/.license",
      "licenses/NOTICE.",
      "licenses/NOTICE..txt",
      "licenses/NOTICE#upstream.txt",
      "licenses/LICENßE.txt",
    ].map((file) => ({
      files: [file],
      message: `tool: deploy.licenseFiles path ${JSON.stringify(file)} has an invalid release asset basename`,
    })),
    {
      files: ["third party/NOTICE.txt", "licenses/NOTICE.txt"],
      message:
        "tool: deploy.licenseFiles has a second release asset named NOTICE.txt",
    },
  ]) {
    await t.test(files.join(", "), (t) => {
      const dir = releaseFixture(t, {
        entitlements: null,
        licenseFiles: files,
      });
      for (const file of files) {
        const path = join(dir, file);
        mkdirSync(dirname(path), { recursive: true });
        writeFileSync(path, "license\n");
      }
      const makePlan = () =>
        plan(status(["tool", "1.2.3"]), readWorkspacePackages(dir));
      const run = spawnSync(process.execPath, [cli, "--check", dir], {
        encoding: "utf8",
      });

      if (message) {
        assert.throws(makePlan, (error) => {
          assert.ok(error instanceof DeployPlanError);
          assert.equal(error.message, message);
          return true;
        });
        assert.equal(run.status, 2, run.stderr);
        assert.deepEqual(JSON.parse(run.stderr.trim()), {
          event: "deploy_plan_error",
          message,
        });
      } else {
        assert.deepEqual(makePlan().binaries[0].licenseFiles, files);
        assert.equal(run.status, 0, run.stderr);
        assert.equal(JSON.parse(run.stdout.trim()).event, "deploy_plan_check");
      }
    });
  }
});

test("check names a malformed workspace manifest", (t) => {
  const dir = releaseFixture(t);
  for (const [name, text] of [
    ["first", '{ "name": "@apps/first" }\n'],
    ["second", '{\n  "name": "@apps/second",\n}\n'],
    ["third", '{ "name": "@apps/third" }\n'],
  ]) {
    mkdirSync(join(dir, "apps", name), { recursive: true });
    writeFileSync(join(dir, "apps", name, "package.json"), text);
  }
  const isNamed = (error) => {
    assert.ok(error instanceof SyntaxError);
    assert.match(
      error.message,
      /^apps\/second\/package\.json: .*\(line 3 column 1\)$/,
    );
    return true;
  };
  assert.throws(() => check(dir), isNamed);

  const cli = fileURLToPath(new URL("./deploy-plan.mjs", import.meta.url));
  const run = spawnSync(process.execPath, [cli, "--check", dir], {
    encoding: "utf8",
  });
  assert.equal(run.status, 2, run.stderr);
  const event = JSON.parse(run.stderr.trim());
  assert.equal(event.event, "deploy_plan_error");
  isNamed(new SyntaxError(event.message));

  assert.deepEqual(
    readWorkspacePackages(dir, { skipUnreadableManifests: true }).map(
      (entry) => entry.dir,
    ),
    ["cmds/delino", "apps/first", "apps/third"],
  );
});

test("check rejects a directory at a license or entitlements path", (t) => {
  const dir = releaseFixture(t);
  mkdirSync(join(dir, "LICENSE"));
  writeFileSync(join(dir, "cmds/delino/entitlements.plist"), validEntitlements);
  assert.throws(() => check(dir), /tool: LICENSE is not a regular file/);
  rmSync(join(dir, "LICENSE"), { recursive: true });
  writeFileSync(join(dir, "LICENSE"), "license\n");
  check(dir);
  rmSync(join(dir, "cmds/delino/entitlements.plist"));
  mkdirSync(join(dir, "cmds/delino/entitlements.plist"));
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist is not a regular file/,
  );
});

test("check accepts omitted entitlements with a regular license file", (t) => {
  const dir = releaseFixture(t, { entitlements: null });
  assert.throws(() => check(dir), /tool: LICENSE does not exist/);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  check(dir);
});

test("check accepts a regular license under a directory symlink", (t) => {
  const dir = releaseFixture(t, {
    entitlements: null,
    licenseFiles: ["license-alias/NOTICE"],
  });
  mkdirSync(join(dir, "licenses"));
  writeFileSync(join(dir, "licenses/NOTICE"), "license\n");
  try {
    symlinkSync("licenses", join(dir, "license-alias"), "dir");
  } catch (error) {
    if (error?.code !== "EPERM") throw error;
    t.skip("cannot create a symlink on this system");
    return;
  }
  check(dir);

  rmSync(join(dir, "licenses"), { recursive: true });
  assert.throws(() => check(dir), /tool: license-alias\/NOTICE does not exist/);
});

test("check rejects a license symlink, even to a regular file", (t) => {
  const dir = releaseFixture(t, { entitlements: null });
  writeFileSync(join(dir, "real-license"), "license\n");
  try {
    symlinkSync("real-license", join(dir, "LICENSE"));
  } catch (error) {
    // Windows needs a privilege to create a symlink.
    if (error?.code === "EPERM") {
      t.skip("cannot create a symlink on this system");
      return;
    }
    throw error;
  }
  assert.throws(() => check(dir), /tool: LICENSE is not a regular file/);
});

test("check accepts an entitlements symlink to a regular file only", (t) => {
  const dir = releaseFixture(t);
  writeFileSync(join(dir, "LICENSE"), "license\n");
  writeFileSync(join(dir, "cmds/delino/real.plist"), validEntitlements);
  try {
    symlinkSync("real.plist", join(dir, "cmds/delino/entitlements.plist"));
  } catch (error) {
    if (error?.code === "EPERM") {
      t.skip("cannot create a symlink on this system");
      return;
    }
    throw error;
  }
  check(dir);
  rmSync(join(dir, "cmds/delino/real.plist"));
  assert.throws(
    () => check(dir),
    /tool: cmds\/delino\/entitlements\.plist does not exist/,
  );
});
