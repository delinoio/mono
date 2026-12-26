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
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { check, main, set, sync } from "./native-version.mjs";

const files = {
  // A dependency version, a nested version and a comment must stay unchanged.
  "apps/one/package.json": `{
  "name": "@apps/one",
  "version": "0.0.1",
  "dependencies": {
    "version": "0.0.1"
  }
}
`,
  "apps/one/src-tauri/Cargo.toml": `# version = "0.0.1"
[package]
name = "one"
version = "0.0.1" # the app version

[dependencies.serde]
version = "0.0.1"
`,
  "apps/one/src-tauri/tauri.conf.json": `{
  "productName": "One",
  "version": "0.0.1",
  "bundle": {
    "version": "0.0.1"
  }
}
`,
  "apps/two/package.json": `{
  "name": "@apps/two",
  "version": "9.9.9"
}
`,
  "apps/two/src-tauri/Cargo.toml": `[package]
name = "two"
version = "9.9.9"
`,
  "apps/two/src-tauri/tauri.conf.json": `{
  "version": "9.9.9"
}
`,
  "apps/two/src-tauri/gen/apple/project.yml": `targets:
  two_iOS:
    info:
      properties:
        CFBundleShortVersionString: 9.9.9
        CFBundleVersion: "9.9.9"
    settings:
      IPHONEOS_DEPLOYMENT_TARGET: 9.9.9
`,
  "apps/two/src-tauri/gen/apple/two_iOS/Info.plist": `<plist version="1.0">
<dict>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleShortVersionString</key>
	<string>9.9.9</string>
	<key>CFBundleVersion</key>
	<string>9.9.9</string>
</dict>
</plist>
`,
  "apps/web/package.json": `{
  "name": "@apps/web",
  "version": "4.0.0"
}
`,
  // The registry crate has the name of the first app.
  "Cargo.lock": `version = 4

[[package]]
name = "one"
version = "0.0.1"
source = "registry+https://github.com/rust-lang/crates.io-index"

[[package]]
name = "one"
version = "0.0.1"
dependencies = [
 "serde",
]

[[package]]
name = "two"
version = "9.9.9"
`,
};

function fixture(t, changes = {}) {
  const root = mkdtempSync(join(tmpdir(), "native-version-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  for (const [path, content] of Object.entries({ ...files, ...changes })) {
    if (content === null) continue;
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), content);
  }
  return root;
}

const read = (root, path) => readFileSync(join(root, path), "utf8");

test("the repository has one version for each native app", () => {
  const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
  assert.deepEqual(
    check(root).map(({ name }) => name),
    ["@apps/delidev", "@apps/lino"],
  );
});

test("sync copies each package version and keeps every other byte", (t) => {
  const root = fixture(t, {
    "apps/one/package.json": files["apps/one/package.json"].replace(
      "0.0.1",
      "10.20.30",
    ),
    "apps/two/package.json": files["apps/two/package.json"].replace(
      "9.9.9",
      "10.0.0",
    ),
  });
  assert.throws(
    () => check(root),
    /@apps\/one: .* has version 10\.20\.30, but/,
  );
  assert.deepEqual(
    sync(root).map(({ name, version, changed }) => [
      name,
      version,
      changed.length,
    ]),
    [
      ["@apps/one", "10.20.30", 3],
      ["@apps/two", "10.0.0", 5],
    ],
  );
  check(root);
  assert.equal(
    read(root, "apps/one/src-tauri/Cargo.toml"),
    files["apps/one/src-tauri/Cargo.toml"].replace(
      'version = "0.0.1" # the',
      'version = "10.20.30" # the',
    ),
  );
  assert.equal(
    read(root, "apps/one/src-tauri/tauri.conf.json"),
    files["apps/one/src-tauri/tauri.conf.json"].replace("0.0.1", "10.20.30"),
  );
  assert.equal(
    read(root, "Cargo.lock"),
    files["Cargo.lock"]
      .replace('version = "0.0.1"\ndep', 'version = "10.20.30"\ndep')
      .replace("9.9.9", "10.0.0"),
  );
  const project = "apps/two/src-tauri/gen/apple/project.yml";
  assert.equal(
    read(root, project),
    files[project]
      .replace("String: 9.9.9", "String: 10.0.0")
      .replace('"9.9.9"', '"10.0.0"'),
  );
  const plist = "apps/two/src-tauri/gen/apple/two_iOS/Info.plist";
  assert.equal(read(root, plist), files[plist].replaceAll("9.9.9", "10.0.0"));
  // A second run has nothing to change.
  assert.ok(sync(root).every(({ changed }) => changed.length === 0));
});

test("set writes a planned version to every file of one app", (t) => {
  const root = fixture(t);
  assert.equal(set(root, "@apps/one", "0.1.0")[0].changed.length, 4);
  assert.deepEqual(check(root), [
    { name: "@apps/one", version: "0.1.0" },
    { name: "@apps/two", version: "9.9.9" },
  ]);
  assert.throws(() => set(root, "@apps/web", "0.1.0"), /not a native app/);
});

test("a version that a store build number cannot hold is rejected", (t) => {
  const root = fixture(t);
  for (const version of ["1.0", "1.0.0-beta.1", "01.0.0", "v1.0.0", ""]) {
    assert.throws(
      () => set(root, "@apps/one", version),
      /must be MAJOR\.MINOR\.PATCH/,
    );
  }
  assert.equal(
    read(root, "apps/one/package.json"),
    files["apps/one/package.json"],
  );
});

test("a missing version file or lockfile entry is reported", (t) => {
  assert.throws(
    () => check(fixture(t, { "apps/one/src-tauri/Cargo.toml": null })),
    /Cargo\.toml: the file does not exist/,
  );
  assert.throws(
    () => check(fixture(t, { "Cargo.lock": "version = 4\n" })),
    /Cargo\.lock: expected one workspace package named one/,
  );
});

test("a repository without a native app has nothing to do", (t) => {
  const root = mkdtempSync(join(tmpdir(), "native-version-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  assert.deepEqual(sync(root), []);
  assert.throws(() => main(["set", "@apps/one"], root), /usage:/);
});
