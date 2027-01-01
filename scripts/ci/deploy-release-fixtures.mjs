// SPDX-License-Identifier: Apache-2.0
//
// Fixtures for `deploy-release.sh` and `release-recovery.sh`, shared by
// `deploy-release.test.mjs` and `deploy-targets.test.mjs`.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { delimiter, dirname, join } from "node:path";
import {
  baseEnv,
  readYamlFixture,
  recordingStepName,
  recovery,
  release,
  root,
  runs,
  scratch,
  stubGh,
  workflowStepRunScript,
  writeChangesetPlan,
} from "./deploy-fixtures.mjs";
import { main as deployPlan } from "./deploy-plan.mjs";

export function git(cwd, ...args) {
  return execFileSync("git", args, {
    cwd,
    env: baseEnv,
    encoding: "utf8",
  }).trim();
}

export function commitAll(cwd, message) {
  git(cwd, "add", "-A");
  git(
    cwd,
    "-c",
    "user.name=t",
    "-c",
    "user.email=t@example.invalid",
    "commit",
    "--quiet",
    "--no-verify",
    "-m",
    message,
  );
}

// The repository Changesets config, with `@apps/delidev` ignored. The fixture
// sets `ignore` itself, so these tests cover ignored packages also while the
// repository ignores none.
export const changesetConfig = JSON.stringify({
  ...JSON.parse(readFileSync(join(root, ".changeset/config.json"), "utf8")),
  ignore: ["@apps/delidev"],
});

// A workspace with packages `a`, `b` and `@apps/delidev`, the Changesets
// config above, a pushed `main` and the repository `node_modules` for the
// Changesets CLI.
export function releaseFixture(t, { sandrun = false, pages = false } = {}) {
  const dir = scratch(t);
  const remote = join(dir, "remote.git");
  const work = join(dir, "work");
  git(dir, "init", "--quiet", "--bare", "--initial-branch=main", remote);
  mkdirSync(work);
  git(work, "init", "--quiet", "--initial-branch=main");
  git(work, "remote", "add", "origin", remote);
  writeFileSync(
    join(work, "package.json"),
    JSON.stringify({ name: "fixture", private: true }),
  );
  const packageRoot = sandrun ? "packages" : "pkgs";
  const workspace = ["packages:", `  - ${packageRoot}/*`];
  if (sandrun) {
    workspace.push("  - cmds/delino");
    mkdirSync(join(work, "cmds/delino"), { recursive: true });
    writeFileSync(
      join(work, "cmds/delino/package.json"),
      readFileSync(join(root, "cmds/delino/package.json")),
    );
  }
  workspace.push("  - apps/*");
  mkdirSync(join(work, "apps/delidev"), { recursive: true });
  writeFileSync(
    join(work, "apps/delidev/package.json"),
    JSON.stringify({ name: "@apps/delidev", version: "0.0.0", private: true }),
  );
  if (pages) {
    mkdirSync(join(work, "apps/docs"), { recursive: true });
    writeFileSync(
      join(work, "apps/docs/package.json"),
      JSON.stringify({
        name: "@apps/docs",
        version: "0.0.0",
        private: true,
        deploy: { target: "cloudflare-pages", project: "docs" },
      }),
    );
  }
  writeFileSync(join(work, "pnpm-workspace.yaml"), workspace.join("\n") + "\n");
  writeFileSync(join(work, ".gitignore"), "node_modules\n");
  for (const name of ["a", "b"]) {
    mkdirSync(join(work, packageRoot, name), { recursive: true });
    writeFileSync(
      join(work, packageRoot, name, "package.json"),
      `${JSON.stringify({ name, version: "0.0.0", private: true }, null, 2)}\n`,
    );
  }
  mkdirSync(join(work, ".changeset"));
  // The large Pages fixture exercises transport and release proofs. Skip the
  // changelog generator, which spawns one Git process per changeset.
  const config = pages
    ? JSON.stringify({ ...JSON.parse(changesetConfig), changelog: false })
    : changesetConfig;
  writeFileSync(join(work, ".changeset/config.json"), config);
  symlinkSync(join(root, "node_modules"), join(work, "node_modules"), "dir");
  execFileSync(
    "pnpm",
    ["install", "--lockfile-only", "--no-frozen-lockfile", "--ignore-scripts"],
    {
      cwd: work,
      env: baseEnv,
      stdio: "ignore",
    },
  );
  commitAll(work, "base");
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return { dir, remote, work };
}

