// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("OwnSand service logo", () => {
  test("ships the pure vector OwnSand isometric cube SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="os-front"');
    expect(svg).toContain('id="os-back-mask"');
  });
});
