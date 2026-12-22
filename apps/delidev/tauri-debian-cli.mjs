// SPDX-License-Identifier: Apache-2.0
import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join } from "node:path";
import { stopProcessGroup } from "./process-group.mjs";

const cli = {
  name: "tauri-cli",
  version: "3.0.0-alpha.6",
  sha256: "f10097923ce015a8a11d5fd840acbaa5b6081a441d065b04f840f995a122cdba",
};
const bundler = {
  name: "tauri-bundler",
  version: "3.0.0-alpha.5",
  sha256: "3584509319122de69155798e3bf6ab931e1bb9165d80e7536cb53ab6ce7bb6f6",
};

// CEF 154 no longer ships standalone ANGLE libraries. The Linux and Windows
// lists below are the portions of Tauri commit
// 6620118f0fe85472abfdccea8d99fd0ec9447c3f for those platforms. macOS copies
// the whole CEF framework and uses the published CLI. Remove this backport when
// the published CLI pin includes the fix.
const angleCopyLists = [
  "src/bundle/linux/debian.rs",
  "src/bundle/linux/rpm.rs",
  "src/bundle/linux/appimage/sharun_cef.rs",
];
const angleFiles =
  '      // ANGLE support\n      "libEGL.so",\n      "libGLESv2.so",\n';
// The MSI and NSIS bundlers fail on a missing file in these lists.
const windowsAngleCopyLists = [
  "src/bundle/windows/msi/mod.rs",
  "src/bundle/windows/nsis/mod.rs",
];
const windowsAngleFiles =
  '      // ANGLE support\n      "libEGL.dll",\n      "libGLESv2.dll",\n';

// The pinned CLI groups CEF with custom runtimes, but CEF uses GTK 4.
// Remove this patch when the published CLI pin declares GTK 4 for CEF.
const cefDependencyPatch = {
  path: "src/runtime/mod.rs",
  before: `      // CEF is shipped with the app
      Self::Cef | Self::Other => &[GTK],`,
  after: `      Self::Cef => &[LinuxDependency {
        deb_package: "libgtk-4-1",
        library: "libgtk-4.so.1",
      }],
      Self::Other => &[GTK],`,
};

export function patchCefLinuxDependencies(source) {
  const { before, after } = cefDependencyPatch;
  const index = source.indexOf(before);
  if (index === -1 || index !== source.lastIndexOf(before)) {
    throw new Error("Could not locate the pinned CEF Linux dependency mapping");
  }
  return source.replace(before, after);
}

// Thrown when a signal stops the CLI preparation. The caller
// exits with the conventional signal status instead of starting Tauri.
export class CliBuildCancelled extends Error {
  constructor(signal) {
    super(`Tauri CLI preparation canceled by ${signal}`);
    this.name = "CliBuildCancelled";
    this.signal = signal;
  }
}

// A canceled preparation must not publish anything, even when a subprocess
// handled the forwarded signal and still exited with status zero. The abort
// reason is the signal name that canceled the build.
function throwIfCancelled(build) {
  if (build.signal.aborted) {
    throw new CliBuildCancelled(build.signal.reason ?? "SIGTERM");
  }
}

// Run a subprocess in its own process group so a wrapper signal reaches Cargo,
// rustc and their descendants. Terminal Ctrl-C does not reach a detached group.
// Windows has no process groups: the child stays attached to the console and a
// cancellation ends its process tree instead (see process-group.mjs).
function runInGroup(build, command, args) {
  return new Promise((resolve, reject) => {
    if (build.signal.aborted) {
      reject(new CliBuildCancelled(build.signal.reason ?? "SIGTERM"));
      return;
    }
    const child = spawn(command, args, {
      stdio: "inherit",
      detached: process.platform !== "win32",
    });
    if (child.pid !== undefined) build.groups.add(child.pid);
    child.once("error", (error) => {
      build.groups.delete(child.pid);
      reject(error);
    });
    child.once("close", (code, signal) => {
      build.groups.delete(child.pid);
      if (code === 0) resolve();
      else {
        reject(
          new Error(`${command} exited with ${signal ?? `status ${code}`}`),
        );
      }
    });
  });
}

