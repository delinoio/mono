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
 * For each value, the length of the longest strictly increasing subsequence
 * that ends with it.
 */
function increasingRanks(values: number[]): number[] {
  // tails[n]: the smallest end of an increasing subsequence of length n + 1.
  const tails: number[] = [];
  return values.map((value) => {
    let low = 0;
    let high = tails.length;
    while (low < high) {
      const mid = (low + high) >>> 1;
      if (tails[mid]! < value) low = mid + 1;
      else high = mid;
    }
    tails[low] = value;
    return low + 1;
  });
}

function longestIncreasingLength(values: number[]): number {
  return increasingRanks(values).reduce((a, b) => Math.max(a, b), 0);
}

/** A line of the old side and the line of the new side with the same text. */
interface LinePair {
  oldIndex: number;
  newIndex: number;
}

/**
 * The pairs that every longest in-order alignment keeps. `pairs` is in old-line
 * order, and so is the result, which is also in new-line order.
 */
function unambiguousAnchors(pairs: LinePair[]): LinePair[] {
  const newIndexes = pairs.map(({ newIndex }) => newIndex);
  const endingAt = increasingRanks(newIndexes);
  // The same ranks from the other end: the longest one that starts with a pair.
  const startingAt = increasingRanks(
    newIndexes.map((index) => -index).reverse(),
  ).reverse();
  const length = endingAt.reduce((a, b) => Math.max(a, b), 0);
  const onLongest = endingAt.map(
    (rank, k) => rank + startingAt[k]! - 1 === length,
  );
  const candidates = new Array<number>(length + 1).fill(0);
  endingAt.forEach((rank, k) => {
    if (onLongest[k]) candidates[rank]!++;
  });
  // A pair is in every longest alignment if no other pair can take its rank.
  return pairs.filter((_, k) => onLongest[k] && candidates[endingAt[k]!] === 1);
}

/**
 * Compares endings above the LCS cell limit. After the common prefix and
 * suffix, a changed region that fits in the cell limit compares exactly by the
 * longest alignment that keeps its endings, so a switch is reported only when
 * every longest alignment has one. Otherwise, without the LCS, compare endings
 * only on matches that need no search: the common prefix and suffix, then
 * lines whose text occurs exactly once on each side of the remaining lines, as
 * far as they keep their order, then (for sides with the same line count)
 * lines at the same position with equal text, then the lines whose text occurs
 * on the other side, paired by their common prefix and suffix, then by their
 * longest in-order match when that remainder fits the cell limit, else (for
 * filtered sides of equal length) the pairs of an alignment that skips one line
 * on each side.
 *
 * This clears the ending of each line whose text occurs once on each side, so
 * that the later checks do not pair a reordered line again.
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
  // The changed region can be small even when the whole diff is above the cell
  // limit. Bound the exact comparison by the same limit, and report a change
  // only when every longest alignment switches an ending.
  const oldCount = endA - start;
  const newCount = endB - start;
  if (oldCount * newCount <= MAX_DIFF_CELLS) {
    const longest = longestLineMatch(
      a,
      start,
      endA,
      b,
      start,
      endB,
      (oldLine, newLine) => oldLine.text === newLine.text,
    );
    const kept = longestLineMatch(
      a,
      start,
      endA,
      b,
      start,
      endB,
      (oldLine, newLine) =>
        oldLine.text === newLine.text && !lineEndingChanged(oldLine, newLine),
    );
    return kept < longest;
  }
  // The index of each text that occurs once in the range, else null.
  const unique = (
    lines: TextLine[],
    end: number,
  ): Map<string, number | null> => {
    const seen = new Map<string, number | null>();
    for (let k = start; k < end; k++) {
      const { text } = lines[k]!;
      seen.set(text, seen.has(text) ? null : k);
    }
    return seen;
  };
  const oldUnique = unique(a, endA);
  const newUnique = unique(b, endB);
  const pairs: LinePair[] = [];
  // A map keeps insertion order, so the pairs are in old-line order.
  for (const [text, oldIndex] of oldUnique) {
    const newIndex = newUnique.get(text);
    if (oldIndex !== null && typeof newIndex === "number") {
      pairs.push({ oldIndex, newIndex });
    }
  }
  // Reordered lines cannot all match. Report a change only if the alignments
  // that keep their endings are shorter than the longest alignment, so that
  // each longest alignment has an LF/CRLF change.
  const keptEndings = pairs.filter(
    ({ oldIndex, newIndex }) => !lineEndingChanged(a[oldIndex]!, b[newIndex]!),
  );
  if (
    longestIncreasingLength(keptEndings.map(({ newIndex }) => newIndex)) <
    longestIncreasingLength(pairs.map(({ newIndex }) => newIndex))
  ) {
    return true;
  }
  const anchors = unambiguousAnchors(pairs);
  for (const { oldIndex, newIndex } of pairs) {
    a[oldIndex]!.ending = LineEnding.None;
    b[newIndex]!.ending = LineEnding.None;
  }
  // Same-position pairs with equal text are an in-order common subsequence, so
  // they are valid matches without a search. This covers repeated lines that
  // the prefix, suffix and unique-line checks cannot pair. Skip a position that
  // an anchor moves across, because that pair is not in the anchor alignment.
  if (a.length === b.length) {
    let oldBefore = 0;
    let newBefore = 0;
    for (let k = start; k < endA; k++) {
      while (oldBefore < anchors.length && anchors[oldBefore]!.oldIndex < k) {
        oldBefore++;
      }
      while (newBefore < anchors.length && anchors[newBefore]!.newIndex < k) {
        newBefore++;
      }
      if (
        oldBefore === newBefore &&
        a[k]!.text === b[k]!.text &&
        lineEndingChanged(a[k]!, b[k]!)
      ) {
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
  const oldLength = oldSharedEnd - sharedStart;
  const newLength = newSharedEnd - sharedStart;
  if (
    oldLength > 0 &&
    newLength > 0 &&
    oldLength * newLength <= MAX_DIFF_CELLS
  ) {
    const longestMatch = longestLineMatch(
      oldShared,
      sharedStart,
      oldSharedEnd,
      newShared,
      sharedStart,
      newSharedEnd,
      (oldLine, newLine) => oldLine.text === newLine.text,
    );
    const longestKeptEndings = longestLineMatch(
      oldShared,
      sharedStart,
      oldSharedEnd,
      newShared,
      sharedStart,
      newSharedEnd,
      (oldLine, newLine) =>
        oldLine.text === newLine.text && !lineEndingChanged(oldLine, newLine),
    );
    // Report a change only if every longest in-order match has an LF/CRLF
    // change, because another longest match that keeps its endings counts as
    // a valid matching alignment.
    return longestKeptEndings < longestMatch;
  }
  return shiftedAlignmentsChangeEnding(
    oldShared,
    sharedStart,
    oldSharedEnd,
    newShared,
    sharedStart,
    newSharedEnd,
  );
}

/**
 * The length of the longest in-order matching pair sequence of the two lines
 * ranges, where a pair can match only when `matches` returns true. Only two
 * rows of lengths are kept, so no comparison matrix is allocated.
 */
