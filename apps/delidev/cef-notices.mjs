// SPDX-License-Identifier: Apache-2.0
import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream, existsSync } from "node:fs";
import { copyFile, readFile, realpath, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { assertNoNoticeConflict } from "./notice-destinations.mjs";

const {
  CEF_PATH,
  DELIDEV_CEF_CALLER_HOOK,
  DELIDEV_CEF_CALLER_RESOURCES,
  DELIDEV_CEF_NOTICE_DIR,
  LOCALAPPDATA,
  SystemRoot,
  TAURI_ENV_TARGET_TRIPLE,
  XDG_CACHE_HOME,
} = process.env;
const tauriDir = fileURLToPath(new URL("./src-tauri/", import.meta.url));
const cargoLock = new URL("../../Cargo.lock", import.meta.url);
const licenseName = "LICENSE.txt";
const creditsName = "CREDITS.html";
const platformLabels = { linux: "Linux", macos: "macOS", windows: "Windows" };
const platformMarkers = {
  linux: "libcef.so",
  macos: "Chromium Embedded Framework.framework",
  windows: "libcef.dll",
};

async function resolveDistribution(platform) {
  const lock = await readFile(cargoLock, "utf8");
  const [, version] =
    /^\[\[package\]\]\r?\nname = "cef"\r?\nversion = "([^"]+)"/m.exec(lock) ??
    [];
  if (!version) throw new Error("Cargo.lock does not contain the CEF version");

  // Match the pinned Tauri CLI resolver. It interprets a relative CEF_PATH
  // from src-tauri and prefers the versioned directory over a direct path.
  const cefVersion = version.split("+")[1] ?? version;
  // download-cef names the 32-bit x86 Windows directory "x86", not "i686".
  const triple = TAURI_ENV_TARGET_TRIPLE.split("-")[0];
  const arch = platform === "windows" && triple === "i686" ? "x86" : triple;
  let cache;
  if (platform === "macos") {
    cache = join(homedir(), "Library", "Caches");
  } else if (platform === "windows") {
    cache =
      LOCALAPPDATA && isAbsolute(LOCALAPPDATA)
        ? LOCALAPPDATA
        : join(homedir(), "AppData", "Local");
  } else {
    cache =
      XDG_CACHE_HOME && isAbsolute(XDG_CACHE_HOME)
        ? XDG_CACHE_HOME
        : join(homedir(), ".cache");
  }
  const cefPath = resolve(tauriDir, CEF_PATH ?? join(cache, "tauri-cef"));
  const versioned = join(cefPath, cefVersion, `cef_${platform}_${arch}`);
  const distribution = existsSync(versioned) ? versioned : cefPath;
  const marker = platformMarkers[platform];
  if (!existsSync(join(distribution, marker))) {
    throw new Error(`no ${marker} in ${distribution}`);
  }
  return realpath(distribution);
}

async function readArchivedLicense(distribution, platform) {
  // download-cef 3.0.1 retains CREDITS.html and the verified archive, but
  // discards LICENSE.txt when it flattens the archive into the cache.
  const { name, sha1 } = JSON.parse(
    await readFile(join(distribution, "archive.json"), "utf8"),
  );
  if (
    !/^cef_binary_[^/]+\.tar\.bz2$/.test(name) ||
    !/^[a-f0-9]{40}$/.test(sha1)
  ) {
    throw new Error(`invalid CEF archive metadata in ${distribution}`);
  }
  const archive = join(dirname(distribution), name);
  const hash = createHash("sha1");
  for await (const chunk of createReadStream(archive)) hash.update(chunk);
  if (hash.digest("hex") !== sha1)
    throw new Error(`CEF archive checksum mismatch for ${archive}`);

  // Archive members always use "/" separators.
  const member = `${name.slice(0, -".tar.bz2".length)}/${licenseName}`;
  // BSD tar on macOS and Windows does not support GNU tar's --occurrence flag.
  const flags = platform === "linux" ? ["--occurrence=1"] : [];
  // Use the bsdtar that ships with Windows. A GNU tar earlier in PATH (for
  // example from Git for Windows) reads "C:" in the archive path as a host.
  const windowsTar = join(SystemRoot ?? "C:\\Windows", "System32", "tar.exe");
  const tar =
    platform === "windows" && existsSync(windowsTar) ? windowsTar : "tar";
  return execFileSync(tar, ["-xOf", archive, ...flags, "--", member]);
}

const platform = TAURI_ENV_TARGET_TRIPLE?.endsWith("-apple-darwin")
  ? "macos"
  : TAURI_ENV_TARGET_TRIPLE?.includes("-linux-")
    ? "linux"
    : TAURI_ENV_TARGET_TRIPLE?.includes("-pc-windows-")
      ? "windows"
      : undefined;

if (platform) {
  try {
    const distribution = await resolveDistribution(platform);
    const license = join(distribution, licenseName);
    const output = join(DELIDEV_CEF_NOTICE_DIR, licenseName);
    await copyFile(
      join(distribution, creditsName),
      join(DELIDEV_CEF_NOTICE_DIR, creditsName),
    );
    try {
      await copyFile(license, output);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
      await writeFile(
        output,
        await readArchivedLicense(distribution, platform),
      );
    }
  } catch (error) {
    console.error(
      `Cannot bundle the original CEF notices for ${platformLabels[platform]}: ${error.message}`,
    );
    process.exitCode = 1;
  }

  // The Windows hook cannot carry the caller's own hook in its command line:
  // the Tauri CLI passes the script through Rust argument quoting, which
  // cmd.exe does not understand. The wrapper passes that hook here instead,
  // and it runs after the notices are staged, in the same working directory.
  // Keep this while the pinned CLI runs hooks through "cmd /S /C".
  if (process.exitCode !== 1 && DELIDEV_CEF_CALLER_HOOK) {
    const { error, status } = spawnSync(DELIDEV_CEF_CALLER_HOOK, {
      shell: true,
      stdio: "inherit",
    });
    if (error) {
      console.error(`Cannot run the beforeBundleCommand: ${error.message}`);
    }
    process.exitCode = status ?? 1;
  }

  // The wrapper checked the caller's Windows resources before the build. The
  // build and the hook above can add files to a directory or glob source, so
  // check again right before the bundler reads them.
  if (!process.exitCode && DELIDEV_CEF_CALLER_RESOURCES) {
    try {
      assertNoNoticeConflict(
        JSON.parse(DELIDEV_CEF_CALLER_RESOURCES),
        tauriDir,
      );
    } catch (error) {
      console.error(error.message);
      process.exitCode = 1;
    }
  }
}
