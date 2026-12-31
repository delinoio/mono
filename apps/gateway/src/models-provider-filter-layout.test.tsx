// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule with exactly this selector. */
function declarations(selector: string): string {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  return css.slice(start, css.indexOf("}", start));
}

// Layout is not computed in happy-dom, so this test pins the rules that keep
// the Models provider filter and its dropdown arrow inside the toolbar card.
// Verified in Chromium with a 120-character provider name: without them the
// closed selector ended past the card's right edge at 320, 390 and 1280 px
// viewport widths; with them it stays inside the card at each width, also for
// a short provider name.
test("the Models provider filter stays inside its card for long provider names", () => {
  // The row is a flex item of .table-toolbar. Without min-width: 0 it grows
  // to the select's longest option, so the select's max-width: 100% resolves
  // against that overflowing row.
  expect(declarations(".table-toolbar > .row")).toContain("min-width: 0;");
  const select = declarations(".toolbar-select");
  expect(select).toContain("min-width: 0;");
  expect(select).toContain("max-width: 100%;");
});
