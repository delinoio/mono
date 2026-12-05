// SPDX-License-Identifier: Apache-2.0

/** The kind of one line of a line diff. */
export enum DiffLineKind {
  Same = "same",
  Removed = "removed",
  Added = "added",
}

export interface DiffLine {
  kind: DiffLineKind;
  text: string;
}

/**
 * Above this many line pairs, skip the search for common lines. If the
 * text differs, show the old text as removed and the new text as added.
 */
export const MAX_DIFF_CELLS = 250_000;

enum LineEnding {
  None,
  LF,
  CRLF,
}

interface TextLine {
  text: string;
  ending: LineEnding;
}

function splitLines(text: string): TextLine[] {
  const parts = text.split("\n");
  const lastPart = parts.length - 1;
  if (parts[lastPart] === "") parts.pop();
  return parts.map((part, index) => {
    if (index === lastPart) return { text: part, ending: LineEnding.None };
    if (part.endsWith("\r")) {
      return { text: part.slice(0, -1), ending: LineEnding.CRLF };
    }
    return { text: part, ending: LineEnding.LF };
  });
}

function lineEndingChanged(a: TextLine, b: TextLine): boolean {
  return (
    a.ending !== LineEnding.None &&
    b.ending !== LineEnding.None &&
    a.ending !== b.ending
  );
}

/**
 * Without the LCS, compare endings only on matches that need no search: the
 * common prefix and suffix, then lines whose text occurs exactly once on each
 * side of the remaining lines, then (for sides with the same line count)
 * lines at the same position with equal text, then the lines whose text occurs
 * on the other side, paired by their common prefix and suffix.
 */
function overCapLineEndingsChanged(a: TextLine[], b: TextLine[]): boolean {
  const limit = Math.min(a.length, b.length);
  let start = 0;
  while (start < limit && a[start]!.text === b[start]!.text) {
    if (lineEndingChanged(a[start]!, b[start]!)) return true;
    start++;
  }
  let endA = a.length;
  let endB = b.length;
  while (
    endA > start &&
    endB > start &&
    a[endA - 1]!.text === b[endB - 1]!.text
  ) {
    if (lineEndingChanged(a[endA - 1]!, b[endB - 1]!)) return true;
    endA--;
    endB--;
  }
  const unique = (
    lines: TextLine[],
    end: number,
  ): Map<string, TextLine | null> => {
    const seen = new Map<string, TextLine | null>();
    for (let k = start; k < end; k++) {
      const line = lines[k]!;
      seen.set(line.text, seen.has(line.text) ? null : line);
    }
    return seen;
  };
  const oldUnique = unique(a, endA);
  const newUnique = unique(b, endB);
  for (const [text, oldLine] of oldUnique) {
    const newLine = newUnique.get(text);
    if (oldLine && newLine && lineEndingChanged(oldLine, newLine)) return true;
  }
  // Same-position pairs with equal text are an in-order common subsequence, so
  // they are valid matches without a search. This covers repeated lines that
  // the prefix, suffix and unique-line checks cannot pair.
  if (a.length === b.length) {
    for (let k = start; k < endA; k++) {
      if (a[k]!.text === b[k]!.text && lineEndingChanged(a[k]!, b[k]!)) {
        return true;
      }
    }
  }
  // Sides with different line counts: keep the lines whose text also occurs on
  // the other side, then pair the filtered lines by common prefix and suffix.
  // Each pair has equal text and the pairs keep their order on both sides, so
  // they are valid matches without a search. Matches that need a longer
  // search stay unreported.
  const oldTexts = new Set<string>();
  const newTexts = new Set<string>();
  for (let k = start; k < endA; k++) oldTexts.add(a[k]!.text);
  for (let k = start; k < endB; k++) newTexts.add(b[k]!.text);
  const oldShared = a
    .slice(start, endA)
    .filter(({ text }) => newTexts.has(text));
  const newShared = b
    .slice(start, endB)
    .filter(({ text }) => oldTexts.has(text));
  const sharedLimit = Math.min(oldShared.length, newShared.length);
  let sharedStart = 0;
  while (
    sharedStart < sharedLimit &&
    oldShared[sharedStart]!.text === newShared[sharedStart]!.text
  ) {
    if (lineEndingChanged(oldShared[sharedStart]!, newShared[sharedStart]!)) {
      return true;
    }
    sharedStart++;
  }
  let oldSharedEnd = oldShared.length;
  let newSharedEnd = newShared.length;
  while (
    oldSharedEnd > sharedStart &&
    newSharedEnd > sharedStart &&
    oldShared[oldSharedEnd - 1]!.text === newShared[newSharedEnd - 1]!.text
  ) {
    if (
      lineEndingChanged(
        oldShared[oldSharedEnd - 1]!,
        newShared[newSharedEnd - 1]!,
      )
    ) {
      return true;
    }
    oldSharedEnd--;
    newSharedEnd--;
  }
  return false;
}

/**
 * A line diff of a tool call `Diff`: the longest common subsequence of the
 * lines, with removed lines before added lines in each changed run. An
 * unset old text (a new file) shows every line as added. Compare line endings
 * on matching lines that each have a terminator.
 */
export function diffLines(
  oldText: string | undefined,
  newText: string,
): { lines: DiffLine[]; lineEndingsChanged: boolean } {
  const a = splitLines(oldText ?? "");
  const b = splitLines(newText);
  // Matching text needs no LCS, including files that exceed the cell limit.
  if (a.length === b.length && a.every(({ text }, i) => text === b[i]!.text)) {
    return {
      lines: a.map(({ text }) => ({ kind: DiffLineKind.Same, text })),
      lineEndingsChanged: a.some((line, i) => lineEndingChanged(line, b[i]!)),
    };
  }
  if (a.length * b.length > MAX_DIFF_CELLS) {
    return {
      lines: [
        ...a.map(({ text }) => ({ kind: DiffLineKind.Removed, text })),
        ...b.map(({ text }) => ({ kind: DiffLineKind.Added, text })),
      ],
      lineEndingsChanged: overCapLineEndingsChanged(a, b),
    };
  }
  // lengths[i][j]: LCS length of a[i:] and b[j:].
  const width = b.length + 1;
  const lengths = new Uint32Array((a.length + 1) * width);
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lengths[i * width + j] =
        a[i]!.text === b[j]!.text
          ? lengths[(i + 1) * width + j + 1]! + 1
          : Math.max(
              lengths[(i + 1) * width + j]!,
              lengths[i * width + j + 1]!,
            );
    }
  }
  const lines: DiffLine[] = [];
  let lineEndingsChanged = false;
  let i = 0;
  let j = 0;
  while (i < a.length && j < b.length) {
    if (a[i]!.text === b[j]!.text) {
      lines.push({ kind: DiffLineKind.Same, text: a[i]!.text });
      lineEndingsChanged ||= lineEndingChanged(a[i]!, b[j]!);
      i++;
      j++;
    } else if (lengths[(i + 1) * width + j]! >= lengths[i * width + j + 1]!) {
      lines.push({ kind: DiffLineKind.Removed, text: a[i]!.text });
      i++;
    } else {
      lines.push({ kind: DiffLineKind.Added, text: b[j]!.text });
      j++;
    }
  }
  for (; i < a.length; i++)
    lines.push({ kind: DiffLineKind.Removed, text: a[i]!.text });
  for (; j < b.length; j++)
    lines.push({ kind: DiffLineKind.Added, text: b[j]!.text });
  return { lines, lineEndingsChanged };
}
