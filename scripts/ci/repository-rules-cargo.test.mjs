// SPDX-License-Identifier: Apache-2.0
//
// TOML comments and literal strings in the Cargo workspace check.
import assert from "node:assert/strict";
import test from "node:test";
import {
  cargoWorkspaceMembers,
  checkCargoWorkspace,
} from "./repository-rules.mjs";

// The paths that the Cargo check reports for a repository of these manifests.
function reported(manifests) {
  const files = Object.keys(manifests);
  return checkCargoWorkspace({
    files,
    tracked: new Set(files),
    read: (path) => manifests[path],
  }).map(({ path }) => path);
}

const crate = '[package]\nname = "a"\n';

test("comments in the members array are not TOML", () => {
  for (const [members, expected] of [
    ['"a",\n  # "b",', ["a"]],
    ['"a", # a ]\n  "b",', ["a", "b"]],
    ['"a", # "legacy"\n  "b",', ["a", "b"]],
    ['"a", # it\'s \'c\'\n  "b",', ["a", "b"]],
  ]) {
    assert.deepEqual(
      cargoWorkspaceMembers(`[workspace]\nmembers = [\n  ${members}\n]\n`),
      expected,
      members,
    );
  }
});

test("a commented member entry does not make its crate a member", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml":
        '[workspace]\nmembers = [\n  "a",\n  # "b",\n  # "ghost",\n]\n',
      "a/Cargo.toml": crate,
      "b/Cargo.toml": crate,
    }),
    ["b/Cargo.toml"],
  );
});

test("a commented header and literal strings keep explicit membership", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml": "[workspace] # root\nmembers = ['a', \"b\"] # all\n",
      "a/Cargo.toml": crate,
      "b/Cargo.toml": crate,
    }),
    [],
  );
});

test("a commented header in a crate manifest is still a header", () => {
  assert.deepEqual(
    reported({
      "Cargo.toml": '[workspace]\nmembers = ["a"]\n',
      "a/Cargo.toml": `${crate}\n[workspace] # nested\n`,
      "b/Cargo.toml": "[package] # unlisted\n",
    }),
    ["a/Cargo.toml", "b/Cargo.toml"],
  );
});

test("a # inside a string does not start a comment", () => {
  for (const value of [
    '"C#"',
    "'C#'",
    '"a \\" # b"',
    '"""\n# """ ',
    "'''\n# ''' ",
    '"""a """"',
    "'''a ''''",
  ]) {
    assert.deepEqual(
      cargoWorkspaceMembers(
        `[workspace]\nx = [${value}, """y""", '''z''']\nmembers = ["a"]\n`,
      ),
      ["a"],
      value,
    );
  }
  assert.deepEqual(
    cargoWorkspaceMembers("[workspace]\nmembers = [\"a#b\", 'c#d']\n"),
    ["a#b", "c#d"],
  );
});
