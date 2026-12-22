// SPDX-License-Identifier: Apache-2.0
// happy-dom computes no layout and no cascade, so these tests check the
// stylesheet source. The OwnSand console end-to-end tests check the rendered
// dialog and select popup widths in a browser.
import { describe, expect, test } from "@rstest/core";
import { block, effectiveDeclaration } from "./stylesheet-source.ts";

describe("long text in dialogs and the select popup", () => {
  // Without it, a name with no space (for example an organization or template
  // name) keeps the title on one line, and the line widens the dialog panel
  // and scrolls it sideways. Titles with spaces still break at the spaces
  // first, and a short title stays on one line.
  test("lets a dialog title break an unbroken word inside the panel", () => {
    const title = block(".dui-dialog-title");
    expect(title).toContain("overflow-wrap: anywhere");
    expect(title).not.toContain("white-space: nowrap");
    expect(title).not.toContain("text-overflow");
  });

  test("caps the select popup width even when the trigger is wider", () => {
    const content = block(".dui-select-content");
    // The minimum takes precedence over the maximum, so cap both widths.
    expect(content).toContain(
      "min-width: min(var(--anchor-width), calc(100vw - 16px))",
    );
    expect(content).toContain("max-width: calc(100vw - 16px)");
  });

  test("bounds the menu panel by the width the positioner reports", () => {
    const menu = block(".dui-menu");
    const available = "var(--available-width, calc(100vw - 16px))";
    // The minimum takes precedence over the maximum, so a trigger as wide as
    // the viewport would otherwise push the panel past the positioner's
    // collision padding. Keep the trigger-aligned minimum when it fits.
    expect(effectiveDeclaration(menu, "min-width")).toMatch(
      /^min\(\s*max\(180px, var\(--anchor-width\)\),\s*var\(--available-width, calc\(100vw - 16px\)\)\s*\)$/,
    );
    expect(effectiveDeclaration(menu, "max-width")).toBe(available);
  });

  test("lets an option break an unbroken word instead of widening the popup", () => {
    expect(block(".dui-select-option")).toContain("overflow-wrap: anywhere");
  });

  test("keeps the select trigger value truncated with an ellipsis", () => {
    const value = block(".dui-select-value");
    expect(value).toContain("text-overflow: ellipsis");
    expect(value).toContain("white-space: nowrap");
    expect(value).not.toContain("overflow-wrap");
  });
});
