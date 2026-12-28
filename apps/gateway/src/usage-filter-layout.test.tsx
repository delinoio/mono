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

// Layout is not computed in happy-dom, so this test pins the two rules that
// keep the Usage date fields apart in a browser. Verified in Chromium: without
// them the From field ends 45 px under Until at a 1050 px viewport.
test("a compact field cannot grow past its flex item", () => {
  expect(declarations(".compact-field")).toContain(
    "grid-template-columns: minmax(0, 1fr)",
  );
});

test("a date and time field reserves room for its content", () => {
  const rule = declarations(
    '.compact-field:has(> input[type="datetime-local"])',
  );
  expect(rule).toContain("flex-basis: 14rem");
  expect(rule).toContain("min-width: 14rem");
});
