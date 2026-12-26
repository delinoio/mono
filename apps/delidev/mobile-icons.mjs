// SPDX-License-Identifier: Apache-2.0
import { spawnSync } from "node:child_process";
import {
  cpSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { crc32, deflateSync, inflateSync } from "node:zlib";
import { dirname, join, sep } from "node:path";

// The pinned Tauri CLI 3.0.0-alpha.7 initializes the Android and iOS host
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
/** The host project directory that `tauri <platform> init` creates, below `src-tauri/`. */
export const IOS_HOST = join("gen", "apple");
export const ANDROID_HOST = join("gen", "android");
/**
 * Set to `1` to install the tracked icons into a host project that existed
 * before this `init` run, for example one generated before the wrapper applied
 * the icons. Without it, init leaves an existing host's icons untouched so
 * launcher customizations survive.
 */
export const REFRESH_LAUNCHER_ICONS_ENV = "DELIDEV_REFRESH_LAUNCHER_ICONS";

// Launcher files that every Android density directory must provide.
const ANDROID_DENSITY_ICONS = [
  "ic_launcher.png",
  "ic_launcher_foreground.png",
  "ic_launcher_round.png",
];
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
 * wrote it. The CLI selects exactly one destination: the generated iOS asset
 * catalog next to `outputDir`'s parent when that directory exists, otherwise
 * `<outputDir>/ios`. Only that destination is rewritten; the other location
 * holds a file the run did not produce, so it stays untouched and cannot fail
 * the run. Returns whether the selected destination held the icon.
 */
export function flattenGeneratedIosIcons(outputDir) {
  const catalog = join(outputDir, "..", IOS_ICON_TARGET);
  const destination = isDirectory(catalog) ? catalog : join(outputDir, "ios");
  return flattenIosMarketingIcon(destination);
}

function isDirectory(path) {
  try {
    return statSync(path).isDirectory();
  } catch {
    return false;
  }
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

/** Returns whether the host project of `platform` exists below `tauriDir`. */
export function mobileHostExists(platform, tauriDir) {
  return existsSync(
    join(tauriDir, platform === "ios" ? IOS_HOST : ANDROID_HOST),
  );
}

/** Marker files below `src-tauri/gen/` that record a host whose icons are not installed yet. */
const PENDING_MARKER_PREFIX = ".delidev-pending-icons-";

// The marker lives next to, not inside, the host project that Tauri creates,
// and `src-tauri/.gitignore` ignores it. It survives `cargo clean`.
function pendingMarkerPath(platform, tauriDir) {
  return join(tauriDir, "gen", `${PENDING_MARKER_PREFIX}${platform}`);
}

/**
 * Records that the `platform` host project still needs the tracked icons.
 * Call it before the stock CLI creates the host or before a refresh of an
 * existing host, so an init that fails before or during icon installation stays
 * retryable.
 */
export function markIconInstallPending(platform, tauriDir) {
  const marker = pendingMarkerPath(platform, tauriDir);
  mkdirSync(dirname(marker), { recursive: true });
  writeFileSync(marker, "");
}

/** Clears the marker after the icons are installed and verified. */
export function clearIconInstallPending(platform, tauriDir) {
  rmSync(pendingMarkerPath(platform, tauriDir), { force: true });
}

/** Returns whether an earlier init left the `platform` host without verified icons. */
export function isIconInstallPending(platform, tauriDir) {
  return existsSync(pendingMarkerPath(platform, tauriDir));
}

/**
 * Decides whether `init` installs the tracked icons. A host that `init` just
 * created, or one whose earlier init did not finish installing them
 * (`iconInstallPending`), always gets them. A completed or legacy host (no
 * marker) only gets them when `env` sets `DELIDEV_REFRESH_LAUNCHER_ICONS=1`.
 */
export function shouldInstallMobileIcons(
  hostExisted,
  iconInstallPending = false,
  env = process.env,
) {
  return (
    !hostExisted ||
    iconInstallPending ||
    env[REFRESH_LAUNCHER_ICONS_ENV] === "1"
  );
}

function missingFiles(directory, files) {
  return files.filter((file) => !existsSync(join(directory, file)));
}

// Returns the `files` below `source` that have no Git index entry, when
// `tauriDir` is in a Git checkout. Only the metadata at the root of this
// repository counts, three directories above `src-tauri/`, so a source tree
// without its own metadata (for example an archive) is not judged by an
// unrelated repository that encloses it.
function unindexedSources(tauriDir, source, files) {
  if (!existsSync(join(tauriDir, "..", "..", "..", ".git"))) return [];
  const env = { ...process.env };
  // A caller such as a Git hook can point Git at another repository or index.
  delete env.GIT_DIR;
  delete env.GIT_WORK_TREE;
  delete env.GIT_INDEX_FILE;
  const { error, status, stdout, stderr } = spawnSync(
    "git",
    ["-C", source, "ls-files", "--cached", "-z"],
    { encoding: "utf8", env },
  );
  if (error || status !== 0) {
    throw new Error(
      `Cannot read the Git index for ${source}: ${error?.message ?? stderr.trim()}`,
    );
  }
  const indexed = new Set(stdout.split("\0"));
  return files.filter((file) => !indexed.has(file.split(sep).join("/")));
}

// Verifies that the host the icons were copied into names only files that now
// exist, and that the repository tracks each of them. The destination alone
// cannot prove the second: the Tauri template ships files with the same names,
// so a missing tracked icon would otherwise leave the template artwork in the
// installed project. Android's manifest selects `@mipmap/ic_launcher`; iOS lists
// its files in the asset catalog's Contents.json.
function verifyInstalledIcons(platform, tauriDir, source, target) {
  // `required` is the set the generated project names; the destination check
  // covers it. `tracked` additionally covers the adaptive icon's resources.
  let required;
  let tracked;
  if (platform === "ios") {
    const catalog = join(target, "Contents.json");
    if (!existsSync(catalog)) {
      throw new Error(
        `The ios project has no asset catalog at ${catalog}; cannot verify the installed icons`,
      );
    }
    required = JSON.parse(readFileSync(catalog, "utf8")).images.flatMap(
      (image) => (image.filename ? [image.filename] : []),
    );
    // The marketing icon is required even when the catalog does not name it.
    tracked = [...new Set([IOS_MARKETING_ICON, ...required])];
  } else {
    const densities = readdirSync(target).filter((entry) =>
      /^mipmap-(?!anydpi)/.test(entry),
    );
    required = [
      ...densities.map((entry) => join(entry, "ic_launcher.png")),
      join("mipmap-anydpi-v26", "ic_launcher.xml"),
    ];
    // The adaptive icon `mipmap-anydpi-v26/ic_launcher.xml` references
    // `@mipmap/ic_launcher_foreground` and `@color/ic_launcher_background`, and
    // the manifest's round icon is `@mipmap/ic_launcher_round`. The Tauri
    // template ships the same names, so a missing tracked file would silently
    // leave template artwork in the installed project.
    tracked = [
      ...densities.flatMap((entry) =>
        ANDROID_DENSITY_ICONS.map((icon) => join(entry, icon)),
      ),
      join("mipmap-anydpi-v26", "ic_launcher.xml"),
      join("values", "ic_launcher_background.xml"),
    ];
  }
  const missing = missingFiles(target, required);
  if (missing.length > 0) {
    throw new Error(
      `The ${platform} project at ${target} still lacks the launcher icons ${missing.join(", ")}; add them under ${platform === "ios" ? IOS_ICON_SOURCE : ANDROID_ICON_SOURCE}`,
    );
  }
  const absent = missingFiles(source, tracked);
  if (absent.length > 0) {
    throw new Error(
      `The tracked ${platform} icons lack the launcher icons ${absent.map((file) => join(source, file)).join(", ")} that the generated ${platform} project at ${target} names; add them under ${source}`,
    );
  }
  const unindexed = unindexedSources(tauriDir, source, tracked);
  if (unindexed.length > 0) {
    throw new Error(
      `Git does not track the launcher icons ${unindexed.map((file) => join(source, file)).join(", ")} that the generated ${platform} project at ${target} names; add them with \`git add\``,
    );
  }
}

/**
 * Copies the tracked DeliDev icons into the project that `tauri <platform>
 * init` generated below `tauriDir` and returns the number of copied files.
 * The iOS marketing icon is made opaque on the way. Afterwards it checks that
 * every launcher file the generated project names exists and that the tracked
 * icons provide each of them.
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
  if (ios) {
    // The generated slot can hold the template marketing icon, which would
    // satisfy the check below without a tracked icon.
    const trackedMarketing = join(source, IOS_MARKETING_ICON);
    if (!existsSync(trackedMarketing)) {
      throw new Error(
        `The tracked ${platform} icons have no ${trackedMarketing}; add the ${IOS_MARKETING_ICON} marketing icon`,
      );
    }
    flattenIosMarketingIcon(target);
  }
  verifyInstalledIcons(platform, tauriDir, source, target);
  return files.length;
}
