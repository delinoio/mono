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
// model and tool identifiers inside their policy cards. Verified in Chromium at
// 320, 390 and 1280 px viewport widths with a 78-character identifier in the
// effective model list and the guard tool list: without them the tool badge
// ended at x=616 while the card grid ended at x=304 and x=374 at 320 and 390
// px, and it crossed into the neighboring desktop column at 1280 px; with them
// both badges wrap inside their cards at each width.
test("long model and tool identifiers wrap inside policy cards", () => {
  const badge = declarations(".policy-grid .pill-list .badge");
  expect(badge).toContain("max-width: 100%;");
  expect(badge).toContain("overflow-wrap: anywhere;");
  expect(badge).toContain("white-space: normal;");
});
