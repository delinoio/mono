// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("SandRun service logo", () => {
  test("ships the pure vector SandRun kinetic chevron SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="sr-outer-top"');
    expect(svg).toContain('id="sr-inner-full"');
  });
});
