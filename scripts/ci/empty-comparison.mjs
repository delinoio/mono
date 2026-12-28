// SPDX-License-Identifier: Apache-2.0
import { execFileSync } from "node:child_process";

// Git resolves the built-in empty tree without writing or fetching an object.
export function emptyTreeSha(cwd) {
  return execFileSync("git", ["hash-object", "-t", "tree", "--stdin"], {
    cwd,
    encoding: "utf8",
    input: "",
    stdio: ["pipe", "pipe", "pipe"],
  }).trim();
}
