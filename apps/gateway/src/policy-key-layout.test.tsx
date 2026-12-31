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
// the Policies scope bar inside a compact viewport. Verified in Chromium:
// without them the document width grows from 375 px to 643 px when the
// virtual key picker holds a key name and a standard UUID.
test("the Policies key picker stays within the viewport", () => {
  expect(declarations(".scope-bar")).toContain("min-width: 0;");
  expect(declarations(".scope-bar > .row")).toContain("min-width: 0;");
  const select = declarations(".toolbar-select");
  expect(select).toContain("min-width: 0;");
  expect(select).toContain("max-width: 100%;");
});
