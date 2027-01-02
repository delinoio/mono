// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  BACKGROUND_PARTS,
  BORDER_COLOR_PARTS,
  BORDER_PARTS,
  OUTLINE_PARTS,
  PADDING_PARTS,
  effectiveValue,
  parseDeclarations,
} from "./declaration-source.ts";
import {
  forcedColorsMedia,
  forcedColorsStyles,
} from "./forced-colors-source.ts";
import {
  block,
  css,
  findAtRuleBlock,
  findRuleBlock,
  topLevelPreludes,
} from "./stylesheet-source.ts";

// happy-dom does not compute the cascade or forced colors, so these check the
// stylesheet text of the single forced-colors block. The block comes after
// the component rules, because it has the same specificity and wins by order.
describe("Forced colors", () => {
  function expectForcedColorsLast(source: string) {
    const layer = findAtRuleBlock(source, "@layer delino-ui");
    expect(layer).not.toBeNull();
    expect(topLevelPreludes(layer ?? "").at(-1)).toBe(forcedColorsMedia);
  }

  test("keeps one forced-colors block at the end of the layer", () => {
    expect(css.split(forcedColorsMedia)).toHaveLength(2);
    expectForcedColorsLast(css);
  });

  test("draws an inside CanvasText outline around Buttons", () => {
    const forced = forcedColorsStyles();
    const rule = findRuleBlock(forced, ".dui-button") ?? "";
    expect(effectiveValue(rule, "outline", OUTLINE_PARTS)).toBe(
      "1px solid CanvasText",
    );
    expect(effectiveValue(rule, "outline-offset")).toBe("-1px");
    // The default rule keeps no border; the focus-visible rule outranks the
    // forced-colors outline and draws the 2px focus ring instead.
    expect(effectiveValue(block(".dui-button"), "border", BORDER_PARTS)).toBe(
      "0",
    );
    expect(block(".dui-button:focus-visible")).toContain(
      "outline: 2px solid var(--dui-color-focus-ring);",
    );
  });

  test("draws an inside CanvasText outline around dialog panels", () => {
    const forced = forcedColorsStyles();
    const rule = findRuleBlock(forced, ".dui-dialog-content") ?? "";
    expect(effectiveValue(rule, "outline", OUTLINE_PARTS)).toBe(
      "1px solid CanvasText",
    );
    expect(effectiveValue(rule, "outline-offset")).toBe("-1px");
    // The default panel is borderless, so forced colors paint it with the
    // same Canvas as the backdrop and the page behind it unless the outline
    // above separates the two.
    expect(
      effectiveValue(block(".dui-dialog-content"), "border", BORDER_PARTS),
    ).toBe("0");
  });

  test("keeps the current app marker visible in the suite app switcher", () => {
    const forced = forcedColorsStyles();
    const rule = findRuleBlock(forced, ".dui-app-switcher-dot") ?? "";
    expect(effectiveValue(rule, "background", BACKGROUND_PARTS)).toBe(
      "Highlight",
    );
    // The default marker carries its color only as a background fill, so
    // forced colors replace it unless the rule above restores a system color.
    expect(block(".dui-app-switcher-dot")).toContain(
      "background: var(--dui-color-accent-graphic);",
    );
  });

  test("draws the selected tab with Highlight and hides the idle ones", () => {
    const forced = forcedColorsStyles();
    expect(findRuleBlock(forced, ".dui-tabs-tab")).toContain(
      "border-bottom-color: Canvas;",
    );
    expect(findRuleBlock(forced, ".dui-tabs-tab[data-selected]")).toContain(
      "border-bottom-color: Highlight;",
    );
    expect(
      findRuleBlock(forced, '.dui-tabs-tab[data-orientation="vertical"]'),
    ).toContain("border-inline-end-color: Canvas;");
    expect(
      findRuleBlock(
        forced,
        '.dui-tabs-tab[data-orientation="vertical"][data-selected]',
      ),
    ).toContain("border-inline-end-color: Highlight;");
    // The default selected cue and the 2px border that keeps the size stay.
    expect(block(".dui-tabs-tab[data-selected]")).toContain(
      "border-bottom-color: var(--dui-color-text);",
    );
    expect(block(".dui-tabs-tab")).toContain("border-bottom: 2px solid");
  });

  test("outlines the Progress, Meter and Slider tracks and fills them", () => {
    const forced = forcedColorsStyles();
    const track = findRuleBlock(
      forced,
      ".dui-progress-track, .dui-slider-track",
    );
    expect(track).toContain("box-sizing: border-box;");
    expect(track).toContain("border: 1px solid CanvasText;");
    // A direct child, so no further media condition restricts the fill.
    expect(
      findRuleBlock(
        forced,
        ".dui-progress-indicator, .dui-slider-indicator, .dui-radio-indicator",
        { directChild: true },
      ),
    ).toContain("background: Highlight;");
    // The default tracks draw the token border; forced colors swap it.
    expect(block(".dui-progress-track")).toContain(
      "border: 1px solid var(--dui-color-border);",
    );
    expect(block(".dui-slider-track")).toContain(
      "border: 1px solid var(--dui-color-border);",
    );
  });

  test("tells the on Switch from the off Switch", () => {
    const forced = forcedColorsStyles();
    // The effective declaration of the exact property is checked, so neither a
    // custom property that carries the text nor a later declaration of the
    // same rule (`border: 0`, `border-width: 0`) can satisfy a check.
    const track = findRuleBlock(forced, ".dui-switch") ?? "";
    expect(effectiveValue(track, "border", BORDER_PARTS)).toBe(
      "2px solid CanvasText",
    );
    // The 2px border plus 1px padding keeps the 3px inset of the default.
    expect(effectiveValue(track, "padding", PADDING_PARTS)).toBe("1px");
    const on = findRuleBlock(forced, ".dui-switch[data-checked]") ?? "";
    expect(effectiveValue(on, "border-color", BORDER_COLOR_PARTS)).toBe(
      "Highlight",
    );
    expect(effectiveValue(on, "background", BACKGROUND_PARTS)).toBe(
      "Highlight",
    );
    expect(
      effectiveValue(
        findRuleBlock(forced, ".dui-switch-thumb") ?? "",
        "background",
        BACKGROUND_PARTS,
      ),
    ).toBe("CanvasText");
    expect(effectiveValue(block(".dui-switch"), "border", BORDER_PARTS)).toBe(
      "0",
    );
  });

  // Any border declaration other than a reset would widen the control.
  function expectNoVisibleBorder(rule: string) {
    expect(
      parseDeclarations(rule).filter(
        ({ property, value }) =>
          BORDER_PARTS.test(property) && !/^(?:0|none)$/.test(value),
      ),
    ).toEqual([]);
  }

  test("fills the pressed Toggle and the current page without a border", () => {
    const forced = forcedColorsStyles();
    const filled = findRuleBlock(
      forced,
      ".dui-toggle[data-pressed], .dui-pagination-link[data-current]",
    );
    expect(filled).toContain("forced-color-adjust: none;");
    expect(filled).toContain("background: Highlight;");
    expect(filled).toContain("color: HighlightText;");
    expectNoVisibleBorder(filled ?? "");
    expect(findRuleBlock(forced, ".dui-toggle[data-pressed]")).toContain(
      "box-shadow: none;",
    );
    // A border would widen both controls, so neither gets one.
    expect(findRuleBlock(forced, ".dui-toggle")).toBeNull();
    expect(block(".dui-toggle")).toContain("border: 0;");
    expect(block(".dui-pagination-link, .dui-pagination-step")).toContain(
      "border: 0;",
    );
  });

  test("draws the pressed Toggle and current page focus outlines in CanvasText", () => {
    expect(
      findRuleBlock(
        forcedColorsStyles(),
        ".dui-toggle[data-pressed]:focus-visible, .dui-pagination-link[data-current]:focus-visible",
      ),
    ).toBe("outline-color: CanvasText;");

    for (const selector of [
      ".dui-toggle:focus-visible",
      ".dui-pagination-link:focus-visible, .dui-pagination-step:focus-visible",
    ]) {
      // The forced-colors rule above only overrides the color, so the base
      // rule must still resolve to the 2px solid outline: a custom property
      // that carries the text or a later `outline-style: none` fails.
      const focus = block(selector);
      expect(effectiveValue(focus, "outline", OUTLINE_PARTS)).toBe(
        "2px solid var(--dui-color-focus-ring)",
      );
      expect(effectiveValue(focus, "outline-offset")).toBe("2px");
    }
  });
});
