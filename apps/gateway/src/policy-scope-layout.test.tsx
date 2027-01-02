// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule that contains this selector. */
function declarations(selector: string): string {
  const marker = `${selector} {`;
  const start = css.indexOf(marker);
  expect(start).toBeGreaterThan(-1);
  const open = start + marker.length - 1;
  return css.slice(open + 1, css.indexOf("}", open));
}

// Layout is not computed in happy-dom, so this test pins the rules that let
// the Policies workspace scope selector wrap. Verified in Chromium with the
// console stylesheet inside the hosted console frame at 320 and 390 px: the
// nonwrapping French and Spanish labels made the document 338 px and 337 px
// wide at 320 px. With these rules the labels wrap inside the scope bar and
// the document matches the viewport in every supported language.
test("the Policies workspace scope selector wraps its translated labels", () => {
  const segmented = declarations(".segmented-inline");
  expect(segmented).toContain("min-width: 0;");
  expect(segmented).toContain("max-width: 100%;");
  const button = declarations(".seg-btn");
  expect(button).toContain("max-width: 100%;");
  expect(button).toContain("white-space: normal;");
});

// The scope bar and its translated controls kept their intrinsic width, so
// the French and Spanish Policies page could widen the #view grid track and
// push the page description beyond the available column. Constrain the track
// and let the scope bar, its rows, badges and actions shrink or wrap inside
// the column at compact widths.
test("the Policies view track and scope controls stay inside the column", () => {
  expect(declarations("#view")).toContain(
    "grid-template-columns: minmax(0, 1fr);",
  );
  expect(declarations(".page-header")).toContain("min-width: 0;");
  for (const selector of [".scope-bar", ".scope-bar > .row"]) {
    const rule = declarations(selector);
    expect(rule).toContain("min-width: 0;");
    expect(rule).toContain("max-width: 100%;");
  }
  const badge = declarations(".scope-bar .badge");
  expect(badge).toContain("max-width: 100%;");
  expect(badge).toContain("overflow-wrap: anywhere;");
  expect(badge).toContain("white-space: normal;");
  const action = declarations(".scope-bar button");
  expect(action).toContain("min-width: 0;");
  expect(action).toContain("max-width: 100%;");
  expect(action).toContain("overflow-wrap: anywhere;");
  expect(action).toContain("white-space: normal;");
});
