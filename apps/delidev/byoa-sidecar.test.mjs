// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { goPlatform } from "./byoa-sidecar.mjs";

// The fake tools below are scripts with a shebang line.
const unixOnly = { skip: process.platform === "win32" };

// A workspace with a copy of the module and fake `go` and `rustc` commands.
async function fixture(t) {
  const workspace = mkdtempSync(join(tmpdir(), "delidev-byoa-sidecar-"));
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const directory = (...path) => {
    const created = join(workspace, ...path);
    mkdirSync(created, { recursive: true });
    return created;
  };
  const app = directory("apps", "delidev");
  const byoa = directory("cmds", "byoa");
  const goroot = directory("goroot");
  const dependency = directory("dependency");
  const bin = directory("bin");
  writeFileSync(join(byoa, "LICENSE"), "byoa license\n");
  writeFileSync(join(byoa, "NOTICE"), "byoa notice\n");
  writeFileSync(join(goroot, "LICENSE"), "go license\n");
  writeFileSync(join(dependency, "LICENSE"), "dependency license\n");
  // Node takes the module format of an extensionless script from the nearest
  // package.json. The fake tools use CommonJS, also when the temporary
  // directory is inside a workspace that defaults to ES modules.
  writeFileSync(
    join(bin, "package.json"),
    JSON.stringify({ type: "commonjs" }),
  );
  writeFileSync(
    join(bin, "go"),
    `#!${process.execPath}
const { writeFileSync } = require("node:fs");
const [command, ...args] = process.argv.slice(2);
const { CGO_ENABLED, GOARCH, GOOS } = process.env;
if (command === "build") {
  if (process.env.FAKE_GO_FAIL) process.exit(1);
  writeFileSync(args[args.indexOf("-o") + 1], [GOOS, GOARCH, CGO_ENABLED].join(" "));
} else if (command === "list") {
  // A module has one line for each of its packages.
  const line = ${JSON.stringify(`example.com/dependency v1.2.3\t${dependency}`)};
  console.log(line + "\\n" + line);
} else {
  console.log(${JSON.stringify(goroot)});
}
`,
    { mode: 0o755 },
  );
  writeFileSync(
    join(bin, "rustc"),
    `#!${process.execPath}\nconsole.log("aarch64-unknown-linux-gnu");\n`,
    { mode: 0o755 },
  );
  const module = join(app, "byoa-sidecar.mjs");
  copyFileSync(new URL("./byoa-sidecar.mjs", import.meta.url), module);
  const path = process.env.PATH;
  t.after(() => {
    process.env.PATH = path;
    delete process.env.FAKE_GO_FAIL;
  });
  process.env.PATH = [bin, path].join(delimiter);
  const { buildByoaSidecar } = await import(pathToFileURL(module));
  return {
    buildByoaSidecar,
    bin,
    goroot,
    binaries: join(app, "src-tauri", "binaries"),
  };
}

test("maps desktop targets to Go platforms", () => {
  for (const [target, goos, goarch] of [
    ["x86_64-unknown-linux-gnu", "linux", "amd64"],
    ["aarch64-unknown-linux-gnu", "linux", "arm64"],
    ["aarch64-apple-darwin", "darwin", "arm64"],
    ["x86_64-apple-darwin", "darwin", "amd64"],
    ["x86_64-pc-windows-msvc", "windows", "amd64"],
    ["i686-pc-windows-msvc", "windows", "386"],
  ]) {
    assert.deepEqual(goPlatform(target), { goos, goarch });
  }
  for (const target of [
    "aarch64-linux-android",
    "aarch64-apple-ios",
    "aarch64-apple-ios-sim",
  ]) {
    assert.equal(goPlatform(target), undefined);
  }
  for (const target of ["universal-apple-darwin", "x86_64-unknown-freebsd"]) {
    assert.throws(() => goPlatform(target), new RegExp(target));
  }
});

test("builds the sidecar with its licenses", unixOnly, async (t) => {
  const { buildByoaSidecar, binaries } = await fixture(t);
  const executable = join(binaries, "delidev-byoa-aarch64-unknown-linux-gnu");
  const licenses = join(binaries, "delidev-byoa-licenses.txt");

  assert.deepEqual(buildByoaSidecar(), {
    bundle: {
      externalBin: ["binaries/delidev-byoa"],
      resources: {
        "binaries/delidev-byoa-licenses.txt": "licenses/byoa/LICENSES.txt",
      },
    },
  });
  assert.equal(readFileSync(executable, "utf8"), "linux arm64 0");
  assert.equal(
    readFileSync(licenses, "utf8"),
    [
      "===== BYOA: LICENSE =====\n\nbyoa license\n",
      "===== BYOA: NOTICE =====\n\nbyoa notice\n",
      "===== Go: LICENSE =====\n\ngo license\n",
      "===== example.com/dependency v1.2.3: LICENSE =====\n\ndependency license\n",
    ].join("\n"),
  );

  // Cargo compiles the app again when the modification time changes.
  const past = new Date(2020, 0, 1);
  for (const file of [executable, licenses]) utimesSync(file, past, past);
  buildByoaSidecar();
  for (const file of [executable, licenses]) {
    assert.deepEqual(statSync(file).mtime, past);
  }

  writeFileSync(executable, "outdated");
  buildByoaSidecar();
  assert.equal(readFileSync(executable, "utf8"), "linux arm64 0");

  buildByoaSidecar("x86_64-pc-windows-msvc");
  assert.deepEqual(readdirSync(binaries).sort(), [
    "delidev-byoa-aarch64-unknown-linux-gnu",
    "delidev-byoa-licenses.txt",
    "delidev-byoa-x86_64-pc-windows-msvc.exe",
  ]);
});

test("builds no sidecar for a mobile target", unixOnly, async (t) => {
  const { buildByoaSidecar, bin } = await fixture(t);
  rmSync(join(bin, "go"));
  assert.equal(buildByoaSidecar("aarch64-linux-android"), undefined);
});

test("reports why the sidecar cannot be built", unixOnly, async (t) => {
  const { buildByoaSidecar, bin, goroot } = await fixture(t);
  process.env.FAKE_GO_FAIL = "1";
  assert.throws(() => buildByoaSidecar(), /go build/);
  delete process.env.FAKE_GO_FAIL;

  rmSync(join(goroot, "LICENSE"));
  assert.throws(() => buildByoaSidecar(), /Cannot find the license of Go/);

  process.env.PATH = bin;
  rmSync(join(bin, "go"));
  assert.throws(
    () => buildByoaSidecar("x86_64-unknown-linux-gnu"),
    /go is required to build the byoa sidecar/,
  );
});

test("starts the sidecar by the name that the bundle has", () => {
  const source = readFileSync(
    new URL("./src-tauri/src/byoa.rs", import.meta.url),
    "utf8",
  );
  assert.deepEqual(
    [...source.matchAll(/^const PROGRAM: &str = "(.+)";$/gm)].map(
      ([, name]) => name,
    ),
    ["delidev-byoa.exe", "delidev-byoa"],
  );
});
