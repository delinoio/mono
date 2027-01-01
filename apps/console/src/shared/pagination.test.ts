// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  hasRepeatedContinuation,
  nextPageTokenUnlessRepeated,
  uniqueRows,
} from "./pagination.ts";

describe("nextPageTokenUnlessRepeated", () => {
  test("offers a nonempty token that the chain has not used", () => {
    expect(
      nextPageTokenUnlessRepeated({ nextPageToken: "next" }, [], undefined, [
        "",
        "previous",
      ]),
    ).toBe("next");
  });

  test("ends paging for an empty token or a token the chain already used", () => {
    expect(
      nextPageTokenUnlessRepeated({ nextPageToken: "" }, [], undefined, []),
    ).toBeUndefined();
    expect(
      nextPageTokenUnlessRepeated({ nextPageToken: "next" }, [], undefined, [
        "next",
      ]),
    ).toBeUndefined();
  });
});

describe("hasRepeatedContinuation", () => {
  test("reports a nonempty final token that the chain already used", () => {
    expect(
      hasRepeatedContinuation({
        pages: [{ nextPageToken: "first" }, { nextPageToken: "first" }],
        pageParams: ["", "first"],
      }),
    ).toBe(true);
  });

  test("ignores absent data, empty pages, and empty or unused final tokens", () => {
    expect(hasRepeatedContinuation(undefined)).toBe(false);
    expect(hasRepeatedContinuation({ pages: [], pageParams: [] })).toBe(false);
    expect(
      hasRepeatedContinuation({
        pages: [{ nextPageToken: "" }],
        pageParams: [""],
      }),
    ).toBe(false);
    expect(
      hasRepeatedContinuation({
        pages: [{ nextPageToken: "next" }],
        pageParams: ["", "previous"],
      }),
    ).toBe(false);
  });
});

describe("uniqueRows", () => {
  test("keeps the first position and the last loaded copy of each row", () => {
    const pages = [
      {
        rows: [
          { id: "a", version: 1 },
          { id: "b", version: 1 },
        ],
      },
      {
        rows: [
          { id: "a", version: 2 },
          { id: "c", version: 1 },
        ],
      },
    ];
    expect(
      uniqueRows(
        pages,
        (page) => page.rows,
        (row) => row.id,
      ),
    ).toEqual([
      { id: "a", version: 2 },
      { id: "b", version: 1 },
      { id: "c", version: 1 },
    ]);
  });

  test("handles an absent page list", () => {
    expect(
      uniqueRows(
        undefined,
        (page: { rows: readonly { id: string }[] }) => page.rows,
        (row) => row.id,
      ),
    ).toEqual([]);
  });
});
