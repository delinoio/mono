#!/usr/bin/env node
// SPDX-License-Identifier: Apache-2.0
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  closeSync,
  existsSync,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  readdirSync,
  readSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { formatLicenses, licenseText } from "./third-party-licenses.mjs";

// The script that the pinned Tauri bundler downloads. A different script can
// add other tools, so it needs a new review of `tools` and `toolFiles`.
const scriptCommit = "ec3aa2eba9913ff2dfb924471865cb06f6efdf04";
const scriptHash =
  "7b5cc70a34dce1bf5f3be20918f6d97f9732fc7d38201f4e8044452b5180b742";

// What the script adds and no package owns: its own files, the programs that
// it downloads, and the runtime that `appimagetool` puts before the image.
const tools = [
  {
    name: "Anylinux-AppImages",
    version: scriptCommit,
    license: "MIT",
    repository: "https://github.com/pkgforge-dev/Anylinux-AppImages",
    file: "anylinux-appimages-MIT.txt",
  },
  {
    name: "Anylinux-sharun",
    version: "3.11.0",
    license: "MIT",
    repository: "https://github.com/pkgforge-dev/Anylinux-sharun",
    file: "anylinux-sharun-MIT.txt",
  },
  {
    name: "dash",
    version: "0.5.13.5",
    license: "BSD-3-Clause",
    sourceCode:
      "http://gondor.apana.org.au/~herbert/dash/files/dash-0.5.13.5.tar.gz",
    file: "dash-BSD-3-Clause.txt",
  },
  {
    name: "cross-libc-dlopen",
    version: "0.2.12",
    license: "MIT",
    repository: "https://github.com/pkgforge-dev/cross-libc-dlopen",
    file: "cross-libc-dlopen-MIT.txt",
  },
  {
    name: "uruntime",
    version: "0.8.5",
    license: "MIT",
    repository: "https://github.com/VHSgunzo/uruntime",
    file: "uruntime-MIT.txt",
  },
  {
    name: "DwarFS",
    version: "0.15.10",
    license: "MIT",
    sourceCode:
      "https://github.com/mhx/dwarfs/releases/download/v0.15.10/dwarfs-0.15.10.tar.xz",
    file: "dwarfs-MIT.txt",
  },
  {
    name: "libfuse",
    version: "3.18.2",
    license: "LGPL-2.1",
    sourceCode:
      "https://github.com/libfuse/libfuse/releases/download/fuse-3.18.2/fuse-3.18.2.tar.gz",
    file: "LGPL-2.1.txt",
  },
];

// The executables of these tools in the AppImage. Debian installs the two
// libraries with longer file names, so a file with a short name is the small
// replacement that comes with `sharun`.
const toolFiles =
  /^(?:sharun|dash|lib\/(?:sharun-preload\/[^/]+\.so|libsndfile\.so\.1|libsystemd\.so\.0))$/;

// The executables of the app and of CEF, which have their own license files.
const ownFiles =
  /^(?:shared\/)?bin\/(?:chrome-sandbox|libcef\.so|libvk_swiftshader\.so|libvulkan\.so\.1)$/;

const triplets = { arm64: "aarch64-linux-gnu", x64: "x86_64-linux-gnu" };

function isElf(path) {
  const magic = Buffer.alloc(4);
  const file = openSync(path, "r");
  try {
    readSync(file, magic, 0, 4, 0);
  } finally {
    closeSync(file);
  }
  return magic.equals(Buffer.from("\x7fELF", "latin1"));
}

// Runs dpkg-query. It exits with 1 when one of several paths has no owner.
function dpkgQuery(args) {
  const { error, status, stdout } = spawnSync("dpkg-query", args, {
    encoding: "utf8",
    env: { ...process.env, LC_ALL: "C" },
    maxBuffer: 64 * 1024 * 1024,
    stdio: ["ignore", "pipe", "pipe"],
  });
  if (error?.code === "ENOENT") {
    throw new Error(
      "dpkg-query is required to find the licenses of the libraries in an AppImage; build the AppImage on Debian or Ubuntu",
    );
  }
  if (error) throw error;
  if (status > 1) throw new Error(`dpkg-query exited with status ${status}`);
  return stdout.split("\n").filter(Boolean);
}

