// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

const COMPACT_QUERY = "(max-width: 760px)";

describe("responsive navigation", () => {
  test("keeps the navigation sticky for every width above the compact query", () => {
    expect(css).toContain(`@media ${COMPACT_QUERY} {`);
    const stickyBlock =
      /@media ([^{]+) \{\s*(?:\/\*[\s\S]*?\*\/\s*)?\.sidenav \{\s*position: sticky;/.exec(
        css,
      );
    expect(stickyBlock).not.toBeNull();
    // A min-width bound would leave fractional widths between the two queries
    // without a sticky navigation.
    expect(stickyBlock?.[1]).toBe(`not all and ${COMPACT_QUERY}`);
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
