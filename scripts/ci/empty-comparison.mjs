// SPDX-License-Identifier: Apache-2.0
//
// The local comparison commit of a push without a prior commit (the first push
// of a branch). The `changes` job creates it, and the `format` job runs in a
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

// Write the exact object bytes. Git wrappers can replace the author and
// committer of `commit-tree` even when the caller sets both identities.
function writeObject(cwd, type, input) {
  return execFileSync("git", ["hash-object", "-w", "-t", type, "--stdin"], {
    cwd,
    encoding: "utf8",
    input,
  }).trim();
}

// This parentless commit stays local and has no branch or tag.
export function createEmptyTreeCommit(cwd) {
  const tree = writeObject(cwd, "tree", "");
  const identity = "CI <ci@example.invalid> 0 +0000";
  return writeObject(
    cwd,
    "commit",
    `tree ${tree}\nauthor ${identity}\ncommitter ${identity}\n\nEmpty comparison\n`,
  );
}
