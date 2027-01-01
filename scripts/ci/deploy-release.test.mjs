// SPDX-License-Identifier: Apache-2.0
//
// Tests for `deploy-release.sh` and `release-recovery.sh` against a local bare remote.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { delimiter, dirname, join } from "node:path";
import test from "node:test";
import {
  baseEnv,
  invalidChangesetPlans,
  invalidPlanFile,
  release,
  runHistoryAtLimit,
  runHistoryLimitError,
  runs,
  scratch,
  skip,
  writeChangesetPlan,
} from "./deploy-fixtures.mjs";
import {
  addChangeset,
  changesetBlobs,
  changesetConfig,
  commitAll,
  git,
  identity,
  landedRelease,
  moveMain,
  planRelease,
  releaseFixture,
  remoteGit,
  remoteRefs,
  runRecovery,
  runRelease,
  runReleaseAfterChange,
  runReleaseWithLostPushResult,
  runReleaseWithMovingMain,
  updateLockfile,
  writeManifest,
} from "./deploy-release-fixtures.mjs";

// --- deploy-release.sh -----------------------------------------------------

test("an empty plan publishes no changeset file artifact", { skip }, (t) => {
  const { work } = releaseFixture(t);
  const plan = planRelease(work);
  assert.equal(plan.outputs.has_changesets, "false");
  assert.equal(plan.outputs.has_servers, "false");
  assert.equal(plan.outputs.has_static_sites, "false");
  assert.equal(plan.outputs.has_binaries, "false");
  assert.deepEqual(plan.ids, { changesets: [], consumedChangesets: [] });
  assert.ok(!existsSync(plan.file));
});

test(
  "release rejects missing or invalid metadata before changing anything",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    const before = remoteRefs(remote);
    const blobs = changesetBlobs(work, sha);
    for (const contents of invalidChangesetPlans(sha, blobs, "one")) {
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        CHANGESET_PLAN_FILE: invalidPlanFile(t, contents),
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(
        result.stdout,
        /CHANGESET_PLAN_FILE is missing|Invalid changeset plan/,
      );
      assert.equal(remoteRefs(remote), before);
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "status", "--porcelain"), "");
    }
  },
);

test("release pushes the version commit and tags atomically", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
  const result = runRelease(work, sha, [
    { name: "a", version: "0.0.1" },
    { name: "b", version: "0.0.1" },
  ]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(remoteGit(remote, "tag"), "a@0.0.1\nb@0.0.1");
  for (const tag of ["a@0.0.1", "b@0.0.1"]) {
    assert.equal(remoteGit(remote, "rev-parse", `${tag}^{commit}^`), sha);
    assert.equal(
      remoteGit(remote, "rev-parse", `${tag}^{commit}`),
      remoteGit(remote, "rev-parse", "main"),
    );
  }
  assert.match(
    remoteGit(remote, "show", "main:pkgs/a/package.json"),
    /"version": "0.0.1"/,
  );
  assert.equal(
    remoteGit(remote, "ls-tree", "--name-only", "main", ".changeset/one.md"),
    "",
  );
  assert.match(result.summary, /`a@0.0.1`/);
  assert.match(result.summary, /`b@0.0.1`/);
});

