// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { dirname, resolve } from "node:path";
import { parseArgs } from "node:util";
import { products, root } from "./stack.mjs";

export function parseTarget(args) {
  const {
    values: { app = "console", product, platform, device, smoke },
  } = parseArgs({
    args,
    options: {
      app: { type: "string" },
      product: { type: "string" },
      platform: { type: "string" },
      device: { type: "string" },
      smoke: { type: "boolean" },
    },
  });
  if (app === "console") {
    if (platform !== undefined || device !== undefined || smoke)
      throw new Error(
        "--platform, --device and --smoke require --app lino or delidev",
      );
    const all = ["console", "accounts", ...products];
    if (product !== undefined && !all.includes(product))
      throw new Error("Choose " + all.join(", "));
    return { app, areas: product ? [product] : all };
  }
  if (!["lino", "delidev"].includes(app))
    throw new Error("Choose --app console, lino or delidev");
  if (product !== undefined) throw new Error("--product is only for Console");
  if (!["ios", "android"].includes(platform))
    throw new Error("Choose --platform ios or android");
  return { app, platform, device, smoke, areas: [`${app}-${platform}`] };
}

export function selectDevice(platform, requested, listing) {
  const devices =
    platform === "ios"
      ? Object.entries(JSON.parse(listing).devices)
          .filter(([runtime]) => runtime.includes(".iOS-"))
          .flatMap(([, entries]) =>
            entries
              .filter((entry) => entry.isAvailable && entry.state === "Booted")
              .map((entry) => entry.udid),
          )
      : [...listing.matchAll(/^(emulator-\d+)[ \t]+device\s*$/gm)].map(
          (match) => match[1],
        );
  if (requested === undefined && devices.length === 1) return devices[0];
  if (devices.includes(requested)) return requested;
  throw new Error(
    `Boot a dedicated ${platform} simulator or emulator and select it with --device. Available: ${devices.join(", ") || "none"}`,
  );
}

export function installMobile(base, { app, platform, device }) {
  const ios = platform === "ios";
  const listing = ios
    ? execFileSync("xcrun", ["simctl", "list", "devices", "booted", "--json"], {
        encoding: "utf8",
      })
    : execFileSync("adb", ["devices"], { encoding: "utf8" });
  const selected = selectDevice(platform, device, listing);
  console.log("Preparing", app, platform, selected);
  execFileSync(
    "pnpm",
    [
      "exec",
      "turbo",
      "run",
      "build",
      `--filter=@apps/${app}^...`,
      `--cache-dir=${resolve(base, "turbo")}`,
    ],
    { cwd: root, stdio: "inherit" },
  );
  const mobile = resolve(base, "mobile");
  mkdirSync(mobile, { recursive: true, mode: 0o700 });
  const stage = mkdtempSync(resolve(mobile, `${app}-${platform}-`));
  try {
    buildAndInstall(stage, app, platform, selected);
  } finally {
    rmSync(stage, { recursive: true, force: true });
  }
  return selected;
}

function buildAndInstall(stage, app, platform, selected) {
  const cwd = resolve(stage, "apps", app);
  const native = resolve(cwd, "src-tauri");
  const source = resolve(root, "apps", app);
  const bundleId = `io.delino.${app}.qa`;
  const env = {
    ...Object.fromEntries(
      Object.entries(process.env).filter(
        ([key]) => !/^(TAURI_|PUBLIC_|DELIDEV_|LINO_)/.test(key),
      ),
    ),
    CARGO_TARGET_DIR: resolve(stage, "../target"),
  };
  const files = execFileSync(
    "git",
    [
      "ls-files",
      "-z",
      "Cargo.toml",
      "Cargo.lock",
      "rust-toolchain",
      "apps/lino/src-tauri",
      "apps/delidev/src-tauri",
      "crates/tauri-plugin-byoa",
      "servers/sandflow-api/worker",
    ],
    { cwd: root, encoding: "utf8" },
  );
  for (const path of files.split("\0").filter(Boolean)) {
    const destination = resolve(stage, path);
    mkdirSync(dirname(destination), { recursive: true });
    copyFileSync(resolve(root, path), destination);
  }
  symlinkSync(
    resolve(source, "node_modules"),
    resolve(cwd, "node_modules"),
    "dir",
  );
  writeFileSync(
    resolve(cwd, "package.json"),
    JSON.stringify({ name: app, private: true, scripts: { tauri: "tauri" } }),
  );
  const configPath = resolve(native, "tauri.conf.json");
  const config = JSON.parse(readFileSync(configPath, "utf8"));
  config.build = { frontendDist: "../dist" };
  writeFileSync(configPath, JSON.stringify(config));
  execFileSync(
    process.execPath,
    [
      resolve(root, "apps/console/e2e/build.ts"),
      resolve(cwd, "dist"),
      app,
      platform,
    ],
    { cwd: source, env: { ...env, NODE_ENV: "production" }, stdio: "inherit" },
  );
  if (platform === "ios")
    installIos({ stage, native, app, config, bundleId, env, selected });
  else installAndroid({ cwd, native, config, bundleId, env, selected });
}

