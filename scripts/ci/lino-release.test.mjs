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
import { isolateGitEnvironment } from "./git-fixture-env.mjs";
import { checkApp, draft, plan } from "./lino-release.mjs";

isolateGitEnvironment(process.env);

function workspace(t) {
  const path = mkdtempSync(join(tmpdir(), "lino-release-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return path;
}

const version = "0.1.1";
const tag = "@apps/lino@" + version;

test("plan follows the recorded deployment even when its version commit was replayed", (t) => {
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
    tag;
  git("commit", "-qm", message);
  git("tag", "-a", tag, "-m", tag + " deployed from " + revision);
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
  git("commit", "--amend", "-qm", "unrelated change");
  assert.throws(() => plan(root), /deployment record/);
  git("commit", "--amend", "-qm", message);
  git("tag", "-fa", tag, "-m", "unrelated tag");
  assert.throws(() => plan(root), /deployment record/);
});

test("checkApp requires the Lino executable, the exact arm64 build and bundled notices", (t) => {
  const app = workspace(t);
  const licenses = join(app, "Contents/Resources/licenses");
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
