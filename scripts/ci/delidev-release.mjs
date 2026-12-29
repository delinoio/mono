// SPDX-License-Identifier: Apache-2.0
//
// Stages, signs and publishes a DeliDev release for `.github/workflows/`.
// Usage:
//
//   VERSION=<version> node scripts/ci/delidev-release.mjs <command> <dir>...
//
//   stage <platform> <out>        collect the output of an unsigned build
//   sign-macos <in> <out>         sign and notarize the apps, build the disk
//                                 images and the update archives
//   sign-ios <in> <out>           export the signed IPA and validate it
//   sign-android <in> <out>       sign the app bundle with the upload key
//   sign-updates <macos> <windows> <linux> <out>
//                                 validate and sign the desktop packages,
//                                 write the update manifest and release assets
//   check-play                    check the access to the Google Play app
//   publish <in>                  create the GitHub Release, then upload the
//                                 update manifest
//   upload-testflight <in>        upload the IPA to App Store Connect
//   upload-play <in>              release the app bundle for internal testing
//
// `stage` runs next to the build and has no secrets. Every other command
// runs in a job that has secrets and builds nothing. The sign commands run
// before the version commit, so a broken signature or store setup leaves no
// tag. The publish and upload commands run after it and are idempotent, so a
// failed job can run again.
import { execFileSync, spawnSync } from "node:child_process";
import {
  createHash,
  createPublicKey,
  createSign,
  randomBytes,
  verify as verifySignature,
} from "node:crypto";
import {
  appendFileSync,
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { homedir, tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { isWorkspaceCli } from "./workspace-node.mjs";

export class DelidevReleaseError extends Error {}

export const PACKAGE = "@apps/delidev";
export const IDENTIFIER = "io.delino.delidev";
const PRODUCT = "DeliDev";
const MANIFEST = "manifest.json";
const MANIFEST_KEY = "delidev/manifest.json";
const LICENSE_FILES = ["LICENSE-APACHE", "NOTICE"];
// The alias of the key in the Android upload keystore.
export const ANDROID_KEY_ALIAS = "upload";

const repositoryRoot = fileURLToPath(new URL("../..", import.meta.url));
const tauriDirectory = "apps/delidev/src-tauri";

// The platforms of the unsigned builds in `ci-delidev.yml`.
export const Platform = Object.freeze({
  MacOs: "macos",
  Windows: "windows",
  Linux: "linux",
  Android: "android",
  Ios: "ios",
});

const macArchitectures = {
  arm64: { target: "aarch64-apple-darwin", updater: "darwin-aarch64" },
  x64: { target: "x86_64-apple-darwin", updater: "darwin-x86_64" },
};

// The files of the GitHub Release without the licenses and the checksums.
// `updater` is the platform key of the Tauri update manifest for a package
// that the installed app downloads.
export function releaseAssets(version) {
  const asset = (platform, suffix, updater) => ({
    name: `${PRODUCT}_${version}_${platform}-${suffix}`,
    platform,
    updater,
  });
  return [
    ...Object.entries(macArchitectures).flatMap(([arch, { updater }]) => [
      asset(Platform.MacOs, `${arch}.dmg`),
      asset(Platform.MacOs, `${arch}.app.tar.gz`, updater),
    ]),
    asset(Platform.Windows, "x64-setup.exe", "windows-x86_64"),
    asset(Platform.Linux, "x64.AppImage", "linux-x86_64"),
    asset(Platform.Linux, "x64.deb"),
    asset(Platform.Linux, "x64.rpm"),
  ];
}

const macAsset = (version, arch, extension) =>
  `${PRODUCT}_${version}_macos-${arch}.${extension}`;

export function releaseTag(version) {
  return `${PACKAGE}@${version}`;
}

function fail(message) {
  throw new DelidevReleaseError(message);
}

// Returns the standard output. The arguments never appear in an error message,
// because some of them are secrets.
export function run(file, args, options) {
  try {
    return String(
      execFileSync(file, args, {
        stdio: ["ignore", "pipe", "inherit"],
        maxBuffer: 64 * 1024 * 1024,
        ...options,
      }) ?? "",
    ).trim();
  } catch (error) {
    return fail(
      `${basename(file)} ${error.code ?? `exited with status ${error.status}`}`,
    );
  }
}

export function requireVersion(env) {
  const version = env.VERSION ?? "";
  if (!/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.test(version))
    fail(`VERSION must be MAJOR.MINOR.PATCH, not ${version || "<empty>"}`);
  return version;
}

export function requireSecrets(env, ...names) {
  const missing = names.filter((name) => !env[name]);
  if (missing.length > 0) fail(`${missing.join(", ")} must be set`);
  return names.map((name) => env[name]);
}

function summarize(env, ...lines) {
  if (env.GITHUB_STEP_SUMMARY)
    appendFileSync(env.GITHUB_STEP_SUMMARY, `${lines.join("\n")}\n`);
}

function requireFile(directory, name) {
  const file = join(directory, name);
  if (!existsSync(file)) fail(`the build artifact has no file ${name}`);
  return file;
}

// The single file with the extension in a bundle directory. An old file of
// another version would otherwise reach the release.
function onlyFile(directory, extension) {
  const files = existsSync(directory)
    ? readdirSync(directory).filter((name) => name.endsWith(extension))
    : [];
  if (files.length !== 1)
    fail(
      `expected one ${extension} file in ${directory}, found ${files.length}`,
    );
  return join(directory, files[0]);
}

// Runs `task` with a private directory for key files and always removes it.
export async function withWorkDirectory(env, task) {
  const work = mkdtempSync(join(env.RUNNER_TEMP ?? tmpdir(), "delidev-"));
  try {
    return await task(work);
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

const secretFile = { mode: 0o600 };

// --- Builds ----------------------------------------------------------------

// A tar file keeps the symbolic links and the modes of an app bundle, which an
// Actions artifact loses. `COPYFILE_DISABLE` keeps `._*` files out.
function pack(archive, parent, name) {
  run("tar", ["-cf", archive, "-C", parent, name], {
    env: { ...process.env, COPYFILE_DISABLE: "1" },
  });
}

const macArtifact = (arch) => `${PRODUCT}-${arch}.app.tar`;
const iosArtifact = `${PRODUCT}.xcarchive.tar`;
const androidArtifact = `${PRODUCT}.aab`;
const archiveName = "delidev_iOS.xcarchive";

export function stage(platform, out, { env, root }) {
  // A release build has written the planned version to this manifest.
  const { version } = JSON.parse(
    readFileSync(join(root, "apps/delidev/package.json"), "utf8"),
  );
  const target = resolve(root, env.CARGO_TARGET_DIR ?? "target");
  const generated = join(root, tauriDirectory, "gen");
  mkdirSync(out, { recursive: true });
  const copy = (directory, extension, name) =>
    copyFileSync(
      onlyFile(join(target, "release/bundle", directory), extension),
      join(out, `${PRODUCT}_${version}_${name}`),
    );
  switch (platform) {
    case Platform.MacOs:
      for (const [arch, { target: triple }] of Object.entries(macArchitectures))
        pack(
          join(out, macArtifact(arch)),
          join(target, triple, "release/bundle/macos"),
          `${PRODUCT}.app`,
        );
      break;
    case Platform.Windows:
      copy("nsis", "-setup.exe", "windows-x64-setup.exe");
      break;
    case Platform.Linux:
      copy("appimage", ".AppImage", "linux-x64.AppImage");
      copy("deb", ".deb", "linux-x64.deb");
      copy("rpm", ".rpm", "linux-x64.rpm");
      break;
    case Platform.Android:
      copyFileSync(
        onlyFile(
          join(generated, "android/app/build/outputs/bundle/universalRelease"),
          ".aab",
        ),
        join(out, androidArtifact),
      );
      break;
    case Platform.Ios:
      pack(join(out, iosArtifact), join(generated, "apple/build"), archiveName);
      break;
    default:
      fail(`unknown platform ${platform}`);
  }
}

// --- Apple signing ---------------------------------------------------------

// Imports a certificate into a temporary keychain and passes the name of its
// identity to `task`. `codesign` and `xcodebuild` find an identity only in a
// keychain of the search list, so the keychain is first in it during the task.
export async function withIdentity(
  { certificate, password, kind, work },
  task,
) {
  const keychain = join(work, "release.keychain-db");
  const keychainPassword = randomBytes(32).toString("hex");
  const searchList = run("security", ["list-keychains", "-d", "user"])
    .split("\n")
    .map((line) => line.trim().replace(/^"|"$/g, ""))
    .filter(Boolean);
  run("security", ["create-keychain", "-p", keychainPassword, keychain]);
  try {
    run("security", ["set-keychain-settings", "-lut", "21600", keychain]);
    run("security", ["unlock-keychain", "-p", keychainPassword, keychain]);
    const file = join(work, "certificate.p12");
    writeFileSync(file, Buffer.from(certificate, "base64"), secretFile);
    // prettier-ignore
    run("security", ["import", file, "-k", keychain, "-P", password, "-T", "/usr/bin/codesign"]);
    rmSync(file);
    // prettier-ignore
    run("security", ["set-key-partition-list", "-S", "apple-tool:,apple:,codesign:", "-s", "-k", keychainPassword, keychain]);
    // prettier-ignore
    run("security", ["list-keychains", "-d", "user", "-s", keychain, ...searchList]);
    const identities = [
      ...run("security", [
        "find-identity",
        "-v",
        "-p",
        "codesigning",
        keychain,
      ]).matchAll(/"([^"]+)"/g),
    ]
      .map(([, name]) => name)
      .filter((name) => name.startsWith(`${kind}: `));
    if (identities.length !== 1)
      fail(
        `the certificate must hold one ${kind} identity, found ${identities.length}`,
      );
    return await task({ identity: identities[0], keychain });
  } finally {
    run("security", ["list-keychains", "-d", "user", "-s", ...searchList]);
    run("security", ["delete-keychain", keychain]);
  }
}

// Signs the code inside an app bundle before the code that contains it.
export function signApp(app, { identity, keychain, entitlements, runner }) {
  const contents = join(app, "Contents");
  const sign = (path, ...options) =>
    runner(
      "codesign",
      [
        "--force",
        "--sign",
        identity,
        ...(keychain ? ["--keychain", keychain] : []),
        "--options",
        "runtime",
        ...(identity === "-" ? [] : ["--timestamp"]),
        ...options,
        path,
      ],
      { stdio: "inherit" },
    );
  const list = (directory) =>
    existsSync(directory) ? readdirSync(directory).sort() : [];
  const frameworks = join(contents, "Frameworks");
  const helpers = [];
  for (const name of list(frameworks)) {
    const path = join(frameworks, name);
    if (name.endsWith(".framework")) {
      for (const library of list(join(path, "Libraries")))
        if (library.endsWith(".dylib")) sign(join(path, "Libraries", library));
      sign(path);
    } else if (name.endsWith(".app")) helpers.push(path);
    else fail(`unexpected file ${name} in the Frameworks directory`);
  }
  // The JavaScript engine of the helper processes writes machine code.
  for (const helper of helpers) sign(helper, "--entitlements", entitlements);
  for (const name of list(join(contents, "MacOS")))
    if (name !== "delidev")
      sign(
        join(contents, "MacOS", name),
        "--identifier",
        `${IDENTIFIER}.${name}`,
      );
  sign(app);
  // prettier-ignore
  runner("codesign", ["--verify", "--deep", "--strict", "--verbose=2", app], { stdio: "inherit" });
}

export function notarize(file, credentials) {
  const options = [
    "--key",
    credentials.keyFile,
    "--key-id",
    credentials.keyId,
    "--issuer",
    credentials.issuer,
  ];
  // A rejected submission also has a non-zero exit status.
  const { stdout } = spawnSync(
    "xcrun",
    // prettier-ignore
    ["notarytool", "submit", file, ...options, "--wait", "--timeout", "45m", "--output-format", "json"],
    { encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] },
  );
  let submission = {};
  try {
    submission = JSON.parse(stdout);
  } catch {
    // The status check below reports the missing result.
  }
  if (submission.status === "Accepted") return submission.id;
  if (submission.id)
    spawnSync("xcrun", ["notarytool", "log", submission.id, ...options], {
      stdio: ["ignore", "inherit", "inherit"],
    });
  return fail(
    `the notarization of ${basename(file)} ended with status ${submission.status ?? "unknown"}`,
  );
}

const helperEntitlements = join(
  repositoryRoot,
  tauriDirectory,
  "entitlements/helper.plist",
);

export async function signMacOs(input, out, { env }) {
  const version = requireVersion(env);
  const [certificate, password, key, keyId, issuer] = requireSecrets(
    env,
    "APPLE_DEVELOPER_ID_CERTIFICATE_P12",
    "APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD",
    "APPLE_NOTARY_API_KEY",
    "APPLE_NOTARY_API_KEY_ID",
    "APPLE_NOTARY_API_ISSUER_ID",
  );
  mkdirSync(out, { recursive: true });
  await withWorkDirectory(env, (work) =>
    withIdentity(
      { certificate, password, kind: "Developer ID Application", work },
      ({ identity, keychain }) => {
        const keyFile = join(work, "notary-key.p8");
        writeFileSync(keyFile, `${key}\n`, secretFile);
        const credentials = { keyFile, keyId, issuer };
        summarize(env, "## macOS signing", `Identity: \`${identity}\``);
        for (const arch of Object.keys(macArchitectures)) {
          const directory = join(work, arch);
          mkdirSync(directory);
          run("tar", [
            "-xf",
            requireFile(input, macArtifact(arch)),
            "-C",
            directory,
          ]);
          const app = join(directory, `${PRODUCT}.app`);
          signApp(app, {
            identity,
            keychain,
            entitlements: helperEntitlements,
            runner: run,
          });
          const zip = join(work, `${arch}.zip`);
          run("ditto", ["-c", "-k", "--keepParent", app, zip]);
          const appSubmission = notarize(zip, credentials);
          rmSync(zip);
          run("xcrun", ["stapler", "staple", app], { stdio: "inherit" });
          run("spctl", ["--assess", "--type", "execute", "--verbose=2", app]);
          run(
            "tar",
            [
              "-czf",
              join(out, macAsset(version, arch, "app.tar.gz")),
              "-C",
              directory,
              `${PRODUCT}.app`,
            ],
            { env: { ...process.env, COPYFILE_DISABLE: "1" } },
          );
          // The user drags the app to the link in the disk image.
          symlinkSync("/Applications", join(directory, "Applications"));
          const image = join(out, macAsset(version, arch, "dmg"));
          // prettier-ignore
          run("hdiutil", ["create", "-volname", PRODUCT, "-srcfolder", directory, "-fs", "HFS+", "-format", "UDZO", image], { stdio: "inherit" });
          // prettier-ignore
          run("codesign", ["--sign", identity, "--keychain", keychain, "--timestamp", image]);
          const imageSubmission = notarize(image, credentials);
          run("xcrun", ["stapler", "staple", image], { stdio: "inherit" });
          rmSync(directory, { recursive: true });
          summarize(
            env,
            `- ${arch}: app \`${appSubmission}\` and disk image \`${imageSubmission}\` accepted`,
          );
        }
      },
    ),
  );
}

function allowsGroup(entitlements, group) {
  const groups = entitlements["com.apple.security.application-groups"];
  return Array.isArray(groups) && groups.includes(group);
}

// Checks that a decoded profile can sign this app for App Store Connect, and
// returns the values that the export needs.
export function readProfile(
  profile,
  now = Date.now(),
  identifier = IDENTIFIER,
  group,
) {
  const [team] = profile.TeamIdentifier ?? [];
  if (!team || !profile.UUID) fail("the provisioning profile is not valid");
  const application = profile.Entitlements?.["application-identifier"];
  if (application !== `${team}.${identifier}`)
    fail(`the provisioning profile is for ${application}, not ${identifier}`);
  if (group && !allowsGroup(profile.Entitlements, group))
    fail(`the provisioning profile for ${identifier} does not allow ${group}`);
  if (profile.ProvisionedDevices || profile.ProvisionsAllDevices)
    fail("the provisioning profile must be an App Store Connect profile");
  if (!(Date.parse(profile.ExpirationDate) > now))
    fail(`the provisioning profile expired on ${profile.ExpirationDate}`);
  return { team, uuid: profile.UUID };
}

// `xcodebuild` reads property lists, and `plutil` converts JSON to one.
function writePlist(file, value) {
  writeFileSync(file, JSON.stringify(value));
  run("plutil", ["-convert", "xml1", file]);
}

// Writes the App Store Connect API key where `altool` looks for it.
function appStoreConnect(env, work) {
  const [key, keyId, issuer] = requireSecrets(
    env,
    "APPLE_NOTARY_API_KEY",
    "APPLE_NOTARY_API_KEY_ID",
    "APPLE_NOTARY_API_ISSUER_ID",
  );
  const directory = join(work, "private_keys");
  mkdirSync(directory);
  writeFileSync(join(directory, `AuthKey_${keyId}.p8`), `${key}\n`, secretFile);
  return (args) =>
    spawnSync(
      "xcrun",
      ["altool", ...args, "--apiKey", keyId, "--apiIssuer", issuer],
      {
        encoding: "utf8",
        env: { ...process.env, API_PRIVATE_KEYS_DIR: directory },
      },
    );
}

export async function signIos(
  input,
  out,
  {
    env,
    product = PRODUCT,
    identifier = IDENTIFIER,
    archive = archiveName,
    checkArchive,
    extension,
  },
) {
  const version = requireVersion(env);
  const [certificate, password, profileText] = requireSecrets(
    env,
    "APPLE_DISTRIBUTION_CERTIFICATE_P12",
    "APPLE_DISTRIBUTION_CERTIFICATE_PASSWORD",
    "APPLE_APP_STORE_PROVISIONING_PROFILE",
  );
  mkdirSync(out, { recursive: true });
  await withWorkDirectory(env, (work) => {
    const unpacked = join(work, "unsigned");
    mkdirSync(unpacked);
    run("tar", [
      "-xf",
      requireFile(input, `${product}.xcarchive.tar`),
      "-C",
      unpacked,
    ]);
    const archivePath = join(unpacked, archive);
    checkArchive?.(archivePath, version);
    return withIdentity(
      { certificate, password, kind: "Apple Distribution", work },
      ({ identity }) => {
        const altool = appStoreConnect(env, work);
        const installed = join(
          homedir(),
          "Library/Developer/Xcode/UserData/Provisioning Profiles",
        );
        mkdirSync(installed, { recursive: true });
        const installedFiles = [];
        const provisioningProfiles = {};
        const install = (bundleId, text, bundle) => {
          const profileFile = join(work, `${bundleId}.mobileprovision`);
          writeFileSync(profileFile, Buffer.from(text, "base64"));
          const decoded = join(work, `${bundleId}.plist`);
          run("security", ["cms", "-D", "-i", profileFile, "-o", decoded]);
          // JSON has no type for the certificates and the dates of a profile.
          const value = (path) => {
            const result = spawnSync(
              "plutil",
              ["-extract", path, "raw", "-o", "-", decoded],
              { encoding: "utf8" },
            );
            return result.status === 0 ? result.stdout.trim() : undefined;
          };
          const profile = readProfile(
            {
              UUID: value("UUID"),
              TeamIdentifier: [value("TeamIdentifier.0")],
              Entitlements: extension
                ? JSON.parse(
                    run("plutil", [
                      "-extract",
                      "Entitlements",
                      "json",
                      "-o",
                      "-",
                      decoded,
                    ]),
                  )
                : {
                    "application-identifier": value(
                      "Entitlements.application-identifier",
                    ),
                  },
              ProvisionedDevices: value("ProvisionedDevices"),
              ProvisionsAllDevices: value("ProvisionsAllDevices"),
              ExpirationDate: value("ExpirationDate"),
            },
            Date.now(),
            bundleId,
            extension?.group,
          );
          const installedProfile = join(
            installed,
            `${profile.uuid}.mobileprovision`,
          );
          copyFileSync(profileFile, installedProfile);
          installedFiles.push(installedProfile);
          provisioningProfiles[bundleId] = profile.uuid;
          if (extension) {
            const entitlements = join(work, `${bundleId}.entitlements`);
            writePlist(entitlements, {
              "application-identifier": `${profile.team}.${bundleId}`,
              "com.apple.developer.team-identifier": profile.team,
              "com.apple.security.application-groups": [extension.group],
            });
            copyFileSync(profileFile, join(bundle, "embedded.mobileprovision"));
            run("codesign", [
              "--force",
              "--sign",
              identity,
              "--entitlements",
              entitlements,
              bundle,
            ]);
          }
          return profile.team;
        };
        try {
          const app = join(
            archivePath,
            "Products/Applications",
            `${product}.app`,
          );
          const extensionTeam =
            extension &&
            install(
              extension.identifier,
              requireSecrets(env, extension.profileSecret)[0],
              join(app, "PlugIns", `${extension.product}.appex`),
            );
          const teamID = install(identifier, profileText, app);
          if (extension && teamID !== extensionTeam)
            fail("the app and extension require the same team");
          const options = join(work, "ExportOptions.plist");
          writePlist(options, {
            method: "app-store-connect",
            destination: "export",
            signingStyle: "manual",
            signingCertificate: identity,
            teamID,
            provisioningProfiles,
            // The version of the app is the version of the release.
            manageAppVersionAndBuildNumber: false,
          });
          const exported = join(work, "export");
          // prettier-ignore
          run("xcodebuild", ["-exportArchive", "-archivePath", archivePath, "-exportPath", exported, "-exportOptionsPlist", options], { stdio: ["ignore", "inherit", "inherit"] });
          const ipa = join(out, `${product}.ipa`);
          copyFileSync(onlyFile(exported, ".ipa"), ipa);
          if (extension) {
            const signed = join(work, "signed");
            run("ditto", ["-x", "-k", ipa, signed]);
            const host = join(signed, "Payload", `${product}.app`);
            for (const bundle of [
              host,
              join(host, "PlugIns", `${extension.product}.appex`),
            ]) {
              const file = join(work, "signed.plist");
              writeFileSync(
                file,
                run("codesign", ["-d", "--entitlements", "-", "--xml", bundle]),
              );
              const entitlements = JSON.parse(
                run("plutil", ["-convert", "json", "-o", "-", file]),
              );
              if (!allowsGroup(entitlements, extension.group))
                fail(`missing app group in signed ${basename(bundle)}`);
            }
          }
          const validation = altool(["--validate-app", "-f", ipa, "-t", "ios"]);
          if (validation.status !== 0)
            fail(
              `App Store Connect rejected the app:\n${validation.stdout}${validation.stderr}`,
            );
          summarize(env, "## iOS signing", `Identity: \`${identity}\``);
        } finally {
          for (const file of installedFiles) rmSync(file, { force: true });
        }
      },
    );
  });
}

// Whether a failed upload means that App Store Connect already has the build
// of this version, for example after a retry.
export function hasUploadedBuild(output, version) {
  const previous =
    /previously uploaded version:\s*[^0-9]{0,3}([0-9.]*[0-9])/i.exec(output);
  return previous
    ? previous[1] === version
    : /redundant binary upload/i.test(output);
}

export async function uploadTestFlight(input, { env, product = PRODUCT }) {
  const version = requireVersion(env);
  const ipa = requireFile(input, `${product}.ipa`);
  await withWorkDirectory(env, (work) => {
    const upload = appStoreConnect(
      env,
      work,
    )(["--upload-app", "-f", ipa, "-t", "ios"]);
    const output = `${upload.stdout}${upload.stderr}`;
    console.log(output);
    const exists = upload.status !== 0 && hasUploadedBuild(output, version);
    if (upload.status !== 0 && !exists)
      fail("App Store Connect did not accept the upload");
    summarize(
      env,
      "## TestFlight",
      exists
        ? `App Store Connect already has build ${version}.`
        : `Uploaded build ${version}. App Store Connect processes it before testers can install it.`,
    );
  });
}

// --- Android ---------------------------------------------------------------

export async function signAndroid(input, out, { env, product = PRODUCT }) {
  requireVersion(env);
  const [keystore] = requireSecrets(
    env,
    "ANDROID_UPLOAD_KEYSTORE",
    "ANDROID_UPLOAD_KEYSTORE_PASSWORD",
  );
  mkdirSync(out, { recursive: true });
  const artifact = `${product}.aab`;
  const bundle = join(out, artifact);
  copyFileSync(requireFile(input, artifact), bundle);
  await withWorkDirectory(env, (work) => {
    const file = join(work, "upload.keystore");
    writeFileSync(file, Buffer.from(keystore, "base64"), secretFile);
    // A PKCS #12 keystore has one password for the store and its keys.
    // prettier-ignore
    run("jarsigner", ["-keystore", file, "-storepass:env", "ANDROID_UPLOAD_KEYSTORE_PASSWORD", "-sigalg", "SHA256withRSA", "-digestalg", "SHA-256", bundle, ANDROID_KEY_ALIAS], { env: { ...process.env, ...env } });
    if (!/^jar verified\.$/m.test(run("jarsigner", ["-verify", bundle])))
      fail("the signature of the app bundle is not valid");
  });
}

const playScope = "https://www.googleapis.com/auth/androidpublisher";
const playHost = "https://androidpublisher.googleapis.com";
// Google documents `qa` as the identifier of the internal testing track. The
// API can also list it as `internal`.
const internalTracks = ["qa", "internal"];

export function androidVersionCode(version) {
  // The rule of the Tauri CLI, which writes the code to the app bundle.
  const [major, minor, patch] = version.split(".").map(Number);
  return major * 1_000_000 + minor * 1_000 + patch;
}

// A minimal client for the edits of one app. An edit changes nothing until
// its commit.
export async function playClient(
  key,
  fetcher = fetch,
  identifier = IDENTIFIER,
) {
  let account;
  try {
    account = JSON.parse(key);
  } catch {
    // The error must not show the key.
  }
  if (!account?.client_email || !account.private_key || !account.token_uri)
    fail("GOOGLE_PLAY_SERVICE_ACCOUNT_KEY is not a service account key");
  const encode = (value) =>
    Buffer.from(JSON.stringify(value)).toString("base64url");
  const now = Math.floor(Date.now() / 1000);
  const claims = `${encode({ alg: "RS256", typ: "JWT" })}.${encode({
    iss: account.client_email,
    scope: playScope,
    aud: account.token_uri,
    iat: now,
    exp: now + 3600,
  })}`;
  const signature = createSign("RSA-SHA256")
    .update(claims)
    .sign(account.private_key, "base64url");
  const request = async (url, options) => {
    const response = await fetcher(url, {
      signal: AbortSignal.timeout(10 * 60_000),
      ...options,
    });
    const text = await response.text();
    if (!response.ok) {
      let message = text;
      try {
        const { error, error_description: description } = JSON.parse(text);
        message = error?.message ?? description ?? text;
      } catch {
        // Not a JSON error: report the text.
      }
      fail(`Google answered ${response.status}: ${message.slice(0, 1000)}`);
    }
    return text ? JSON.parse(text) : {};
  };
  const { access_token: token } = await request(account.token_uri, {
    method: "POST",
    body: new URLSearchParams({
      grant_type: "urn:ietf:params:oauth:grant-type:jwt-bearer",
      assertion: `${claims}.${signature}`,
    }),
  });
  const app = `androidpublisher/v3/applications/${identifier}/edits`;
  const call = (
    method,
    path,
    body,
    { type = "application/json", upload } = {},
  ) =>
    request(
      `${playHost}/${upload ? "upload/" : ""}${app}${path}${upload ? "?uploadType=media" : ""}`,
      {
        method,
        headers: {
          authorization: `Bearer ${token}`,
          ...(body === undefined ? {} : { "content-type": type }),
        },
        body: body === undefined || upload ? body : JSON.stringify(body),
      },
    );
  return {
    async withEdit(task) {
      const { id } = await call("POST", "", {});
      let committed = false;
      try {
        return await task({
          call: (method, path, ...rest) =>
            call(method, `/${id}${path}`, ...rest),
          commit: async () => {
            await call("POST", `/${id}:commit`);
            committed = true;
          },
        });
      } finally {
        if (!committed) await call("DELETE", `/${id}`).catch(() => {});
      }
    },
  };
}

// Proves before the version commit that the app exists in Google Play and
// that the service account can change it.
export async function checkPlay({ env, fetcher, identifier }) {
  const [key] = requireSecrets(env, "GOOGLE_PLAY_SERVICE_ACCOUNT_KEY");
  const client = await playClient(key, fetcher, identifier);
  await client.withEdit((edit) => internalTrack(edit));
}

async function internalTrack(edit) {
  const { tracks = [] } = await edit.call("GET", "/tracks");
  const track = tracks.find((t) => internalTracks.includes(t.track));
  if (!track) fail("the Google Play app has no internal testing track");
  return track;
}

export async function uploadPlay(
  input,
  { env, fetcher, identifier, product = PRODUCT },
) {
  const version = requireVersion(env);
  const [key] = requireSecrets(env, "GOOGLE_PLAY_SERVICE_ACCOUNT_KEY");
  const bundle = readFileSync(requireFile(input, `${product}.aab`));
  const code = androidVersionCode(version);
  const client = await playClient(key, fetcher, identifier);
  const result = await client.withEdit(async (edit) => {
    const track = await internalTrack(edit);
    const released = (track.releases ?? []).some((release) =>
      release.versionCodes?.map(Number).includes(code),
    );
    if (released) return "Google Play already has this version.";
    const { bundles = [] } = await edit.call("GET", "/bundles");
    if (!bundles.some((b) => b.versionCode === code)) {
      const uploaded = await edit.call("POST", "/bundles", bundle, {
        type: "application/octet-stream",
        upload: true,
      });
      if (uploaded.versionCode !== code)
        fail(
          `the app bundle has version code ${uploaded.versionCode}, not ${code}`,
        );
    }
    const release = (status) =>
      edit.call("PUT", `/tracks/${track.track}`, {
        track: track.track,
        releases: [{ name: version, versionCodes: [String(code)], status }],
      });
    await release("completed");
    try {
      await edit.commit();
      return "Testers can install this version.";
    } catch (error) {
      // Google Play accepts only draft releases until the maintainer completes
      // the setup of a new app.
      if (!/draft/i.test(error.message)) throw error;
      await release("draft");
      await edit.commit();
      console.log(
        "::warning::Google Play accepted only a draft release. Complete the app setup and roll out the release in the Google Play Console.",
      );
      return "This version is a draft. Roll it out in the Google Play Console.";
    }
  });
  summarize(env, "## Google Play", `${version} (${code}): ${result}`);
}

// --- Updates and the GitHub Release ----------------------------------------

export function readPublicKey(root) {
  const config = JSON.parse(
    readFileSync(join(root, tauriDirectory, "tauri.conf.json"), "utf8"),
  );
  const { pubkey, endpoints } = config.plugins.updater;
  if (!pubkey)
    fail(
      `plugins.updater.pubkey in ${tauriDirectory}/tauri.conf.json is empty`,
    );
  return { pubkey, endpoint: endpoints[0] };
}

const lines = (text) => text.split("\n");

// Checks a signature of `tauri signer sign` as the updater of the app does:
// a minisign signature of the BLAKE2b hash, with a trusted comment that names
// the version. A key that does not match the app would stop all updates.
export function verifyUpdate(data, signatureText, publicKeyText, version) {
  const decode = (text) => Buffer.from(text, "base64").toString("utf8");
  const key = Buffer.from(lines(decode(publicKeyText))[1] ?? "", "base64");
  const [, signatureLine = "", comment = "", globalLine = ""] = lines(
    decode(signatureText),
  );
  const signature = Buffer.from(signatureLine, "base64");
  const trusted = comment.replace(/^trusted comment: /, "");
  if (key.length !== 42 || signature.length !== 74) return false;
  // The key identifier is between the algorithm and the key.
  if (!key.subarray(2, 10).equals(signature.subarray(2, 10))) return false;
  const publicKey = createPublicKey({
    key: Buffer.concat([
      Buffer.from("302a300506032b6570032100", "hex"),
      key.subarray(10),
    ]),
    format: "der",
    type: "spki",
  });
  const hash = createHash("blake2b512").update(data).digest();
  return (
    verifySignature(null, hash, publicKey, signature.subarray(10)) &&
    verifySignature(
      null,
      Buffer.concat([signature.subarray(10), Buffer.from(trusted)]),
      publicKey,
      Buffer.from(globalLine, "base64"),
    ) &&
    trusted.split("\t").includes(`version:${version}`)
  );
}

export function updateManifest(version, repository, signatures, date) {
  const base = `https://github.com/${repository}/releases/download/${releaseTag(version).replaceAll("@", "%40")}`;
  return {
    version,
    pub_date: date,
    platforms: Object.fromEntries(
      releaseAssets(version)
        .filter(({ updater }) => updater)
        .map(({ name, updater }) => [
          updater,
          { url: `${base}/${name}`, signature: signatures[name] },
        ]),
    ),
  };
}

const digest = (file) =>
  createHash("sha256").update(readFileSync(file)).digest("hex");

function validateUpdateArtifact(platform, directory, expected) {
  if (!lstatSync(directory, { throwIfNoEntry: false })?.isDirectory())
    fail(`${platform} artifact must be a directory`);
  const entries = readdirSync(directory);
  const unexpected = entries.filter((name) => !expected.includes(name));
  if (unexpected.length > 0)
    fail(
      `${platform} artifact has unexpected entries: ${JSON.stringify(unexpected)}`,
    );
  for (const name of expected) {
    if (!entries.includes(name))
      fail(`${platform} artifact is missing ${name}`);
    const entry = lstatSync(join(directory, name));
    if (!entry.isFile() || entry.nlink !== 1)
      fail(
        `${platform} artifact entry ${name} must be a regular file with no links`,
      );
  }
}

export function signUpdates(
  macos,
  windows,
  linux,
  out,
  { env, root, runner = run },
) {
  const version = requireVersion(env);
  const inputs = {
    [Platform.MacOs]: macos,
    [Platform.Windows]: windows,
    [Platform.Linux]: linux,
  };
  const files = releaseAssets(version);
  for (const [platform, directory] of Object.entries(inputs))
    validateUpdateArtifact(
      platform,
      directory,
      files
        .filter((asset) => asset.platform === platform)
        .map(({ name }) => name),
    );

  const { pubkey } = readPublicKey(root);
  const [key, password, repository] = requireSecrets(
    env,
    "DELIDEV_UPDATE_SIGNING_KEY",
    "DELIDEV_UPDATE_SIGNING_KEY_PASSWORD",
    "REPOSITORY",
  );
  const assets = join(out, "assets");
  mkdirSync(assets, { recursive: true });
  const signatures = {};
  for (const { name, platform, updater } of files) {
    const file = join(assets, name);
    copyFileSync(join(inputs[platform], name), file);
    if (!updater) continue;
    // prettier-ignore
    runner("pnpm", ["--filter", PACKAGE, "exec", "tauri", "signer", "sign", "--app-version", version, file], {
      cwd: root,
      env: {
        ...process.env,
        TAURI_SIGNING_PRIVATE_KEY: key,
        TAURI_SIGNING_PRIVATE_KEY_PASSWORD: password,
      },
    });
    signatures[name] = readFileSync(`${file}.sig`, "utf8").trim();
    rmSync(`${file}.sig`);
    if (!verifyUpdate(readFileSync(file), signatures[name], pubkey, version))
      fail(
        `the public key of the app does not accept the signature of ${name}`,
      );
  }
  for (const name of LICENSE_FILES)
    copyFileSync(join(root, name), join(assets, name));
  writeFileSync(
    join(assets, "SHA256SUMS"),
    readdirSync(assets)
      .sort()
      .map((name) => `${digest(join(assets, name))}  ${name}\n`)
      .join(""),
  );
  writeFileSync(
    join(out, MANIFEST),
    `${JSON.stringify(
      updateManifest(version, repository, signatures, new Date().toISOString()),
      null,
      2,
    )}\n`,
  );
}

function compareVersions(a, b) {
  const [left, right] = [a, b].map((v) => v.split(".").map(Number));
  return left[0] - right[0] || left[1] - right[1] || left[2] - right[2];
}

// The releases bucket through the S3 API of R2. The credentials reach curl
// through its standard input, so they are not in the process arguments.
function releasesBucket(env) {
  const [account, id, secret, bucket] = requireSecrets(
    env,
    "RELEASES_R2_ACCOUNT_ID",
    "RELEASES_R2_ACCESS_KEY_ID",
    "RELEASES_R2_SECRET_ACCESS_KEY",
    "RELEASES_R2_BUCKET",
  );
  const config = `user = "${id}:${secret}"\naws-sigv4 = "aws:amz:auto:s3"\n`;
  const url = `https://${account}.r2.cloudflarestorage.com/${bucket}/${MANIFEST_KEY}`;
  const curl = (runner, ...args) =>
    // prettier-ignore
    runner("curl", ["--config", "-", "-sS", "--retry", "3", "-w", "%{http_code}", ...args, url], {
      input: config,
      stdio: ["pipe", "pipe", "inherit"],
    });
  return {
    get(runner, file) {
      const status = curl(runner, "-o", file);
      if (status !== "200" && status !== "404")
        fail(`reading the update manifest returned HTTP ${status}`);
      return status === "200" ? readFileSync(file, "utf8") : undefined;
    },
    put(runner, file) {
      // prettier-ignore
      const status = curl(runner, "-o", "/dev/null", "-X", "PUT", "-H", "Content-Type: application/json", "-H", "Cache-Control: no-cache", "--data-binary", `@${file}`);
      if (!/^2\d\d$/.test(status))
        fail(`uploading the update manifest returned HTTP ${status}`);
    },
  };
}

// The tag must be the annotated tag of this deployment: its commit has the
// deployed revision as the only parent.
function checkTag(gh, repository, tag, sha) {
  const api = (path) =>
    JSON.parse(gh(["api", `repos/${repository}/git/${path}`]));
  const reference = api(`ref/tags/${tag}`);
  if (reference.object.type !== "tag") fail(`${tag} is not an annotated tag`);
  const { object } = api(`tags/${reference.object.sha}`);
  const parents = api(`commits/${object.sha}`).parents.map((p) => p.sha);
  if (parents.length !== 1 || parents[0] !== sha)
    fail(`${tag} is not the release of ${sha}`);
}

export async function publish(input, { env, runner = run }) {
  const version = requireVersion(env);
  const [repository, sha] = requireSecrets(
    env,
    "REPOSITORY",
    "SHA",
    "GH_TOKEN",
  );
  const tag = releaseTag(version);
  const gh = (args) => runner("gh", args, { env: { ...process.env, ...env } });
  const bucket = releasesBucket(env);
  const assets = join(input, "assets");
  const names = [
    ...releaseAssets(version).map(({ name }) => name),
    ...LICENSE_FILES,
    "SHA256SUMS",
  ];
  for (const name of names) requireFile(assets, name);
  const manifestFile = requireFile(input, MANIFEST);
  checkTag(gh, repository, tag, sha);

  const list = JSON.parse(
    gh([
      "api",
      `repos/${repository}/releases?per_page=100`,
      "--paginate",
      "--slurp",
    ]),
  ).flat();
  const release = list.find((r) => r.tag_name === tag);
  const upload = [];
  for (const name of names) {
    const file = join(assets, name);
    const existing = release?.assets.find((a) => a.name === name);
    if (!existing || existing.state !== "uploaded") upload.push(file);
    // An installed app checks the signature of the published bytes.
    else if (existing.digest !== `sha256:${digest(file)}`)
      fail(`the GitHub Release ${tag} already has another file ${name}`);
  }
  const options = ["--repo", repository];
  if (!release) {
    const notes = `See the [changelog](https://github.com/${repository}/blob/${tag.replaceAll("@", "%40")}/apps/delidev/CHANGELOG.md).

The Windows installer has no code signature yet, so Microsoft Defender SmartScreen can show a warning. Compare the SHA-256 checksum of the installer with \`SHA256SUMS\` before you run it.

The macOS app, the Windows app and the AppImage update themselves. The Debian and RPM packages do not.`;
    // prettier-ignore
    gh(["release", "create", tag, ...upload, ...options, "--verify-tag", "--latest=false", "--title", `${PRODUCT} ${version}`, "--notes", notes]);
  } else {
    if (upload.length > 0)
      gh(["release", "upload", tag, ...upload, ...options, "--clobber"]);
    if (release.draft)
      // prettier-ignore
      gh(["release", "edit", tag, ...options, "--draft=false", "--latest=false"]);
  }

  // After every asset is public. An older run must not replace a newer
  // manifest, because the installed apps would miss that version.
  await withWorkDirectory(env, (work) => {
    const current = bucket.get(runner, join(work, MANIFEST));
    const live = current === undefined ? undefined : JSON.parse(current);
    const superseded = live && compareVersions(live.version, version) > 0;
    if (superseded)
      console.log(
        `::warning::The update manifest already lists ${live.version}, so ${version} does not replace it.`,
      );
    else bucket.put(runner, manifestFile);
    summarize(
      env,
      "## DeliDev release",
      `- GitHub Release \`${tag}\` with ${names.length} files`,
      superseded
        ? `- The update manifest stays at ${live.version}`
        : `- The update manifest lists ${version}`,
    );
  });
}

export async function main(
  [command, ...args],
  { env = process.env, root = repositoryRoot } = {},
) {
  const context = { env, root };
  const commands = {
    stage: [2, ([platform, out]) => stage(platform, resolve(out), context)],
    "sign-macos": [2, (d) => signMacOs(...d.map((p) => resolve(p)), context)],
    "sign-ios": [2, (d) => signIos(...d.map((p) => resolve(p)), context)],
    "sign-android": [
      2,
      (d) => signAndroid(...d.map((p) => resolve(p)), context),
    ],
    "sign-updates": [
      4,
      (d) => signUpdates(...d.map((p) => resolve(p)), context),
    ],
    "check-play": [0, () => checkPlay(context)],
    publish: [1, ([input]) => publish(resolve(input), context)],
    "upload-testflight": [
      1,
      ([input]) => uploadTestFlight(resolve(input), context),
    ],
    "upload-play": [1, ([input]) => uploadPlay(resolve(input), context)],
  };
  const [count, task] = Object.hasOwn(commands, command ?? "")
    ? commands[command]
    : [];
  if (!task || args.length !== count)
    fail(
      `usage: delidev-release.mjs ${Object.keys(commands).join("|")} <directory>...`,
    );
  await task(args);
  console.log(JSON.stringify({ event: "delidev_release", command }));
}

if (isWorkspaceCli(import.meta)) {
  try {
    await main(process.argv.slice(2));
  } catch (error) {
    // A stack trace helps only for an unexpected error.
    const text =
      error instanceof DelidevReleaseError ? error.message : error.stack;
    console.error(`::error::${text}`);
    process.exitCode = 1;
  }
}