test(
  "release wraps each tag in backticks in the version commit message",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t, { pages: true });
    const sha = addChangeset(work, "one", {
      "@apps/docs": "patch",
      a: "patch",
    });
    const result = runRelease(work, sha, [
      { name: "@apps/docs", version: "0.0.1" },
      { name: "a", version: "0.0.1" },
    ]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const message = remoteGit(remote, "log", "-1", "--format=%B", "main");
    assert.match(message, /^- `@apps\/docs@0\.0\.1`$/m);
    assert.match(message, /^- `a@0\.0\.1`$/m);
    // No tag line may hold text outside the backticks, such as a bare scope.
    assert.doesNotMatch(message, /^- [^`]/m);
    // The message formatting does not change the Git tag names.
    assert.equal(remoteGit(remote, "tag"), "@apps/docs@0.0.1\na@0.0.1");
  },
);

test("release formats the changelogs that it writes", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  writeFileSync(
    join(work, ".changeset/one.md"),
    '---\n"a": patch\n---\n\nChange one:\n\n- first\n- second\n',
  );
  commitAll(work, "changeset one");
  git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const sha = git(work, "rev-parse", "HEAD");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const changelog = remoteGit(remote, "show", "main:pkgs/a/CHANGELOG.md");
  assert.match(changelog, /- first/);
  assert.doesNotMatch(changelog, /^[ \t]+$/m);
});

// The `jq` stub fails only the tag extraction; every other call reaches the
// real `jq`.
for (const [name, extraction, error] of [
  ["fails before the first tag", "exit 17", /Could not extract/],
  ["fails after one of two tags", "echo a@0.0.1; exit 17", /Could not extract/],
  [
    "succeeds with one of two tags",
    "echo a@0.0.1; exit 0",
    /Extracted 1 release tags from RELEASES, expected 2/,
  ],
]) {
  test(
    `release stops before versioning when the tag extraction ${name}`,
    { skip },
    (t) => {
      const { dir, remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
      const before = remoteRefs(remote);
      const realJq = execFileSync("sh", ["-c", "command -v jq"], {
        encoding: "utf8",
      }).trim();
      const bin = join(dir, "bin");
      mkdirSync(bin);
      writeFileSync(
        join(bin, "jq"),
        `#!/bin/sh
case "$*" in
  *'@\\(.version)'*) ${extraction} ;;
esac
exec '${realJq}' "$@"
`,
        { mode: 0o755 },
      );

      const result = runRelease(
        work,
        sha,
        [
          { name: "a", version: "0.0.1" },
          { name: "b", version: "0.0.1" },
        ],
        { PATH: `${bin}${delimiter}${baseEnv.PATH}` },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.match(result.stdout, error);
      // `changeset version` did not run and nothing was pushed.
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "status", "--porcelain"), "");
      assert.equal(git(work, "tag"), "");
      assert.equal(remoteRefs(remote), before);
    },
  );
}

test(
  "release leaves all refs unchanged when the remote rejects a tag",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch", b: "patch" });
    const before = remoteRefs(remote);
    writeFileSync(
      join(remote, "hooks/update"),
      `#!/bin/sh
if [ "$1" = "refs/tags/a@0.0.1" ]; then
  echo "Fixture rejected refs/tags/a@0.0.1" >&2
  exit 1
fi
exit 0
`,
      { mode: 0o755 },
    );

    const result = runRelease(work, sha, [
      { name: "a", version: "0.0.1" },
      { name: "b", version: "0.0.1" },
    ]);
    assert.match(result.stderr, /Fixture rejected refs\/tags\/a@0\.0\.1/);
    assert.equal(
      remoteRefs(remote),
      before,
      "the remote refs must match the snapshot",
    );
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /The push was rejected although main did not move\./,
    );
  },
);

test("release consumes none-only changesets without tags", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "none", { a: "none" });
  const result = runRelease(work, sha, []);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(remoteGit(remote, "tag"), "");
  assert.equal(
    remoteGit(remote, "ls-tree", "--name-only", "main", ".changeset/none.md"),
    "",
  );
  assert.match(result.summary, /No tags/);
});

test(
  "release fails when changeset version creates its own commit",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    // The repository config sets `commit: false`. Switch it on to make
    // Changesets commit the versions itself, as a misconfiguration would.
    writeFileSync(
      join(work, ".changeset/config.json"),
      JSON.stringify({ ...JSON.parse(changesetConfig), commit: true }),
    );
    commitAll(work, "enable the Changesets commit setting");
    git(work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
    const sha = addChangeset(work, "one", { a: "patch" });
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(result.stdout, /::error::changeset version created a commit/);
    assert.match(result.stdout, /`commit` setting.*must be false/);
    assert.notEqual(git(work, "rev-parse", "HEAD"), sha);
    assert.equal(remoteRefs(remote), before);
    assert.equal(remoteGit(remote, "tag"), "");
  },
);

test(
  "release skips the commit when only ignored packages changed",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "native", { "@apps/delidev": "patch" });
    const plan = planRelease(work);
    assert.deepEqual(plan.blobs, changesetBlobs(work, sha));
    assert.deepEqual(plan.consumedBlobs, {});
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, plan.releases, {
      CHANGESET_PLAN_FILE: plan.file,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /changed nothing/);
    assert.equal(remoteRefs(remote), before);
  },
);

test(
  "release writes the version of a native app to its Cargo and Tauri files",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    // The fixture ignores the app. Select it, as the repository config does.
    writeFileSync(
      join(work, ".changeset/config.json"),
      JSON.stringify({ ...JSON.parse(changesetConfig), ignore: [] }),
    );
    const native = join(work, "apps/delidev/src-tauri");
    mkdirSync(native);
    writeFileSync(
      join(work, "apps/delidev/package.json"),
      '{\n  "name": "@apps/delidev",\n  "version": "0.0.1",\n  "private": true\n}\n',
    );
    const crate = 'name = "delidev"\nversion = "0.0.1"\n';
    writeFileSync(join(native, "Cargo.toml"), `[package]\n${crate}`);
    writeFileSync(join(work, "Cargo.lock"), `[[package]]\n${crate}`);
    writeFileSync(
      join(native, "tauri.conf.json"),
      '{\n  "productName": "DeliDev",\n  "version": "0.0.1"\n}\n',
    );
    commitAll(work, "native app");
    const sha = addChangeset(work, "native", { "@apps/delidev": "minor" });
    const result = runRelease(work, sha, [
      { name: "@apps/delidev", version: "0.1.0" },
    ]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    for (const file of [
      "apps/delidev/package.json",
      "apps/delidev/src-tauri/Cargo.toml",
      "apps/delidev/src-tauri/tauri.conf.json",
      "Cargo.lock",
    ]) {
      assert.match(
        remoteGit(remote, "show", `@apps/delidev@0.1.0:${file}`),
        /"?version"?(?:: | = )"0\.1\.0"/,
        file,
      );
    }
  },
);

test(
  "release keeps tags on the deployed tree when main moved",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(dir, remote, "pkgs/b/later.txt", "not deployed\n");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(result.stdout, /main moved during the deployment/);
    // The tag holds the deployed tree; main has the later commit and the bump.
    assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
    assert.throws(() =>
      remoteGit(remote, "cat-file", "-e", "a@0.0.1:pkgs/b/later.txt"),
    );
    assert.equal(
      remoteGit(remote, "show", "main:pkgs/b/later.txt"),
      "not deployed",
    );
    assert.match(
      remoteGit(remote, "show", "main:pkgs/a/package.json"),
      /"version": "0.0.1"/,
    );
  },
);

test(
  "release keeps changesets merged during the deployment pending",
  { skip },
  (t) => {
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(
      dir,
      remote,
      ".changeset/later.md",
      '---\n"b": patch\n---\n\nLater.\n',
    );
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(
      remoteGit(
        remote,
        "ls-tree",
        "--name-only",
        "main",
        ".changeset/later.md",
      ),
      ".changeset/later.md",
    );
    assert.match(
      remoteGit(remote, "show", "main:pkgs/b/package.json"),
      /"version": "0.0.0"/,
    );
  },
);

test("release fails at once when a tag already exists", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "none" });
  git(work, "tag", "a@0.0.0");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.0" }]);
  assert.equal(result.status, 1);
  assert.match(result.stdout, /Tag a@0.0.0 already exists/);
  assert.equal(remoteGit(remote, "rev-parse", "main"), sha);
});

test("release stops when main withdrew a planned changeset", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  // Another clone deletes the planned changeset while the run deploys.
  const other = join(dir, "withdraw");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  git(other, "rm", "--quiet", ".changeset/one.md");
  commitAll(other, "withdraw changeset");
  git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  const withdrawn = remoteGit(remote, "rev-parse", "main");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 1);
  assert.match(
    result.stdout,
    /\.changeset\/one\.md changed or was removed on main/,
  );
  assert.equal(remoteGit(remote, "rev-parse", "main"), withdrawn);
  assert.equal(remoteGit(remote, "tag"), "");
});

test("release does not restore a rewound main", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const before = git(work, "rev-parse", "HEAD");
  const sha = addChangeset(work, "one", { a: "patch" });
  // A maintainer rewinds main to the commit before the deployed revision.
  const other = join(dir, "rewind");
  git(dir, "clone", "--quiet", "--branch", "main", remote, other);
  git(
    other,
    "push",
    "--quiet",
    "--force",
    "origin",
    `${before}:refs/heads/main`,
  );
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
  assert.equal(result.status, 1);
  assert.ok(
    result.stdout.includes(
      `main was rewound or rewritten from expected tip ${sha} to fetched tip ${before}.`,
    ),
    result.stdout + result.stderr,
  );
  assert.equal(remoteGit(remote, "rev-parse", "main"), before);
  assert.equal(remoteGit(remote, "tag"), "");
});

for (const movement of ["rewind", "rewrite", "fast-forward"]) {
  test(
    `release handles a ${movement} of main before the second push`,
    { skip },
    (t) => {
      const { dir, remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch" });
      const other = moveMain(dir, remote, "pkgs/b/later.txt", "not deployed\n");
      const firstTip = git(other, "rev-parse", "HEAD");
      let secondTip = sha;
      if (movement !== "rewind") {
        if (movement === "rewrite") git(other, "reset", "--hard", sha);
        writeFileSync(join(other, "pkgs/b/newer.txt"), "new main change\n");
        commitAll(other, "change main before the second push");
        secondTip = git(other, "rev-parse", "HEAD");
      }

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
  if [[ "$(wc -l < "$RELEASE_TEST_PUSH_LOG")" -eq 2 ]]; then
    git -C "$RELEASE_TEST_OTHER" push --quiet --force-with-lease="refs/heads/main:$RELEASE_TEST_FIRST_TIP" origin "$RELEASE_TEST_SECOND_TIP:refs/heads/main"
  fi
fi
exec git "$@"
`,
        { mode: 0o755 },
      );
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        PATH: `${bin}${delimiter}${baseEnv.PATH}`,
        DEPLOY_RELEASE_MAX_ATTEMPTS: "3",
        RELEASE_TEST_PATH: baseEnv.PATH,
        RELEASE_TEST_PUSH_LOG: pushLog,
        RELEASE_TEST_OTHER: other,
        RELEASE_TEST_FIRST_TIP: firstTip,
        RELEASE_TEST_SECOND_TIP: secondTip,
      });

      const advances = movement === "fast-forward";
      assert.equal(
        result.status,
        advances ? 0 : 1,
        result.stdout + result.stderr,
      );
      assert.deepEqual(
        readFileSync(pushLog, "utf8").trimEnd().split("\n"),
        [sha, firstTip, ...(advances ? [secondTip] : [])].map(
          (tip) => `--force-with-lease=refs/heads/main:${tip}`,
        ),
      );
      if (advances) {
        assert.equal(remoteGit(remote, "rev-parse", "main^"), secondTip);
        assert.equal(remoteGit(remote, "cat-file", "-t", "a@0.0.1"), "tag");
        assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
      } else {
        assert.ok(
          result.stdout.includes(
            `main was rewound or rewritten from expected tip ${firstTip} to fetched tip ${secondTip}.`,
          ),
          result.stdout + result.stderr,
        );
        assert.equal(remoteGit(remote, "rev-parse", "main"), secondTip);
        assert.equal(remoteGit(remote, "tag"), "");
      }
    },
  );
}

