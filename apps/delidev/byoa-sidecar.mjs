// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const repositoryRoot = fileURLToPath(new URL("../../", import.meta.url));
const binariesDir = fileURLToPath(
  new URL("./src-tauri/binaries/", import.meta.url),
);
const commandPackage = "./oss/byoa/cmd/byoa";

// Debian and RPM packages install a sidecar in /usr/bin. This name keeps the
// name `byoa` free for a separate installation of the command. Keep it equal
// to `PROGRAM` in src-tauri/src/byoa.rs.
const sidecarName = "delidev-byoa";
const licensesName = `${sidecarName}-licenses.txt`;

const goArchitectures = { aarch64: "arm64", i686: "386", x86_64: "amd64" };
const goSystems = [
  [/-linux-(?:gnu|musl)$/, "linux"],
  [/-apple-darwin$/, "darwin"],
  [/-pc-windows-/, "windows"],
];

// The Go platform of a Rust target, or undefined for a mobile target, which
// cannot start a sidecar.
export function goPlatform(target) {
  if (/-(?:linux-android|apple-ios)/.test(target)) return;
  const goarch = goArchitectures[target.split("-")[0]];
  const goos = goSystems.find(([pattern]) => pattern.test(target))?.[1];
  if (!goarch || !goos) {
    throw new Error(`Cannot build the byoa sidecar for the target ${target}`);
  }
  return { goos, goarch };
}

function run(command, args, options) {
  try {
    return execFileSync(command, args, {
      cwd: repositoryRoot,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "inherit"],
      ...options,
    });
  } catch (error) {
    if (error.code === "ENOENT") {
      throw new Error(`${command} is required to build the byoa sidecar`);
    }
    throw error;
  }
}

// The license texts that a distribution of `byoa` must contain: its own, the
// one of the Go toolchain and those of the linked modules.
function licenses(env) {
  const byoa = join(repositoryRoot, "oss/byoa");
  const modules = run(
    "go",
    [
      "list",
      // The state of the Git checkout is slow to read and not needed.
      "-buildvcs=false",
      "-deps",
      "-f",
      "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}",
      commandPackage,
    ],
    { env },
  );
  const sources = [
    ["BYOA", byoa],
    ["Go", run("go", ["env", "GOROOT"], { env }).trim()],
    ...[...new Set(modules.split(/\r?\n/).filter(Boolean))]
      .sort()
      .map((line) => line.split("\t")),
  ];
  return sources
    .flatMap(([name, directory]) => {
      const files = readdirSync(directory)
        .filter((file) => /^(?:LICEN[CS]E|COPYING|NOTICE|PATENTS)/i.test(file))
        .sort();
      if (!files.some((file) => /^(?:LICEN[CS]E|COPYING)/i.test(file))) {
        throw new Error(`Cannot find the license of ${name} in ${directory}`);
      }
      return files.map(
        (file) =>
          `===== ${name}: ${file} =====\n\n${readFileSync(join(directory, file), "utf8").trimEnd()}\n`,
      );
    })
    .join("\n");
}

// Moves a new file to its place only when the content differs. Cargo compares
// the modification times of the sidecar files, and a newer file makes it
// compile the app again.
function replaceIfChanged(staged, path) {
  if (existsSync(path) && readFileSync(path).equals(readFileSync(staged))) {
    rmSync(staged);
  } else {
    renameSync(staged, path);
  }
}

// Builds the `byoa` command for a Rust target (default: the host) and returns
// the Tauri configuration that ships it with the app. The configuration is not
// in tauri.conf.json, because `tauri-build` fails when a sidecar is missing,
// and a plain `cargo` command must work without Go.
export function buildByoaSidecar(requestedTarget) {
  const target =
    requestedTarget ?? run("rustc", ["--print", "host-tuple"]).trim();
  const platform = goPlatform(target);
  if (!platform) return;

  const env = {
    ...process.env,
    // Without cgo, Go needs no C toolchain for the target, and the Linux
    // executable does not depend on the C library of the build machine.
    CGO_ENABLED: "0",
    GOOS: platform.goos,
    GOARCH: platform.goarch,
  };
  mkdirSync(binariesDir, { recursive: true });
  const extension = platform.goos === "windows" ? ".exe" : "";
  const executable = join(binariesDir, `${sidecarName}-${target}${extension}`);
  const licensesFile = join(binariesDir, licensesName);
  const staged = join(binariesDir, `.staged-${process.pid}`);
  run(
    "go",
    [
      "build",
      "-trimpath",
      // A commit alone must not change the executable.
      "-buildvcs=false",
      "-o",
      staged,
      commandPackage,
    ],
    { env },
  );
  replaceIfChanged(staged, executable);
  writeFileSync(staged, licenses(env));
  replaceIfChanged(staged, licensesFile);
  return {
    bundle: {
      externalBin: [`binaries/${sidecarName}`],
      resources: {
        [`binaries/${licensesName}`]: "licenses/byoa/LICENSES.txt",
      },
    },
  };
}
