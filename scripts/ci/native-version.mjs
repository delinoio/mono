// SPDX-License-Identifier: Apache-2.0
//
// Keeps one version for each native app. `changeset version` changes only the
// `package.json` of an app, but a Tauri app (an app package with
// `src-tauri/tauri.conf.json`) also has a version in its Cargo manifest, in
// the root `Cargo.lock` and in its Tauri configuration.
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
import { existsSync, readFileSync, writeFileSync } from "node:fs";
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

// Lists the native apps with the current version of every version file.
export function readNativeApps(root) {
  return readWorkspacePackages(root)
    .filter(({ dir }) =>
      existsSync(join(root, dir, "src-tauri", "tauri.conf.json")),
    )
    .map(({ dir, manifest }) => {
      const cargoFile = `${dir}/src-tauri/Cargo.toml`;
      const cargoText = readText(root, cargoFile);
      const section = cargoPackageSection(cargoFile, cargoText);
      const crate = cargoString(cargoFile, section, "name").value;
      const read = (file, find) => {
        const text = readText(root, file);
        return { file, ...find(file, text) };
      };
      return {
        name: manifest.name,
        files: [
          read(`${dir}/package.json`, jsonVersion),
          { file: cargoFile, ...cargoString(cargoFile, section, "version") },
          read(`${dir}/src-tauri/tauri.conf.json`, jsonVersion),
          read("Cargo.lock", (file, text) => lockVersion(file, text, crate)),
        ],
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
  const changed = [];
  for (const { file, value, start } of app.files) {
    if (value === version) continue;
    const path = join(root, file);
    // Read again: two apps share `Cargo.lock`, so an earlier write can have
    // moved the position.
    const text = readFileSync(path, "utf8");
    if (text.slice(start, start + value.length) !== value) {
      fail(file, "the version moved while the versions were written");
    }
    writeFileSync(
      path,
      text.slice(0, start) + version + text.slice(start + value.length),
    );
    changed.push(file);
  }
  return changed;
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
  // Read one app at a time, because each write can move a later position in
  // the shared `Cargo.lock`.
  return readNativeApps(root).map(({ name }) => {
    const app = readNativeApps(root).find((other) => other.name === name);
    const version = app.files[0].value;
    return { name, version, changed: writeVersion(root, app, version) };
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
