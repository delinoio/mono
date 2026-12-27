// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("Gateway Cloud service logo", () => {
  test("ships the pure vector Gateway SVG and removes the legacy hidden #mark symbol", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="gw-arch"');
    expect(svg).toContain('id="gw-wave"');

    const html = readFileSync(
      new URL("../../../apps/console/index.html", import.meta.url),
      "utf8",
    );
    expect(html).not.toContain('id="mark"');
  });
});
