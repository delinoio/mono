// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";

import { diffLines, MAX_DIFF_CELLS } from "./diff.ts";

/** The smallest line count per side that is above the cell limit. */
const OVER_CAP = Math.floor(Math.sqrt(MAX_DIFF_CELLS)) + 1;

/**
 * Whether the diff of two sides reports changed line endings. Lines that occur
 * on one side only pad each side to `count` lines. Every line has a terminator.
 */
function endingsChanged(
  oldHead: string[],
  newHead: string[],
  count: number = OVER_CAP,
): boolean {
  const side = (head: string[], name: string): string =>
    head.join("") +
    Array.from(
      { length: count - head.length },
      (_, i) => `${name} only ${i}\n`,
    ).join("");
  return diffLines(side(oldHead, "old"), side(newHead, "new"))
    .lineEndingsChanged;
}

describe("line endings of reordered lines in a large diff", () => {
  test.each([OVER_CAP - 1, OVER_CAP])(
    "ignores a moved line when the retained lines keep their endings (%i lines)",
    (count) => {
      expect(
        endingsChanged(["A\r\n", "B\n", "C\n"], ["B\n", "C\n", "A\n"], count),
      ).toBe(false);
    },
  );

  test.each([OVER_CAP - 1, OVER_CAP])(
    "reports a retained line next to a moved line (%i lines)",
    (count) => {
      expect(
        endingsChanged(["A\n", "B\r\n", "C\n"], ["B\n", "C\n", "A\n"], count),
      ).toBe(true);
    },
  );

  test("reports a changed ending on a shared prefix line", () => {
    expect(
      endingsChanged(
        ["prefix\r\n", "A\r\n", "B\n", "C\n"],
        ["prefix\n", "B\n", "C\n", "A\n"],
      ),
    ).toBe(true);
  });

  test("ignores a swap if one of the two alignments keeps its ending", () => {
    expect(endingsChanged(["A\r\n", "B\n"], ["B\n", "A\n"])).toBe(false);
  });

  test("reports a swap if each of the two alignments changes its ending", () => {
    expect(endingsChanged(["A\r\n", "B\r\n"], ["B\n", "A\n"])).toBe(true);
  });

  test("does not pair a reordered unique line again by its position", () => {
    expect(
      endingsChanged(
        ["B\n", "X\r\n", "C\n", "D\n"],
        ["C\n", "X\n", "D\n", "B\n"],
      ),
    ).toBe(false);
  });

  test("does not pair a repeated line by position across a moved line", () => {
    // "B" and "C" are the alignment. The second "blank" is after "B" on the new
    // side only, although it keeps its position.
    expect(
      endingsChanged(
        ["A\n", "blank\r\n", "B\n", "C\n", "blank\n"],
        ["B\n", "blank\n", "C\n", "A\n"],
      ),
    ).toBe(false);
  });

  test("pairs a repeated line by position if no line is certain to move", () => {
    // The unique lines have more than one longest alignment.
    expect(
      endingsChanged(
        ["A\n", "B\n", "blank\r\n", "C\n", "D\n", "blank\n"],
        ["B\n", "A\n", "blank\n", "D\n", "C\n"],
      ),
    ).toBe(true);
  });

  test.each([0, 490, 500])(
    "ignores a CRLF on an inserted duplicate after %i identical LF prefix lines",
    (prefixLines) => {
      const prefix = "padding line\n".repeat(prefixLines);
      const oldText = `${prefix}A\nA\nB\nB\nA\nA\n`;
      // The only longest match maps the first four old lines to new lines
      // 2, 4, 5 and 6. The third new line is inserted, so its CRLF is not a
      // switch of a match.
      const insertedCrlf = `${prefix}B\nA\nB\r\nA\nB\nB\n`;
      const matchedCrlf = `${prefix}B\nA\r\nB\nA\nB\nB\n`;
      const allLf = `${prefix}B\nA\nB\nA\nB\nB\n`;
      expect(diffLines(oldText, insertedCrlf).lineEndingsChanged).toBe(false);
      expect(diffLines(oldText, matchedCrlf).lineEndingsChanged).toBe(true);
      expect(diffLines(oldText, allLf).lineEndingsChanged).toBe(false);
    },
  );

  test.each([0, 495, 500])(
    "reports changed endings on the only longest match of shifted repeated lines (%i prefix lines)",
    (padding) => {
      const prefix = Array.from(
        { length: padding },
        (_, i) => `unchanged ${i}\n`,
      );
      const oldText = [...prefix, "A\n", "A\n", "B\n", "B\n"].join("");
      const newText = [...prefix, "B\n", "A\r\n", "A\r\n"].join("");
      expect(diffLines(oldText, newText).lineEndingsChanged).toBe(true);
    },
  );

  test.each([0, 495, 500])(
    "does not report unchanged endings on the only longest match of shifted repeated lines (%i prefix lines)",
    (padding) => {
      const prefix = Array.from(
        { length: padding },
        (_, i) => `unchanged ${i}\n`,
      );
      const oldText = [...prefix, "A\n", "A\n", "B\n", "B\n"].join("");
      const newText = [...prefix, "B\n", "A\n", "A\n"].join("");
      expect(diffLines(oldText, newText).lineEndingsChanged).toBe(false);
    },
  );
});
