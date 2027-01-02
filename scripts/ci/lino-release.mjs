// SPDX-License-Identifier: Apache-2.0
// Prepare a release candidate for the current Lino tag. Publishing the draft
// is a separate action after acceptance on a disposable Mac.
import { createHash } from "node:crypto";
import {
  appendFileSync,
  copyFileSync,
  mkdirSync,
  lstatSync,
  readdirSync,
  readFileSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import {
  checkPlay,
  signAndroid,
  uploadPlay,
  notarize,
  requireSecrets,
  requireVersion,
  run,
  signIos,
  uploadTestFlight,
  withIdentity,
  withWorkDirectory,
} from "./delidev-release.mjs";
import { isWorkspaceCli } from "./workspace-node.mjs";

const packageName = "@apps/lino";
const tagName = (version) => `${packageName}@${version}`;
const macTargets = [
  { rust: "aarch64", cpu: "arm64", asset: "arm64" },
  { rust: "x86_64", cpu: "x86_64", asset: "x64" },
];
const diskImage = (version, arch) => `Lino_${version}_macos-${arch}.dmg`;
const otherInstallers = (version) => [
  `Lino_${version}_windows-x64-setup.exe`,
  ...["AppImage", "deb", "rpm"].map(
    (ext) => `Lino_${version}_linux-x64.${ext}`,
  ),
];
const licenses = ["LICENSE-APACHE", "NOTICE"];
export const lino = { product: "Lino", identifier: "io.delino.lino" };
const ios = {
  ...lino,
  extension: {
    product: "LinoShare",
    identifier: "io.delino.lino.share",
    group: "group.io.delino.lino",
    profileSecret: "LINO_SHARE_APPLE_APP_STORE_PROVISIONING_PROFILE",
  },
  archive: "lino_iOS.xcarchive",
  checkArchive: checkIosArchive,
};

// deploy-release.sh can replay the version commit onto a newer main. The
// annotated tag still points at the original commit. Build its sole parent,
// which must be on main, and apply the release version as DeliDev does.
export function plan(root = process.cwd(), branch = "HEAD") {
  const git = (...args) => run("git", args, { cwd: root });
  const manifest = (ref) =>
    JSON.parse(git("show", `${ref}:apps/lino/package.json`));
  const version = requireVersion({ VERSION: manifest(branch).version });
  const tag = tagName(version);
  const ref = "refs/tags/" + tag;
  const tag_id = git("rev-parse", "--verify", ref + "^{tag}");
  const tagged = manifest(ref);
  const revision = git("log", "-1", "--format=%P", ref);
  const message = git("log", "-1", "--format=%B", ref);
  const lines = message.split("\n");
  const record = git(
    "log",
    "--first-parent",
    "-1",
    "--format=%B",
    "--fixed-strings",
    "--grep=Deployed revision: " + revision,
    branch,
  );
  if (
    tagged.name !== packageName ||
    tagged.version !== version ||
    !/^[a-f0-9]{40}$/.test(revision) ||
    git("for-each-ref", "--format=%(contents:subject)", ref) !==
      `${tag} deployed from ${revision}` ||
    !message.startsWith("chore(release): version deployed packages\n") ||
    (!lines.includes("- `" + tag + "`") && !lines.includes("- " + tag)) ||
    !lines.includes("Deployed revision: " + revision) ||
    !/^Deployment run: [0-9]+$/m.test(message) ||
    message !== record
  )
    throw new Error("Lino tag does not match a deployment record on main");
  git("merge-base", "--is-ancestor", revision, branch);
  return { version, revision, tag_id };
}

export function checkApp(app, version, runner = run, cpu = "arm64") {
  const contents = join(app, "Contents");
  const plist = (field) =>
    runner("plutil", [
      "-extract",
      field,
      "raw",
      "-o",
      "-",
      join(contents, "Info.plist"),
    ]);
  if (
    plist("CFBundleIdentifier") !== "io.delino.lino" ||
    plist("CFBundleExecutable") !== "lino" ||
    plist("CFBundleShortVersionString") !== version ||
    plist("CFBundleVersion") !== version ||
    runner("lipo", ["-archs", join(contents, "MacOS/lino")]) !== cpu
  )
    throw new Error("Unexpected Lino application, version or architecture");
  return checkNotices(join(contents, "Resources/licenses"));
}

function checkNotices(directory) {
  for (const name of [
    ...licenses,
    "npm/LICENSES.txt",
    "rust/LICENSES.txt",
    "rust/STANDARD-LIBRARY.html",
  ]) {
    if (!readFileSync(join(directory, name)).length)
      throw new Error(`Empty notice: ${name}`);
  }
  return directory;
}

export function checkIosArchive(archive, version, runner = run) {
  const applications = join(archive, "Products/Applications");
  const app = join(applications, "Lino.app");
  const read =
    (bundle) =>
    (field, ...options) =>
      runner("plutil", [
        "-extract",
        field,
        "raw",
        ...options,
        "-o",
        "-",
        join(bundle, "Info.plist"),
      ]);
  const plist = read(app);
  if (
    readdirSync(applications).length !== 1 ||
    readdirSync(archive, { recursive: true, withFileTypes: true }).some(
      (entry) => !entry.isFile() && !entry.isDirectory(),
    ) ||
    plist("CFBundleIdentifier") !== ios.identifier ||
    plist("CFBundleExecutable") !== ios.product ||
    plist("CFBundleShortVersionString") !== version ||
    plist("CFBundleVersion") !== version ||
    plist("CFBundleSupportedPlatforms.0") !== "iPhoneOS" ||
    runner("lipo", ["-archs", join(app, ios.product)]) !== "arm64"
  )
    throw new Error("Unexpected Lino iOS application, version or architecture");
  const plugins = join(app, "PlugIns");
  const extension = join(plugins, `${ios.extension.product}.appex`);
  const share = read(extension);
  if (
    readdirSync(plugins).length !== 1 ||
    share("CFBundleIdentifier") !== ios.extension.identifier ||
    share("CFBundleExecutable") !== ios.extension.product ||
    share("CFBundleShortVersionString") !== version ||
    share("CFBundleVersion") !== version ||
    share("CFBundleSupportedPlatforms.0") !== "iPhoneOS" ||
    share("NSExtension.NSExtensionPointIdentifier") !==
      "com.apple.share-services" ||
    runner("lipo", ["-archs", join(extension, ios.extension.product)]) !==
      "arm64"
  )
    throw new Error("Unexpected Lino share extension, version or architecture");
  for (const bundle of [plist, share]) {
    const sdk = bundle("DTSDKName");
    const match = /^iphoneos(\d+)(?:\.\d+)*$/.exec(sdk);
    if (!match || Number(match[1]) < 27)
      throw new Error(
        `Lino requires iOS SDK 27 or later for ${bundle("CFBundleIdentifier")}, got ${sdk}`,
      );
  }
  const directory = checkNotices(join(app, "assets/licenses"));
  const crates = readFileSync(join(directory, "rust/LICENSES.txt"), "utf8");
  if (
    plist("ITSAppUsesNonExemptEncryption", "-expect", "bool") !== "false" ||
    !/^native-tls /m.test(crates) ||
    !/^security-framework /m.test(crates) ||
    /^(?:rustls|ring|openssl(?:-sys)?|aws-lc-(?:rs|sys)|boring(?:-sys)?) /m.test(
      crates,
    )
  )
    throw new Error(
      "Review Lino iOS encryption and export compliance before signing",
    );
}

async function sign(env) {
  const version = requireVersion(env);
  const [certificate, password, key, keyId, issuer] = requireSecrets(
    env,
    "APPLE_DEVELOPER_ID_CERTIFICATE_P12",
    "APPLE_DEVELOPER_ID_CERTIFICATE_PASSWORD",
    "APPLE_NOTARY_API_KEY",
    "APPLE_NOTARY_API_KEY_ID",
    "APPLE_NOTARY_API_ISSUER_ID",
  );
  const out = join(env.RUNNER_TEMP, "signed");
  mkdirSync(out);
  for (const name of otherInstallers(version)) {
    const file = join(env.RUNNER_TEMP, "unsigned", name);
    const stat = lstatSync(file);
    if (!stat.isFile() || !stat.size)
      throw new Error(`Invalid installer: ${name}`);
    copyFileSync(file, join(out, name));
  }
  for (const { rust, cpu, asset } of macTargets) {
    await withWorkDirectory(env, async (work) => {
      const stage = join(work, "stage");
      mkdirSync(stage);
      run("tar", [
        "-xf",
        join(env.RUNNER_TEMP, "unsigned", `Lino-${rust}.tar`),
        "-C",
        stage,
      ]);
      const app = join(stage, "Lino.app");
      if (
        readdirSync(stage).length !== 1 ||
        readdirSync(stage, { recursive: true, withFileTypes: true }).some(
          (e) => !e.isFile() && !e.isDirectory(),
        )
      )
        throw new Error("Unexpected entry in the unsigned app archive");
      const licenseDir = checkApp(app, version, run, cpu);
      for (const name of licenses)
        copyFileSync(join(licenseDir, name), join(out, name));
      await withIdentity(
        { certificate, password, kind: "Developer ID Application", work },
        ({ identity, keychain }) => {
          const keyFile = join(work, "notary-key.p8");
          writeFileSync(keyFile, key + "\n", { mode: 0o600 });
          const options = [
            "--sign",
            identity,
            "--keychain",
            keychain,
            "--timestamp",
          ];
          run("codesign", ["--force", "--options", "runtime", ...options, app]);
          run("codesign", ["--verify", "--deep", "--strict", app]);
          const zip = join(work, "Lino.zip");
          run("ditto", ["-c", "-k", "--keepParent", app, zip]);
          notarize(zip, { keyFile, keyId, issuer });
          run("xcrun", ["stapler", "staple", app]);
          run("spctl", ["--assess", "--type", "execute", app]);
          symlinkSync("/Applications", join(stage, "Applications"));
          const image = join(out, diskImage(version, asset));
          run("hdiutil", [
            "create",
            "-volname",
            "Lino",
            "-srcfolder",
            stage,
            "-fs",
            "HFS+",
            "-format",
            "UDZO",
            image,
          ]);
          run("codesign", [...options, image]);
          notarize(image, { keyFile, keyId, issuer });
          run("xcrun", ["stapler", "staple", image]);
          run("xcrun", ["stapler", "validate", image]);
          run("codesign", ["--verify", "--strict", image]);
        },
      );
    });
  }
}

function verifyTag(env, runner) {
  const version = requireVersion(env);
  const [repo, tagId] = requireSecrets(
    env,
    "GITHUB_REPOSITORY",
    "TAG_ID",
    "GH_TOKEN",
  );
  const tag = tagName(version);
  const gh = (...args) => runner("gh", args);
  const ref = JSON.parse(gh("api", `repos/${repo}/git/ref/tags/${tag}`));
  if (ref.object.type !== "tag" || ref.object.sha !== tagId)
    throw new Error("Lino release tag changed");
  return { version, repo, tag, gh };
}

export function draft(env, runner = run) {
  const { version, repo, tag, gh } = verifyTag(env, runner);
  const pages = JSON.parse(
    gh("api", `repos/${repo}/releases?per_page=100`, "--paginate", "--slurp"),
  );
  if (pages.flat().some((r) => r.tag_name === tag))
    throw new Error("A Lino release or draft already exists for this version");
  const dir = join(env.RUNNER_TEMP, "signed");
  const files = [
    ...macTargets.map(({ asset }) => diskImage(version, asset)),
    ...otherInstallers(version),
    ...licenses,
  ];
  const checksums = files.map((name) => {
    const digest = createHash("sha256")
      .update(readFileSync(join(dir, name)))
      .digest("hex");
    return `${digest}  ${name}\n`;
  });
  writeFileSync(join(dir, "SHA256SUMS"), checksums.join(""));
  const assets = [...files, "SHA256SUMS"].map((name) => join(dir, name));
  const url = gh(
    "release",
    "create",
    tag,
    "--repo",
    repo,
    "--draft",
    "--verify-tag",
    "--latest=false",
    "--title",
    `Lino ${version}`,
    "--notes",
    "Choose the arm64 or x64 disk image for macOS 13 or later, the x64 installer for Windows, or the x64 AppImage, Debian or RPM package for Linux. The Windows installer is unsigned.",
    ...assets,
  );
  console.log(url);
}

if (isWorkspaceCli(import.meta)) {
  switch (process.argv[2]) {
    case "plan":
      for (const [key, value] of Object.entries(
        plan(process.cwd(), process.argv[3]),
      ))
        appendFileSync(process.env.GITHUB_OUTPUT, `${key}=${value}\n`);
      break;
    case "sign":
      await sign(process.env);
      break;
    case "draft":
      draft(process.env);
      break;
    case "sign-android":
      await signAndroid(process.argv[3], process.argv[4], {
        ...lino,
        env: process.env,
      });
      break;
    case "check-play":
      await checkPlay({ ...lino, env: process.env });
      break;
    case "upload-play":
      await uploadPlay(process.argv[3], { ...lino, env: process.env });
      break;
    case "sign-ios":
      await signIos(
        join(process.env.RUNNER_TEMP, "unsigned"),
        join(process.env.RUNNER_TEMP, "signed"),
        { ...ios, env: process.env },
      );
      break;
    case "upload-testflight":
      verifyTag(process.env, run);
      await uploadTestFlight(join(process.env.RUNNER_TEMP, "signed"), {
        ...ios,
        env: process.env,
      });
      break;
    default:
      throw new Error(
        "Expected plan, sign, draft, sign-ios, upload-testflight, sign-android, check-play or upload-play",
      );
  }
}
