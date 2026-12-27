// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";
import { hasAlphaChannel } from "../mobile-icons.mjs";

describe("DeliDev service logo", () => {
  test("ships the pure vector DeliDev brackets SVG and opaque iOS marketing icon", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="dd-l-top"');
    expect(svg).toContain('id="dd-r-top"');

    const trackedIos = readFileSync(
      new URL("../src-tauri/icons/ios/AppIcon-512@2x.png", import.meta.url),
    );
    const genIos = readFileSync(
      new URL(
        "../src-tauri/gen/apple/Assets.xcassets/AppIcon.appiconset/AppIcon-512@2x.png",
        import.meta.url,
      ),
    );
    expect(hasAlphaChannel(trackedIos)).toBe(false);
    expect(hasAlphaChannel(genIos)).toBe(false);
    expect(trackedIos.equals(genIos)).toBe(true);
  });
});