async function unpackCrate(build, { name, version, sha256 }) {
  const { workDir } = build;
  const packageName = `${name}-${version}`;
  const url = `https://static.crates.io/crates/${name}/${packageName}.crate`;
  const response = await fetch(url, { signal: build.signal });
  if (!response.ok) {
    throw new Error(
      `Could not download ${packageName}: HTTP ${response.status}`,
    );
  }
  const bytes = Buffer.from(await response.arrayBuffer());
  if (createHash("sha256").update(bytes).digest("hex") !== sha256) {
    throw new Error(`Checksum mismatch for ${packageName}`);
  }

  const archive = join(workDir, `${packageName}.crate`);
  writeFileSync(archive, bytes);
  // Use the bsdtar that ships with Windows. A GNU tar earlier in PATH (for
  // example from Git for Windows) reads "C:" in the archive path as a host.
  const windowsTar = join(
    process.env.SystemRoot ?? "C:\\Windows",
    "System32",
    "tar.exe",
  );
  const tar =
    process.platform === "win32" && existsSync(windowsTar) ? windowsTar : "tar";
  await runInGroup(build, tar, ["-xzf", archive, "-C", workDir]);
  return join(workDir, packageName);
}

// The patches and the cache location of the CLI for one host platform.
function backport(host) {
  const hash = (...parts) => {
    const digest = createHash("sha256")
      .update(cli.sha256)
      .update(bundler.sha256);
    for (const part of parts) digest.update(part);
    return digest.digest("hex");
  };
  const { LOCALAPPDATA, XDG_CACHE_HOME } = process.env;

  if (process.platform === "win32") {
    const cache =
      LOCALAPPDATA && isAbsolute(LOCALAPPDATA)
        ? LOCALAPPDATA
        : join(homedir(), "AppData", "Local");
    // The MSVC tools fail on paths over 260 characters, and Cargo creates deep
    // paths below the build directory. Keep this directory short: the hash
    // covers the host, which therefore needs no directory of its own.
    const version = hash(
      host,
      JSON.stringify([windowsAngleCopyLists, windowsAngleFiles]),
    ).slice(0, 16);
    return {
      platformName: "Windows",
      cacheDir: join(cache, "delidev", "tauri-cli", version),
      executableName: "cargo-tauri.exe",
      cliPatches: [],
      copyLists: windowsAngleCopyLists,
      removedFiles: windowsAngleFiles,
    };
  }

  const cache =
    XDG_CACHE_HOME && isAbsolute(XDG_CACHE_HOME)
      ? XDG_CACHE_HOME
      : join(homedir(), ".cache");
  const version = hash(
    JSON.stringify([angleCopyLists, angleFiles, cefDependencyPatch]),
  );
  return {
    platformName: "Linux",
    cacheDir: join(cache, "delidev", "tauri-debian-cli", host, version),
    executableName: "cargo-tauri",
    cliPatches: [
      { path: cefDependencyPatch.path, apply: patchCefLinuxDependencies },
    ],
    copyLists: angleCopyLists,
    removedFiles: angleFiles,
  };
}

