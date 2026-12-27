// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  mkdtempSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { workflowJob } from "./workflow-job.mjs";
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { readProfile } from "./delidev-release.mjs";
import { checkApp, checkIosArchive, draft, plan } from "./lino-release.mjs";

isolateGitEnvironment(process.env);

function workspace(t) {
  const path = mkdtempSync(join(tmpdir(), "lino-release-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return path;
}

const version = "0.1.1";
const tag = "@apps/lino@" + version;

function recordedDeployment(t, entry) {
  const root = workspace(t);
  const git = (...args) =>
    execFileSync("git", args, { cwd: root, encoding: "utf8" }).trim();
  git("init", "-q", "-b", "main");
  git("config", "user.name", "Fixture");
  git("config", "user.email", "fixture@example.org");
  git("commit", "--allow-empty", "-qm", "source");
  const revision = git("rev-parse", "HEAD");
  const file = join(root, "apps/lino/package.json");
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, JSON.stringify({ name: "@apps/lino", version }));
  git("add", ".");
  const message =
    "chore(release): version deployed packages\n\nDeployed revision: " +
    revision +
    "\nDeployment run: 42\n\n- " +
    entry;
  git("commit", "-qm", message);
  git("tag", "-a", tag, "-m", tag + " deployed from " + revision);
  return { root, git, revision, message };
}

test("plan accepts legacy deployment records with unquoted tags", (t) => {
  const { root } = recordedDeployment(t, tag);
  assert.equal(plan(root).version, version);
});

test("plan rejects an incomplete quote or a different version", (t) => {
  for (const entry of ["`" + tag, "`" + tag + "0`"]) {
    const { root } = recordedDeployment(t, entry);
    assert.throws(() => plan(root), /deployment record/);
  }
});

test("plan follows a quoted tag even when the version commit was replayed", (t) => {
  const { root, git, revision, message } = recordedDeployment(
    t,
    "`" + tag + "`",
  );
  const expected = {
    version,
    revision,
    tag_id: git("rev-parse", "refs/tags/" + tag),
  };
  assert.deepEqual(plan(root), expected);
  git("reset", "--hard", revision);
  git("commit", "--allow-empty", "-qm", "intervening change");
  git("cherry-pick", tag);
  assert.deepEqual(plan(root), expected);
  git("update-ref", "refs/remotes/origin/main", "HEAD");
  git("checkout", "--detach", "-q", revision);
  assert.deepEqual(plan(root, "refs/remotes/origin/main"), expected);
  git("checkout", "-q", "main");
  git("commit", "--amend", "-qm", "unrelated change");
  assert.throws(() => plan(root), /deployment record/);
  git("commit", "--amend", "-qm", message);
  git("tag", "-fa", tag, "-m", "unrelated tag");
  assert.throws(() => plan(root), /deployment record/);
});

function writeNotices(licenses) {
  for (const name of [
    "LICENSE-APACHE",
    "NOTICE",
    "npm/LICENSES.txt",
    "rust/LICENSES.txt",
    "rust/STANDARD-LIBRARY.html",
  ]) {
    const path = join(licenses, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, "notice");
  }
}

test("checkApp requires the Lino executable, the exact arm64 build and bundled notices", (t) => {
  const app = workspace(t);
  const licenses = join(app, "Contents/Resources/licenses");
  writeNotices(licenses);
  const fields = {
    CFBundleIdentifier: "io.delino.lino",
    CFBundleExecutable: "lino",
    CFBundleShortVersionString: version,
    CFBundleVersion: version,
  };
  const runner = (tool, args) => (tool === "lipo" ? "arm64" : fields[args[1]]);
  assert.equal(checkApp(app, version, runner), licenses);
  assert.throws(() => checkApp(app, "0.1.2", runner), /version/);
  assert.throws(
    () =>
      checkApp(app, version, (tool, args) =>
        tool === "lipo" ? "x86_64" : runner(tool, args),
      ),
    /architecture/,
  );
  writeFileSync(join(licenses, "NOTICE"), "");
  assert.throws(() => checkApp(app, version, runner), /Empty notice/);
});

test("iOS signing requires an iPhoneOS archive with the reviewed encryption settings", (t) => {
  const archive = workspace(t);
  const licenses = join(
    archive,
    "Products/Applications/Lino.app/assets/licenses",
  );
  writeNotices(licenses);
  const notices = join(licenses, "rust/LICENSES.txt");
  const systemTls =
    "native-tls 0.2.18\nsecurity-framework 3.7.0\nrustls-pki-types 1.16.0\n";
  writeFileSync(notices, systemTls);
  mkdirSync(
    join(archive, "Products/Applications/Lino.app/PlugIns/LinoShare.appex"),
    { recursive: true },
  );
  const share = {
    CFBundleIdentifier: "io.delino.lino.share",
    CFBundleExecutable: "LinoShare",
    "NSExtension.NSExtensionPointIdentifier": "com.apple.share-services",
  };
  const fields = {
    CFBundleIdentifier: "io.delino.lino",
    CFBundleExecutable: "Lino",
    CFBundleShortVersionString: version,
    CFBundleVersion: version,
    "CFBundleSupportedPlatforms.0": "iPhoneOS",
    ITSAppUsesNonExemptEncryption: "false",
  };
  const runner = (tool, args) => {
    if (tool === "lipo") return "arm64";
    if (args.at(-1).includes("LinoShare.appex/"))
      return share[args[1]] ?? fields[args[1]];
    if (args[1] === "ITSAppUsesNonExemptEncryption")
      assert.deepEqual(args.slice(3, 5), ["-expect", "bool"]);
    return fields[args[1]];
  };
  checkIosArchive(archive, version, runner);
  share.CFBundleIdentifier = "io.delino.lino";
  assert.throws(
    () => checkIosArchive(archive, version, runner),
    /share extension/,
  );
  share.CFBundleIdentifier = "io.delino.lino.share";
  assert.throws(() => checkIosArchive(archive, "0.1.2", runner), /version/);
  fields["CFBundleSupportedPlatforms.0"] = "iPhoneSimulator";
  assert.throws(() => checkIosArchive(archive, version, runner), /application/);
  fields["CFBundleSupportedPlatforms.0"] = "iPhoneOS";
  fields.ITSAppUsesNonExemptEncryption = "true";
  assert.throws(() => checkIosArchive(archive, version, runner), /encryption/);
  fields.ITSAppUsesNonExemptEncryption = "false";
  for (const crates of [
    "",
    systemTls + "ring 0.17.0",
    systemTls + "rustls 0.23.0",
  ]) {
    writeFileSync(notices, crates || "other 1.0.0");
    assert.throws(
      () => checkIosArchive(archive, version, runner),
      /encryption/,
    );
  }
});

test("the Lino and DeliDev App Store profiles are not interchangeable", () => {
  const profile = {
    TeamIdentifier: ["TEAM"],
    UUID: "uuid",
    ExpirationDate: "2030-01-01",
    Entitlements: { "application-identifier": "TEAM.io.delino.lino" },
  };
  const now = Date.parse("2026-01-01");
  assert.equal(readProfile(profile, now, "io.delino.lino").uuid, "uuid");
  const group = "group.io.delino.lino";
  assert.throws(
    () => readProfile(profile, now, "io.delino.lino", group),
    /does not allow/,
  );
  profile.Entitlements["com.apple.security.application-groups"] = [group];
  assert.equal(readProfile(profile, now, "io.delino.lino", group).team, "TEAM");
  assert.throws(
    () => readProfile(profile, now, "io.delino.lino.share", group),
    /not io.delino.lino.share/,
  );
  assert.throws(() => readProfile(profile, now), /not io.delino.delidev/);
  profile.Entitlements["application-identifier"] = "TEAM.io.delino.delidev";
  assert.throws(
    () => readProfile(profile, now, "io.delino.lino"),
    /not io.delino.lino/,
  );
});

test("draft verifies the tag and preserves existing releases and drafts", (t) => {
  const dir = workspace(t);
  const env = {
    VERSION: version,
    GH_TOKEN: "stub",
    GITHUB_REPOSITORY: "example/project",
    TAG_ID: "original",
    RUNNER_TEMP: dir,
  };
  const signed = join(dir, "signed");
  mkdirSync(signed);
  const names = ["Lino_0.1.1_macos-arm64.dmg", "LICENSE-APACHE", "NOTICE"];
  for (const name of names) writeFileSync(join(signed, name), name);
  const calls = [];
  let sha = "moved";
  let pages = [[], [{ tag_name: tag, draft: true }]];
  function runner(tool, args) {
    assert.equal(tool, "gh");
    if (args[0] === "api") {
      if (args[1] === "repos/example/project/git/ref/tags/" + tag)
        return JSON.stringify({ object: { sha, type: "tag" } });
      assert.deepEqual(args.slice(1), [
        "repos/example/project/releases?per_page=100",
        "--paginate",
        "--slurp",
      ]);
      return JSON.stringify(pages);
    }
    calls.push(args);
    return "draft";
  }
  assert.throws(() => draft(env, runner), /tag changed/);
  sha = env.TAG_ID;
  assert.throws(() => draft(env, runner), /already exists/);
  pages[1][0].draft = false;
  assert.throws(() => draft(env, runner), /already exists/);
  assert.equal(calls.length, 0);
  pages = [[]];
  draft(env, runner);
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].slice(0, 8), [
    "release",
    "create",
    tag,
    "--repo",
    env.GITHUB_REPOSITORY,
    "--draft",
    "--verify-tag",
    "--latest=false",
  ]);
  assert.deepEqual(
    calls[0].slice(-4),
    [...names, "SHA256SUMS"].map((name) => join(signed, name)),
  );
  assert.equal(
    readFileSync(join(signed, "SHA256SUMS"), "utf8"),
    names
      .map(
        (name) =>
          createHash("sha256").update(name).digest("hex") + "  " + name + "\n",
      )
      .join(""),
  );
});

