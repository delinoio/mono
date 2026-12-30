// SPDX-License-Identifier: Apache-2.0

// Color contrast helpers of the theme tests of the two Rspress sites, which
// keep the same brand variables and contrast rules in `theme/index.css`.
//
// `browser.evaluate` serializes the function that it receives. A function that
// runs in the page therefore must not read a value of this module: pass it as
// the argument, as `readHeroButtonInterior` does with its selector.
import { readFile } from "node:fs/promises";

type Json = string | number | boolean | null | Json[] | { [key: string]: Json };

// The parts of the e2e fixtures that the helpers use. The repository root,
// which resolves the imports of this directory, does not depend on
// `@e2e-dev/web`, so the type is not imported from there.
interface PageFixtures {
  app: { screenshot(label?: string): Promise<string> };
  browser: {
    evaluate<T extends Json, Arg extends Json>(
      fn: (arg: Arg) => T | Promise<T>,
      arg: Arg,
    ): Promise<T>;
  };
}

// An sRGB color with 0..255 channels and a 0..1 alpha.
export type Rgba = { r: number; g: number; b: number; a: number };

// Helpers that `installColorKit` attaches to `window`. `browser.evaluate`
// serializes one function, so a test that needs color math installs the kit
// first and reads it from the page in the function that it evaluates.
export interface ColorKit {
  parse(color: string): Rgba;
  resolve(name: string): Rgba;
  over(foreground: Rgba, background: Rgba): Rgba;
  stops(image: string): Rgba[];
  ratio(foreground: Rgba, background: Rgba): number;
  effectiveOpacity(element: Element): number;
  renderedRatio(
    foreground: Rgba,
    surface: Rgba,
    page: Rgba,
    opacity: number,
  ): number;
}

export type BrandContrast = { token: string; surface: string; ratio: number };

