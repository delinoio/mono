// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("SandFlow service logo", () => {
  test("ships the pure vector SandFlow parallel S-wave SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="sf-cool"');
    expect(svg).toContain('id="sf-warm"');
  });
});
