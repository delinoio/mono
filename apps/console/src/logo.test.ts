// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

describe("Console service logo", () => {
  test("ships the pure vector Console interlocking-shell icon SVG", () => {
    const svg = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(svg).toContain('viewBox="0 0 512 512"');
    expect(svg).toContain('id="cn-cool"');
    expect(svg).toContain('id="cn-warm"');
    expect(svg).toContain('id="cn-core"');
  });
});

test("nested routes install the same standalone Console at the root", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const { head } = new DOMParser().parseFromString(html, "text/html");
  const manifestPath = head
    .querySelector('link[rel="manifest"]')
    ?.getAttribute("href");
  expect(manifestPath).toBe("/manifest.webmanifest");
  const manifest = JSON.parse(
    readFileSync(new URL(`../public${manifestPath}`, import.meta.url), "utf8"),
  );
  expect(manifest).toMatchObject({
    id: "/",
    name: "Delino Console",
    start_url: "/",
    scope: "/",
    display: "standalone",
  });

  const appleIcon = head
    .querySelector('link[rel="apple-touch-icon"]')
    ?.getAttribute("href");
  expect(appleIcon).toBe("/apple-touch-icon.png");
  expectPngSize(appleIcon!, 180);
  for (const size of [192, 512]) {
    const icon = manifest.icons.find(
      (entry: { sizes: string; purpose?: string }) =>
        entry.sizes === `${size}x${size}` && (entry.purpose ?? "any") === "any",
    );
    expect(icon.type).toBe("image/png");
    expectPngSize(icon.src, size);
  }
});

function expectPngSize(path: string, size: number) {
  const png = readFileSync(new URL(`../public${path}`, import.meta.url));
  expect(png.toString("ascii", 1, 4)).toBe("PNG");
  // The PNG IHDR chunk stores the width and height as big-endian integers.
  expect(png.readUInt32BE(16)).toBe(size);
  expect(png.readUInt32BE(20)).toBe(size);
}