test("release accepts changed package manifests on main", { skip }, (t) => {
  for (const [name, change] of [
    [
      "a new workspace dependency and lockfile",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:*" },
        });
        updateLockfile(other);
      },
    ],
    [
      "a dependency by relative path",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:../a" },
        });
        updateLockfile(other);
      },
    ],
    [
      "a removed package",
      (other) => {
        git(other, "mv", "pkgs/b/package.json", "pkgs/b/package.disabled");
        updateLockfile(other);
      },
    ],
  ]) {
    const { remote, result, sha, tip } = runReleaseAfterChange(t, change);
    assert.equal(result.status, 0, name + result.stdout + result.stderr);
    assert.match(result.stdout, /main changed package manifests/, name);
    assert.equal(remoteGit(remote, "rev-parse", "main^"), tip, name);
    assert.match(
      remoteGit(remote, "show", "main:pkgs/a/package.json"),
      /"version": "0\.0\.1"/,
    );
    // The tag keeps the deployed revision and not the changes of `main`.
    assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
    assert.equal(
      remoteGit(remote, "show", "main:pnpm-lock.yaml"),
      remoteGit(remote, "show", `${tip}:pnpm-lock.yaml`),
      name,
    );
  }
});

test("release updates a stale lockfile of main", { skip }, (t) => {
  // The new manifest is on `main` without its lockfile entry. The replay adds
  // it, as the version commit does for a changed workspace range.
  const { remote, result } = runReleaseAfterChange(t, (other) => {
    mkdirSync(join(other, "pkgs/c"));
    writeManifest(other, "pkgs/c/package.json", {
      name: "c",
      version: "0.0.0",
      private: true,
      dependencies: { a: "workspace:*" },
    });
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(
    remoteGit(remote, "show", "main:pnpm-lock.yaml"),
    /^ {2}pkgs\/c:$/m,
  );
  assert.match(
    remoteGit(remote, "log", "-1", "--format=%B", "main"),
    /^Deployed revision: /m,
  );
});

test("release stops when the versions do not fit main", { skip }, (t) => {
  for (const [name, change, message] of [
    [
      "an exact range on the old version",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { a: "workspace:0.0.0" },
        });
        updateLockfile(other);
      },
      /pkgs\/b\/package\.json on main has the range a@workspace:0\.0\.0, .* Start a new deployment/,
    ],
    [
      "an exact range of an alias on the old version",
      (other) => {
        writeManifest(other, "pkgs/b/package.json", {
          name: "b",
          version: "0.0.0",
          private: true,
          dependencies: { alias: "workspace:a@0.0.0" },
        });
        updateLockfile(other);
      },
      /pkgs\/b\/package\.json on main has the range a@workspace:0\.0\.0, /,
    ],
    [
      // Git applies the version to the renamed file.
      "a released package that main removed",
      (other) =>
        git(other, "mv", "pkgs/a/package.json", "pkgs/a/package.disabled"),
      /main has no package manifest for a@0\.0\.1 after the replay|conflicts with main/,
    ],
    [
      "another version of the released package",
      (other) =>
        writeManifest(other, "pkgs/a/package.json", {
          name: "a",
          version: "0.5.0",
          private: true,
        }),
      /The version commit conflicts with main \(pkgs\/a\/package\.json\)/,
    ],
  ]) {
    const { remote, result, tip } = runReleaseAfterChange(t, change);
    assert.equal(result.status, 1, name + result.stdout + result.stderr);
    assert.match(result.stdout, message, name);
    assert.equal(remoteGit(remote, "rev-parse", "main"), tip, name);
    assert.equal(remoteGit(remote, "tag"), "", name);
  }
});