function qaProject(project, key, identifier, bundleId) {
  const original = readFileSync(project, "utf8");
  if (!original.includes(key))
    throw new Error("Missing mobile application identifier");
  return original.replaceAll(key, key.replace(identifier, bundleId));
}

function installIos({ stage, native, app, config, bundleId, env, selected }) {
  const apple = resolve(native, "gen/apple");
  const project = resolve(apple, `${app}.xcodeproj/project.pbxproj`);
  const updated = qaProject(
    project,
    `PRODUCT_BUNDLE_IDENTIFIER = ${config.identifier};`,
    config.identifier,
    bundleId,
  );
  const target = "aarch64-apple-ios-sim";
  const deployment = updated.match(/IPHONEOS_DEPLOYMENT_TARGET = ([\d.]+);/);
  if (!deployment) throw new Error("Missing iOS deployment target");
  execFileSync(
    "cargo",
    [
      "build",
      "--lib",
      "--target",
      target,
      "--features",
      "tauri/custom-protocol",
    ],
    {
      cwd: native,
      env: { ...env, IPHONEOS_DEPLOYMENT_TARGET: deployment[1] },
      stdio: "inherit",
    },
  );
  const libs = resolve(apple, "Externals/arm64/debug");
  mkdirSync(libs, { recursive: true });
  mkdirSync(resolve(apple, "assets"), { recursive: true });
  copyFileSync(
    resolve(env.CARGO_TARGET_DIR, target, "debug", `lib${app}_lib.a`),
    resolve(libs, "libapp.a"),
  );
  // Tauri's archive command rejects installed simulator SDKs such as 27.3.
  // Link the prebuilt library in QA only until Tauri accepts those SDKs.
  const linked = updated.replace(
    /shellScript = "pnpm tauri ios xcode-script .*?";/,
    'shellScript = "true";',
  );
  if (linked === updated) throw new Error("Missing iOS Rust build phase");
  writeFileSync(project, linked);
  execFileSync(
    "xcodebuild",
    [
      "-project",
      `${app}.xcodeproj`,
      "-scheme",
      `${app}_iOS`,
      "-configuration",
      "debug",
      "-sdk",
      "iphonesimulator",
      "-destination",
      "generic/platform=iOS Simulator",
      "-derivedDataPath",
      resolve(stage, "derived"),
      "CODE_SIGNING_ALLOWED=NO",
      "-quiet",
      "build",
    ],
    { cwd: apple, env, stdio: "inherit" },
  );
  const artifact = resolve(
    stage,
    "derived/Build/Products/debug-iphonesimulator",
    `${config.productName}.app`,
  );
  const identifier = execFileSync(
    "plutil",
    ["-extract", "CFBundleIdentifier", "raw", resolve(artifact, "Info.plist")],
    { encoding: "utf8" },
  ).trim();
  if (identifier !== bundleId) throw new Error("Unexpected iOS QA identifier");
  execFileSync("xcrun", ["simctl", "install", selected, artifact], {
    stdio: "inherit",
  });
}

function installAndroid({ cwd, native, config, bundleId, env, selected }) {
  const project = resolve(native, "gen/android/app/build.gradle.kts");
  const updated = qaProject(
    project,
    `applicationId = "${config.identifier}"`,
    config.identifier,
    bundleId,
  );
  writeFileSync(project, updated);
  execFileSync(
    "pnpm",
    [
      "tauri",
      "android",
      "build",
      "--ci",
      "--debug",
      "--target",
      process.arch === "arm64" ? "aarch64" : "x86_64",
      "--apk",
    ],
    { cwd, env, stdio: "inherit" },
  );
  const output = resolve(
    native,
    "gen/android/app/build/outputs/apk/universal/debug",
  );
  const metadata = JSON.parse(
    readFileSync(resolve(output, "output-metadata.json"), "utf8"),
  );
  if (metadata.applicationId !== bundleId)
    throw new Error("Unexpected Android QA identifier");
  execFileSync(
    "adb",
    [
      "-s",
      selected,
      "install",
      "-r",
      resolve(output, metadata.elements[0].outputFile),
    ],
    { stdio: "inherit" },
  );
}
