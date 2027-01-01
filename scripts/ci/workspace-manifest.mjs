// SPDX-License-Identifier: Apache-2.0
//
// Workspace manifest parser shared by the CI tests that cross-check
// `pnpm-workspace.yaml` against the planner and copy workspace packages into
// isolated fixtures.
import assert from "node:assert/strict";

export const WORKSPACE_MANIFEST_NAME = "pnpm-workspace.yaml";
export const WORKSPACE_PACKAGES_KEY = "packages:";

// A planner-supported workspace glob is exactly "<root>/*": a plain directory
// path of one or more segments (such as "apps" or "protos/delino") followed by
// a single-level wildcard. Anything else (negation, "**", relative prefixes,
// bare directories) is not understood by the planner's workspace manifest
// selector.
const WORKSPACE_GLOB_PATTERN =
  /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)\/\*$/;
// A planner-supported single package entry is a plain directory path of one
// or more segments without a wildcard (such as "cmds/delino"). The planner
// lists these directories in `workspacePackageDirs`.
const WORKSPACE_DIR_PATTERN = /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)$/;

// Reads the supported "<root>/*" globs and single package directories from the
// `packages:` block. Entries can use quotes, trailing comments, or a split line.
export function workspaceEntries(manifest) {
  const lines = manifest.split(/\r?\n/);
  const start = lines.findIndex(
    (line) => line.trimEnd() === WORKSPACE_PACKAGES_KEY,
  );
  assert.notEqual(
    start,
    -1,
    `${WORKSPACE_MANIFEST_NAME} has no packages block`,
  );
  const roots = [];
  const dirs = [];
  const blankOrComment = /^\s*(#.*)?$/;
  for (let index = start + 1; index < lines.length; index++) {
    const line = lines[index];
    // Blank and comment-only lines, at any indentation, do not end the block.
    if (blankOrComment.test(line)) {
      continue;
    }
    if (/^\S/.test(line)) {
      break;
    }
    const entryMatch = line.match(/^(\s*)-(?=\s|$)(.*)$/);
    if (!entryMatch) {
      continue;
    }
    const [, indent, inlineValue] = entryMatch;
    const split = blankOrComment.test(inlineValue);
    let value = inlineValue;
    if (split) {
      const markerLine = index + 1;
      do {
        index++;
      } while (index < lines.length && blankOrComment.test(lines[index]));
      value = lines[index] ?? "";
      if (value.search(/\S/) <= indent.length) {
        throw new Error(
          `${WORKSPACE_MANIFEST_NAME}:${markerLine} workspace entry has no scalar after -`,
        );
      }
    }
    let entry = value.replace(/\s+#.*$/, "").trim();
    const quoted = entry.match(/^(['"])(.*)\1$/);
    if (quoted) {
      entry = quoted[2];
    }
    const globMatch = entry.match(WORKSPACE_GLOB_PATTERN);
    const dirMatch = entry.match(WORKSPACE_DIR_PATTERN);
    // Reject YAML structure that the path patterns could accept as a string.
    const unsupportedSplitValue =
      split && !quoted && /^[-?:](?:\s|$)|^[\[\]{}&|>]|:(?:\s|$)/.test(entry);
    if ((!globMatch && !dirMatch) || unsupportedSplitValue) {
      throw new Error(
        `unsupported ${WORKSPACE_MANIFEST_NAME} workspace entry: ${entry}`,
      );
    }
    if (globMatch) {
      roots.push(globMatch[1]);
    } else {
      dirs.push(dirMatch[1]);
    }
  }
  if (roots.length === 0) {
    throw new Error(`${WORKSPACE_MANIFEST_NAME} packages block has no entries`);
  }
  return { roots, dirs };
}