test(
  "release rejects a missing release list before changing anything",
  { skip },
  (t) => {
    const { remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    for (const releases of ["", "null", "{}"]) {
      const result = spawnSync("bash", [release], {
        cwd: work,
        encoding: "utf8",
        env: {
          ...baseEnv,
          RELEASES: releases,
          CHANGESET_PLAN_FILE: writeChangesetPlan(
            dirname(work),
            sha,
            changesetBlobs(work, sha),
          ),
          SHA: sha,
        },
      });
      assert.equal(result.status, 1, JSON.stringify(releases));
      assert.match(result.stdout, /RELEASES is not a JSON list/);
    }
    assert.equal(remoteGit(remote, "rev-parse", "main"), sha);
    assert.equal(git(work, "status", "--porcelain"), "");
  },
);

test("release stops when main changed the prerelease state", { skip }, (t) => {
  // Add, edit, remove and rename `.changeset/pre.json` between the deployed
  // revision and the fetched tip. Each case needs its own checkout.
  const pre = `${JSON.stringify({ mode: "exit", tag: "beta", initialVersions: { a: "0.0.0", b: "0.0.0" }, changesets: [] }, null, 2)}\n`;
  for (const [name, prepare, change] of [
    [
      "add",
      () => {},
      (other) => writeFileSync(join(other, ".changeset/pre.json"), pre),
    ],
    [
      "edit",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) =>
        writeFileSync(
          join(other, ".changeset/pre.json"),
          pre.replace("beta", "rc"),
        ),
    ],
    [
      "remove",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) => rmSync(join(other, ".changeset/pre.json")),
    ],
    [
      "rename",
      (work) => writeFileSync(join(work, ".changeset/pre.json"), pre),
      (other) =>
        renameSync(
          join(other, ".changeset/pre.json"),
          join(other, ".changeset/pre.disabled"),
        ),
    ],
  ]) {
    const { dir, remote, work } = releaseFixture(t);
    prepare(work);
    const sha = addChangeset(work, "one", { a: "patch" });
    const other = join(dir, `pre-${name}`);
    git(dir, "clone", "--quiet", "--branch", "main", remote, other);
    change(other);
    commitAll(other, `pre ${name}`);
    git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 1, name + result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /main changed the Changesets settings during the deployment \(\.changeset\/pre\.json\)/,
      name,
    );
    assert.equal(remoteGit(remote, "tag"), "", name);
  }
});

