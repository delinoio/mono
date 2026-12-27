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
const DELINO_UI_COMPACT_QUERY = "(max-width: 900px)";

describe("responsive navigation", () => {
  test("leaves the sticky navigation offset to delino-ui", () => {
    // The top bar wraps, so a fixed app offset would let it cover the
    // navigation. delino-ui offsets `.dui-sidebar` by the measured height.
    for (const [, body] of css.matchAll(
      /\.sidenav(?![-\w])[^{}]*\{([^}]*)\}/g,
    )) {
      expect(body).not.toMatch(/(?:^|[\s;])(?:position|top|inset[\w-]*)\s*:/);
    }
    // The sticky range is the exact complement of the delino-ui compact query. A
    // min-width bound would leave fractional widths without a sticky navigation.
    expect(css).toContain(`@media ${COMPACT_QUERY} {`);
    const sticky =
      /@media ([^{]+) \{\s*\.dui-sidebar \{\s*position: sticky;\s*top: calc\(var\(--topbar-height/.exec(
        uiCss,
      );
    expect(sticky?.[1]).toBe(`not all and ${DELINO_UI_COMPACT_QUERY}`);
  });
});
