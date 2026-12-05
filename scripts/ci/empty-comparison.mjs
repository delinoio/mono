// SPDX-License-Identifier: Apache-2.0
//
// The local comparison commit of a push without a prior commit (the first push
// of a branch). The `changes` job creates it, and the `quality` job runs in a
// different checkout that never received the object, so the commit must be
// reconstructible: fixed author, committer, dates and message make every
// checkout produce the same SHA. This module imports nothing from the other CI
// scripts, so both `comparison.mjs` and `format-changed.mjs` can import it
// (`comparison.mjs` already imports `format-changed.mjs`).
import { execFileSync } from "node:child_process";

// The SHA-1 object name of the commit that `createEmptyTreeCommit` writes.
// A test recreates the commit and compares it with this value, so a change to
// the fixed inputs below fails loudly instead of silently diverging between
// the jobs.
export const EMPTY_TREE_COMMIT_SHA = "058f5bd35415d2b8444f7b843a386a491307d1ca";

// Every input of the commit object, so that the SHA does not depend on the
// runner, its Git configuration or the time of the run.
const FIXED_COMMIT_ENVIRONMENT = Object.freeze({
  GIT_AUTHOR_NAME: "CI",
  GIT_AUTHOR_EMAIL: "ci@example.invalid",
  GIT_AUTHOR_DATE: "1970-01-01T00:00:00Z",
  GIT_COMMITTER_NAME: "CI",
  GIT_COMMITTER_EMAIL: "ci@example.invalid",
  GIT_COMMITTER_DATE: "1970-01-01T00:00:00Z",
});

// Every Git call gets an empty standard input, so `hash-object --stdin` hashes
// the empty tree and no call can wait for the runner's input.
const git = (cwd, args, env = process.env) =>
  execFileSync("git", args, { cwd, encoding: "utf8", input: "", env }).trim();

// Writes the parentless empty-tree commit to the object database of `cwd` and
// returns its SHA, which equals `EMPTY_TREE_COMMIT_SHA`. The commit is never
// pushed.
export function createEmptyTreeCommit(cwd) {
  const tree = git(cwd, ["hash-object", "-t", "tree", "--stdin"]);
  return git(
    cwd,
    [
      // A configured signing default must not add a signature to the object.
      "-c",
      "commit.gpgsign=false",
      // A configured legacy `i18n.commitEncoding` adds an `encoding` header to
      // the object and changes its SHA.
      "-c",
      "i18n.commitEncoding=UTF-8",
      "commit-tree",
      tree,
      "-m",
      "Empty comparison",
    ],
    { ...process.env, ...FIXED_COMMIT_ENVIRONMENT },
  );
}
