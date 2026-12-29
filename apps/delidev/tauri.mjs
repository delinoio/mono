// SPDX-License-Identifier: Apache-2.0
import { spawn, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createRequire } from "node:module";
import { constants, tmpdir } from "node:os";
import { delimiter, extname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { run } from "@tauri-apps/cli";
import { buildByoaSidecar } from "./byoa-sidecar.mjs";
import {
  clearIconInstallPending,
  flattenGeneratedIosIcons,
  isIconInstallPending,
  markIconInstallPending,
  mobileHostExists,
  REFRESH_LAUNCHER_ICONS_ENV,
  shouldInstallMobileIcons,
  syncMobileIcons,
} from "./mobile-icons.mjs";
import {
  assertNoNoticeConflict,
  WINDOWS_NOTICE_TARGETS,
} from "./notice-destinations.mjs";
import { stopProcessGroup } from "./process-group.mjs";
import { buildThirdPartyLicenses } from "./third-party-licenses.mjs";

const args = process.argv.slice(2);
const commandIndex = args.findIndex((arg) => !arg.startsWith("-"));
const command = args[commandIndex];
// Root flags before the command word (for example `--help build`) are handled
// by the stock CLI before it dispatches the subcommand.
const leadingOptions = commandIndex === -1 ? args : args.slice(0, commandIndex);
const options = args.slice(commandIndex + 1);
const forwardedIndex = options.indexOf("--");
const tauriOptions =
  forwardedIndex === -1 ? options : options.slice(0, forwardedIndex);
const require = createRequire(import.meta.url);
const tauriSourceDir = fileURLToPath(new URL("./src-tauri/", import.meta.url));

function requestedBundles(options) {
  let formats;
  for (const [index, option] of options.entries()) {
    const format = /^(?:--bundles(?:=(.*))?|-[dv]*b(?:=?(.*))?)$/.exec(option);
    if (!format) continue;

    formats ??= [];
    const attached = format[1] ?? format[2];
    if (attached) formats.push(...attached.split(","));
    for (const value of options.slice(index + 1)) {
      if (value.startsWith("-")) break;
      formats.push(...value.split(","));
    }
  }
  return formats;
}

function requestedTarget(options) {
  for (const [index, option] of options.entries()) {
    const target = /^(?:--target(?:=(.*))?|-[dv]*t(?:=?(.*))?)$/.exec(option);
    if (target) {
      return (target[1] ?? target[2]) || options[index + 1];
    }
  }
}

function requestedOutput(options) {
  for (const [index, option] of options.entries()) {
    const output = /^(?:--output(?:=(.*))?|-[dv]*o(?:=?(.*))?)$/.exec(option);
    if (output) {
      return (output[1] ?? output[2]) || options[index + 1];
    }
  }
}

// `tauri icon --png <sizes>` writes only PNG files of the requested sizes and
// leaves the platform icon sets, including the iOS marketing icon, untouched.
function requestsCustomPngSizes(options) {
  return options.some((option) =>
    /^(?:--png(?:=.*)?|-[dv]*p(?:=?.*)?)$/.test(option),
  );
}

// The pinned CLI's mobile init leaves the Tauri template artwork in the
// generated projects, and its `icon` command writes an iOS marketing icon with
// an alpha channel that Apple rejects. Apply the tracked DeliDev icons after a
// successful init of a newly created host, of a host whose earlier install did
// not finish (a pending marker, set before the CLI creates the host or a
// refresh runs and cleared after the verified install), or of any host with
// DELIDEV_REFRESH_LAUNCHER_ICONS=1, and make the marketing icon opaque after
// `icon` that writes it (not `icon --png`, which only writes custom sizes).
// Remove this when the pinned CLI does both itself.
// Whether the stock CLI only prints help or the version: a help or version
// flag after the subcommand (for example `android init --version`), or a root
// help or version flag before the command word (for example
// `--help android init`), which the stock CLI handles before it dispatches the
// subcommand. Options after `--` are forwarded to the app and never count.
function isHelpRequest() {
  return [...leadingOptions, ...tauriOptions].some(isHelpOrVersionOption);
}

function mobileSubcommand() {
  return command === "android" || command === "ios"
    ? tauriOptions.find((option) => !option.startsWith("-"))
    : undefined;
}

function isMobileInit() {
  return mobileSubcommand() === "init";
}

function afterTauriCommand(mobileHostExisted, iconInstallPending) {
  if (isHelpRequest()) {
    return;
  }
  const tauriDir = fileURLToPath(new URL("./src-tauri/", import.meta.url));
  const mobileCommand = tauriOptions.find((option) => !option.startsWith("-"));
  if (
    (command === "android" || command === "ios") &&
    mobileCommand === "init"
  ) {
    if (shouldInstallMobileIcons(mobileHostExisted, iconInstallPending)) {
      const copied = syncMobileIcons(command, tauriDir);
      // Only a verified install clears the marker; a failure above keeps the
      // init retryable.
      clearIconInstallPending(command, tauriDir);
      console.error(`Applied ${copied} DeliDev ${command} icon files`);
    } else {
      // Keep launcher customizations of a host that init did not create.
      console.error(
        `Kept the icons of the existing ${command} project; set ${REFRESH_LAUNCHER_ICONS_ENV}=1 to install the DeliDev icons`,
      );
    }
  } else if (command === "icon") {
    // A custom-size run does not write the marketing icon; flattening here
    // would rewrite an existing one that the run did not produce.
    if (requestsCustomPngSizes(tauriOptions)) {
      return;
    }
    const output = requestedOutput(tauriOptions);
    flattenGeneratedIosIcons(
      output === undefined ? join(tauriDir, "icons") : resolve(output),
    );
  }
}

function mergeConfig(base, patch, deleteNulls) {
  if (patch === null || typeof patch !== "object" || Array.isArray(patch)) {
    return patch;
  }
  const merged = Object.create(null);
  if (base !== null && typeof base === "object" && !Array.isArray(base)) {
    Object.assign(merged, base);
  }
  for (const [key, value] of Object.entries(patch)) {
    if (value === null && deleteNulls) {
      delete merged[key];
    } else {
      merged[key] = mergeConfig(merged[key], value, deleteNulls);
    }
  }
  return merged;
}

function readConfig(value, getProbeDir) {
  if (value === undefined) throw new Error("Missing Tauri configuration");
  if (value.startsWith("{")) return JSON.parse(value);
  const extension = extname(value);
  if (extension !== ".toml" && extension !== ".json5") {
    const content = readFileSync(value, "utf8");
    try {
      return JSON.parse(content);
    } catch {
      // Tauri also accepts JSON5 in files with the .json extension.
    }
  }

  // The pinned CLI exports the parsed CLI override as TAURI_CONFIG before
  // validating the merged app configuration. Use an isolated app directory
  // and an empty bundle list so the probe never runs build or bundle hooks.
  // Remove the probe when the CLI exposes a config parsing API.
  const probeDir = getProbeDir();
  writeFileSync(
    join(probeDir, "Tauri.toml"),
    'identifier = "io.delino.config-probe"\n',
  );
  const { stdout, stderr, error, status } = spawnSync(
    process.execPath,
    [
      "-e",
      `const { run } = require(process.argv[1]);
       delete process.env.TAURI_CONFIG;
       run(["bundle", "--config", process.argv[2], "--bundles"], "pnpm tauri")
         .catch(error => { if (!process.env.TAURI_CONFIG) throw error; })
         .then(() => process.stdout.write(process.env.TAURI_CONFIG));`,
      "--",
      require.resolve("@tauri-apps/cli"),
      value,
    ],
    {
      encoding: "utf8",
      env: { ...process.env, TAURI_APP_PATH: probeDir },
    },
  );
  if (error) throw error;
  if (status !== 0) {
    throw new Error(
      stderr.trim() || `Failed to read Tauri configuration ${value}`,
    );
  }
  return JSON.parse(stdout);
}

function resolveConfig(platformName) {
  let probeDir;
  const getProbeDir = () =>
    (probeDir ??= mkdtempSync(join(tmpdir(), "delidev-config-")));
  try {
    const tauriDir = fileURLToPath(new URL("./src-tauri/", import.meta.url));
    const base = ["tauri.conf.json", "tauri.conf.json5", "Tauri.toml"]
      .map((file) => join(tauriDir, file))
      .find(existsSync);
    const platform = [
      `tauri.${platformName}.conf.json`,
      `tauri.${platformName}.conf.json5`,
      `Tauri.${platformName}.toml`,
    ]
      .map((file) => join(tauriDir, file))
      .find(existsSync);

    // Tauri applies the platform patch first. It combines CLI patches
    // separately so their nulls can remove base or platform keys.
    let baseConfig = readConfig(base, getProbeDir);
    if (platform) {
      baseConfig = mergeConfig(
        baseConfig,
        readConfig(platform, getProbeDir),
        true,
      );
    }
    let overrides = {};
    let configIndex = 0;
    let debFilesCleared = false;
    for (let index = 0; index < tauriOptions.length; index++) {
      const option = tauriOptions[index];
      // The `s` flag lets an attached JSON value span lines, like the CLI.
      const config = /^(?:--config(?:=(.*))?|-[dv]*c(?:=?(.*))?)$/s.exec(
        option,
      );
      if (!config) continue;

      const value = (config[1] ?? config[2]) || tauriOptions[++index];
      const patch = readConfig(value, getProbeDir);
      const linux = patch?.bundle?.linux;
      debFilesCleared ||=
        patch?.bundle === null ||
        linux === null ||
        linux?.deb === null ||
        linux?.deb?.files === null;
      overrides = mergeConfig(overrides, patch, false);
      configIndex = index + 1;
    }
    return {
      config: mergeConfig(baseConfig, overrides, true),
      baseConfig,
      overrides,
      configIndex,
      debFilesCleared,
    };
  } finally {
    if (probeDir) rmSync(probeDir, { recursive: true, force: true });
  }
}

// Whether an option makes the stock CLI print help or the version and exit
// before it reads any configuration: the long forms, or a group of the short
// flags the build commands accept (`-d`, `-v`, `-h`, `-V`) that contains `-h`
// or `-V` (for example `-dV` or `-vh`).
function isHelpOrVersionOption(option) {
  return (
    option === "--help" ||
    option === "--version" ||
    /^-[dvhV]*[hV][dvhV]*$/.test(option)
  );
}

function resolveBundleConfig() {
  if (
    (command !== "build" && command !== "bundle") ||
    [...leadingOptions, ...tauriOptions].some(isHelpOrVersionOption) ||
    tauriOptions.includes("--no-bundle")
  ) {
    return;
  }

  const target = requestedTarget(tauriOptions);
  let platformName;
  let noticeFormats;
  if (
    process.platform === "linux" &&
    (!target || (target.includes("-linux-") && !target.includes("android")))
  ) {
    platformName = "linux";
    noticeFormats = ["deb", "rpm", "appimage"];
  } else if (
    process.platform === "darwin" &&
    (!target || target.endsWith("-apple-darwin"))
  ) {
    platformName = "macos";
    noticeFormats = ["app", "dmg"];
  } else if (
    process.platform === "win32" &&
    (!target || target.includes("-pc-windows-"))
  ) {
    platformName = "windows";
    noticeFormats = ["msi", "nsis"];
  } else {
    return;
  }

  const supportedFormats =
    platformName === "linux" ? ["deb", "rpm", "appimage"] : noticeFormats;
  const includesFormat = (formats, candidates) =>
    formats.some((format) => candidates.includes(format));
  const explicitFormats = requestedBundles(tauriOptions)?.map((format) =>
    format.toLowerCase(),
  );
  if (explicitFormats && !includesFormat(explicitFormats, supportedFormats)) {
    return;
  }

  const resolved = resolveConfig(platformName);
  const bundle = resolved.config?.bundle;
  if (!explicitFormats && command === "build" && bundle?.active !== true) {
    return;
  }
  const targets = bundle?.targets ?? "all";
  const selectedFormats =
    explicitFormats ??
    (typeof targets === "string" && targets.toLowerCase() === "all"
      ? supportedFormats
      : [targets]
          .flat()
          .filter((target) => typeof target === "string")
          .map((target) => target.toLowerCase()));
  if (!includesFormat(selectedFormats, supportedFormats)) return;
  const formats = supportedFormats.filter((format) =>
    selectedFormats.includes(format),
  );
  const embedsCef = bundle?.cef?.embed !== false;
  const stageNotices =
    embedsCef && includesFormat(selectedFormats, noticeFormats);
  return {
    ...resolved,
    platformName,
    formats,
    stageNotices,
  };
}

function shellQuote(value) {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

// Quote a path for a batch file. Windows paths cannot contain double quotes,
// and a percent sign starts a variable reference unless it is doubled.
function batchQuote(value) {
  return `"${value.replaceAll("%", "%%")}"`;
}

// Adding a nested object to a CLI patch can replace an earlier clear: a null,
// or an empty list such as `bundle.resources: []`. Clear the corresponding base
// fields explicitly in that case.
function preserveClears(base, override, additions) {
  if (typeof additions !== "object" || additions === null) return additions;
  const cleared =
    override === null || (Array.isArray(override) && override.length === 0);
  const patch = cleared
    ? Object.fromEntries(Object.keys(base ?? {}).map((key) => [key, null]))
    : Object.create(null);
  for (const [key, value] of Object.entries(additions)) {
    patch[key] = preserveClears(
      base?.[key],
      cleared ? null : override?.[key],
      value,
    );
  }
  return patch;
}

// Resolves { status, terminated }. `terminated` is false when a cancellation
// could not verify that the CLI's process group (on Windows, its process tree)
// ended, so the caller must keep the files that a surviving process may still
// use.
async function runCli(args, options) {
  // The CLI runs hooks in child shells. Own their process group so
  // terminal Ctrl-C and wrapper-only SIGTERM both reach the entire group.
  // Windows has no process groups: the child stays attached to the console
  // and an interruption ends its process tree instead (see process-group.mjs).
  const windows = process.platform === "win32";
  const { promise: cancellation, resolve: onSignal } = Promise.withResolvers();
  const signals = windows
    ? ["SIGINT", "SIGTERM", "SIGBREAK", "SIGHUP"]
    : ["SIGINT", "SIGTERM"];
  // Listen before the spawn. The CLI can run while the wrapper does not, and a
  // signal that ends the wrapper then leaves the CLI and the staging directory.
  for (const signal of signals) process.on(signal, onSignal);
  try {
    const child = spawn(
      process.execPath,
      [require.resolve("@tauri-apps/cli/tauri.js"), ...args],
      { ...options, detached: !windows },
    );
    let failure;
    child.on("error", (error) => {
      failure = error;
    });
    const closed = new Promise((resolve) => {
      child.once("close", (code, signal) => resolve({ code, signal }));
    });
    const result = await Promise.race([closed, cancellation]);
    const interrupted = typeof result === "string" ? result : undefined;
    let terminated = true;
    if (interrupted && child.pid !== undefined) {
      terminated = await stopProcessGroup(child.pid, interrupted);
    }
    if (interrupted && !terminated) {
      // Shutdown stayed unverified after the bounded phase, so the CLI may
      // never close (for example, SIGKILL could not be delivered or the
      // process sleeps uninterruptibly). Waiting for "close" would keep the
      // cancellation pending and hide the retained-directory diagnostic. Report
      // the signal status now, and stop the child handle from keeping this
      // process alive. Stdio is inherited, so no pipe holds the event loop.
      // Remove this branch only if the cancellation no longer needs to bound
      // the wait for an unverified process.
      child.unref();
      return { status: 128 + constants.signals[interrupted], terminated };
    }
    const { code, signal } = await closed;
    if (failure) throw failure;
    const stoppingSignal = interrupted ?? signal;
    return {
      status: stoppingSignal ? 128 + constants.signals[stoppingSignal] : code,
      terminated,
    };
  } finally {
    for (const signal of signals) process.off(signal, onSignal);
  }
}

async function runNoticeBuild({
  config,
  baseConfig,
  overrides,
  configIndex,
  debFilesCleared,
  platformName,
  formats,
}) {
  // Tauri reads its file mappings before Cargo downloads CEF. Stage the files
  // in a private directory after the download and before Tauri bundles the app.
  const windows = platformName === "windows";
  const resources = config?.bundle?.resources;
  if (windows && Array.isArray(resources)) {
    // The notices are mapped through the map form of bundle.resources, which
    // cannot be combined with the list form.
    if (resources.length > 0) {
      throw new Error(
        'Cannot add the CEF notices to the list form of bundle.resources; use the map form {"source": "target"}',
      );
    }
  }
  const callerResources =
    windows && !Array.isArray(resources) ? (resources ?? {}) : {};
  // Fail before the build for the sources that already exist. The notice helper
  // checks again for the files that the build or the caller's hook creates.
  assertNoNoticeConflict(callerResources, tauriSourceDir);
  // The Windows bundler resolves absolute resource paths against the drive of
  // its working directory (src-tauri), so stage below src-tauri/target, which
  // Git ignores, instead of the user's temporary directory that can be on
  // another drive.
  const stagingRoot = windows ? join(tauriSourceDir, "target") : tmpdir();
  if (windows) mkdirSync(stagingRoot, { recursive: true });
  const noticeDir = mkdtempSync(join(stagingRoot, "delidev-cef-"));
  // Keep the staging directory when a canceled CLI group or tree could not be
  // verified as ended, because a surviving hook may still read it.
  let retainNoticeDir = false;
  try {
    const build = config?.build ?? {};
    const key = Object.hasOwn(build, "before-bundle-command")
      ? "before-bundle-command"
      : "beforeBundleCommand";
    const hook = build[key];
    const helper = fileURLToPath(new URL("./cef-notices.mjs", import.meta.url));
    const custom = typeof hook === "string" ? hook : hook?.script;
    const extraEnv = {};
    let script;
    if (windows) {
      // The CLI runs hooks as `cmd /S /C <script>` and Rust escapes every
      // double quote in that script, which cmd.exe does not understand. A
      // quote-free command that names a batch launcher on PATH avoids this.
      // The launcher runs the Node helper, which then runs the caller's hook.
      // Remove this when the pinned CLI passes hooks to cmd.exe unescaped.
      const launcher = "delidev-cef-notices.cmd";
      writeFileSync(
        join(noticeDir, launcher),
        [
          "@echo off",
          `@${batchQuote(process.execPath)} ${batchQuote(helper)}`,
          "@exit /b %ERRORLEVEL%",
          "",
        ].join("\r\n"),
      );
      // Windows environment variable names are case-insensitive.
      const pathKey =
        Object.keys(process.env).find((name) => /^path$/i.test(name)) ?? "PATH";
      extraEnv[pathKey] = [noticeDir, process.env[pathKey]]
        .filter(Boolean)
        .join(delimiter);
      if (custom) extraEnv.DELIDEV_CEF_CALLER_HOOK = custom;
      extraEnv.DELIDEV_CEF_CALLER_RESOURCES = JSON.stringify(callerResources);
      script = launcher;
    } else {
      const stage = `${shellQuote(process.execPath)} ${shellQuote(helper)}`;
      script = stage;
      if (custom) {
        const hookPath = join(noticeDir, "before-bundle.sh");
        writeFileSync(
          hookPath,
          `${stage} && exec sh -c ${shellQuote(custom)}\n`,
        );
        script = `exec sh ${shellQuote(hookPath)}`;
      }
    }
    const noticeFiles = (docDir) => ({
      [`${docDir}/LICENSE.txt`]: join(noticeDir, "LICENSE.txt"),
      [`${docDir}/CREDITS.html`]: join(noticeDir, "CREDITS.html"),
    });
    const composedHook =
      hook?.cwd === undefined ? script : { script, cwd: hook.cwd };
    const additions = { build: { [key]: composedHook } };
    if (windows) {
      // MSI and NSIS install bundle.resources below the installation
      // directory. Map the staged files by their file names; a map target
      // that names a file is the destination of that file.
      additions.bundle = {
        resources: Object.fromEntries(
          Object.entries(WINDOWS_NOTICE_TARGETS).map(([file, target]) => [
            join(noticeDir, file),
            target,
          ]),
        ),
      };
    } else if (platformName === "macos") {
      // The macOS files map is relative to Contents and is only read during
      // bundling. Leave the caller's bundle.resources list or map intact.
      const macKey = Object.hasOwn(config?.bundle ?? {}, "macos")
        ? "macos"
        : "macOS";
      additions.bundle = {
        [macKey]: { files: noticeFiles("Resources/cef") },
      };
    } else {
      const linux = {};
      if (debFilesCleared && formats.includes("deb")) {
        // The clear removes the notice defaults. Restore them in the final patch.
        linux.deb = { files: noticeFiles("/usr/share/doc/delidev/cef") };
      }
      if (formats.includes("rpm")) {
        linux.rpm = {
          files: noticeFiles("/usr/share/doc/delidev/cef"),
        };
      }
      if (formats.includes("appimage")) {
        linux.appimage = {
          files: noticeFiles("usr/share/doc/delidev/cef"),
        };
      }
      if (Object.keys(linux).length > 0) additions.bundle = { linux };
    }
    const patch = preserveClears(baseConfig, overrides, additions);
    args.splice(
      commandIndex + 1 + configIndex,
      0,
      "--config",
      JSON.stringify(patch),
    );
    if (!debFilesCleared && formats.includes("deb")) {
      // Preserve the precedence of the Debian file mapping.
      const fileConfig = JSON.stringify({
        bundle: {
          linux: {
            deb: { files: noticeFiles("/usr/share/doc/delidev/cef") },
          },
        },
      });
      args.splice(commandIndex + 1, 0, "--config", fileConfig);
    }

    // A CLI subprocess lets us clean up even when Tauri exits during argument parsing.
    const options = {
      env: {
        ...process.env,
        ...extraEnv,
        DELIDEV_CEF_NOTICE_DIR: noticeDir,
      },
      stdio: "inherit",
      shell: false,
    };
    const outcome = await runCli(args, options);
    process.exitCode = outcome.status;
    if (!outcome.terminated) {
      retainNoticeDir = true;
      const unverified =
        process.platform === "win32"
          ? "process tree ended, because taskkill did not succeed"
          : "process group ended after SIGKILL";
      console.error(
        `Could not verify that the Tauri CLI ${unverified}. Kept the staging directory ${noticeDir}; remove it after the processes have ended.`,
      );
    }
  } finally {
    // Windows can keep files of a just-terminated process locked for a moment.
    if (!retainNoticeDir) {
      rmSync(noticeDir, {
        recursive: true,
        force: true,
        maxRetries: 10,
        retryDelay: 100,
      });
    }
  }
}

// Passes a configuration of the wrapper to the CLI. The first override has the
// lowest precedence, so the caller's own overrides still apply.
function addFirstOverride(word, config, resolved) {
  if (!config) return;
  const override = ["--config", JSON.stringify(config)];
  args.splice(args.indexOf(word, commandIndex) + 1, 0, ...override);
  if (resolved) resolved.configIndex += override.length;
}

// Whether the host project that a mobile init targets exists before init runs.
const mobileHostExisted =
  (command === "android" || command === "ios") &&
  mobileHostExists(
    command,
    fileURLToPath(new URL("./src-tauri/", import.meta.url)),
  );

// Whether an earlier init of this platform left its host without verified icons.
const mobileIconInstallPending =
  (command === "android" || command === "ios") &&
  isIconInstallPending(
    command,
    fileURLToPath(new URL("./src-tauri/", import.meta.url)),
  );

try {
  // The pinned CLI forwards TAURI_* to Xcode and Gradle but drops DELIDEV_*.
  // Remove these aliases when mobile builds inherit the original settings.
  if (["build", "dev", "open"].includes(mobileSubcommand())) {
    for (const key of ["DELIDEV_LOGTO_ENDPOINT", "DELIDEV_LOGTO_APP_ID"]) {
      process.env[`TAURI_${key}`] = process.env[key] ?? "";
    }
  }
  const resolved = resolveBundleConfig();
  if (["dev", "build", "bundle"].includes(command) && !isHelpRequest()) {
    addFirstOverride(
      command,
      buildByoaSidecar(requestedTarget(tauriOptions)),
      resolved,
    );
  }
  // Only these commands build an app for distribution.
  const buildCommand = mobileSubcommand() ?? command;
  if (["build", "bundle"].includes(buildCommand) && !isHelpRequest()) {
    addFirstOverride(
      buildCommand,
      buildThirdPartyLicenses(command, requestedTarget(tauriOptions)),
      resolved,
    );
  }
  if (resolved?.formats.includes("appimage")) {
    if (resolved.config.bundle.useLocalToolsDir) {
      throw new Error(
        "Cannot add the licenses of the system libraries to an AppImage with bundle.useLocalToolsDir",
      );
    }
    // The AppImage script of the pinned bundler starts this program to make the
    // image. It adds the licenses of the libraries that the script copied.
    process.env.APPIMAGETOOL = fileURLToPath(
      new URL("./appimage-licenses.mjs", import.meta.url),
    );
  }
  if (resolved?.stageNotices) {
    await runNoticeBuild(resolved);
  } else {
    if (
      isMobileInit() &&
      !isHelpRequest() &&
      shouldInstallMobileIcons(mobileHostExisted)
    ) {
      // Record the pending install before the stock CLI creates the host or a
      // refresh changes an existing one, so a failed init or icon install
      // leaves a retryable state.
      markIconInstallPending(command, tauriSourceDir);
    }
    await run(args, "pnpm tauri");
    afterTauriCommand(mobileHostExisted, mobileIconInstallPending);
  }
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
