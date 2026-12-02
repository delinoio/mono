// SPDX-License-Identifier: Apache-2.0
import {
  cpSync,
  existsSync,
  readFileSync,
  readdirSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { crc32, deflateSync, inflateSync } from "node:zlib";
import { join } from "node:path";

// The pinned Tauri CLI 3.0.0-alpha.6 initializes the Android and iOS host
// projects from its own templates, which carry the Tauri artwork. `tauri icon`
// only writes into those projects when they already exist. This module copies
// the DeliDev icons that the repository tracks under `src-tauri/icons/` into
// the generated projects after `tauri android init` and `tauri ios init`.
// Remove it when the CLI's mobile init applies the project icons itself.

const PNG_SIGNATURE = Buffer.from([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
]);
const COLOR_TYPE_RGB = 2;
const COLOR_TYPE_RGBA = 6;

/** The iOS marketing icon is the 1024x1024 `ios-marketing` entry of the asset catalog. */
export const IOS_MARKETING_ICON = "AppIcon-512@2x.png";

export const IOS_ICON_SOURCE = join("icons", "ios");
export const IOS_ICON_TARGET = join(
  "gen",
  "apple",
  "Assets.xcassets",
  "AppIcon.appiconset",
);
export const ANDROID_ICON_SOURCE = join("icons", "android");
export const ANDROID_ICON_TARGET = join(
  "gen",
  "android",
  "app",
  "src",
  "main",
  "res",
);

function readChunks(png) {
  if (
    png.length < PNG_SIGNATURE.length ||
    !png.subarray(0, 8).equals(PNG_SIGNATURE)
  ) {
    throw new Error("Not a PNG file");
  }
  const chunks = [];
  let offset = PNG_SIGNATURE.length;
  while (offset + 12 <= png.length) {
    const length = png.readUInt32BE(offset);
    const type = png.toString("latin1", offset + 4, offset + 8);
    chunks.push({
      type,
      data: png.subarray(offset + 8, offset + 8 + length),
    });
    offset += 12 + length;
    if (type === "IEND") break;
  }
  return chunks;
}

function writeChunk(type, data) {
  const body = Buffer.concat([Buffer.from(type, "latin1"), data]);
  const chunk = Buffer.alloc(body.length + 8);
  chunk.writeUInt32BE(data.length, 0);
  body.copy(chunk, 4);
  chunk.writeUInt32BE(crc32(body), body.length + 4);
  return chunk;
}

/** Reads the header fields that decide whether a PNG carries an alpha channel. */
export function readPngHeader(png) {
  const header = readChunks(png).find((chunk) => chunk.type === "IHDR");
  if (!header || header.data.length !== 13) {
    throw new Error("PNG has no valid IHDR chunk");
  }
  return {
    width: header.data.readUInt32BE(0),
    height: header.data.readUInt32BE(4),
    bitDepth: header.data[8],
    colorType: header.data[9],
    interlace: header.data[12],
  };
}

export function hasAlphaChannel(png) {
  const { colorType } = readPngHeader(png);
  // Grayscale with alpha (4) and RGBA (6) carry alpha; a tRNS chunk adds it
  // to the remaining color types.
  return (
    colorType === 4 ||
    colorType === 6 ||
    readChunks(png).some((chunk) => chunk.type === "tRNS")
  );
}

function paeth(left, up, upLeft) {
  const estimate = left + up - upLeft;
  const distanceLeft = Math.abs(estimate - left);
  const distanceUp = Math.abs(estimate - up);
  const distanceUpLeft = Math.abs(estimate - upLeft);
  if (distanceLeft <= distanceUp && distanceLeft <= distanceUpLeft) return left;
  return distanceUp <= distanceUpLeft ? up : upLeft;
}

function unfilter(data, width, height, bytesPerPixel) {
  const stride = width * bytesPerPixel;
  if (data.length !== (stride + 1) * height) {
    throw new Error("PNG image data has an unexpected length");
  }
  const pixels = Buffer.alloc(stride * height);
  for (let row = 0; row < height; row++) {
    const filter = data[row * (stride + 1)];
    const source = row * (stride + 1) + 1;
    const target = row * stride;
    for (let column = 0; column < stride; column++) {
      const left =
        column >= bytesPerPixel ? pixels[target + column - bytesPerPixel] : 0;
      const up = row > 0 ? pixels[target - stride + column] : 0;
      const upLeft =
        row > 0 && column >= bytesPerPixel
          ? pixels[target - stride + column - bytesPerPixel]
          : 0;
      let predictor;
      switch (filter) {
        case 0:
          predictor = 0;
          break;
        case 1:
          predictor = left;
          break;
        case 2:
          predictor = up;
          break;
        case 3:
          predictor = (left + up) >> 1;
          break;
        case 4:
          predictor = paeth(left, up, upLeft);
          break;
        default:
          throw new Error(`PNG uses unknown filter type ${filter}`);
      }
      pixels[target + column] = (data[source + column] + predictor) & 0xff;
    }
  }
  return pixels;
}

/**
 * Decodes an 8-bit non-interlaced RGB or RGBA PNG into raw pixels.
 */
export function decodePng(png) {
  const { width, height, bitDepth, colorType, interlace } = readPngHeader(png);
  if (
    bitDepth !== 8 ||
    interlace !== 0 ||
    (colorType !== COLOR_TYPE_RGB && colorType !== COLOR_TYPE_RGBA)
  ) {
    throw new Error(
      `Unsupported PNG (bit depth ${bitDepth}, color type ${colorType}, interlace ${interlace}); expected 8-bit non-interlaced RGB or RGBA`,
    );
  }
  const channels = colorType === COLOR_TYPE_RGBA ? 4 : 3;
  const idat = Buffer.concat(
    readChunks(png)
      .filter((chunk) => chunk.type === "IDAT")
      .map((chunk) => chunk.data),
  );
  return {
    width,
    height,
    channels,
    pixels: unfilter(inflateSync(idat), width, height, channels),
  };
}

/**
 * Re-encodes an 8-bit RGBA PNG as an 8-bit RGB PNG with no alpha channel.
 * Translucent pixels are composited over `background`. A PNG that already has
 * no alpha channel is returned unchanged.
 */
export function flattenPng(png, background = [255, 255, 255]) {
  if (!hasAlphaChannel(png)) return png;
  const { width, height, channels, pixels } = decodePng(png);
  if (channels !== 4) {
    throw new Error("Cannot flatten a PNG whose alpha channel is a tRNS chunk");
  }
  const stride = width * 3;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let row = 0; row < height; row++) {
    // Filter type 0 (None) keeps the encoder simple; deflate does the rest.
    raw[row * (stride + 1)] = 0;
    for (let column = 0; column < width; column++) {
      const source = (row * width + column) * 4;
      const target = row * (stride + 1) + 1 + column * 3;
      const alpha = pixels[source + 3];
      for (let channel = 0; channel < 3; channel++) {
        raw[target + channel] = Math.round(
          (pixels[source + channel] * alpha +
            background[channel] * (255 - alpha)) /
            255,
        );
      }
    }
  }
  return encodePng(width, height, COLOR_TYPE_RGB, raw);
}

