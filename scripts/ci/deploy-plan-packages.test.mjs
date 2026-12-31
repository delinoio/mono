// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  DeployKind,
  DeployPlanError,
  DeployTarget,
  ReleaseType,
  check,
  main,
  plan,
  readWorkspacePackages,
} from "./deploy-plan.mjs";
import { root, pkg, status } from "./deploy-plan-fixtures.mjs";

test("only a Lino version bump selects its builds independently of DeliDev", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "lino-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const input = join(dir, "status.json");
  const output = join(dir, "output");
  const lino = ["@apps/lino", "0.1.3"];
  const delidev = ["@apps/delidev", "0.3.4"];
  for (const [changes, linoVersion, delidevVersion] of [
    [status(lino), "0.1.3", ""],
    [status([...lino, "none"]), "", ""],
    [status(delidev), "", "0.3.4"],
    [status(delidev, lino), "0.1.3", "0.3.4"],
  ]) {
    writeFileSync(input, JSON.stringify(changes));
    writeFileSync(output, "");
    main({ argv: [input], env: { GITHUB_OUTPUT: output }, repoRoot: root });
    const result = readFileSync(output, "utf8").split("\n");
    assert.ok(result.includes(`lino_version=${linoVersion}`));
    for (const [app, version] of [
      ["lino", linoVersion],
      ["delidev", delidevVersion],
    ]) {
      const manifest = JSON.parse(
        readFileSync(join(root, "apps", app, "package.json"), "utf8"),
      );
      assert.ok(
        result.includes(
          `${app}_google_play=${Boolean(version && manifest.deploy.googlePlay)}`,
        ),
      );
    }
    assert.ok(result.includes(`delidev_version=${delidevVersion}`));
  }
});

test("only a Gateway version bump selects image publication", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "gateway-plan-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const input = join(dir, "status.json");
  const output = join(dir, "output");
  for (const [name, type, version] of [
    ["delino-gateway", "patch", "1.2.3"],
    ["delino-gateway", "none", ""],
    ["@apps/gateway", "patch", ""],
    ["delino-cli", "patch", ""],
  ]) {
    writeFileSync(input, JSON.stringify(status([name, "1.2.3", type])));
    writeFileSync(output, "");
    main({ argv: [input], env: { GITHUB_OUTPUT: output }, repoRoot: root });
    const result = readFileSync(output, "utf8").split("\n");
    assert.ok(result.includes(`gateway_version=${version}`));
    assert.ok(result.includes("has_servers=false"));
    assert.ok(result.includes("has_static_sites=false"));
  }
});

test("the Gateway release plan must match its packager", () => {
  const gateway = readWorkspacePackages(root).find(
    (p) => p.dir === "cmds/delino-gateway",
  );
  for (const changes of [
    { platforms: ["linux-amd64"] },
    { binary: "other" },
    { licenseFiles: ["LICENSE-APACHE", "NOTICE"] },
  ]) {
    const manifest = {
      ...gateway.manifest,
      deploy: { ...gateway.manifest.deploy, ...changes },
    };
    assert.throws(
      () =>
        plan(status(["delino-gateway", "1.2.3"]), [pkg(gateway.dir, manifest)]),
      /must match the Gateway/,
    );
  }
});

const npmManifest = (dir, name, fields = {}) =>
  pkg(dir, {
    name,
    repository: {
      type: "git",
      url: "git+https://github.com/delinoio/mono.git",
      directory: dir,
    },
    publishConfig: { access: "public" },
    deploy: { target: DeployTarget.Npm },
    ...fields,
  });
const npmWorkspace = (fields) => [
  npmManifest("oss-servers/x/client", "@delino/client", {
    dependencies: { "@delino/proto": "workspace:*" },
    ...fields,
  }),
  npmManifest("protos/delino/x", "@delino/proto"),
];

test("npm packages are planned in dependency order", () => {
  const result = plan(
    status(["@delino/client", "1.2.0"], ["@delino/proto", "1.2.0"]),
    npmWorkspace(),
  );
  const fields = { kind: DeployKind.NpmPackage, target: DeployTarget.Npm };
  assert.deepEqual(result.npmPackages, [
    {
      name: "@delino/proto",
      dir: "protos/delino/x",
      ...fields,
      version: "1.2.0",
    },
    {
      name: "@delino/client",
      dir: "oss-servers/x/client",
      ...fields,
      version: "1.2.0",
    },
  ]);
  assert.deepEqual(result.binaries, []);
});

test("an npm package without a stable new version is not published", () => {
  assert.deepEqual(
    plan(status(["@delino/proto", "1.2.0", ReleaseType.None]), npmWorkspace())
      .npmPackages,
    [],
  );
  assert.throws(
    () => plan(status(["@delino/proto", "1.2.0-rc.0"]), npmWorkspace()),
    /an npm package release version must be MAJOR\.MINOR\.PATCH/,
  );
});

