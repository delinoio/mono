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
});

describe("inline links", () => {
  test("underlines links inside running text at rest", () => {
    // Link and surrounding text differ by color only (about 1.3:1), so an
    // underline must identify the link without hover.
    const rule =
      /:where\(p, \.empty, \.notice\) a:where\(:not\(\.dui-button\)\) \{([^}]*)\}/.exec(
        css,
      );
    expect(rule?.[1]).toMatch(/text-decoration:\s*underline/);
  });

  test("keeps navigation links plain at rest", () => {
    const base = /\na:where\(:not\(\.dui-button\)\) \{([^}]*)\}/.exec(css);
    expect(base?.[1]).toMatch(/text-decoration:\s*none/);
    // The prose rule must not reach the navigation classes.
    for (const name of ["brand", "topbar-link", "list-link", "sidenav"]) {
      expect(css).not.toMatch(
        new RegExp(`:where\\(p, \\.empty, \\.notice\\)[^{]*\\.${name}\\b`),
      );
    }
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\s*\{[^}]*color:\s*var\(--dui-color-text-muted\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a:hover\s*\{[^}]*color:\s*var\(--dui-color-text\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\[aria-current="page"\]\s*\{[^}]*color:\s*var\(--dui-color-accent-graphic\);/,
    );
  });
});
