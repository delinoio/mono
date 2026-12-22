// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { describe, expect, test } from "@rstest/core";

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");
const uiCss = readFileSync(
  createRequire(import.meta.url).resolve("delino-ui/styles.css"),
  "utf8",
);

const COMPACT_QUERY = "(max-width: 760px)";

describe("responsive navigation", () => {
  test("leaves the sticky navigation offset to delino-ui", () => {
    // The top bar wraps, so a fixed app offset would let it cover the
    // navigation. delino-ui offsets `.dui-sidebar` by the measured height.
    for (const [, body] of css.matchAll(
      /\.sidenav(?![-\w])[^{}]*\{([^}]*)\}/g,
    )) {
      expect(body).not.toMatch(/(?:^|[\s;])(?:position|top|inset[\w-]*)\s*:/);
    }
    // The sticky range is the exact complement of the compact query. A
    // min-width bound would leave fractional widths without a sticky navigation.
    expect(css).toContain(`@media ${COMPACT_QUERY} {`);
    const sticky =
      /@media ([^{]+) \{\s*\.dui-sidebar \{\s*position: sticky;\s*top: calc\(var\(--topbar-height/.exec(
        uiCss,
      );
    expect(sticky?.[1]).toBe(`not all and ${COMPACT_QUERY}`);
  });

  test("wraps the top bar outside the compact query too", () => {
    // Long labels (for example German) overflow a non-wrapping bar between the
    // compact query and wide desktops.
    const rule = (selector: string) =>
      new RegExp(`\\n${selector} \\{([^}]*)\\}`).exec(css)?.[1] ?? "";
    expect(rule("\\.topbar")).toContain("flex-wrap: wrap;");
    expect(rule("\\.topbar-links")).toContain("flex-wrap: wrap;");
  });
});

describe("sticky top bar", () => {
  test("scrolls targets below the measured top bar height", () => {
    // The bar wraps, so a fixed offset would leave a footnote target under it
    // at some widths or languages. `shell.tsx` publishes the measured height.
    const root = /\nhtml \{([^}]*)\}/.exec(css)?.[1] ?? "";
    expect(root).toContain("scroll-padding-top: calc(var(--topbar-height");
  });
});
