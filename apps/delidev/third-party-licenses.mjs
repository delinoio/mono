// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  writeFileSync,
} from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const repositoryRoot = fileURLToPath(new URL("../../", import.meta.url));
const appDir = fileURLToPath(new URL("./", import.meta.url));

// The file in the frontend build output that lists the npm packages.
export const npmLicensesAsset = "third-party-licenses.txt";

const androidTargets = [
  "aarch64-linux-android",
  "armv7-linux-androideabi",
  "i686-linux-android",
  "x86_64-linux-android",
];

// The license files of repositories whose packages contain none. The key is the
// license and the repository that the package declares, so a package that changes
// its license needs a new review. Copy the file of the repository without
// changes, and never write a copyright notice yourself.
const upstreamTexts = {
  // LICENSE and the header of packages/protobuf/src/wire/varint.ts at
  // b3b232f7f466eda27c66e8f63c82f930578b6cc6. The npm package requires both.
  "(Apache-2.0 AND BSD-3-Clause) https://github.com/bufbuild/protobuf-es.git": [
    "protobuf-es-Apache-2.0.txt",
    "protobuf-es-BSD-3-Clause.txt",
  ],
  // LICENSE-MIT.txt at ee9a7ada2131f5944b8750428e265c15632f2a19.
  "MIT https://github.com/madsmtm/objc2": "objc2-MIT.txt",
  // LICENSE at d0304f3bcd2ceae6688277091ee7473aa7480e51.
  "MIT https://github.com/OpenByteDev/dlopen2": "dlopen2-MIT.txt",
  // LICENSE at edc2caf886175ccaebe86078c9cfe1ae2a187328.
  "MIT https://github.com/wravery/webview2-rs": "webview2-rs-MIT.txt",
  // LICENSE at 0a81fd6928ea3b33c8cd484aa4575d50ffb98012.
  "BSD-3-Clause https://github.com/dropbox/rust-alloc-no-stdlib":
    "rust-alloc-no-stdlib-BSD-3-Clause.txt",
};

// Licenses whose text is the same for every work and names no copyright
// holder, in the order of preference.
const standardTexts = ["Apache-2.0", "MPL-2.0"];

const legalName =
  /^[\w-]*(?:licen[cs]e|copying|copyright|notice|patents)(?!.*\.(?:[cm]?[jt]s|rs|json|toml)$)/i;
const licenseName = /(?:licen[cs]e|copying)(?!.*\.spdx$)/i;
// A shorter file only names a license or another file.
const minimumLicenseLength = 400;

// Reads a reviewed license text.
export function licenseText(file) {
  return readFileSync(
    new URL(`./license-texts/${file}`, import.meta.url),
    "utf8",
  );
}

function run(command, args) {
  try {
    return execFileSync(command, args, {
      cwd: repositoryRoot,
      encoding: "utf8",
      maxBuffer: 256 * 1024 * 1024,
      stdio: ["ignore", "pipe", "inherit"],
    });
  } catch (error) {
    if (error.code === "ENOENT") {
      throw new Error(`${command} is required to list the linked crates`);
    }
    throw error;
  }
}

function needsSourceCode(license) {
  return /\bMPL-/.test(license);
}

