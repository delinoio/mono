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

// Layout is not computed in happy-dom, so this test pins the rules that let a
// short dialog scroll its title away from the body. Verified in Chromium at
// 320x400 and 390x320 with an installation named with 128 uppercase W
// characters: without them the header took 332 px and 263 px of the 352 px
// and 282 px dialog, leaving a 32 px #modal-body for the 40 px final button
// (y=339-379 inside y=343-375 and y=264-304 inside y=268-300). With them the
// header scrolls out, the body keeps its full height, and the focused button
// and its outline stay inside the dialog for both the long and the short name.
test("a dialog scrolls its long header instead of clipping the body controls", () => {
  const dialog = declarations("dialog:not(.gw-nav-drawer)");
  expect(dialog).toContain("overflow-x: hidden;");
  expect(dialog).toContain("overflow-y: auto;");
  const body = declarations("#modal-body");
  expect(body).toContain("flex: none;");
  expect(body).not.toContain("overflow-y: auto;");
});
