// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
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

// CEF 154 no longer ships standalone ANGLE libraries. Remove this backport
// of Tauri commit 6620118f0fe85472abfdccea8d99fd0ec9447c3f when the CLI pin
// includes the fix.
const linuxAngleCopyLists = [
  "src/bundle/linux/debian.rs",
  "src/bundle/linux/rpm.rs",
  "src/bundle/linux/appimage/sharun_cef.rs",
];
const linuxAngleFiles =
  '      // ANGLE support\n      "libEGL.so",\n      "libGLESv2.so",\n';
const windowsAngleFiles =
  '      // ANGLE support\n      "libEGL.dll",\n      "libGLESv2.dll",\n';

// Add the staged files at installer time. Keeping the caller's iterator
// preserves list, directory and glob targets, and Cargo never sees the staging
// paths as build resources. Remove these patches when Tauri ships both notices.
const windowsResources = String.raw`
pub(super) fn installer_resources(
  settings: &crate::Settings,
) -> impl Iterator<Item = crate::Result<tauri_utils::resources::Resource>> + '_ {
  use std::{collections::HashMap, path::PathBuf, sync::LazyLock};
  use tauri_utils::resources::ResourcePaths;

  static NOTICES: LazyLock<HashMap<String, String>> = LazyLock::new(|| {
    ["LICENSE.txt", "CREDITS.html"]
      .into_iter()
      .map(|name| (name.to_owned(), format!("licenses/cef/{name}")))
      .collect()
  });

  let notice_dir = settings
    .webview_runtime()
    .cef_distribution()
    .and_then(|_| std::env::var_os("DELIDEV_CEF_NOTICE_DIR"));
  let notices = notice_dir.as_ref().map(|dir| {
    ResourcePaths::from_map(&NOTICES, false)
      .with_base_dir(PathBuf::from(dir))
      .iter()
  });
  let caller_resources = settings.resource_files().iter().map(move |resource| {
    let resource = resource?;
    if notice_dir.is_some() {
      let target = resource.target().to_string_lossy().replace('\\', "/");
      if NOTICES.values().any(|notice| target.eq_ignore_ascii_case(notice)) {
        return Err(crate::Error::GenericError(format!(
          "Bundle resource destination {target} is reserved for an original CEF notice"
        )));
      }
    }
    Ok(resource)
  });
  caller_resources.chain(notices.into_iter().flatten().map(|notice| notice.map_err(Into::into)))
}
`;
const windowsBundlerPatches = [
  {
    path: "src/bundle/windows/mod.rs",
    before: "mod util;\n",
    after: `mod util;\n${windowsResources}`,
  },
  ...["msi", "nsis"].flatMap((format) => {
    const path = `src/bundle/windows/${format}/mod.rs`;
    return [
      { path, before: windowsAngleFiles, after: "" },
      {
        path,
        before: "for resource in settings.resource_files().iter() {",
        after: "for resource in super::installer_resources(settings) {",
      },
    ];
  }),
];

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

async function unpackCrate(workDir, { name, version, sha256 }) {
  const packageName = `${name}-${version}`;
  const url = `https://static.crates.io/crates/${name}/${packageName}.crate`;
  const response = await fetch(url);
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
  execFileSync("tar", ["-xzf", archive, "-C", workDir], { stdio: "inherit" });
  return join(workDir, packageName);
}

function applyBundlerPatches(bundlerDir, patches) {
  for (const { path, before, after } of patches) {
    const sourcePath = join(bundlerDir, path);
    const source = readFileSync(sourcePath, "utf8");
    const index = source.indexOf(before);
    if (index === -1 || index !== source.lastIndexOf(before)) {
      throw new Error(`Could not locate the pinned CEF patch in ${path}`);
    }
    writeFileSync(
      sourcePath,
      source.replace(before, () => after),
    );
  }
}

export async function patchedCefCli(platform) {
  const windows = platform === "windows";
  const manifest = JSON.parse(
    readFileSync(new URL("./package.json", import.meta.url)),
  );
  if (manifest.devDependencies["@tauri-apps/cli"] !== cli.version) {
    throw new Error("Review the CEF backport for the new Tauri CLI version");
  }
  const rustc = execFileSync("rustc", ["-vV"], { encoding: "utf8" });
  const host = /^host: (.+)$/m.exec(rustc)?.[1];
  if (!host) throw new Error("Could not determine the Rust host target");

  const cacheOverride = windows
    ? process.env.LOCALAPPDATA
    : process.env.XDG_CACHE_HOME;
  const cache =
    cacheOverride && isAbsolute(cacheOverride)
      ? cacheOverride
      : join(homedir(), ".cache");
  const patches = windows
    ? windowsBundlerPatches
    : linuxAngleCopyLists.map((path) => ({
        path,
        before: linuxAngleFiles,
        after: "",
      }));
  const cacheVersion = createHash("sha256")
    .update(cli.sha256)
    .update(bundler.sha256)
    .update(
      JSON.stringify(
        windows
          ? patches
          : [linuxAngleCopyLists, linuxAngleFiles, cefDependencyPatch],
      ),
    )
    .digest("hex");
  const cacheDir = join(
    cache,
    "delidev",
    windows ? "tauri-cef-cli" : "tauri-debian-cli",
    host,
    cacheVersion,
  );
  const binName = host.includes("-windows-")
    ? "cargo-tauri.exe"
    : "cargo-tauri";
  const executable = join(cacheDir, binName);
  if (existsSync(executable)) return executable;

  mkdirSync(cacheDir, { recursive: true });
  const workDir = mkdtempSync(join(cacheDir, "build-"));
  try {
    console.error(
      `Building Tauri CLI ${cli.version} with the CEF backport for ${platform}`,
    );
    const cliDir = await unpackCrate(workDir, cli);
    const bundlerDir = await unpackCrate(workDir, bundler);
    if (!windows) {
      const runtimePath = join(cliDir, cefDependencyPatch.path);
      writeFileSync(
        runtimePath,
        patchCefLinuxDependencies(readFileSync(runtimePath, "utf8")),
      );
    }
    applyBundlerPatches(bundlerDir, patches);

    // Keep the published lockfile and dependency graph. An empty workspace
    // isolates the extracted CLI when the cache is inside a Cargo workspace.
    const cliManifest = join(cliDir, "Cargo.toml");
    const originalManifest = readFileSync(cliManifest, "utf8");
    writeFileSync(cliManifest, `${originalManifest}\n[workspace]\n`);
    const targetDir = join(workDir, "target");
    execFileSync(
      "cargo",
      [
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
      ],
      { stdio: "inherit" },
    );

    const stagedCli = join(workDir, binName);
    copyFileSync(join(targetDir, host, "release", binName), stagedCli);
    try {
      renameSync(stagedCli, executable);
    } catch (error) {
      // A concurrent build may already be running the cached executable.
      if (!windows || !existsSync(executable)) throw error;
    }
    return executable;
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
}
