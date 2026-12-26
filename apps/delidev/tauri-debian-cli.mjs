// SPDX-License-Identifier: Apache-2.0
import { spawn } from "node:child_process";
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

// The pinned bundler runs an AppImage script from the main branch of its
// repository, and that script compiles two files from the main branch of
// another repository, which no longer has them. Use one commit that has all
// the files, and a fixed release of appimagetool, so that a change in these
// repositories cannot break or change a build. Remove this patch when the
// published CLI pin uses fixed versions.
const appImageSources =
  "https://raw.githubusercontent.com/FabianLars/Anylinux-AppImages/";
const appImageCommit = "3e280d1b2270fecfcb2c2c823b490c782ecf1277";
const appImagePatch = {
  path: "src/bundle/linux/appimage/sharun_cef.rs",
  branch: `${appImageSources}refs/heads/main/`,
  commit: `${appImageSources}${appImageCommit}/`,
  before: '    .env("ADD_HOOKS", "fix-namespaces.hook");',
  after: `    .env("ADD_HOOKS", "fix-namespaces.hook")
    .env("ANYLINUX_LIB_SOURCE", "${appImageSources}${appImageCommit}/useful-tools/lib/anylinux.c")
    .env("GTK_CLASS_FIX_SOURCE", "${appImageSources}${appImageCommit}/useful-tools/lib/gtk-class-fix.c")
    .env("APPIMAGETOOL_LINK", format!("https://github.com/pkgforge-dev/appimagetool/releases/download/0.7.2/appimagetool-{}-linux", std::env::consts::ARCH));`,
};

export function patchAppImageTools(source) {
  const { branch, commit, before, after } = appImagePatch;
  // The bundler names the branch for the script and for its hooks.
  if (source.split(branch).length !== 3 || source.split(before).length !== 2) {
    throw new Error("Could not locate the pinned AppImage tool sources");
  }
  return source.replaceAll(branch, commit).replace(before, () => after);
}

// The pinned bundler downloads the AppImage script with one request, so one
// server error from raw.githubusercontent.com fails a build that already
// compiled the app. Repeat only that request, and only for a 5xx status, with
// a bounded wait. Other statuses, other failures and the build itself are not
// repeated. Remove this patch when the published CLI pin retries the download.
const downloadRetryPatch = {
  path: "src/utils/http_utils.rs",
  before: "  let response = agent.get(&final_url).call().map_err(Box::new)?;\n",
  after: `  let mut attempt = 1;
  let response = loop {
    match agent.get(&final_url).call() {
      Err(ureq::Error::StatusCode(status @ 500..=599)) if attempt < 5 => {
        let delay = 5 << (attempt - 1);
        log::warn!("download failed with HTTP status {status} on attempt {attempt} of 5; next attempt in {delay}s: {final_url}");
        std::thread::sleep(std::time::Duration::from_secs(delay));
        attempt += 1;
      }
      result => break result,
    }
  }
  .map_err(Box::new)?;
`,
};