// The places on the build host that a file in the AppImage can come from. The
// script copies `/usr/lib/<triplet>/x` and `/usr/lib/x` to `lib/x`, any other
// `/usr/x` to `lib/x`, and data directories to `share` and `etc`.
function hostPaths(file, triplet) {
  const [, directory, rest] = /^([^/]+)\/(.+)$/.exec(file) ?? [];
  const libraries = ["/usr/lib", "/lib"];
  switch (directory) {
    case "lib":
      return [
        ...libraries.map((library) => `${library}/${triplet}/${rest}`),
        ...libraries.map((library) => `${library}/${rest}`),
        `/usr/${rest}`,
        `/${rest}`,
      ];
    case "share":
      return [`/usr/share/${rest}`];
    case "etc":
      return [`/etc/${rest}`];
    case "shared":
    case "bin":
      return [`/usr/bin/${rest.replace(/^bin\//, "")}`];
    default:
      return [];
  }
}

// The paths of the regular files. `readdirSync` with `recursive` also follows
// links to directories, and `lib` contains a link to itself.
function* walkFiles(directory) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const path = join(directory, entry.name);
    if (entry.isDirectory()) yield* walkFiles(path);
    else if (entry.isFile()) yield path;
  }
}

function isRegularFile(path) {
  return lstatSync(path, { throwIfNoEntry: false })?.isFile() ?? false;
}

// The names of the Debian packages that own the files in the AppImage. Fails
// for an executable or library that has no known owner. Other files without an
// owner are output of the script, for example caches.
function copiedPackages(appDir, root, triplet, product) {
  const resourcesDir = `lib/${product}`;
  const binaries = product === "Lino" ? ["lino"] : ["delidev", "delidev-byoa"];
  const sharun = readFileSync(join(appDir, "sharun"));
  const files = new Map();
  for (const path of walkFiles(appDir)) {
    let file = relative(appDir, path).split(sep).join("/");
    if (file.startsWith(`${resourcesDir}/`)) continue;
    // The script also copies the libraries of the app itself, with their path.
    const copy = `lib${appDir}/`;
    if (file.startsWith(copy)) file = file.slice(copy.length);
    const elf = isElf(path);
    if (elf) {
      if (ownFiles.test(file) || toolFiles.test(file)) continue;
      if (
        binaries.some(
          (name) => file === `bin/${name}` || file === `shared/bin/${name}`,
        )
      )
        continue;
      // `sharun` has a link with the name of every program that it starts.
      if (readFileSync(path).equals(sharun)) continue;
    }
    files.set(file, { elf, paths: hostPaths(file, triplet) });
  }

  const owners = new Map();
  const candidates = [...files.values()].flatMap(({ paths }) =>
    paths.filter((path) => isRegularFile(join(root, path))),
  );
  if (candidates.length > 0) {
    for (const line of dpkgQuery(["--search", "--", ...candidates])) {
      const [, names, path] = /^(.+?): (\/.+)$/.exec(line) ?? [];
      if (!path || /^diversion by /.test(names)) continue;
      owners.set(path, names.split(", "));
    }
  }

  const packages = new Set();
  const unknown = [];
  for (const [file, { elf, paths }] of files) {
    const names = paths.flatMap((path) => owners.get(path) ?? []);
    for (const name of names) packages.add(name);
    if (elf && names.length === 0) unknown.push(file);
  }
  if (unknown.length > 0) {
    throw new Error(
      `Cannot find the package of these files in the AppImage: ${unknown.sort().join(", ")}`,
    );
  }
  return [...packages];
}

// The address of the exact source package. The archive of a distribution
// removes old versions, but these services keep them.
function sourceAddress(root, name, version) {
  const release = readFileSync(join(root, "etc/os-release"), "utf8");
  const id = /^ID="?([^"\n]+)"?$/m.exec(release)?.[1];
  if (id === "ubuntu") {
    return `https://launchpad.net/ubuntu/+source/${name}/${version}`;
  }
  if (id === "debian") {
    return `https://snapshot.debian.org/package/${name}/${version}/`;
  }
  throw new Error(`Cannot tell where the source packages of ${id} are`);
}

