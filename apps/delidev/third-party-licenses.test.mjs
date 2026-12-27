// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import {
  copyFileSync,
  cpSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  symlinkSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

// The fake tools below are scripts with a shebang line.
const unixOnly = { skip: process.platform === "win32" };
const registry = "registry+https://github.com/rust-lang/crates.io-index";
const apacheText = readFileSync(
  new URL("./license-texts/Apache-2.0.txt", import.meta.url),
  "utf8",
);

// A text that is long enough for a license.
const licenseText = (holder) =>
  `Copyright ${holder}\n\n${"Permission is granted. ".repeat(30).trim()}`;

// A workspace with a copy of the module and fake `cargo`, `rustc` and `pnpm`
// commands. `crates` are the linked crates.
async function fixture(t, crates = []) {
  const workspace = realpathSync(
    mkdtempSync(join(tmpdir(), "delidev-third-party-licenses-")),
  );
  t.after(() => rmSync(workspace, { recursive: true, force: true }));
  const write = (path, content, options) => {
    const file = join(workspace, path);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, content, options);
    return file;
  };
  // The fixtures use CommonJS commands even when the test temporary
  // directory is inside a workspace that defaults to ES modules.
  write("bin/package.json", JSON.stringify({ type: "commonjs" }));
  const tool = (name, script) =>
    write(`bin/${name}`, `#!${process.execPath}\n${script}`, { mode: 0o755 });

  const packages = [
    { name: "delidev", version: "0.2.0", source: null, license: "Apache-2.0" },
    ...crates,
  ].map(({ files = {}, ...details }) => {
    for (const [file, text] of Object.entries(files)) {
      write(`crates/${details.name}/${file}`, text);
    }
    return {
      id: details.name,
      authors: [],
      repository: null,
      source: registry,
      manifest_path: write(`crates/${details.name}/Cargo.toml`, ""),
      ...details,
    };
  });
  const metadata = {
    // A crate that is in the metadata but that the app does not link.
    packages: [...packages, { id: "x", name: "unlinked", version: "1.0.0" }],
    workspace_members: ["delidev"],
  };
  const log = join(workspace, "log");
  tool(
    "cargo",
    `const { appendFileSync } = require("node:fs");
const args = process.argv.slice(2);
appendFileSync(${JSON.stringify(log)}, args.join(" ") + "\\n");
if (args[0] === "tree") {
  for (const line of ${JSON.stringify(
    packages.map(({ name, version, source }) =>
      source ? `${name} v${version}` : `${name} v${version} (/a path)`,
    ),
  )}) console.log(line + "\\n" + line + " (*)");
} else {
  console.log(${JSON.stringify(JSON.stringify(metadata))});
}
`,
  );
  tool(
    "rustc",
    `console.log(process.argv[3] === "sysroot" ? ${JSON.stringify(
      join(workspace, "sysroot"),
    )} : "aarch64-unknown-linux-gnu");\n`,
  );
  tool(
    "pnpm",
    `require("node:fs").appendFileSync(${JSON.stringify(log)}, "pnpm " + process.argv.slice(2).join(" ") + "\\n");\n`,
  );
  write("sysroot/share/doc/rust/COPYRIGHT-library.html", "<p>std</p>\n");

  const app = join(workspace, "apps", "delidev");
  mkdirSync(app, { recursive: true });
  const module = join(app, "third-party-licenses.mjs");
  copyFileSync(new URL("./third-party-licenses.mjs", import.meta.url), module);
  cpSync(
    new URL("./license-texts", import.meta.url),
    join(app, "license-texts"),
    { recursive: true },
  );
  const path = process.env.PATH;
  t.after(() => {
    process.env.PATH = path;
  });
  process.env.PATH = [join(workspace, "bin"), path].join(delimiter);
  return {
    ...(await import(pathToFileURL(module))),
    workspace,
    write,
    rust: join(app, "src-tauri", "licenses", "rust.txt"),
    standardLibrary: join(
      app,
      "src-tauri",
      "licenses",
      "rust-standard-library.html",
    ),
    commands: () => readFileSync(log, "utf8").trim().split("\n"),
  };
}