export function writeChangeset(work, id, releases) {
  const header = Object.entries(releases)
    .map(([name, type]) => `"${name}": ${type}`)
    .join("\n");
  writeFileSync(
    join(work, ".changeset", `${id}.md`),
    `---\n${header}\n---\n\nChange ${id}.\n`,
  );
}

export function addChangeset(work, id, releases) {
  writeChangeset(work, id, releases);
  commitAll(work, `changeset ${id}`);
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return git(work, "rev-parse", "HEAD");
}

// Pushes a commit to `main` from a second clone, as if a PR merged during the
// deployment.
export function moveMain(dir, remote, file, content) {
  const other = join(dir, `other-${Math.random().toString(36).slice(2)}`);
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  writeFileSync(join(other, file), content);
  commitAll(other, `move main: ${file}`);
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  return other;
}

// Blob SHAs of the changesets at `sha`, as the plan job records them.
export function changesetBlobs(work, sha) {
  const blobs = {};
  for (const line of git(work, "ls-tree", sha, ".changeset/").split("\n")) {
    const match = /^\S+ blob (\S+)\t\.changeset\/(.+)\.md$/.exec(line);
    if (match && match[2] !== "README") blobs[match[2]] = match[1];
  }
  return blobs;
}

function readOutputs(file) {
  return Object.fromEntries(
    readFileSync(file, "utf8")
      .trim()
      .split("\n")
      .map((line) => [
        line.slice(0, line.indexOf("=")),
        line.slice(line.indexOf("=") + 1),
      ]),
  );
}

// Run the planner and the workflow's blob-recording step on real Changesets
// status output. Keep the artifact outside the checkout, as on the runner.
export function planRelease(work) {
  const dir = join(work, "..");
  const status = join(dir, "status.json");
  const planOutput = join(dir, "plan-output");
  const ids = join(dir, "changeset-ids.json");
  execFileSync("pnpm", ["exec", "changeset", "status", "--output", status], {
    cwd: work,
    env: baseEnv,
  });
  deployPlan({
    argv: [status, ids],
    env: { GITHUB_OUTPUT: planOutput },
    repoRoot: work,
  });
  const outputs = readOutputs(planOutput);
  const workflow = readYamlFixture(".github/workflows/deploy.yml");
  const script = workflowStepRunScript(workflow, "plan", recordingStepName);
  const file = join(dir, "changeset-plan.json");
  if (outputs.has_changesets === "true") {
    execFileSync("bash", ["-c", script], {
      cwd: work,
      env: {
        ...baseEnv,
        RUNNER_TEMP: dir,
        SHA: git(work, "rev-parse", "HEAD"),
      },
    });
  }
  return {
    outputs,
    ids: JSON.parse(readFileSync(ids, "utf8")),
    releases: JSON.parse(outputs.releases),
    hasBinaries: outputs.has_binaries,
    file,
    ...(existsSync(file) ? JSON.parse(readFileSync(file, "utf8")) : {}),
  };
}

export function runRelease(
  work,
  sha,
  releases,
  { CHANGESET_PLAN_FILE, ...extraEnv } = {},
) {
  const summary = join(work, "..", "summary.md");
  writeFileSync(summary, "");
  const planFile =
    CHANGESET_PLAN_FILE ??
    writeChangesetPlan(
      dirname(work),
      sha,
      changesetBlobs(work, git(work, "rev-parse", "HEAD")),
    );
  const result = spawnSync("bash", [release], {
    cwd: work,
    encoding: "utf8",
    env: {
      ...baseEnv,
      GIT_AUTHOR_NAME: "t",
      GIT_AUTHOR_EMAIL: "t@example.invalid",
      GIT_COMMITTER_NAME: "t",
      GIT_COMMITTER_EMAIL: "t@example.invalid",
      RELEASES: JSON.stringify(releases),
      CHANGESET_PLAN_FILE: planFile,
      SHA: sha,
      GITHUB_STEP_SUMMARY: summary,
      ...extraEnv,
    },
  });
  return { ...result, summary: readFileSync(summary, "utf8") };
}

export const remoteGit = (remote, ...args) => git(remote, ...args);

export const remoteRefs = (remote) =>
  remoteGit(remote, "for-each-ref", "--format=%(refname) %(objectname)");

