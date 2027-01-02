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

// Layout is not computed in happy-dom. A failed request list refresh keeps
// the notice as the first child of the master-detail grid, so it must span
// both columns to keep the table and inspector side by side below it.
test("a request log failure notice spans both master-detail columns", () => {
  expect(declarations(".master-detail > .notice")).toContain(
    "grid-column: 1 / -1;",
  );
});