test(
  "release replays the version commit after unrelated changes",
  { skip },
  (t) => {
    // Control for the prerelease state check: a `.changeset` file that is not
    // `config.json` or `pre.json` does not stop the retry.
    const { dir, remote, work } = releaseFixture(t);
    const sha = addChangeset(work, "one", { a: "patch" });
    moveMain(dir, remote, "moved.txt", "moved\n");
    const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }]);
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(remoteGit(remote, "cat-file", "-t", "a@0.0.1"), "tag");
  },
);

function assertLandedReleaseReported(result, remote, sha, movedTip = null) {
  assert.equal(result.status, 1, result.stdout + result.stderr);
  assert.match(result.stdout, /the version commit and tags are on the remote/);
  assert.match(
    result.stdout,
    /Rerun the failed job of this run; do not start a new deployment\./,
  );
  assert.doesNotMatch(result.stdout + result.stderr, /not pushed/);
  assert.equal(remoteGit(remote, "cat-file", "-t", "a@0.0.1"), "tag");
  assert.equal(remoteGit(remote, "rev-parse", "a@0.0.1^{commit}^"), sha);
  assert.equal(remoteGit(remote, "rev-parse", "main^"), movedTip ?? sha);
}

test(
  "release reports a landed push when the push result is lost",
  { skip },
  (t) => {
    const { remote, result, sha } = runReleaseWithLostPushResult(t);
    assertLandedReleaseReported(result, remote, sha);
  },
);

test(
  "release reports a landed push on the last allowed attempt",
  { skip },
  (t) => {
    const { remote, result, sha } = runReleaseWithLostPushResult(t, {
      DEPLOY_RELEASE_MAX_ATTEMPTS: "1",
    });
    assertLandedReleaseReported(result, remote, sha);
  },
);

test(
  "release reports a landed replayed push after main moved",
  { skip },
  (t) => {
    const { movedTip, pushes, remote, result, sha } =
      runReleaseWithLostPushResult(t, { movedBefore: true });
    assert.equal(pushes, 2);
    assertLandedReleaseReported(result, remote, sha, movedTip);
  },
);

test("release stops when main keeps moving", { skip }, (t) => {
  const { dir, remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  moveMain(dir, remote, "moved.txt", "moved\n");
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    DEPLOY_RELEASE_MAX_ATTEMPTS: "1",
  });
  assert.equal(result.status, 1);
  assert.match(result.stdout, /main kept moving/);
  assert.equal(remoteGit(remote, "tag"), "");
});

for (const [limit, attempts] of [
  [undefined, 5],
  ["7", 7],
  ["010", 10],
  ["08", 8],
  ["09", 9],
]) {
  test(
    `release stops after ${attempts} push attempts for limit ${limit ?? "<unset>"}`,
    { skip },
    (t) => {
      const { result, pushes, remote } = runReleaseWithMovingMain(
        t,
        limit === undefined ? {} : { DEPLOY_RELEASE_MAX_ATTEMPTS: limit },
      );
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.equal(pushes, attempts);
      assert.ok(
        result.stdout.includes(
          `the version commit and tags were not pushed after ${attempts} attempts.`,
        ),
        result.stdout + result.stderr,
      );
      assert.ok(
        result.stdout.includes(`(attempt ${attempts - 1} of ${attempts}).`),
        result.stdout + result.stderr,
      );
      assert.equal(remoteGit(remote, "tag"), "");
    },
  );
}

for (const limit of [
  "",
  "abc",
  "0",
  "000",
  "-1",
  "+1",
  "1.5",
  "0x10",
  " 3",
  "3 ",
  "99999999999999999999",
]) {
  test(
    `release rejects the attempt limit ${JSON.stringify(limit)} before any release step`,
    { skip },
    (t) => {
      const { remote, work } = releaseFixture(t);
      const sha = addChangeset(work, "one", { a: "patch" });
      const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
        DEPLOY_RELEASE_MAX_ATTEMPTS: limit,
      });
      assert.equal(result.status, 1, result.stdout + result.stderr);
      assert.ok(
        result.stdout.includes(
          "::error::DEPLOY_RELEASE_MAX_ATTEMPTS must be a positive decimal integer in range.",
        ),
        result.stdout + result.stderr,
      );
      // No version commit, tag or push happened.
      assert.equal(git(work, "rev-parse", "HEAD"), sha);
      assert.equal(git(work, "tag"), "");
      assert.equal(remoteGit(remote, "tag"), "");
    },
  );
}

// --- release-recovery.sh ---------------------------------------------------

