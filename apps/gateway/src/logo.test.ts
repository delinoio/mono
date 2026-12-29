// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("Gateway icon", () => {
  test("keeps the warm-wave mask over the full icon viewport", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain(
      '<mask id="gw-wave-under-left" maskUnits="userSpaceOnUse" x="0" y="0" width="512" height="512">',
    );
  });
});
