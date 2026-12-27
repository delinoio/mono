// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("Accounts service logo", () => {
  test("ships the pure vector Accounts shield icon SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="ac-outer-top"');
    expect(svg).toContain('id="ac-inner"');
  });
});