// An undefined custom property would make the probe inherit the body color.
// Fail before resolving the probe so that inherited color cannot pass a check.
export const installColorKit = () =>
  function () {
    const parse = (color: string): Rgba => {
      // `color-mix()` computes to `color(srgb r g b / a)` with 0..1 channels,
      // while `rgb()` and `rgba()` use 0..255 channels.
      if (color.startsWith("color(") && !color.startsWith("color(srgb ")) {
        throw new Error(`Unsupported color space in ${color}`);
      }
      const scale = color.startsWith("color(") ? 255 : 1;
      // Keep the sign of every component: CSS allows negative components,
      // and dropping the minus would measure a different color.
      const channels = (color.match(/-?\d*\.?\d+(?:e[-+]?\d+)?/gi) ?? []).map(
        Number,
      );
      const [r, g, b] = channels.slice(0, 3).map((value) => value * scale);
      // The contrast math covers only the sRGB gamut and does no gamut
      // mapping, so an out-of-gamut color fails instead of being guessed.
      if ([r, g, b].some((value) => value! < 0 || value! > 255)) {
        throw new Error(`Unsupported out-of-gamut color ${color}`);
      }
      return { r: r!, g: g!, b: b!, a: channels[3] ?? 1 };
    };
    const resolve = (name: string): Rgba => {
      if (
        !getComputedStyle(document.documentElement)
          .getPropertyValue(name)
          .trim()
      ) {
        throw new Error(`${name} is not defined`);
      }
      const probe = document.createElement("span");
      document.body.append(probe);
      probe.style.color = `var(${name})`;
      const color = parse(getComputedStyle(probe).color);
      probe.remove();
      return color;
    };
    // Composites a translucent foreground over an opaque background.
    const over = (foreground: Rgba, background: Rgba): Rgba => ({
      r: foreground.r * foreground.a + background.r * (1 - foreground.a),
      g: foreground.g * foreground.a + background.g * (1 - foreground.a),
      b: foreground.b * foreground.a + background.b * (1 - foreground.a),
      a: 1,
    });
    // Reads the color stops of a computed `linear-gradient(...)`. It splits
    // the gradient into its top-level arguments and returns one color per
    // color stop. It skips the optional leading direction and the bare
    // interpolation hints, and ignores the optional stop positions. It
    // throws when a stop uses a syntax that `parse` cannot read, such as
    // `oklab()`, `oklch()` or `hsl()`. A regex scan for known color
    // functions would drop such a stop and check the remaining colors only.
    const stops = (image: string): Rgba[] => {
      const prefix = "linear-gradient(";
      if (!image.startsWith(prefix) || !image.endsWith(")")) {
        throw new Error(`Expected a linear-gradient(), got ${image}`);
      }
      const args: string[] = [];
      let depth = 0;
      let start = prefix.length;
      for (let i = start; i < image.length - 1; i += 1) {
        const char = image[i];
        if (char === "(") {
          depth += 1;
        } else if (char === ")") {
          depth -= 1;
          if (depth < 0) {
            throw new Error(`Unbalanced parentheses in ${image}`);
          }
        } else if (char === "," && depth === 0) {
          args.push(image.slice(start, i).trim());
          start = i + 1;
        }
      }
      if (depth !== 0) {
        throw new Error(`Unbalanced parentheses in ${image}`);
      }
      args.push(image.slice(start, image.length - 1).trim());

      const length = "-?(?:\\d*\\.)?\\d+(?:%|[a-z]+)?";
      const direction = new RegExp(
        `^(?:to\\s|in\\s|-?(?:\\d*\\.)?\\d+(?:deg|grad|rad|turn)$)`,
      );
      const hint = new RegExp(`^${length}$`);
      const stop = new RegExp(
        `^(rgba?\\([^()]*\\)|color\\(srgb [^()]*\\))((?:\\s+${length}){0,2})$`,
      );
      const candidates = args.filter(
        (arg, index) =>
          !(index === 0 && direction.test(arg)) && !hint.test(arg),
      );
      const unsupported = candidates.filter((arg) => !stop.test(arg));
      if (unsupported.length > 0) {
        throw new Error(
          `Unsupported gradient color stop ${unsupported
            .map((arg) => `"${arg}"`)
            .join(", ")} in ${image}`,
        );
      }
      const found = candidates.map((arg) => parse(stop.exec(arg)![1]!));
      if (found.length !== candidates.length) {
        throw new Error(
          `Parsed ${found.length} of ${candidates.length} gradient color stops in ${image}`,
        );
      }
      if (found.length < 2) {
        throw new Error(`Expected a gradient with color stops, got ${image}`);
      }
      return found;
    };
    const luminance = ({ r, g, b }: Rgba) => {
      const [lr, lg, lb] = [r, g, b].map((value) => {
        const channel = value / 255;
        return channel <= 0.03928
          ? channel / 12.92
          : ((channel + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * lr! + 0.7152 * lg! + 0.0722 * lb!;
    };
    const ratio = (foreground: Rgba, background: Rgba) => {
      const first = luminance(foreground);
      const second = luminance(background);
      return (
        (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05)
      );
    };
    // Every element composites its whole subtree as a group, so a faded
    // ancestor fades the element even when its own opacity stays 1.
    const effectiveOpacity = (element: Element) => {
      let opacity = 1;
      for (
        let node: Element | null = element;
        node;
        node = node.parentElement
      ) {
        opacity *= Number(getComputedStyle(node).opacity);
      }
      return opacity;
    };
    // Contrast as painted: group opacity fades the foreground and the
    // surface under it toward the opaque page behind the faded group. The
    // surface must be opaque.
    const renderedRatio = (
      foreground: Rgba,
      surface: Rgba,
      page: Rgba,
      opacity: number,
    ) => {
      const fade = (color: Rgba) => over({ ...color, a: opacity }, page);
      return ratio(fade(over(foreground, surface)), fade(surface));
    };
    const kit: ColorKit = {
      parse,
      resolve,
      over,
      stops,
      ratio,
      effectiveOpacity,
      renderedRatio,
    };
    (window as unknown as { colorKit: ColorKit }).colorKit = kit;
    return true;
  };

export const readBrandContrast = () =>
  function (checkDarkContrast: boolean) {
    const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
    const join = ({ r, g, b }: Rgba) => [r, g, b].join(",");
    const brand = kit.resolve("--rp-c-brand");
    const brandLight = kit.resolve("--rp-c-brand-light");
    const brandLighter = kit.resolve("--rp-c-brand-lighter");
    const palette = {
      brand: join(brand),
      brandLight: join(brandLight),
      brandLighter: join(brandLighter),
      brandDark: join(kit.resolve("--rp-c-brand-dark")),
      brandDarker: join(kit.resolve("--rp-c-brand-darker")),
    };
    if (!checkDarkContrast) {
      return { ...palette, contrasts: [] };
    }

    const surfaces = [
      "--rp-c-bg",
      "--rp-c-bg-soft",
      "--rp-c-bg-mute",
      "--rp-c-bg-alt",
    ].map((surface) => {
      const background = kit.resolve(surface);
      if (background.a !== 1) {
        throw new Error(`${surface} must be opaque, got alpha ${background.a}`);
      }
      return { surface, background };
    });
    const tokens = [
      { token: "--rp-c-brand", foreground: brand },
      { token: "--rp-c-brand-light", foreground: brandLight },
      { token: "--rp-c-brand-lighter", foreground: brandLighter },
    ];
    const contrasts: BrandContrast[] = tokens.flatMap(({ token, foreground }) =>
      surfaces.map(({ surface, background }) => ({
        token,
        surface,
        ratio: kit.ratio(kit.over(foreground, background), background),
      })),
    );
    return { ...palette, contrasts };
  };

// Adds a minimal overview group, which Rspress renders on its overview
// pages, because neither app has such a page. It reuses the Rspress class
// names, so the real Rspress and theme styles apply.
export const addOverviewGroup = () =>
  function () {
    const group = document.createElement("div");
    group.style.cssText =
      "position:fixed;top:80px;left:200px;right:200px;z-index:9999;padding:24px;background:var(--rp-c-bg)";
    group.innerHTML =
      '<div class="rp-overview-group"><div class="rp-overview-group__item">' +
      '<div class="rp-overview-group__item__title">' +
      '<a class="rp-overview-group__item__title__link" href="#">Overview group</a>' +
      "</div></div></div>";
    document.body.append(group);
    return true;
  };

// Returns the alpha channel of a computed CSS color. Browsers serialize computed
// colors as `rgb(r, g, b)`, `rgba(r, g, b, a)`, or the modern space-separated
// forms such as `rgb(r g b / a)` and `color(srgb r g b / a)`. A color without
// an alpha component is fully opaque; an unparseable color throws so the test
// cannot pass on a format it does not understand.
export function computedColorAlpha(color: string): number {
  const normalized = color.trim().toLowerCase();
  if (normalized === "transparent") {
    return 0;
  }
  const match = /^(?:rgba?|color)\((.*)\)$/.exec(normalized);
  if (!match) {
    throw new Error(`Unrecognized computed color: ${color}`);
  }
  const body = match[1];
  const slash = body.indexOf("/");
  let alphaText: string | undefined;
  if (slash >= 0) {
    alphaText = body.slice(slash + 1).trim();
  } else if (body.includes(",")) {
    const parts = body.split(",").map((part) => part.trim());
    alphaText = parts.length === 4 ? parts[3] : undefined;
  }
  if (alphaText === undefined) {
    return 1;
  }
  const alpha = alphaText.endsWith("%")
    ? parseFloat(alphaText) / 100
    : parseFloat(alphaText);
  if (Number.isNaN(alpha)) {
    throw new Error(`Unrecognized computed color alpha: ${color}`);
  }
  return alpha;
}

export const heroButtonSelector = ".rp-home-hero__action.rp-button--brand";

// Samples the colors that the browser actually paints across the hero
// button, label hidden, and returns the lowest contrast of the label color
// against them. The stop list cannot see colors between stops: their
// positions and the interpolation space (for example `in hsl longer hue`)
// decide what is painted there.
export const readHeroButtonInterior = async (
  { app, browser }: PageFixtures,
  effectiveOpacity: number,
) => {
  const { originalStyles, ...sample } = await browser.evaluate(
    async ({ selector }) => {
      await document.fonts.ready;
      const element = document.querySelector<HTMLElement>(selector);
      if (!element) {
        throw new Error("The hero button is missing");
      }
      const style = getComputedStyle(element);
      // Read the label color before the label is hidden: `style` is live.
      const label = style.color;
      const rect = element.getBoundingClientRect();
      // Rounded corners paint the page behind the button. Stay inside them.
      const radius = Math.min(
        parseFloat(style.borderTopLeftRadius) || 0,
        rect.width / 2,
        rect.height / 2,
      );
      const inset = Math.ceil(radius * 0.35) + 1;
      const hiddenStyles = {
        color: "transparent",
        "-webkit-text-fill-color": "transparent",
        "text-shadow": "none",
      };
      const originalStyles = Object.entries(hiddenStyles).map(
        ([property, value]) => {
          const original = element.style.getPropertyValue(property);
          const priority = element.style.getPropertyPriority(property);
          element.style.setProperty(property, value, "important");
          return { property, original, priority };
        },
      );
      return {
        area: {
          left: rect.left + inset,
          top: rect.top + inset,
          right: rect.right - inset,
          bottom: rect.bottom - inset,
        },
        label,
        width: window.innerWidth,
        height: window.innerHeight,
        originalStyles,
      };
    },
    { selector: heroButtonSelector },
  );

  let screenshot: string;
  try {
    screenshot = await app.screenshot("hero-button-interior");
  } finally {
    await browser.evaluate(
      ({ selector, originalStyles }) => {
        const element = document.querySelector<HTMLElement>(selector);
        if (!element) {
          throw new Error("Cannot restore the hero button");
        }
        for (const { property, original, priority } of originalStyles) {
          element.style.setProperty(property, original, priority);
        }
        return true;
      },
      { selector: heroButtonSelector, originalStyles },
    );
  }

  const png = await readFile(screenshot, "base64");
  return browser.evaluate(
    async ({ png, area, label, width, height, effectiveOpacity }) => {
      const { colorKit: kit } = window as unknown as { colorKit: ColorKit };
      const image = new Image();
      image.src = `data:image/png;base64,${png}`;
      await image.decode();
      const canvas = document.createElement("canvas");
      canvas.width = image.naturalWidth;
      canvas.height = image.naturalHeight;
      const context = canvas.getContext("2d");
      if (!context) {
        throw new Error("Cannot sample the hero button: no canvas");
      }
      context.drawImage(image, 0, 0);
      const scaleX = canvas.width / width;
      const scaleY = canvas.height / height;
      const left = Math.max(0, Math.ceil(area.left * scaleX));
      const top = Math.max(0, Math.ceil(area.top * scaleY));
      const right = Math.min(canvas.width, Math.floor(area.right * scaleX));
      const bottom = Math.min(canvas.height, Math.floor(area.bottom * scaleY));
      if (right <= left || bottom <= top) {
        throw new Error("The hero button interior is not in the screenshot");
      }
      const { data } = context.getImageData(
        left,
        top,
        right - left,
        bottom - top,
      );
      // The label fades with the button and with every ancestor.
      const parsed = kit.parse(label);
      const text = { ...parsed, a: parsed.a * effectiveOpacity };
      let lowest = Infinity;
      for (let i = 0; i < data.length; i += 4) {
        if (data[i + 3] !== 255) {
          throw new Error("A hero button pixel is translucent");
        }
        const paint = { r: data[i]!, g: data[i + 1]!, b: data[i + 2]!, a: 1 };
        lowest = Math.min(lowest, kit.ratio(kit.over(text, paint), paint));
      }
      return lowest;
    },
    { png, ...sample, effectiveOpacity },
  );
};