// Runs the release after `change` edited `main` in another clone, and returns
// the tip that the change made.
export function runReleaseAfterChange(t, change) {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const other = join(dir, "manifests");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  change(other);
  commitAll(other, "change manifests");
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const tip = remoteGit(remote, "rev-parse", "main");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  return { remote, result, sha, tip };
}
export const writeManifest = (dir, path, manifest) =>
  writeFileSync(join(dir, path), `${JSON.stringify(manifest, null, 2)}\n`);
export const updateLockfile = (dir) =>
  execFileSync(
    "pnpm",
    ["install", "--lockfile-only", "--no-frozen-lockfile", "--ignore-scripts"],
    { cwd: dir, env: baseEnv, stdio: "ignore" },
  );

// Runs the release with a `git` stub that moves `main` on the remote before
// each atomic push, so that every push is rejected and the retry limit decides
// when the release stops. Returns the result and the number of push attempts.
export function runReleaseWithMovingMain(t, extraEnv) {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const other = moveMain(dir, remote, "moved-0.txt", "moved\n");
  const bin = join(dir, "bin");
  const pushLog = join(dir, "atomic-pushes");
  mkdirSync(bin);
  writeFileSync(
    join(bin, "git"),
    `#!/usr/bin/env bash
set -euo pipefail
export PATH="$RELEASE_TEST_PATH"
if [[ "\${1:-}" == push && "\${2:-}" == --atomic ]]; then
  printf '%s\\n' "$3" >> "$RELEASE_TEST_PUSH_LOG"
  count="$(wc -l < "$RELEASE_TEST_PUSH_LOG")"
  git -C "$RELEASE_TEST_OTHER" fetch --quiet origin main
  git -C "$RELEASE_TEST_OTHER" reset --quiet --hard origin/main
  printf 'moved\\n' > "$RELEASE_TEST_OTHER/moved-$count.txt"
  git -C "$RELEASE_TEST_OTHER" add -A
  git -C "$RELEASE_TEST_OTHER" -c user.name=t -c user.email=t@example.invalid commit --quiet --message "move main $count"
  git -C "$RELEASE_TEST_OTHER" push --quiet origin HEAD:refs/heads/main
fi
exec git "$@"
`,
    { mode: 0o755 },
  );
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
    RELEASE_TEST_PATH: baseEnv.PATH,
    RELEASE_TEST_PUSH_LOG: pushLog,
    RELEASE_TEST_OTHER: other,
    ...extraEnv,
  });
  const pushes = existsSync(pushLog)
    ? readFileSync(pushLog, "utf8").trimEnd().split("\n").length
    : 0;
  return { result, pushes, remote };
}

// Runs the release with a `git` stub that runs every atomic push and then
// reports failure, as when the response is lost after the push landed. With
// `movedBefore`, another clone moves `main` before the first push, so that
// push is rejected and the replayed push lands and still reports failure.
export function runReleaseWithLostPushResult(
  t,
  { movedBefore = false, ...extraEnv } = {},
) {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const movedTip = movedBefore
    ? git(moveMain(dir, remote, "moved.txt", "moved\n"), "rev-parse", "HEAD")
    : null;
  const bin = join(dir, "bin");
  const pushLog = join(dir, "atomic-pushes");
  mkdirSync(bin);
  writeFileSync(
    join(bin, "git"),
    `#!/usr/bin/env bash
set -euo pipefail
export PATH="$RELEASE_TEST_PATH"
if [[ "\${1:-}" == push && "\${2:-}" == --atomic ]]; then
  printf '%s\\n' "$3" >> "$RELEASE_TEST_PUSH_LOG"
  status=0
  git "$@" || status=$?
  if [[ "$status" -eq 0 ]]; then
    exit 1
  fi
  exit "$status"
fi
exec git "$@"
`,
    { mode: 0o755 },
  );
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    PATH: `${bin}${delimiter}${baseEnv.PATH}`,
    RELEASE_TEST_PATH: baseEnv.PATH,
    RELEASE_TEST_PUSH_LOG: pushLog,
    ...extraEnv,
  });
  const pushes = existsSync(pushLog)
    ? readFileSync(pushLog, "utf8").trimEnd().split("\n").length
    : 0;
  return { dir, remote, work, sha, movedTip, result, pushes };
}

export const recoveryRunId = "555";