test("release records the run of the deployment", { skip }, (t) => {
  const { remote, work } = releaseFixture(t);
  const sha = addChangeset(work, "one", { a: "patch" });
  const result = runRelease(work, sha, [{ name: "a", version: "0.0.1" }], {
    GITHUB_RUN_ID: "42",
  });
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const message = remoteGit(remote, "log", "-1", "--format=%B", "main");
  assert.match(message, /^Deployed revision: [0-9a-f]{40}$/m);
  assert.match(message, /^Deployment run: 42$/m);
});

test("recovery accepts a release that already landed", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true");
  assert.ok(result.refsUnchanged);
  assert.match(result.summary, /Recovered/);
  assert.match(result.summary, /`a@0.0.1`/);
  // The planned revision stays checked out and nothing was committed.
  assert.equal(git(state.work, "rev-parse", "HEAD"), state.sha);
});

test("recovery accepts a cherry-picked version commit", { skip }, (t) => {
  const state = landedRelease(t, { moved: true });
  const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
  assert.notEqual(tagged, remoteGit(state.remote, "rev-parse", "main"));
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true");
  assert.ok(result.refsUnchanged);
});

test("recovery accepts packages that main moved", { skip }, (t) => {
  const state = landedRelease(t, { movedPackage: true, multi: true });
  assert.match(
    remoteGit(state.remote, "show", "main:pkgs/new-a/package.json"),
    /"version": "0\.0\.1"/,
  );
  const result = runRecovery(t, state);
  assert.equal(
    result.recovered,
    "recovered=true",
    result.stdout + result.stderr,
  );
  assert.ok(result.refsUnchanged);
});

test(
  "recovery accepts a changelog that main added during the deployment",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    const path = "pkgs/a/CHANGELOG.md";
    const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
    const main = remoteGit(state.remote, "rev-parse", "main");
    assert.notEqual(tagged, main);
    // The tagged commit adds the changelog, the copy on `main` modifies it.
    const status = (commit) =>
      remoteGit(
        state.remote,
        "diff-tree",
        "-r",
        "--no-renames",
        "--no-commit-id",
        "--name-status",
        `${commit}~1`,
        commit,
      )
        .split("\n")
        .find((line) => line.endsWith(`\t${path}`))
        ?.split("\t")[0];
    assert.equal(status(tagged), "A");
    assert.equal(status(main), "M");
    const result = runRecovery(t, state);
    assert.equal(
      result.recovered,
      "recovered=true",
      result.stdout + result.stderr,
    );
    assert.ok(result.refsUnchanged);
    assert.equal(git(state.work, "rev-parse", "HEAD"), state.sha);
  },
);

for (const moved of [false, true]) {
  const mode = moved ? "cherry-picked" : "direct";
  test(
    `recovery accepts a ${mode} SandRun release with an ignored changeset`,
    { skip },
    (t) => {
      const state = landedRelease(t, { mixed: true, moved });
      const { remote, sha, tag, blobs, consumedBlobs } = state;
      const planned = changesetBlobs(state.work, sha);
      const { native, ...consumed } = planned;
      assert.ok(native);
      assert.deepEqual(Object.keys(consumed), ["empty", "none", "one"]);
      assert.deepEqual(blobs, planned);
      assert.deepEqual(consumedBlobs, consumed);
      assert.equal(state.hasBinaries, "true");
      // The patch changeset advances the current CLI version by one patch.
      const current = JSON.parse(
        readFileSync(join(state.work, "cmds/delino/package.json"), "utf8"),
      ).version;
      const [major, minor, patch] = current.split(".").map(Number);
      assert.deepEqual(state.releases, [
        { name: "delino-cli", version: `${major}.${minor}.${patch + 1}` },
      ]);
      for (const id of Object.keys(consumed)) {
        assert.equal(
          remoteGit(remote, "ls-tree", "main", `.changeset/${id}.md`),
          "",
        );
      }
      assert.equal(
        remoteGit(remote, "rev-parse", "main:.changeset/native.md"),
        native,
      );
      assert.equal(remoteGit(remote, "cat-file", "-t", tag), "tag");
      assert.equal(
        remoteGit(remote, "rev-parse", `${tag}^{commit}`) ===
          remoteGit(remote, "rev-parse", "main"),
        !moved,
      );

      const result = runRecovery(t, state);
      assert.equal(
        result.recovered,
        "recovered=true",
        result.stdout + result.stderr,
      );
      assert.ok(result.refsUnchanged);
    },
  );
}

test(
  "release rejects a changed ignored changeset when main moves",
  { skip },
  (t) => {
    const { dir, remote, work, sha, releases, file } = landedRelease(t, {
      mixed: true,
      land: false,
    });
    moveMain(
      dir,
      remote,
      ".changeset/native.md",
      '---\n"@apps/delidev": patch\n---\n\nChanged.\n',
    );
    const before = remoteRefs(remote);
    const result = runRelease(work, sha, releases, {
      CHANGESET_PLAN_FILE: file,
    });
    assert.equal(result.status, 1, result.stdout + result.stderr);
    assert.match(
      result.stdout,
      /\.changeset\/native\.md changed or was removed on main/,
    );
    assert.equal(remoteRefs(remote), before);
  },
);