test("the manual workflow isolates signing from the build and downloads by artifact ID", () => {
  const workflow = readFileSync(
    new URL("../../.github/workflows/lino-macos.yml", import.meta.url),
    "utf8",
  );
  const [build, sign] = workflow.split("\n  draft:\n");
  assert.match(build, /workflow_dispatch:/);
  assert.match(build, /if: github.ref == 'refs\/heads\/main'/);
  assert.match(build, /ref: \$\{\{ needs.plan.outputs.revision \}\}/);
  assert.match(build, /native-version\.mjs set @apps\/lino/);
  assert.doesNotMatch(build, /secrets\.|contents: write|environment: releases/);
  assert.match(sign, /environment: releases/);
  assert.match(sign, /if: needs\.build\.outputs\.artifact == ''\s+run: exit 1/);
  assert.match(sign, /artifact-ids: \$\{\{ needs.build.outputs.artifact \}\}/);
  assert.doesNotMatch(sign, /upload-artifact|pnpm install|tauri build/);
});

test("deployment builds Lino alongside other builds and uploads that archive only after tagging", () => {
  const deploy = readFileSync(
    new URL("../../.github/workflows/deploy.yml", import.meta.url),
    "utf8",
  );
  assert.match(
    deploy,
    /git diff --quiet .* HEAD -- .*lino-ios-build\.yml .*lino-ios\.yml scripts\/ci\//,
  );
  assert.match(
    deploy,
    /lino_version: \$\{\{ steps.plan.outputs.lino_version \}\}/,
  );
  const build = workflowJob(deploy, "build-lino-ios");
  assert.match(build, /^    needs: plan$/m);
  assert.match(build, /^    if: needs\.plan\.outputs\.lino_version != ''$/m);
  assert.match(build, /uses: \.\/\.github\/workflows\/lino-ios-build\.yml/);
  assert.match(build, /revision: \$\{\{ needs\.plan\.outputs\.sha \}\}/);
  assert.match(
    build,
    /version: \$\{\{ needs\.plan\.outputs\.lino_version \}\}/,
  );
  assert.doesNotMatch(build, /secrets:|environment:/);
  for (const name of ["deploy-servers", "deploy-static-sites"]) {
    assert.doesNotMatch(workflowJob(deploy, name), /\bbuild-lino-ios\b/);
  }
  const release = workflowJob(deploy, "release");
  for (const name of [
    "deploy-servers",
    "deploy-static-sites",
    "build-lino-ios",
  ])
    assert.match(release, new RegExp(`^        ${name},$`, "m"));
  assert.match(release, /!cancelled\(\) && !failure\(\)/);
  const job = workflowJob(deploy, "upload-lino-testflight");
  assert.match(job, /needs: \[plan, build-lino-ios, release\]/);
  assert.match(
    job,
    /needs\.release\.result == 'success' && needs\.build-lino-ios\.result == 'success' && needs\.plan\.outputs\.lino_version != ''/,
  );
  assert.match(
    job,
    /artifact: \$\{\{ needs\.build-lino-ios\.outputs\.artifact \}\}/,
  );
  assert.match(job, /uses: \.\/\.github\/workflows\/lino-ios\.yml/);
  assert.match(job, /revision: \$\{\{ needs.plan.outputs.sha \}\}/);
  assert.match(job, /version: \$\{\{ needs.plan.outputs.lino_version \}\}/);
  assert.doesNotMatch(job, /export_reviewed/);
});