// The pairs of a name and a text that a distribution of the package must
// contain. Fails when the package has no license text.
function legalTexts({ name, version, license, repository, directory }) {
  const texts = readdirSync(directory, { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile() && legalName.test(entry.name))
    .map((entry) => {
      const file = join(entry.parentPath, entry.name);
      return [
        file.slice(directory.length + 1).replaceAll("\\", "/"),
        readFileSync(file, "utf8"),
      ];
    })
    .filter(([, text]) => text.trim())
    .sort(([a], [b]) => (a < b ? -1 : 1));
  // A license file in a subdirectory covers only a part of the package.
  const isLicense = ([file, text]) =>
    !file.includes("/") &&
    licenseName.test(file) &&
    text.length >= minimumLicenseLength;
  if (texts.some(isLicense)) return texts;

  const upstream = upstreamTexts[`${license} ${repository}`];
  if (upstream) {
    const files = Array.isArray(upstream) ? upstream : [upstream];
    return [
      ...files.map((file) => [
        "License file of the repository",
        licenseText(file),
      ]),
      ...texts,
    ];
  }
  // Any one license of a list of alternatives is sufficient.
  const alternatives = /[()]|\bAND\b/.test(license)
    ? []
    : (license ?? "").split(/\s*\/\s*|\s+OR\s+/);
  const standard = standardTexts.find((id) => alternatives.includes(id));
  if (standard) {
    return [
      [`Standard text of ${standard}`, licenseText(`${standard}.txt`)],
      ...texts,
    ];
  }
  throw new Error(
    `Cannot find a license text of ${name} ${version} (${license}) in ${directory}; add the license file of ${repository ?? "its repository"} to apps/delidev/third-party-licenses.mjs`,
  );
}

// Lists the packages and then each different text once. A package has a
// `directory` with its license files or the `texts` themselves.
export function formatLicenses(introduction, packages, product = "DeliDev") {
  const texts = new Map();
  const entries = packages
    .toSorted((a, b) =>
      `${a.name} ${a.version}` < `${b.name} ${b.version}` ? -1 : 1,
    )
    .map((details) => {
      const { name, version, license, authors, repository } = details;
      const references = (details.texts ?? legalTexts(details)).map(
        ([file, text]) => {
          const key = text.replaceAll("\r\n", "\n").replace(/^\n+|\s+$/g, "");
          if (!texts.has(key)) texts.set(key, texts.size + 1);
          return `${file} [${texts.get(key)}]`;
        },
      );
      const lines = [
        `${name} ${version}`,
        `  License: ${license ?? "see the license texts"}`,
      ];
      if (authors.length > 0) lines.push(`  Authors: ${authors.join(", ")}`);
      if (repository) lines.push(`  Repository: ${repository}`);
      if (details.modified) {
        lines.push(`  ${product} contains a modified version of this package.`);
      }
      if (details.sourceCode) {
        lines.push(`  Source code: ${details.sourceCode}`);
      }
      if (needsSourceCode(license)) {
        // Section 3.2 of MPL-2.0: tell the recipient how to get the source code.
        if (!details.sourceCode || details.modified) {
          throw new Error(
            `Cannot tell where the source code of ${name} ${version} (${license}) is available`,
          );
        }
        lines.push(
          `  The source code is available under ${license}. ${product} contains this package without changes.`,
        );
      }
      lines.push(`  Texts: ${references.join(", ")}`);
      return lines.join("\n");
    });
  return [
    introduction,
    "The number after the name of a text is the number of its section at the end of this file.",
    ...entries,
    ...[...texts].map(([text, number]) => `===== [${number}] =====\n\n${text}`),
    "",
  ].join("\n\n");
}

// The crates of other authors that the app links for the targets. Procedural
// macros and build dependencies run only on the build machine.
function linkedCrates(targets, crate) {
  // Cargo resolves the features as in a build only in `cargo tree`. The crate
  // details are only in `cargo metadata`, which can also contain crates that
  // the app does not link.
  const names = run("cargo", [
    "tree",
    "--locked",
    `--package=${crate}`,
    "--edges=normal,no-proc-macro",
    "--prefix=none",
    "--format={p}",
    ...targets.flatMap((target) => ["--target", target]),
  ])
    .split(/\r?\n/)
    .filter(Boolean)
    .map((line) => line.split(" ", 2).join(" "));
  const { packages, workspace_members: ownPackages } = JSON.parse(
    run("cargo", [
      "metadata",
      "--locked",
      "--format-version=1",
      ...targets.flatMap((target) => ["--filter-platform", target]),
    ]),
  );
  const byName = new Map(
    packages.map((details) => [`${details.name} v${details.version}`, details]),
  );
  return [...new Set(names)].flatMap((key) => {
    const details = byName.get(key);
    if (!details) throw new Error(`Cannot find the crate ${key}`);
    const { id, name, version, license, authors, repository, source } = details;
    if (ownPackages.includes(id)) return [];
    return {
      name,
      version,
      license,
      authors,
      repository,
      directory: dirname(details.manifest_path),
      sourceCode:
        needsSourceCode(license) &&
        source === "registry+https://github.com/rust-lang/crates.io-index"
          ? `https://static.crates.io/crates/${name}/${name}-${version}.crate`
          : undefined,
    };
  });
}

// Writes the license files of the Rust code for a build of the `platform`
// (`android`, `ios` or a desktop command) and returns the Tauri configuration
// that ships them and the npm license file with the app.
export function buildThirdPartyLicenses(
  platform,
  requestedTarget,
  { product = "DeliDev", crate = "delidev", directory = appDir } = {},
) {
  const licensesDir = join(directory, "src-tauri", "licenses");
  let targets;
  if (platform === "android") {
    targets = androidTargets;
  } else if (platform === "ios") {
    targets = ["aarch64-apple-ios"];
    // The pinned CLI copies the resources of an iOS build before it runs
    // `beforeBuildCommand`, which writes the npm license file. Remove this
    // when the CLI copies them after the command, as it does for Android.
    run("pnpm", ["--dir", directory, "build"]);
  } else {
    targets = [
      requestedTarget ?? run("rustc", ["--print", "host-tuple"]).trim(),
    ];
  }

  mkdirSync(licensesDir, { recursive: true });
  // A newer file can make Cargo compile the app again.
  const write = (file, content) => {
    const path = join(licensesDir, file);
    if (!existsSync(path) || readFileSync(path, "utf8") !== content) {
      writeFileSync(path, content);
    }
  };
  write(
    "rust.txt",
    formatLicenses(
      `${product} contains the Rust crates in this list. The license file of the Rust standard library is STANDARD-LIBRARY.html.`,
      linkedCrates(targets, crate),
      product,
    ),
  );
  // The Rust project generates this file for the standard library and the
  // crates that it contains.
  const sysroot = run("rustc", ["--print", "sysroot"]).trim();
  write(
    "rust-standard-library.html",
    readFileSync(
      join(sysroot, "share/doc/rust/COPYRIGHT-library.html"),
      "utf8",
    ),
  );
  return {
    bundle: {
      resources: {
        "licenses/rust.txt": "licenses/rust/LICENSES.txt",
        "licenses/rust-standard-library.html":
          "licenses/rust/STANDARD-LIBRARY.html",
        [`../dist/${npmLicensesAsset}`]: "licenses/npm/LICENSES.txt",
      },
    },
  };
}

// The manifest of the npm package that contains the file or directory.
function npmPackage(file) {
  for (let directory = file; ; directory = dirname(directory)) {
    const path = join(directory, "package.json");
    if (existsSync(path)) {
      const manifest = JSON.parse(readFileSync(path, "utf8"));
      // A manifest without a name only sets options for a subdirectory.
      if (manifest.name && manifest.version) return { ...manifest, directory };
    }
    if (basename(directory) === "node_modules") {
      throw new Error(`Cannot find the npm package of ${file}`);
    }
  }
}

// The license file of the npm packages that own the files which a frontend
// build read. This includes packages of which the build used only styles, a
// loader or no code in the end.
export function npmLicenses(files, product = "DeliDev") {
  const packages = new Map();
  for (const file of new Set([...files].map((path) => realpathSync(path)))) {
    // Packages of this repository are not in `node_modules`.
    if (!/[\\/]node_modules[\\/]/.test(file)) continue;
    const { name, version, license, author, repository, directory } =
      npmPackage(file);
    const key = `${name} ${version}`;
    if (packages.has(key)) continue;
    const authorName = typeof author === "object" ? author?.name : author;
    packages.set(key, {
      name,
      version,
      license,
      authors: authorName ? [authorName] : [],
      repository: (typeof repository === "object"
        ? repository?.url
        : repository
      )?.replace(/^git\+/, ""),
      directory,
      // pnpm applies the changes in `patches/` to these packages.
      modified: existsSync(
        join(
          repositoryRoot,
          "patches",
          `${name.replace("/", "__")}@${version}.patch`,
        ),
      ),
    });
  }
  return formatLicenses(
    `The user interface of ${product} contains code of the npm packages in this list or was built with them.`,
    [...packages.values()],
    product,
  );
}
