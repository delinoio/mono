// SPDX-License-Identifier: Apache-2.0
//
// Keeps one version for each native app. `changeset version` changes only the
// `package.json` of an app, but a Tauri app (an app package with
// `src-tauri/tauri.conf.json`) also has a version in its Cargo manifest, in
// the root `Cargo.lock`, in its Tauri configuration and in its iOS host
// project, when the repository has one.
//
//   native-version.mjs check                 fail when the versions differ
//   native-version.mjs sync                  copy each `package.json` version
//                                            to the native files
//   native-version.mjs set <name> <version>  write a planned version to every
//                                            file of one app, for a release
//                                            build that runs before the
//                                            version commit
//
// The commands work on the current directory, which must be the repository
// root. They print one JSON record and change only the version values.
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { isWorkspaceCli } from "./workspace-node.mjs";
import { readWorkspacePackages } from "./workspace-packages.mjs";

export class NativeVersionError extends Error {}

// Tauri derives the Android version code and the iOS bundle version from the
// app version, and both accept only a plain MAJOR.MINOR.PATCH.
const nativeVersion = /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/;

function fail(file, problem) {
  throw new NativeVersionError(`${file}: ${problem}`);
}

// Each format returns the version value and its position in the text, so that
// a write keeps every other byte, including comments and the key order.
function jsonVersion(file, text) {
  const { version } = JSON.parse(text);
  // The formatter indents a top-level key with two spaces.
  const matches = [...text.matchAll(/^ {2}"version": "([^"\n]*)"/gm)];
  if (matches.length !== 1 || matches[0][1] !== version) {
    fail(file, 'expected one top-level "version" string');
  }
  return locate(matches[0]);
}