test(
  "lists the linked crates with their license texts",
  unixOnly,
  async (t) => {
    const { buildThirdPartyLicenses, rust, standardLibrary, commands } =
      await fixture(t, [
        {
          name: "beta",
          version: "2.0.0",
          license: "MIT AND ISC",
          authors: ["B. Author"],
          repository: "https://example.com/beta",
          files: {
            LICENSE: `${licenseText("Alpha").replaceAll("\n", "\r\n")}\r\n`,
            NOTICE: "beta notice\n",
            "third_party/part/COPYING": "part license\n",
            "src/license.rs": "code",
            "empty/LICENSE": "\n",
          },
        },
        {
          name: "alpha",
          version: "1.0.0",
          license: "MIT",
          files: { "LICENSE-MIT": licenseText("Alpha") },
        },
      ]);
    assert.deepEqual(buildThirdPartyLicenses("build", "x86_64-apple-darwin"), {
      bundle: {
        resources: {
          "licenses/rust.txt": "licenses/rust/LICENSES.txt",
          "licenses/rust-standard-library.html":
            "licenses/rust/STANDARD-LIBRARY.html",
          "../dist/third-party-licenses.txt": "licenses/npm/LICENSES.txt",
        },
      },
    });
    assert.equal(
      readFileSync(rust, "utf8"),
      [
        "DeliDev contains the Rust crates in this list. The license file of the Rust standard library is STANDARD-LIBRARY.html.",
        "The number after the name of a text is the number of its section at the end of this file.",
        "alpha 1.0.0\n  License: MIT\n  Texts: LICENSE-MIT [1]",
        "beta 2.0.0\n  License: MIT AND ISC\n  Authors: B. Author\n  Repository: https://example.com/beta\n  Texts: LICENSE [1], NOTICE [2], third_party/part/COPYING [3]",
        `===== [1] =====\n\n${licenseText("Alpha")}`,
        "===== [2] =====\n\nbeta notice",
        "===== [3] =====\n\npart license",
        "",
      ].join("\n\n"),
    );
    assert.equal(readFileSync(standardLibrary, "utf8"), "<p>std</p>\n");
    assert.deepEqual(commands(), [
      "tree --locked --package=delidev --edges=normal,no-proc-macro --prefix=none --format={p} --target x86_64-apple-darwin",
      "metadata --locked --format-version=1 --filter-platform x86_64-apple-darwin",
    ]);

    // Cargo compiles the app again when the modification time changes.
    const past = new Date(2020, 0, 1);
    for (const file of [rust, standardLibrary]) utimesSync(file, past, past);
    buildThirdPartyLicenses("build");
    for (const file of [rust, standardLibrary]) {
      assert.deepEqual(statSync(file).mtime, past);
    }
    assert.match(commands()[2], /--target aarch64-unknown-linux-gnu$/);
  },
);

test("lists the crates of every mobile target", unixOnly, async (t) => {
  const { buildThirdPartyLicenses, commands, workspace } = await fixture(t);
  buildThirdPartyLicenses("android", "aarch64");
  const targets = [
    "aarch64-linux-android",
    "armv7-linux-androideabi",
    "i686-linux-android",
    "x86_64-linux-android",
  ];
  assert.deepEqual(commands(), [
    `tree --locked --package=delidev --edges=normal,no-proc-macro --prefix=none --format={p} ${targets.map((target) => `--target ${target}`).join(" ")}`,
    `metadata --locked --format-version=1 ${targets.map((target) => `--filter-platform ${target}`).join(" ")}`,
  ]);

  // The frontend build writes the npm license file before the CLI copies it.
  buildThirdPartyLicenses("ios");
  assert.equal(
    commands()[2],
    `pnpm --dir ${join(workspace, "apps/delidev/")} build`,
  );
  assert.match(commands()[3], /--target aarch64-apple-ios$/);
  const directory = join(workspace, "apps/lino");
  buildThirdPartyLicenses("ios", undefined, { directory });
  assert.equal(commands()[5], `pnpm --dir ${directory} build`);
});