export function patchBundlerDownload(source) {
  const { before, after } = downloadRetryPatch;
  if (source.split(before).length !== 2) {
    throw new Error("Could not locate the pinned bundler download");
  }
  return source.replace(before, () => after);
}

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
// With `captureStdout`, the promise resolves with the standard output as text.
function runInGroup(build, command, args, { captureStdout = false } = {}) {
  return new Promise((resolve, reject) => {
    if (build.signal.aborted) {
      reject(new CliBuildCancelled(build.signal.reason ?? "SIGTERM"));
      return;
    }
    const child = spawn(command, args, {
      stdio: ["ignore", captureStdout ? "pipe" : "inherit", "inherit"],
      detached: process.platform !== "win32",
    });
    if (child.pid !== undefined) build.groups.set(child.pid, child);
    let output = "";
    if (captureStdout) {
      child.stdout.setEncoding("utf8");
      child.stdout.on("data", (chunk) => {
        output += chunk;
      });
      // A descendant outside the group can keep the pipe open after the group
      // ended, and "close" waits for the pipe. A canceled build must not wait
      // for it, and it needs no more output.
      build.signal.addEventListener("abort", () => child.stdout.destroy(), {
        once: true,
      });
    }
    child.once("error", (error) => {
      build.groups.delete(child.pid);
      reject(error);
    });
    child.once("close", (code, signal) => {
      build.groups.delete(child.pid);
      if (code === 0) resolve(output);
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
      bundlerPatches: [],
      copyLists: windowsAngleCopyLists,
      removedFiles: windowsAngleFiles,
    };
  }

  const cache =
    XDG_CACHE_HOME && isAbsolute(XDG_CACHE_HOME)
      ? XDG_CACHE_HOME
      : join(homedir(), ".cache");
  const version = hash(
    JSON.stringify([
      angleCopyLists,
      angleFiles,
      cefDependencyPatch,
      appImagePatch,
      downloadRetryPatch,
    ]),
  );
  return {
    platformName: "Linux",
    cacheDir: join(cache, "delidev", "tauri-debian-cli", host, version),
    executableName: "cargo-tauri",
    cliPatches: [
      { path: cefDependencyPatch.path, apply: patchCefLinuxDependencies },
    ],
    bundlerPatches: [
      { path: appImagePatch.path, apply: patchAppImageTools },
      { path: downloadRetryPatch.path, apply: patchBundlerDownload },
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

  // Own the signals for the whole preparation, from the Rust host probe on. The
  // wrapper must stop the probe, the download and Cargo, and remove the build
  // directory before it exits, and it must not publish a partial executable.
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
  // The cache location depends on the host, so the build directory exists only
  // after the probe: `workDir` stays undefined until then.
  const build = { workDir: undefined, signal: abort.signal, groups: new Map() };
  const preparing = prepareCli(build);
  // The cancellation path awaits the preparation; avoid an unhandled rejection
  // while it is still being stopped.
  preparing.catch(() => {});
  // Keep the build directory when a canceled subprocess group (on Windows,
  // process tree) could not be verified as ended, because a surviving process
  // may still write into it.
  let retainWorkDir = false;
  try {
    const result = await Promise.race([preparing, cancellation]);
    if (typeof result === "string") return result;
    const { signal } = result;
    const surviving = [...build.groups];
    const verified = await Promise.all(
      surviving.map(([group]) => stopProcessGroup(group, signal)),
    );
    if (verified.includes(false)) {
      retainWorkDir = true;
      // A subprocess that survived the bounded shutdown may never close, so
      // waiting for the preparation would keep the cancellation pending. The
      // aborted signal already stops the preparation from publishing. Release
      // every subprocess handle, so a survivor cannot keep this process alive.
      // Remove this branch only if the cancellation no longer needs to bound
      // the wait for an unverified process.
      for (const [, child] of surviving) child.unref();
      const unverified =
        process.platform === "win32"
          ? "ended, because taskkill did not succeed"
          : "ended after SIGKILL";
      // The host probe runs before the build directory exists.
      const kept = build.workDir
        ? ` Kept the build directory ${build.workDir}; remove it after the processes have ended.`
        : "";
      console.error(
        `Could not verify that the Tauri CLI build processes ${unverified}.${kept}`,
      );
    } else {
      await preparing.catch(() => {});
    }
    throw new CliBuildCancelled(signal);
  } finally {
    for (const signal of signals) process.off(signal, cancel);
    // Windows can keep files of a just-terminated process locked for a moment.
    if (build.workDir && !retainWorkDir) {
      rmSync(build.workDir, {
        recursive: true,
        force: true,
        maxRetries: 10,
        retryDelay: 100,
      });
    }
  }
}

// Detects the host, then reuses or builds the CLI. Every subprocess runs in an
// owned group of `build`, so a cancellation can stop it. A cancellation that
// the probe survives must not reach the cache, so the check follows the probe.
async function prepareCli(build) {
  const rustc = await runInGroup(build, "rustc", ["-vV"], {
    captureStdout: true,
  });
  throwIfCancelled(build);
  const host = /^host: (.+)$/m.exec(rustc)?.[1];
  if (!host) throw new Error("Could not determine the Rust host target");

  const patches = backport(host);
  const { cacheDir } = patches;
  const executable = join(cacheDir, patches.executableName);
  if (existsSync(executable)) return executable;

  mkdirSync(cacheDir, { recursive: true });
  build.workDir = mkdtempSync(join(cacheDir, "build-"));
  return buildCli(build, host, patches, executable);
}

async function buildCli(build, host, patches, executable) {
  const { workDir } = build;
  console.error(
    `Building Tauri CLI ${cli.version} with the ${patches.platformName} CEF backport`,
  );
  const cliDir = await unpackCrate(build, cli);
  const bundlerDir = await unpackCrate(build, bundler);
  for (const [directory, sourcePatches] of [
    [cliDir, patches.cliPatches],
    [bundlerDir, patches.bundlerPatches],
  ]) {
    for (const { path, apply } of sourcePatches) {
      const patched = join(directory, path);
      writeFileSync(patched, apply(readFileSync(patched, "utf8")));
    }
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