test("invalid npm packages fail", () => {
  for (const [fields, message] of [
    [{ name: "client" }, /npm package name must match/],
    [{ private: true }, /must not set private/],
    [{ publishConfig: {} }, /publishConfig\.access must be public/],
    [{ repository: undefined }, /repository must have the url/],
    [
      { deploy: { target: DeployTarget.Npm, needs: ["@delino/proto"] } },
      /allows no other deploy field/,
    ],
    [
      { peerDependencies: { ui: "workspace:*" } },
      /peerDependencies names ui, which is not an npm deployable/,
    ],
  ]) {
    assert.throws(
      () =>
        plan({ changesets: [], releases: [] }, [
          ...npmWorkspace(fields),
          pkg("packages/ui", { name: "ui" }),
        ]),
      (error) =>
        error instanceof DeployPlanError && message.test(error.message),
    );
  }
});

test("the BYOA npm packages are released together", () => {
  const names = readWorkspacePackages(root)
    .filter((p) => p.manifest.deploy?.target === DeployTarget.Npm)
    .map((p) => p.manifest.name)
    .sort();
  const { fixed } = JSON.parse(
    readFileSync(join(root, ".changeset/config.json"), "utf8"),
  );
  assert.deepEqual(names, [
    "@delino/byoa-protocol",
    "@delino/byoa-react",
    "@delino/byoa-tauri",
  ]);
  assert.deepEqual(fixed, [names]);
});

const nativeAppManifest = (fields = {}) =>
  pkg("apps/delidev", {
    name: "@apps/delidev",
    private: true,
    deploy: { target: DeployTarget.NativeApp, googlePlay: true },
    ...fields,
  });

test("the native app is planned with its new version", () => {
  const release = (type) =>
    plan(status(["@apps/delidev", "0.1.0", type]), [nativeAppManifest()]);
  assert.deepEqual(release("minor").nativeApps, [
    {
      name: "@apps/delidev",
      dir: "apps/delidev",
      kind: DeployKind.NativeApp,
      target: DeployTarget.NativeApp,
      googlePlay: true,
      version: "0.1.0",
    },
  ]);
  assert.deepEqual(release(ReleaseType.None).nativeApps, []);
  assert.throws(
    () => plan(status(["@apps/delidev", "0.1.0-rc.0"]), [nativeAppManifest()]),
    /a native app release version must be MAJOR\.MINOR\.PATCH/,
  );
  for (const fields of [
    { name: "@apps/other" },
    { deploy: { target: DeployTarget.NativeApp, project: "x" } },
  ])
    assert.throws(
      () => plan(status(), [nativeAppManifest(fields)]),
      /is allowed only for @apps\/delidev/,
    );
  for (const googlePlay of [undefined, "false"])
    assert.throws(
      () =>
        plan(status(), [
          nativeAppManifest({
            deploy: { target: DeployTarget.NativeApp, googlePlay },
          }),
        ]),
      /deploy\.googlePlay must be a boolean/,
    );
});

test("Changesets cannot release the app without an update public key", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "deploy-plan-native-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const write = (path, value) => {
    mkdirSync(join(dir, path, ".."), { recursive: true });
    writeFileSync(join(dir, path), JSON.stringify(value));
  };
  const configure = (ignore, pubkey) => {
    write(".changeset/config.json", { ignore });
    write("apps/delidev/package.json", nativeAppManifest().manifest);
    write("apps/delidev/src-tauri/tauri.conf.json", {
      plugins: { updater: { pubkey } },
    });
  };
  configure(["@apps/delidev"], "");
  check(dir);
  configure([], "key");
  check(dir);
  configure([], "");
  assert.throws(() => check(dir), /pubkey in .*tauri\.conf\.json is empty/);
});

test("native apps select the Google Play track independently", () => {
  const lino = pkg("apps/lino", {
    name: "@apps/lino",
    private: true,
    deploy: { target: DeployTarget.NativeApp, googlePlay: false },
  });
  const packages = [lino, nativeAppManifest()];
  const result = plan(
    status(["@apps/lino", "0.1.3"], ["@apps/delidev", "0.3.4"]),
    packages,
  );
  assert.deepEqual(
    result.nativeApps.map(({ name, googlePlay }) => [name, googlePlay]),
    [
      ["@apps/delidev", true],
      ["@apps/lino", false],
    ],
  );
  assert.throws(
    () => plan(status(), [nativeAppManifest({ name: "@apps/lino" })]),
    /app directories/,
  );
});