test(
  "recovery rejects a release that leaves an expected changeset pending",
  { skip },
  (t) => {
    const state = landedRelease(t, { mixed: true });
    const { work, sha } = state;
    git(work, "fetch", "--quiet", "origin", "main");
    git(work, "checkout", "--quiet", "--detach", "FETCH_HEAD");
    git(
      work,
      "restore",
      "--source",
      sha,
      "--staged",
      "--worktree",
      ".changeset/one.md",
    );
    git(work, ...identity, "commit", "--quiet", "--amend", "--no-edit");
    git(work, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    git(work, "checkout", "--quiet", "--detach", sha);

    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /\.changeset\/one\.md is not consumed by the version commit/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test(
  "recovery requires valid metadata with consumed entries",
  { skip },
  (t) => {
    const state = landedRelease(t);
    for (const contents of invalidChangesetPlans(
      state.sha,
      state.blobs,
      "one",
    )) {
      const result = runRecovery(t, state, {
        env: { CHANGESET_PLAN_FILE: invalidPlanFile(t, contents) },
      });
      assert.equal(result.recovered, "recovered=false");
      assert.match(result.stdout, /changeset plan is missing or invalid/);
      assert.ok(result.refsUnchanged);
    }
    const emptyConsumed = writeChangesetPlan(
      scratch(t),
      state.sha,
      state.blobs,
      {},
    );
    const result = runRecovery(t, state, {
      env: { CHANGESET_PLAN_FILE: emptyConsumed },
    });
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /changeset plan has no readable consumed entries/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test("recovery proves nothing when the push never landed", { skip }, (t) => {
  const state = landedRelease(t, { land: false });
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not exactly one|missing on the remote/);
  assert.ok(result.refsUnchanged);
});

test("recovery needs a rerun", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { env: { GITHUB_RUN_ATTEMPT: "1" } });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not a rerun/);
});

test("recovery rejects a version commit of another run", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { env: { GITHUB_RUN_ID: "556" } });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not exactly one/);
});

test("recovery rejects a missing tag", { skip }, (t) => {
  const state = landedRelease(t);
  remoteGit(state.remote, "tag", "--delete", "a@0.0.1");
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /tag a@0\.0\.1 is missing/);
});

// The `jq` stub fails only one listing of the planned releases; every other
// call reaches the real `jq`. The tag listing prints `name@version` and the
// version listing prints tab-separated rows. A failed listing must never count as a
// proof, even when it printed some of the rows before it failed.
for (const [name, listing, extraction, error] of [
  [
    "fails before the first tag",
    "@\\(.version)",
    "exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "fails after one of two tags",
    "@\\(.version)",
    "echo a@0.0.1; exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "omits a tag without failing",
    "@\\(.version)",
    "echo a@0.0.1; exit 0",
    /listed 1 tags and 2 versions from RELEASES, expected 2/,
  ],
  [
    "fails before the first version",
    "[.name, .version] | @tsv",
    "exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "fails after one of two versions",
    "[.name, .version] | @tsv",
    "printf 'a\\t0.0.1\\n'; exit 17",
    /could not list the planned tags and versions/,
  ],
  [
    "omits a version without failing",
    "[.name, .version] | @tsv",
    "printf 'a\\t0.0.1\\n'; exit 0",
    /listed 2 tags and 1 versions from RELEASES, expected 2/,
  ],
]) {
  test(
    `recovery rejects a plan when the ${listing === "[.name, .version] | @tsv" ? "version" : "tag"} listing ${name}`,
    { skip },
    (t) => {
      const state = landedRelease(t, { multi: true });
      const dir = scratch(t);
      const realJq = execFileSync("sh", ["-c", "command -v jq"], {
        encoding: "utf8",
      }).trim();
      const bin = join(dir, "bin");
      mkdirSync(bin);
      writeFileSync(
        join(bin, "jq"),
        `#!/bin/sh
case "$*" in
  *'${listing}'*) ${extraction} ;;
esac
exec '${realJq}' "$@"
`,
        { mode: 0o755 },
      );
      const result = runRecovery(t, state, {
        env: { PATH: `${bin}${delimiter}${baseEnv.PATH}` },
      });
      assert.equal(result.recovered, "recovered=false", result.stdout);
      assert.match(result.stdout, error);
      assert.ok(result.refsUnchanged);
    },
  );
}

test(
  "recovery keeps accepting a landed plan that advances no version",
  { skip },
  (t) => {
    const state = landedRelease(t, { noRelease: true });
    assert.deepEqual(state.releases, []);
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=true", result.stdout);
    assert.match(result.summary, /No tags/);
    assert.ok(result.refsUnchanged);
  },
);

test("recovery accepts a landed release with several tags", { skip }, (t) => {
  const state = landedRelease(t, { multi: true });
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=true", result.stdout);
  assert.match(result.summary, /`a@0.0.1`/);
  assert.match(result.summary, /`b@0.0.1`/);
  assert.ok(result.refsUnchanged);
});

test("recovery rejects a tag on the wrong commit", { skip }, (t) => {
  const state = landedRelease(t);
  // The tag keeps its message but moved to the deployed revision.
  git(
    state.remote,
    ...identity,
    "tag",
    "--force",
    "--annotate",
    "a@0.0.1",
    "--message",
    `a@0.0.1 deployed from ${state.sha}`,
    state.sha,
  );
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /does not have the deployed revision/);
});

