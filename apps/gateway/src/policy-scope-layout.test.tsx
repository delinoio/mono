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