function longestLineMatch(
  oldLines: TextLine[],
  oldStart: number,
  oldEnd: number,
  newLines: TextLine[],
  newStart: number,
  newEnd: number,
  matches: (oldLine: TextLine, newLine: TextLine) => boolean,
): number {
  const width = newEnd - newStart;
  let previous = new Uint32Array(width + 1);
  let current = new Uint32Array(width + 1);
  for (let i = oldStart; i < oldEnd; i++) {
    const oldLine = oldLines[i]!;
    for (let j = newStart; j < newEnd; j++) {
      current[j - newStart + 1] = matches(oldLine, newLines[j]!)
        ? previous[j - newStart]! + 1
        : Math.max(previous[j - newStart + 1]!, current[j - newStart]!);
    }
    [previous, current] = [current, previous];
  }
  return previous[width]!;
}

/**
 * Filtered sides of equal length with a mismatch at both ends can only share
 * all but one line when old[i + 1] pairs with new[i] (the old side skips its
 * first line and the new side its last) or old[i] pairs with new[i + 1] (the
 * reverse). Each alignment is checked with one linear scan, so no comparison
 * matrix is allocated. Report a change only when every valid alignment has an
 * LF/CRLF change, because the matches of the exact diff can follow any of them.
 */
function shiftedAlignmentsChangeEnding(
  oldLines: TextLine[],
  oldStart: number,
  oldEnd: number,
  newLines: TextLine[],
  newStart: number,
  newEnd: number,
): boolean {
  const length = oldEnd - oldStart;
  if (length < 2 || length !== newEnd - newStart) return false;
  let validAlignments = 0;
  for (const shift of [1, -1]) {
    // shift 1: old[i + 1] pairs with new[i]; shift -1: old[i] with new[i + 1].
    const oldOffset = oldStart + (shift === 1 ? 1 : 0);
    const newOffset = newStart + (shift === 1 ? 0 : 1);
    let valid = true;
    let changed = false;
    for (let k = 0; k < length - 1; k++) {
      const oldLine = oldLines[oldOffset + k]!;
      const newLine = newLines[newOffset + k]!;
      if (oldLine.text !== newLine.text) {
        valid = false;
        break;
      }
      changed ||= lineEndingChanged(oldLine, newLine);
    }
    if (!valid) continue;
    if (!changed) return false;
    validAlignments++;
  }
  return validAlignments > 0;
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