// The copyright file of a package, and the common license texts that it names
// instead of a copy.
function packageTexts(root, name) {
  const path = join(root, "usr/share/doc", name, "copyright");
  if (!existsSync(path)) {
    throw new Error(`Cannot find the license text of the package ${name}`);
  }
  const copyright = readFileSync(path, "utf8");
  const common = new Set(
    [
      ...copyright.matchAll(
        /\/usr\/share\/common-licenses\/([\w+-]+(?:\.[\w+-]+)*)/g,
      ),
    ].map(([, license]) => license),
  );
  return [
    ["copyright", copyright],
    ...[...common].sort().map((license) => {
      const file = join(root, "usr/share/common-licenses", license);
      if (!existsSync(file)) {
        throw new Error(
          `Cannot find the license ${license} that the package ${name} names`,
        );
      }
      return [license, readFileSync(file, "utf8")];
    }),
  ];
}

// The license file of the libraries and data that the script copied into the
// AppImage and of the tools that it added.
export function appImageLicenses(
  appDir,
  { root = "/", triplet = triplets[process.arch], product = "DeliDev" } = {},
) {
  const packages = copiedPackages(appDir, root, triplet, product);
  const details = dpkgQuery([
    "--show",
    "--showformat=${Package}\\t${Version}\\t${source:Package}\\t${source:Version}\\n",
    "--",
    ...packages,
  ]).map((line) => {
    const [name, version, source, sourceVersion] = line.split("\t");
    return {
      name,
      version,
      authors: [],
      sourceCode: sourceAddress(root, source, sourceVersion),
      texts: packageTexts(root, name),
    };
  });
  if (details.length !== packages.length) {
    throw new Error("Cannot read the versions of all packages in the AppImage");
  }
  return formatLicenses(
    [
      "This AppImage contains files of the Debian packages in this list. The libraries are separate files in the directory lib, so that you can replace them.",
      `The build removes the debug symbols of the libraries and changes file paths in some of them. This script does it: https://github.com/pkgforge-dev/Anylinux-AppImages/blob/${scriptCommit}/useful-tools/quick-sharun.sh`,
      "The list also contains the tools that make the AppImage run.",
    ].join("\n\n"),
    [
      ...details,
      ...tools.map(({ file, ...tool }) => ({
        ...tool,
        authors: [],
        texts: [["License", licenseText(file)]],
      })),
    ],
    product,
  );
}

// The script starts this file instead of `appimagetool`, after it copied all
// libraries and before it makes the image. It passes no arguments.
export function main(env = process.env, options = {}) {
  const appDir = realpathSync(env.APPDIR);
  const cache =
    env.XDG_CACHE_HOME && isAbsolute(env.XDG_CACHE_HOME)
      ? env.XDG_CACHE_HOME
      : join(homedir(), ".cache");
  const script = join(cache, "tauri", "quick-sharun.sh");
  const hash = createHash("sha256").update(readFileSync(script)).digest("hex");
  if (hash !== (options.scriptHash ?? scriptHash)) {
    throw new Error(
      `The AppImage script ${script} is not the reviewed version. Review the tools that it adds and update apps/delidev/appimage-licenses.mjs`,
    );
  }

  // GTK needs only the index of this icon theme. The script copies the whole
  // theme of the build host, with the icons of unrelated programs like Firefox.
  const icons = join(appDir, "share/icons/hicolor");
  for (const name of existsSync(icons) ? readdirSync(icons) : []) {
    if (name !== "index.theme") {
      rmSync(join(icons, name), { recursive: true });
    }
  }

  const output = join(
    appDir,
    "lib",
    options.product ?? "DeliDev",
    "licenses/appimage/LICENSES.txt",
  );
  mkdirSync(dirname(output), { recursive: true });
  writeFileSync(output, appImageLicenses(appDir, options));

  // The script downloads and starts its own `appimagetool` in this mode.
  const { APPIMAGETOOL: _, ...toolEnv } = env;
  execFileSync("sh", [script, "--make-appimage"], {
    env: toolEnv,
    stdio: "inherit",
  });
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
