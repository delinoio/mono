// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// delino-ui is loaded in cascade layers, while the OwnSand stylesheet is
// unlayered. A universal reset reaches the layered toast region and overrides
// the content-box sizing that lets its expanded shadow-bleed padding stay
// outside a bounded scrollport. Keep the reset off the region and restore the
// expanded sizing against the Console shell's own universal reset.
const css = readFileSync(
  new URL("./index.css", import.meta.url),
  "utf8",
).replace(/\/\*[\s\S]*?\*\//g, "");

describe("global box-sizing reset", () => {
  test("does not match the delino-ui toast region", () => {
    expect(css).not.toMatch(/(?:^|\n)\*\s*\{/);
    const reset =
      /(?:^|\n)\*:where\(:not\(\.dui-toast-region\)\)\s*\{([^}]*)\}/.exec(css);
    expect(reset?.[1]).toMatch(/box-sizing:\s*border-box\s*;/);
  });

  test("restores content-box sizing on an expanded toast region", () => {
    const expanded =
      /(?:^|\n)\.dui-toast-region\[data-expanded\]\s*\{([^}]*)\}/.exec(css);
    expect(expanded?.[1]).toMatch(/box-sizing:\s*content-box\s*;/);
  });
});