test("recovery rejects a tag of another deployment", { skip }, (t) => {
  const state = landedRelease(t);
  const tagged = remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}");
  git(
    state.remote,
    ...identity,
    "tag",
    "--force",
    "--annotate",
    "a@0.0.1",
    "--message",
    `a@0.0.1 deployed from ${"d".repeat(40)}`,
    tagged,
  );
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not an annotated tag of the deployment/);
});

test("recovery rejects changesets that differ from the plan", { skip }, (t) => {
  const state = landedRelease(t);
  const file = writeChangesetPlan(state.dir, state.sha, {
    one: "e".repeat(40),
  });
  const result = runRecovery(t, { ...state, file });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /not consumed by the version commit/);
});

test("recovery rejects a changeset that exists again", { skip }, (t) => {
  const state = landedRelease(t, { mixed: true });
  // The same file content returns to main, so its blob equals the plan.
  git(state.work, "fetch", "--quiet", "origin", "main");
  git(state.work, "checkout", "--quiet", "--detach", "FETCH_HEAD");
  git(
    state.work,
    "restore",
    "--source",
    state.sha,
    "--worktree",
    ".changeset/one.md",
  );
  commitAll(state.work, "restore changeset");
  git(state.work, "push", "--quiet", "origin", "HEAD:refs/heads/main");
  git(state.work, "checkout", "--quiet", "--detach", state.sha);
  const result = runRecovery(t, state);
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /exists again on the tip of main/);
});

test(
  "recovery rejects a version commit that changes other files",
  { skip },
  (t) => {
    const state = landedRelease(t, { moved: true });
    // The commit on `main` is a copy of the tagged commit with an extra file.
    const other = join(state.dir, "forge");
    git(state.dir, "clone", "--quiet", "--branch", "main", state.remote, other);
    const version = git(other, "rev-parse", "HEAD");
    git(other, "reset", "--quiet", "--hard", `${version}~1`);
    git(other, "cherry-pick", "--no-commit", version);
    writeFileSync(join(other, "extra.txt"), "extra\n");
    git(other, "add", "-A");
    git(other, ...identity, "commit", "--quiet", "--no-verify", "-C", version);
    git(other, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(result.stdout, /change different files/);
  },
);

test(
  "recovery rejects a changelog copy with another path after a status change",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    // Replace the commit on `main` with a copy that changes another path than
    // the tagged commit, although it keeps the version of the package.
    const other = join(state.dir, "forge");
    git(state.dir, "clone", "--quiet", "--branch", "main", state.remote, other);
    const version = git(other, "rev-parse", "HEAD");
    git(other, "reset", "--quiet", "--hard", `${version}~1`);
    git(other, "cherry-pick", "--no-commit", version);
    git(other, "rm", "--quiet", "--cached", "pkgs/a/CHANGELOG.md");
    writeFileSync(join(other, "pkgs/a/OTHER.md"), "other\n");
    git(other, "add", "-A");
    git(other, ...identity, "commit", "--quiet", "--no-verify", "-C", version);
    git(other, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/main");
    const result = runRecovery(t, state);
    assert.equal(result.recovered, "recovered=false");
    assert.match(result.stdout, /change different files/);
    assert.ok(result.refsUnchanged);
  },
);

test(
  "recovery rejects the wrong version after a status change",
  { skip },
  (t) => {
    const state = landedRelease(t, { emptyChangelog: true });
    // Give the planned tag of the wrong version a valid annotation on the
    // tagged commit, so that only the package manifests can refuse the proof.
    git(
      state.remote,
      ...identity,
      "tag",
      "--annotate",
      "a@0.0.2",
      "--message",
      `a@0.0.2 deployed from ${state.sha}`,
      remoteGit(state.remote, "rev-parse", "a@0.0.1^{commit}"),
    );
    const result = runRecovery(t, {
      ...state,
      releases: [{ name: "a", version: "0.0.2" }],
    });
    assert.equal(result.recovered, "recovered=false");
    assert.match(
      result.stdout,
      /a@0\.0\.2 is not the version of a changed package\.json on both the tagged commit and main/,
    );
    assert.ok(result.refsUnchanged);
  },
);

test("recovery rejects a superseding deployment", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, {
    responses: runs(
      [8, "completed", "success"],
      [7, "completed", "success", 2],
    ),
  });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, /run #8 of deploy\.yml started after this run/);
  assert.match(result.stdout, /newer deployment run exists/);
  assert.ok(result.refsUnchanged);
});

test("recovery rejects incomplete workflow run history", { skip }, (t) => {
  const state = landedRelease(t);
  const result = runRecovery(t, state, { responses: runHistoryAtLimit() });
  assert.equal(result.recovered, "recovered=false");
  assert.match(result.stdout, runHistoryLimitError);
  assert.ok(result.refsUnchanged);
});

test(
  "release refuses a checkout that is not the deployed revision",
  { skip },
  (t) => {
    const { work } = releaseFixture(t);
    addChangeset(work, "one", { a: "patch" });
    const result = runRelease(work, "0".repeat(40), []);
    assert.equal(result.status, 1);
    assert.match(result.stdout, /HEAD is not the deployed revision/);
  },
);
