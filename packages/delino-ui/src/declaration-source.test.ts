// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";

import {
  BACKGROUND_PARTS,
  BORDER_COLOR_PARTS,
  BORDER_PARTS,
  OUTLINE_PARTS,
  PADDING_PARTS,
  declaresAny,
  effectiveFlexShrink,
  effectiveValue,
  parseDeclarations,
} from "./declaration-source.ts";

describe("declaration parser", () => {
  test("parses ordered declarations and the important flag", () => {
    expect(
      parseDeclarations("Width: 1px; color: red !important; --X: 1;"),
    ).toEqual([
      { property: "width", value: "1px", important: false },
      { property: "color", value: "red", important: true },
      { property: "--X", value: "1", important: false },
    ]);
  });

  test("keeps semicolons inside strings and parentheses", () => {
    expect(
      parseDeclarations('content: ";"; background: url(a;b); color: red')
        .map(({ property, value }) => `${property}=${value}`)
        .join("|"),
    ).toBe('content=";"|background=url(a;b)|color=red');
  });
});

describe("effective value", () => {
  test("reads the exact property and lets the last declaration win", () => {
    expect(effectiveValue("padding: 1px; padding: 2px;", "padding")).toBe(
      "2px",
    );
    expect(effectiveValue("width: 1px;", "padding")).toBeNull();
  });

  test("does not accept a custom property or a similar property", () => {
    expect(
      effectiveValue("--switch-border: 2px solid CanvasText;", "border"),
    ).toBeNull();
    expect(effectiveValue("scroll-padding: 1px;", "padding")).toBeNull();
    expect(effectiveValue("outline-offset: 2px;", "outline")).toBeNull();
  });

  test("lets an important declaration beat a later normal one", () => {
    expect(
      effectiveValue("padding: 1px !important; padding: 2px;", "padding"),
    ).toBe("1px");
  });

  test("rejects a value that a later part declaration overrides", () => {
    const outline = "outline: 2px solid red;";
    expect(effectiveValue(outline, "outline", OUTLINE_PARTS)).toBe(
      "2px solid red",
    );
    for (const reset of [
      "outline-style: none",
      "outline-width: 0",
      "outline-color: transparent",
    ]) {
      expect(
        effectiveValue(`${outline} ${reset};`, "outline", OUTLINE_PARTS),
      ).toBeNull();
    }
    // A longhand before the shorthand is reset by the shorthand.
    expect(
      effectiveValue(
        `outline-style: none; ${outline}`,
        "outline",
        OUTLINE_PARTS,
      ),
    ).toBe("2px solid red");
    expect(
      effectiveValue(`${outline} outline: 0;`, "outline", OUTLINE_PARTS),
    ).toBe("0");
  });

  test("rejects a border or padding that a later longhand overrides", () => {
    const border = "border: 2px solid CanvasText;";
    expect(effectiveValue(border, "border", BORDER_PARTS)).toBe(
      "2px solid CanvasText",
    );
    for (const reset of [
      "border: 0",
      "border-width: 0",
      "border-style: none",
      "border-top-width: 0",
      "border-inline-color: red",
    ]) {
      expect(
        effectiveValue(`${border} ${reset};`, "border", BORDER_PARTS),
      ).toBe(reset.startsWith("border:") ? "0" : null);
    }
    expect(
      effectiveValue(`${border} border-radius: 4px;`, "border", BORDER_PARTS),
    ).toBe("2px solid CanvasText");
    expect(
      effectiveValue(
        "border-color: Highlight;",
        "border-color",
        BORDER_COLOR_PARTS,
      ),
    ).toBe("Highlight");
    expect(
      effectiveValue(
        "border-color: Highlight; border: 0;",
        "border-color",
        BORDER_COLOR_PARTS,
      ),
    ).toBeNull();
    expect(
      effectiveValue(
        "padding: 1px; padding-left: 0;",
        "padding",
        PADDING_PARTS,
      ),
    ).toBeNull();
    expect(
      effectiveValue("background: Highlight;", "background", BACKGROUND_PARTS),
    ).toBe("Highlight");
    expect(
      effectiveValue(
        "background: Highlight; background-color: red;",
        "background",
        BACKGROUND_PARTS,
      ),
    ).toBeNull();
  });

  test("detects a declared property by its exact name", () => {
    expect(declaresAny("flex-shrink: 1;", ["flex", "flex-shrink"])).toBe(true);
    expect(declaresAny("--flex: 1; align-self: start;", ["flex"])).toBe(false);
  });
});

describe("effective flex-shrink", () => {
  test.each([
    ["flex-shrink: 0;", 0],
    ["flex-shrink: 0.0;", 0],
    ["flex-shrink: 0.5;", 0.5],
    ["flex-shrink: 0; flex-shrink: 0.5;", 0.5],
    ["flex-shrink: 0; flex: 0 0.5 auto;", 0.5],
    ["flex-shrink: 0.5; flex: 0 0 auto;", 0],
    ["flex: none;", 0],
    ["flex: auto;", 1],
    ["flex: 1;", 1],
    ["flex: 1 0;", 0],
    ["flex: 1 0px;", 1],
    ["flex: 0 0 0;", 0],
    ["flex: 0 1 10px;", 1],
    ["flex-shrink: 0 !important; flex-shrink: 1;", 0],
  ])("resolves %s to %s", (body, expected) => {
    expect(effectiveFlexShrink(body)).toBe(expected);
  });

  test("returns null when the factor is not declared or not known", () => {
    expect(effectiveFlexShrink("align-self: flex-start;")).toBeNull();
    expect(effectiveFlexShrink("--flex-shrink: 0;")).toBeNull();
    expect(effectiveFlexShrink("flex-shrink: var(--shrink);")).toBeNull();
    expect(effectiveFlexShrink("flex: inherit;")).toBeNull();
  });
});
