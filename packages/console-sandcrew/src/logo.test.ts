// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("SandCrew service logo", () => {
  test("ships the pure vector SandCrew interlocking loop SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="sc-cool"');
    expect(svg).toContain('id="sc-warm"');
  });
});