// The state of a rerun after the atomic push landed although the job failed:
// the remote holds the version commit and the tags, and the rerun checks out
// the planned revision again. `moved` moves `main` during the deployment, so
// that the release pushes a cherry-picked copy of the tagged commit.
export function landedRelease(
  t,
  {
    moved = false,
    land = true,
    mixed = false,
    emptyChangelog = false,
    multi = false,
    noRelease = false,
    movedPackage = false,
  } = {},
) {
  const fixture = releaseFixture(t, { sandrun: mixed });
  const { dir, remote, work } = fixture;
  if (movedPackage) {
    // An earlier release wrote the changelogs. Git reports a conflict for a
    // new file in a moved directory.
    for (const pkg of ["a", "b"]) {
      writeFileSync(
        join(work, `pkgs/${pkg}/CHANGELOG.md`),
        `# ${pkg}\n\n## 0.0.0\n\n### Patch Changes\n\n- An earlier change.\n`,
      );
    }
  }
  const name = mixed ? "delino-cli" : "a";
  if (mixed) {
    addChangeset(work, "native", { "@apps/delidev": "patch" });
    addChangeset(work, "empty", {});
    addChangeset(work, "none", { a: "none" });
  }
  const sha = addChangeset(
    work,
    "one",
    noRelease
      ? { a: "none" }
      : multi
        ? { a: "patch", b: "patch" }
        : { [name]: "patch" },
  );
  const blobs = changesetBlobs(work, sha);
  const plan = mixed
    ? planRelease(work)
    : {
        releases: noRelease
          ? []
          : multi
            ? [
                { name: "a", version: "0.0.1" },
                { name: "b", version: "0.0.1" },
              ]
            : [{ name, version: "0.0.1" }],
        blobs,
        consumedBlobs: blobs,
        file: writeChangesetPlan(dir, sha, blobs),
      };
  // The real SandRun version moves with every release, so derive the tag from
  // the planned release instead of hardcoding a version.
  const release = plan.releases.find((candidate) => candidate.name === name);
  assert.ok(noRelease || release, `the plan releases ${name}`);
  const tag = noRelease ? null : `${name}@${release.version}`;
  if (moved) moveMain(dir, remote, "moved.txt", "moved\n");
  if (movedPackage) {
    const other = join(dir, "move-packages");
    git(dir, "clone", "--quiet", "--branch", "main", remote, other);
    git(other, "mv", "pkgs/a", "pkgs/new-a");
    git(other, "mv", "pkgs/b", "pkgs/new-b");
    updateLockfile(other);
    commitAll(other, "move the packages");
    git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  }
  // `main` adds an empty changelog of the released package during the
  // deployment. The version commit adds the same path, so the tagged commit
  // has status `A` and the cherry-picked copy on `main` has status `M`.
  if (emptyChangelog) moveMain(dir, remote, `pkgs/${name}/CHANGELOG.md`, "");
  if (land) {
    const result = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: plan.file,
      GITHUB_RUN_ID: recoveryRunId,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    // The rerun starts from a fresh checkout of the planned revision.
    git(work, "reset", "--quiet", "--hard", sha);
    if (tag) git(work, "tag", "--delete", tag);
  }
  return { ...fixture, ...plan, sha, tag };
}

export function runRecovery(t, state, { env = {}, responses } = {}) {
  const dir = scratch(t);
  const bin = stubGh(
    dir,
    responses ??
      runs([7, "completed", "success", 2], [6, "completed", "success"]),
  );
  const output = join(dir, "output");
  const summary = join(dir, "summary.md");
  writeFileSync(output, "");
  writeFileSync(summary, "");
  const before = remoteRefs(state.remote);
  const result = spawnSync("bash", [recovery], {
    cwd: state.work,
    encoding: "utf8",
    env: {
      ...baseEnv,
      PATH: `${bin}${delimiter}${baseEnv.PATH}`,
      RELEASES: JSON.stringify(state.releases),
      CHANGESET_PLAN_FILE: state.file,
      SHA: state.sha,
      GITHUB_RUN_ID: recoveryRunId,
      GITHUB_RUN_ATTEMPT: "2",
      GITHUB_RUN_NUMBER: "7",
      REPOSITORY: "owner/repo",
      WORKFLOW: "deploy.yml",
      GH_TOKEN: "token",
      CHECK_RETRY_DELAY: "0",
      GITHUB_OUTPUT: output,
      GITHUB_STEP_SUMMARY: summary,
      ...env,
    },
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  return {
    ...result,
    recovered: readFileSync(output, "utf8").trim(),
    summary: readFileSync(summary, "utf8"),
    refsUnchanged: remoteRefs(state.remote) === before,
  };
}

export const identity = [
  "-c",
  "user.name=t",
  "-c",
  "user.email=t@example.invalid",
];
