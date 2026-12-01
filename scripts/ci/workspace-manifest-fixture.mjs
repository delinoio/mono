// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";

export const WORKSPACE_MANIFEST_NAME = "pnpm-workspace.yaml";
export const WORKSPACE_PACKAGES_KEY = "packages:";

// A supported workspace glob has a plain directory path followed by "/*".
const WORKSPACE_GLOB_PATTERN =
  /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)\/\*$/;
// A single package entry has only a plain directory path.
const WORKSPACE_DIR_PATTERN = /^([^*/\s!.][^*/\s!]*(?:\/[^*/\s!.][^*/\s!]*)*)$/;

// Reads the supported "<root>/*" globs and single package directories from the
// `packages:` block. Entries can use quotes, trailing comments, or a split line.
export function parseWorkspaceEntries(lines) {
  const start = lines.findIndex(
    (line) => line.trimEnd() === WORKSPACE_PACKAGES_KEY,
  );
  assert.notEqual(
    start,
    -1,
    `${WORKSPACE_MANIFEST_NAME} has no packages block`,
  );
  const entries = [];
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
    const markerLine = index;
    const [, indent, inlineValue] = entryMatch;
    const split = blankOrComment.test(inlineValue);
    let value = inlineValue;
    if (split) {
      do {
        index++;
      } while (index < lines.length && blankOrComment.test(lines[index]));
      value = lines[index] ?? "";
      if (value.search(/\S/) <= indent.length) {
        throw new Error(
          `${WORKSPACE_MANIFEST_NAME}:${markerLine + 1} workspace entry has no scalar after -`,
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
    entries.push({
      directory: (globMatch ?? dirMatch)[1],
      glob: Boolean(globMatch),
      markerLine,
      scalarLine: index,
      indent,
    });
  }
  return entries;
}