function cargoPackageSection(file, text) {
  const header = /^\[package\][ \t]*$/m.exec(text);
  if (!header) fail(file, "expected a [package] section");
  const start = header.index + header[0].length;
  const next = /^\[/m.exec(text.slice(start));
  return {
    start,
    body: next ? text.slice(start, start + next.index) : text.slice(start),
  };
}

function cargoString(file, section, key) {
  const match = new RegExp(`^${key} = "([^"\\n]*)"`, "m").exec(section.body);
  if (!match) fail(file, `expected a ${key} string in the [package] section`);
  return locate(match, section.start);
}

function lockVersion(file, text, crate) {
  // A workspace member has no `source` line, unlike a registry crate that has
  // the same name.
  const blocks = [
    ...text.matchAll(
      /^\[\[package\]\]\r?\nname = "([^"\n]*)"\r?\nversion = "([^"\n]*)"(\r?\nsource = )?/gm,
    ),
  ].filter(([, name, , source]) => name === crate && !source);
  if (blocks.length !== 1) {
    fail(file, `expected one workspace package named ${crate}`);
  }
  const [block] = blocks;
  const value = block[2];
  const offset = block.index + block[0].indexOf(`version = "${value}"`);
  return { value, start: offset + 'version = "'.length };
}

// The Tauri CLI writes the app version to both bundle version keys of the
// `Info.plist` in each iOS build, and XcodeGen writes them from `project.yml`.
const bundleVersionKeys = ["CFBundleShortVersionString", "CFBundleVersion"];

function bundleVersion(key, pattern) {
  return (file, text) => {
    const matches = [...text.matchAll(pattern)];
    if (matches.length !== 1) fail(file, `expected one ${key} value`);
    const [match] = matches;
    return {
      value: match[1],
      start: match.index + match[0].lastIndexOf(match[1]),
    };
  };
}

// The version values of a committed iOS host project.
function appleVersions(root, dir) {
  const host = `${dir}/src-tauri/gen/apple`;
  if (!existsSync(join(root, host, "project.yml"))) return [];
  const plists = readdirSync(join(root, host))
    .map((name) => `${host}/${name}/Info.plist`)
    .filter((file) => existsSync(join(root, file)));
  return bundleVersionKeys.flatMap((key) => [
    [
      `${host}/project.yml`,
      bundleVersion(key, new RegExp(`^ *${key}: "?([^"\\s]+)"?$`, "gm")),
    ],
    ...plists.map((file) => [
      file,
      bundleVersion(
        key,
        new RegExp(`<key>${key}</key>\\s*<string>([^<]+)</string>`, "g"),
      ),
    ]),
  ]);
}

function locate(match, base = 0) {
  return {
    value: match[1],
    start: base + match.index + match[0].lastIndexOf(`"${match[1]}"`) + 1,
  };
}

function readText(root, file) {
  const path = join(root, file);
  if (!existsSync(path)) fail(file, "the file does not exist");
  return readFileSync(path, "utf8");
}

// Lists the native apps. Each entry of `files` has the current value of one
// version and the function that finds it, and the first one is `package.json`.
export function readNativeApps(root) {
  return readWorkspacePackages(root)
    .filter(({ dir }) =>
      existsSync(join(root, dir, "src-tauri", "tauri.conf.json")),
    )
    .map(({ dir, manifest }) => {
      const cargoFile = `${dir}/src-tauri/Cargo.toml`;
      const cargoValue = (key) => (file, text) =>
        cargoString(file, cargoPackageSection(file, text), key);
      const crate = cargoValue("name")(cargoFile, readText(root, cargoFile));
      return {
        name: manifest.name,
        files: [
          [`${dir}/package.json`, jsonVersion],
          [cargoFile, cargoValue("version")],
          [`${dir}/src-tauri/tauri.conf.json`, jsonVersion],
          ["Cargo.lock", (file, text) => lockVersion(file, text, crate.value)],
          ...appleVersions(root, dir),
        ].map(([file, find]) => ({
          file,
          find,
          value: find(file, readText(root, file)).value,
        })),
      };
    });
}

function checkVersion(name, version) {
  if (!nativeVersion.test(version)) {
    throw new NativeVersionError(
      `${name}: a native app version must be MAJOR.MINOR.PATCH, not ${version}`,
    );
  }
}

function writeVersion(root, app, version) {
  checkVersion(app.name, version);
  const changed = new Set();
  for (const { file, find } of app.files) {
    // Find the position again: an earlier write to the same file can move it.
    const text = readText(root, file);
    const { value, start } = find(file, text);
    if (value === version) continue;
    writeFileSync(
      join(root, file),
      text.slice(0, start) + version + text.slice(start + value.length),
    );
    changed.add(file);
  }
  return [...changed];
}

export function check(root) {
  const apps = readNativeApps(root);
  for (const app of apps) {
    const [manifest, ...native] = app.files;
    checkVersion(app.name, manifest.value);
    const different = native.filter(({ value }) => value !== manifest.value);
    if (different.length > 0) {
      throw new NativeVersionError(
        `${app.name}: ${manifest.file} has version ${manifest.value}, but ${different
          .map(({ file, value }) => `${file} has ${value}`)
          .join(" and ")}. Run \`node scripts/ci/native-version.mjs sync\``,
      );
    }
  }
  return apps.map(({ name, files }) => ({ name, version: files[0].value }));
}

export function sync(root) {
  return readNativeApps(root).map((app) => {
    const version = app.files[0].value;
    return {
      name: app.name,
      version,
      changed: writeVersion(root, app, version),
    };
  });
}

export function set(root, name, version) {
  const app = readNativeApps(root).find((other) => other.name === name);
  if (!app) throw new NativeVersionError(`${name} is not a native app package`);
  return [{ name, version, changed: writeVersion(root, app, version) }];
}

export function main(argv = process.argv.slice(2), root = process.cwd()) {
  const [command, ...args] = argv;
  let apps;
  if (command === "check" && args.length === 0) apps = check(root);
  else if (command === "sync" && args.length === 0) apps = sync(root);
  else if (command === "set" && args.length === 2) apps = set(root, ...args);
  else {
    throw new NativeVersionError(
      "usage: native-version.mjs check | sync | set <name> <version>",
    );
  }
  console.log(JSON.stringify({ event: "native_version", command, apps }));
}

if (isWorkspaceCli(import.meta)) {
  try {
    main();
  } catch (error) {
    console.error(
      JSON.stringify({ event: "native_version_error", message: error.message }),
    );
    process.exitCode = 2;
  }
}
