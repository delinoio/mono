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
});