// Builds, or reuses, the pinned CLI with the CEF backport of the host.
export async function patchedCefCli() {
  const manifest = JSON.parse(
    readFileSync(new URL("./package.json", import.meta.url)),
  );
  if (manifest.devDependencies["@tauri-apps/cli"] !== cli.version) {
    throw new Error("Review the CEF backport for the new Tauri CLI version");
  }
  const rustc = execFileSync("rustc", ["-vV"], { encoding: "utf8" });
  const host = /^host: (.+)$/m.exec(rustc)?.[1];
  if (!host) throw new Error("Could not determine the Rust host target");

  const patches = backport(host);
  const { cacheDir } = patches;
  const executable = join(cacheDir, patches.executableName);
  if (existsSync(executable)) return executable;

  // Own the signals for the whole preparation. The wrapper must stop Cargo and
  // remove the build directory before it exits, and it must not publish a
  // partial executable.
  const abort = new AbortController();
  const { promise: cancellation, resolve: onSignal } = Promise.withResolvers();
  const cancel = (signal) => {
    abort.abort(signal);
    onSignal({ signal });
  };
  const signals =
    process.platform === "win32"
      ? ["SIGINT", "SIGTERM", "SIGBREAK", "SIGHUP"]
      : ["SIGINT", "SIGTERM"];
  for (const signal of signals) process.on(signal, cancel);
  mkdirSync(cacheDir, { recursive: true });
  const workDir = mkdtempSync(join(cacheDir, "build-"));
  const build = { workDir, signal: abort.signal, groups: new Set() };
  const building = buildCli(build, host, patches, executable);
  // The cancellation path awaits the build; avoid an unhandled rejection
  // while it is still being stopped.
  building.catch(() => {});
  // Keep the build directory when a canceled subprocess group (on Windows,
  // process tree) could not be verified as ended, because a surviving process
  // may still write into it.
  let retainWorkDir = false;
  try {
    const result = await Promise.race([building, cancellation]);
    if (typeof result === "string") return result;
    const { signal } = result;
    const verified = await Promise.all(
      [...build.groups].map((group) => stopProcessGroup(group, signal)),
    );
    await building.catch(() => {});
    if (verified.includes(false)) {
      retainWorkDir = true;
      const unverified =
        process.platform === "win32"
          ? "ended, because taskkill did not succeed"
          : "ended after SIGKILL";
      console.error(
        `Could not verify that the Tauri CLI build processes ${unverified}. Kept the build directory ${workDir}; remove it after the processes have ended.`,
      );
    }
    throw new CliBuildCancelled(signal);
  } finally {
    for (const signal of signals) process.off(signal, cancel);
    // Windows can keep files of a just-terminated process locked for a moment.
    if (!retainWorkDir) {
      rmSync(workDir, {
        recursive: true,
        force: true,
        maxRetries: 10,
        retryDelay: 100,
      });
    }
  }
}

async function buildCli(build, host, patches, executable) {
  const { workDir } = build;
  console.error(
    `Building Tauri CLI ${cli.version} with the ${patches.platformName} CEF backport`,
  );
  const cliDir = await unpackCrate(build, cli);
  const bundlerDir = await unpackCrate(build, bundler);
  for (const { path, apply } of patches.cliPatches) {
    const patched = join(cliDir, path);
    writeFileSync(patched, apply(readFileSync(patched, "utf8")));
  }
  for (const copyList of patches.copyLists) {
    const sourcePath = join(bundlerDir, copyList);
    const source = readFileSync(sourcePath, "utf8");
    if (!source.includes(patches.removedFiles)) {
      throw new Error(
        `Could not locate the pinned ANGLE copy list in ${copyList}`,
      );
    }
    writeFileSync(sourcePath, source.replace(patches.removedFiles, ""));
  }

  // Keep the published lockfile and dependency graph. An empty workspace
  // isolates the extracted CLI when the cache is inside a Cargo workspace.
  const cliManifest = join(cliDir, "Cargo.toml");
  const originalManifest = readFileSync(cliManifest, "utf8");
  writeFileSync(cliManifest, `${originalManifest}\n[workspace]\n`);
  const targetDir = join(workDir, "target");
  await runInGroup(build, "cargo", [
    "build",
    "--locked",
    "--release",
    "--bin",
    "cargo-tauri",
    "--manifest-path",
    cliManifest,
    "--target",
    host,
    "--target-dir",
    targetDir,
    "--config",
    `paths = [${JSON.stringify(bundlerDir)}]`,
  ]);

  // Cargo can exit with status zero after it handled the forwarded signal.
  // Everything below runs synchronously, so a cancellation cannot interleave.
  throwIfCancelled(build);
  const { executableName } = patches;
  const stagedCli = join(workDir, executableName);
  copyFileSync(join(targetDir, host, "release", executableName), stagedCli);
  renameSync(stagedCli, executable);
  return executable;
}