function encodePng(width, height, colorType, raw, level = 9) {
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header[8] = 8;
  header[9] = colorType;
  return Buffer.concat([
    PNG_SIGNATURE,
    writeChunk("IHDR", header),
    writeChunk("IDAT", deflateSync(raw, { level })),
    writeChunk("IEND", Buffer.alloc(0)),
  ]);
}

/**
 * Encodes 8-bit RGBA pixels as a PNG. Test fixtures use it to build icons.
 */
export function encodeRgbaPng(width, height, rgba) {
  const stride = width * 4;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let row = 0; row < height; row++) {
    Buffer.from(rgba.buffer, rgba.byteOffset + row * stride, stride).copy(
      raw,
      row * (stride + 1) + 1,
    );
  }
  return encodePng(width, height, COLOR_TYPE_RGBA, raw, 6);
}

/**
 * Rewrites the iOS marketing icon in `directory` without an alpha channel.
 * Apple rejects a marketing icon that carries one. Returns whether the file
 * existed.
 */
export function flattenIosMarketingIcon(directory) {
  const path = join(directory, IOS_MARKETING_ICON);
  if (!existsSync(path)) return false;
  const png = readFileSync(path);
  const flattened = flattenPng(png);
  if (flattened !== png) writeFileSync(path, flattened);
  return true;
}

/**
 * Makes the iOS marketing icon opaque where `tauri icon --output <outputDir>`
 * wrote it: in the generated iOS project next to `outputDir`'s parent when that
 * project exists, otherwise in `<outputDir>/ios`. Checks both and returns
 * whether either held the icon.
 */
export function flattenGeneratedIosIcons(outputDir) {
  const generated = flattenIosMarketingIcon(
    join(outputDir, "..", IOS_ICON_TARGET),
  );
  const tracked = flattenIosMarketingIcon(join(outputDir, "ios"));
  return generated || tracked;
}

function listFiles(directory, prefix = "") {
  const files = [];
  for (const entry of readdirSync(directory)) {
    const relative = prefix ? join(prefix, entry) : entry;
    if (statSync(join(directory, entry)).isDirectory()) {
      files.push(...listFiles(join(directory, entry), relative));
    } else {
      files.push(relative);
    }
  }
  return files;
}

/**
 * Copies the tracked DeliDev icons into the project that `tauri <platform>
 * init` generated below `tauriDir` and returns the number of copied files.
 * The iOS marketing icon is made opaque on the way.
 */
export function syncMobileIcons(platform, tauriDir) {
  const ios = platform === "ios";
  const source = join(tauriDir, ios ? IOS_ICON_SOURCE : ANDROID_ICON_SOURCE);
  const target = join(tauriDir, ios ? IOS_ICON_TARGET : ANDROID_ICON_TARGET);
  if (!existsSync(source)) {
    throw new Error(`Missing ${platform} icons in ${source}`);
  }
  if (!existsSync(target)) {
    throw new Error(
      `The ${platform} project has no icon directory at ${target}; run \`tauri ${platform} init\` first`,
    );
  }
  const files = listFiles(source);
  if (files.length === 0) {
    throw new Error(`The ${platform} icon directory ${source} is empty`);
  }
  for (const file of files) {
    cpSync(join(source, file), join(target, file), {
      recursive: true,
      force: true,
    });
  }
  if (ios && !flattenIosMarketingIcon(target)) {
    throw new Error(`The ${platform} icons have no ${IOS_MARKETING_ICON}`);
  }
  return files.length;
}
