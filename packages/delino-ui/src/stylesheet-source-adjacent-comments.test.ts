// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";

import { findRuleBlock } from "./stylesheet-source.ts";

describe("stylesheet source helper: comments one character apart", () => {
  test.each([
    [".a/**/b/**/c", ".a/**/bc"],
    [".a/**/b/**/c/**/d", ".a/**/bcd"],
    [".a/**/bb/**/c", ".a/**/bbc"],
  ])("keeps every comment of %s", (selector, withoutLaterComment) => {
    const source = `${selector} { color: red; }`;
    expect(findRuleBlock(source, selector)).toBe("color: red;");
    expect(findRuleBlock(source, withoutLaterComment)).toBeNull();
  });

  test("keeps the later comment after a comment next to whitespace", () => {
    const source = ".a /**/b/**/c { color: red; }";
    expect(findRuleBlock(source, ".a b/**/c")).toBe("color: red;");
    expect(findRuleBlock(source, ".a bc")).toBeNull();
  });

  test("removes consecutive comments at the start of a selector", () => {
    const source = "/**//**/.a { color: red; }";
    expect(findRuleBlock(source, ".a")).toBe("color: red;");
  });
});