test(
  "uses a reviewed text for a crate without a license file",
  unixOnly,
  async (t) => {
    const objc2 = "https://github.com/madsmtm/objc2";
    const { buildThirdPartyLicenses, rust } = await fixture(t, [
      { name: "a", version: "1.0.0", license: "MIT", repository: objc2 },
      { name: "b", version: "1.0.0", license: "Zlib OR Apache-2.0 OR MIT" },
      {
        name: "c",
        version: "1.0.0",
        license: "MIT/Apache-2.0",
        // Neither file has the license of the whole crate.
        files: {
          LICENSE: "MIT OR Apache-2.0",
          "vendor/LICENSE": licenseText("Vendor"),
        },
      },
    ]);
    buildThirdPartyLicenses("build");
    const text = readFileSync(rust, "utf8");
    assert.match(text, /^ {2}Texts: License file of the repository \[1\]$/m);
    assert.match(text, /^Copyright 2026 Mads Marquart$/m);
    assert.match(text, /^ {2}Texts: Standard text of Apache-2\.0 \[2\]$/m);
    assert.match(
      text,
      /^ {2}Texts: Standard text of Apache-2\.0 \[2\], LICENSE \[3\], vendor\/LICENSE \[4\]$/m,
    );
    assert.ok(text.includes(apacheText.trimEnd()));
  },
);

test(
  "includes the upstream MIT notice for both WebView2 crates",
  unixOnly,
  async (t) => {
    const { buildThirdPartyLicenses, rust } = await fixture(
      t,
      ["webview2-com", "webview2-com-sys"].map((name) => ({
        name,
        version: "0.39.1",
        license: "MIT",
        repository: "https://github.com/wravery/webview2-rs",
      })),
    );
    buildThirdPartyLicenses("build", "x86_64-pc-windows-msvc");
    const text = readFileSync(rust, "utf8");
    assert.equal(
      text.match(/Texts: License file of the repository \[1\]/g)?.length,
      2,
    );
    assert.match(text, /^Copyright \(c\) 2021 Bill Avery$/m);
  },
);

test("fails for a crate without a license text", unixOnly, async (t) => {
  for (const [license, repository] of [
    ["MIT", "https://example.com/crate"],
    ["MIT AND (Apache-2.0 OR ISC)", null],
    ["Apache-2.0 AND ISC", null],
    // The license of the reviewed text is different.
    ["ISC", "https://github.com/madsmtm/objc2"],
    [null, null],
  ]) {
    const { buildThirdPartyLicenses } = await fixture(t, [
      { name: "crate", version: "1.0.0", license, repository },
    ]);
    assert.throws(
      () => buildThirdPartyLicenses("build"),
      /Cannot find a license text of crate 1\.0\.0/,
    );
  }
});

test(
  "tells where the source code of MPL-2.0 crates is",
  unixOnly,
  async (t) => {
    const crate = { name: "crate", version: "1.2.3", license: "MPL-2.0" };
    const { buildThirdPartyLicenses, rust } = await fixture(t, [crate]);
    buildThirdPartyLicenses("build");
    const text = readFileSync(rust, "utf8");
    assert.match(
      text,
      /^ {2}Source code: https:\/\/static\.crates\.io\/crates\/crate\/crate-1\.2\.3\.crate\n {2}The source code is available under MPL-2\.0\./m,
    );
    assert.match(text, /^Mozilla Public License Version 2\.0$/m);

    // A fork can contain changes that crates.io does not have.
    const fork = await fixture(t, [
      { ...crate, source: "git+https://a.example" },
    ]);
    assert.throws(
      () => fork.buildThirdPartyLicenses("build"),
      /Cannot tell where the source code of crate 1\.2\.3/,
    );
  },
);