test("Deploy passes only the required Lino signing and upload secrets", () => {
  const deploy = readFileSync(
    new URL("../../.github/workflows/deploy.yml", import.meta.url),
    "utf8",
  );
  const workflow = readFileSync(
    new URL("../../.github/workflows/lino-ios.yml", import.meta.url),
    "utf8",
  );
  const job = deploy.split("\n  upload-lino-testflight:\n")[1].split("\n\n")[0];
  const call = workflow
    .split("\n  workflow_call:\n")[1]
    .split("\n  workflow_dispatch:")[0];
  const sign = workflow.split("\n  testflight:\n")[1];
  const names = new Set(
    Array.from(sign.matchAll(/secrets\.(\w+)/g), (match) => match[1]),
  );
  assert.match(job, /^    secrets:$/m);
  assert.match(call, /^    secrets:$/m);
  for (const name of names) {
    assert.ok(job.includes(`\n      ${name}: \${{ secrets.${name} }}`), name);
    assert.ok(call.includes(`\n      ${name}:\n        required: true`), name);
  }
  assert.equal(job.match(/\$\{\{ secrets\./g)?.length, names.size);
});

test("the reusable iOS build returns an unsigned archive ID without signing secrets", () => {
  const build = readFileSync(
    new URL("../../.github/workflows/lino-ios-build.yml", import.meta.url),
    "utf8",
  );
  assert.match(build, /value: \$\{\{ jobs\.build\.outputs\.artifact \}\}/);
  assert.match(
    build,
    /artifact: \$\{\{ steps\.upload\.outputs\.artifact-id \}\}/,
  );
  assert.match(
    build,
    /if: steps\.upload\.outputs\.artifact-id == ''\s+run: exit 1/,
  );
  assert.match(build, /ref: \$\{\{ inputs\.revision \}\}/);
  assert.match(build, /VERSION: \$\{\{ inputs\.version \}\}/);
  assert.match(build, /native-version\.mjs set @apps\/lino/);
  assert.match(build, /tauri ios build --ci --archive-only --no-sign/);
  assert.doesNotMatch(build, /secrets\.|contents: write|environment: releases/);
});

test("TestFlight verifies the tag on both paths and rebuilds only for a reviewed manual retry", () => {
  const workflow = readFileSync(
    new URL("../../.github/workflows/lino-ios.yml", import.meta.url),
    "utf8",
  );
  const [review, sign] = workflow.split("\n  testflight:\n");
  assert.match(review, /workflow_dispatch:/);
  assert.match(review, /if: github.ref == 'refs\/heads\/main'/);
  assert.match(review, /workflow_call:/);
  assert.match(
    review,
    /inputs.revision == '' && !inputs.export_reviewed \}\}\s+run: exit 1/,
  );
  assert.match(review, /ref: \$\{\{ github.sha \}\}\s+fetch-depth: 0/);
  assert.match(review, /lino-release\.mjs plan refs\/remotes\/origin\/main/);
  assert.match(
    review,
    /inputs.revision != '' && \(steps.release.outputs.revision != inputs.revision \|\| steps.release.outputs.version != inputs.version\)\s+run: exit 1/,
  );
  const build = workflowJob(workflow, "build");
  assert.match(build, /needs: plan\s+if: inputs\.revision == ''/);
  assert.match(build, /uses: \.\/\.github\/workflows\/lino-ios-build\.yml/);
  assert.match(build, /revision: \$\{\{ needs\.plan\.outputs\.revision \}\}/);
  assert.match(build, /version: \$\{\{ needs\.plan\.outputs\.version \}\}/);
  assert.doesNotMatch(
    review,
    /secrets\.|contents: write|environment: releases/,
  );
  assert.match(sign, /needs: \[plan, build\]/);
  assert.match(
    sign,
    /!cancelled\(\) && !failure\(\) && needs\.plan\.result == 'success'/,
  );
  assert.match(sign, /environment: releases/);
  assert.match(
    sign,
    /ARCHIVE_ID: \$\{\{ inputs\.artifact \|\| needs\.build\.outputs\.artifact \}\}/,
  );
  assert.match(sign, /if: env\.ARCHIVE_ID == ''\s+run: exit 1/);
  assert.match(sign, /artifact-ids: \$\{\{ env\.ARCHIVE_ID \}\}/);
  assert.match(sign, /secrets\.LINO_APPLE_APP_STORE_PROVISIONING_PROFILE/);
  assert.match(
    sign,
    /secrets\.LINO_SHARE_APPLE_APP_STORE_PROVISIONING_PROFILE/,
  );
  assert.match(
    sign,
    /lino-release\.mjs sign-ios[\s\S]*needs.plan.outputs.tag_id[\s\S]*lino-release\.mjs upload-testflight/,
  );
  assert.doesNotMatch(
    sign,
    /secrets\.APPLE_APP_STORE_PROVISIONING_PROFILE|upload-artifact|pnpm install|tauri ios build/,
  );
});
