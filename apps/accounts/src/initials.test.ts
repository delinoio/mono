// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { initialsOf } from "./initials.ts";

describe("initialsOf", () => {
  test.each([
    ["Ada Lovelace", "AL"],
    ["  grace   hopper  ", "GH"],
    ["Ada", "AD"],
    ["A", "A"],
    ["", ""],
    ["   ", ""],
  ])("shows the initials of %j as %j", (name, expected) => {
    expect(initialsOf(name)).toBe(expected);
  });

  test("keeps a supplementary character whole as the first initial", () => {
    expect(initialsOf("🍒 Berry")).toBe("🍒B");
    expect(initialsOf("Berry 🍒")).toBe("B🍒");
  });

  test("keeps supplementary characters whole in a single word", () => {
    expect(initialsOf("🍒🍓🍇")).toBe("🍒🍓");
  });

  test("shows no lone surrogate", () => {
    for (const name of ["🍒 Berry", "🍒🍓", "𠮷野 家"]) {
      // encodeURIComponent throws a URIError on a lone surrogate.
      expect(() => encodeURIComponent(initialsOf(name))).not.toThrow();
    }
  });
});
