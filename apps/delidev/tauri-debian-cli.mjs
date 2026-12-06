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

// Linux portion of Tauri commit 6620118f0fe85472abfdccea8d99fd0ec9447c3f.
// CEF 154 no longer ships standalone ANGLE libraries. Remove this backport
// when the published CLI pin includes the fix.
const angleCopyLists = [
  "src/bundle/linux/debian.rs",
  "src/bundle/linux/rpm.rs",
  "src/bundle/linux/appimage/sharun_cef.rs",
];
const angleFiles =
  '      // ANGLE support\n      "libEGL.so",\n      "libGLESv2.so",\n';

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

// Thrown when SIGINT or SIGTERM stops the Linux CLI preparation. The caller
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
function runInGroup(build, command, args) {
  return new Promise((resolve, reject) => {
    if (build.signal.aborted) {
      reject(new CliBuildCancelled(build.signal.reason ?? "SIGTERM"));
      return;
    }
    const child = spawn(command, args, { stdio: "inherit", detached: true });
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
  await runInGroup(build, "tar", ["-xzf", archive, "-C", workDir]);
  return join(workDir, packageName);
}

export async function linuxCefCli() {
  const manifest = JSON.parse(
    readFileSync(new URL("./package.json", import.meta.url)),
  );
  if (manifest.devDependencies["@tauri-apps/cli"] !== cli.version) {
    throw new Error(
      "Review the Linux CEF backport for the new Tauri CLI version",
    );
  }
  const rustc = execFileSync("rustc", ["-vV"], { encoding: "utf8" });
  const host = /^host: (.+)$/m.exec(rustc)?.[1];
  if (!host) throw new Error("Could not determine the Rust host target");

  const { XDG_CACHE_HOME } = process.env;
  const cache =
    XDG_CACHE_HOME && isAbsolute(XDG_CACHE_HOME)
      ? XDG_CACHE_HOME
      : join(homedir(), ".cache");
  const cacheVersion = createHash("sha256")
    .update(cli.sha256)
    .update(bundler.sha256)
    .update(JSON.stringify([angleCopyLists, angleFiles, cefDependencyPatch]))
    .digest("hex");
  const cacheDir = join(
    cache,
    "delidev",
    "tauri-debian-cli",
    host,
    cacheVersion,
  );
  const executable = join(cacheDir, "cargo-tauri");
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
  process.on("SIGINT", cancel);
  process.on("SIGTERM", cancel);
  mkdirSync(cacheDir, { recursive: true });
  const workDir = mkdtempSync(join(cacheDir, "build-"));
  const build = { workDir, signal: abort.signal, groups: new Set() };
  const building = buildCli(build, host, executable);
  // The cancellation path awaits the build; avoid an unhandled rejection
  // while it is still being stopped.
  building.catch(() => {});
  // Keep the build directory when a canceled subprocess group could not be
  // verified as ended, because a surviving process may still write into it.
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
      console.error(
        `Could not verify that the Tauri CLI build processes ended after SIGKILL. Kept the build directory ${workDir}; remove it after the processes have ended.`,
      );
    }
    throw new CliBuildCancelled(signal);
  } finally {
    process.off("SIGINT", cancel);
    process.off("SIGTERM", cancel);
    if (!retainWorkDir) rmSync(workDir, { recursive: true, force: true });
  }
}

async function buildCli(build, host, executable) {
  const { workDir } = build;
  console.error(
    `Building Tauri CLI ${cli.version} with the Linux CEF backport`,
  );
  const cliDir = await unpackCrate(build, cli);
  const bundlerDir = await unpackCrate(build, bundler);
  const runtimePath = join(cliDir, cefDependencyPatch.path);
  writeFileSync(
    runtimePath,
    patchCefLinuxDependencies(readFileSync(runtimePath, "utf8")),
  );
  for (const copyList of angleCopyLists) {
    const sourcePath = join(bundlerDir, copyList);
    const source = readFileSync(sourcePath, "utf8");
    if (!source.includes(angleFiles)) {
      throw new Error(
        `Could not locate the pinned ANGLE copy list in ${copyList}`,
      );
    }
    writeFileSync(sourcePath, source.replace(angleFiles, ""));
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
  const stagedCli = join(workDir, "cargo-tauri");
  copyFileSync(join(targetDir, host, "release", "cargo-tauri"), stagedCli);
  renameSync(stagedCli, executable);
  return executable;
}