test("lists the npm packages of the frontend build", unixOnly, async (t) => {
  const { npmLicenses, workspace, write } = await fixture(t);
  const add = (path, manifest, files) => {
    write(`${path}/package.json`, JSON.stringify(manifest));
    for (const [file, text] of Object.entries(files)) {
      write(`${path}/${file}`, text);
    }
  };
  const store = "node_modules/.pnpm";
  const plain = `${store}/plain@1.0.0/node_modules/plain`;
  add(
    plain,
    {
      name: "plain",
      version: "1.0.0",
      license: "MIT",
      author: { name: "P. Author" },
      repository: { url: "git+https://example.com/plain.git" },
    },
    { LICENSE: licenseText("Plain"), "esm/package.json": '{"type":"module"}' },
  );
  const patched = `${store}/@scope+patched@2.0.0/node_modules/@scope/patched`;
  add(
    patched,
    { name: "@scope/patched", version: "2.0.0", license: "Apache-2.0" },
    {},
  );
  write("patches/@scope__patched@2.0.0.patch", "");
  mkdirSync(join(workspace, "packages/own/node_modules"), { recursive: true });
  symlinkSync(
    join(workspace, plain),
    join(workspace, "packages/own/node_modules/plain"),
  );
  const own = write("packages/own/index.js", "");

  const text = npmLicenses([
    own,
    join(workspace, patched),
    write(`${plain}/esm/index.js`, ""),
    join(workspace, "packages/own/node_modules/plain/package.json"),
  ]);
  assert.deepEqual(text.split("\n\n").slice(2, 5), [
    "@scope/patched 2.0.0\n  License: Apache-2.0\n  DeliDev contains a modified version of this package.\n  Texts: Standard text of Apache-2.0 [1]",
    "plain 1.0.0\n  License: MIT\n  Authors: P. Author\n  Repository: https://example.com/plain.git\n  Texts: LICENSE [2]",
    "===== [1] =====",
  ]);

  const missing = `${store}/missing@1.0.0/node_modules/missing`;
  add(missing, { name: "missing", version: "1.0.0", license: "MIT" }, {});
  assert.throws(
    () => npmLicenses([join(workspace, missing, "package.json")]),
    /Cannot find a license text of missing 1\.0\.0/,
  );
});

test(
  "includes both upstream notices for the Sand protobuf runtime",
  unixOnly,
  async (t) => {
    const { npmLicenses, write } = await fixture(t);
    const manifest = write(
      "node_modules/@bufbuild/protobuf/package.json",
      JSON.stringify({
        name: "@bufbuild/protobuf",
        version: "2.16.0",
        license: "(Apache-2.0 AND BSD-3-Clause)",
        repository: { url: "https://github.com/bufbuild/protobuf-es.git" },
      }),
    );
    const text = npmLicenses([manifest]);
    for (const license of ["Apache-2.0", "BSD-3-Clause"]) {
      const original = readFileSync(
        new URL(`./license-texts/protobuf-es-${license}.txt`, import.meta.url),
        "utf8",
      );
      assert.ok(text.includes(original.trim()));
    }
  },
);

test(
  "keeps the native package and notices of each app separate",
  unixOnly,
  async (t) => {
    const { workspace, commands, buildThirdPartyLicenses, npmLicenses } =
      await fixture(t);
    const directory = join(workspace, "apps", "lino");
    buildThirdPartyLicenses("build", "aarch64-apple-darwin", {
      product: "Lino",
      crate: "lino",
      directory,
    });
    assert.match(commands()[0], /--package=lino /);
    const rust = readFileSync(
      join(directory, "src-tauri", "licenses", "rust.txt"),
      "utf8",
    );
    assert.match(rust, /^Lino contains the Rust crates/);
    assert.match(npmLicenses([], "Lino"), /^The user interface of Lino /);
  },
);
