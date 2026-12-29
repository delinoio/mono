// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";
import sharp from "sharp";

const warmPixel = (pixels: Buffer, width: number, x: number, y: number) => {
  const offset = (y * width + x) * 3;
  const red = pixels[offset];
  const blue = pixels[offset + 2];
  return red > 180 && red - blue > 60;
};

const coolPixel = (pixels: Buffer, width: number, x: number, y: number) => {
  const offset = (y * width + x) * 3;
  return pixels[offset + 2] > pixels[offset] && pixels[offset + 2] > 100;
};

const renderIcon = async (svg: string, size: number) => {
  const { data, info } = await sharp(Buffer.from(svg))
    .resize(size, size)
    .flatten({ background: "#ffffff" })
    .raw()
    .toBuffer({ resolveWithObject: true });
  return { pixels: data, width: info.width };
};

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

  test("renders the full warm wave at standard and favicon sizes", async () => {
    const source = readFileSync(
      new URL("../public/icon.svg", import.meta.url),
      "utf8",
    );
    const served = readFileSync(
      new URL("../../../apps/gateway/public/icon.svg", import.meta.url),
      "utf8",
    );
    expect(served).toBe(source);

    for (const size of [512, 32, 16]) {
      const { pixels, width } = await renderIcon(source, size);
      const scale = size / 512;
      const x = Math.round(340 * scale);
      const expectedBottom = Math.round(331 * scale);
      const warmRows = Array.from({ length: size }, (_, y) => y).filter((y) =>
        warmPixel(pixels, width, x, y),
      );

      expect(Math.max(...warmRows)).toBeGreaterThanOrEqual(expectedBottom - 1);
      expect(Math.max(...warmRows)).toBeLessThanOrEqual(expectedBottom + 1);

      for (
        let column = Math.ceil(98 * scale - 0.5);
        column <= Math.floor(120 * scale - 0.5);
        column++
      ) {
        const tailRowsStart = Math.floor(205 * scale);
        const tailRowsEnd = Math.ceil(286 * scale);
        const hasWarmPixelInTail = Array.from(
          { length: tailRowsEnd - tailRowsStart + 1 },
          (_, offset) => tailRowsStart + offset,
        ).some((row) => warmPixel(pixels, width, column, row));
        expect(hasWarmPixelInTail).toBe(true);
      }

      if (size === 512) {
        const leftTailTopRows = Array.from(
          { length: 31 },
          (_, index) => 98 + index,
        ).map((column) => {
          const top = Array.from({ length: 512 }, (_, row) => row).find((row) =>
            warmPixel(pixels, width, column, row),
          );
          expect(top).toBeDefined();
          return top!;
        });
        expect(Math.min(...leftTailTopRows)).toBeGreaterThanOrEqual(207);
        expect(Math.max(...leftTailTopRows)).toBeLessThanOrEqual(230);
        expect(
          Math.max(...leftTailTopRows) - Math.min(...leftTailTopRows),
        ).toBeGreaterThanOrEqual(3);

        for (let column = 330; column <= 350; column++) {
          const hasWarmPixelAtLowerEdge = Array.from(
            { length: 7 },
            (_, offset) => 325 + offset,
          ).some((row) => warmPixel(pixels, width, column, row));
          expect(hasWarmPixelAtLowerEdge).toBe(true);
        }

        for (let column = 129; column <= 214; column++) {
          for (let row = 150; row <= 420; row++) {
            expect(warmPixel(pixels, width, column, row)).toBe(false);
          }
        }
        const hasWarmPixelByLeftPillar = Array.from(
          { length: 11 },
          (_, offset) => warmPixel(pixels, width, 128, 221 + offset),
        ).some(Boolean);
        const hasWarmPixelByRightPillar = Array.from(
          { length: 11 },
          (_, offset) => warmPixel(pixels, width, 215, 221 + offset),
        ).some(Boolean);
        expect(hasWarmPixelByLeftPillar).toBe(true);
        expect(hasWarmPixelByRightPillar).toBe(true);
        expect(coolPixel(pixels, width, 340, 250)).toBe(true);
        expect(coolPixel(pixels, width, 340, 370)).toBe(true);
        expect(warmRows.some((row) => coolPixel(pixels, width, 340, row))).toBe(
          false,
        );
      }
    }
  });
});
