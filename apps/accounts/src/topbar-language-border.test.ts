// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { describe, expect, test } from "@rstest/core";

const css = stripComments(
  readFileSync(new URL("./index.css", import.meta.url), "utf8"),
);
const uiCss = stripComments(
  readFileSync(
    createRequire(import.meta.url).resolve("delino-ui/styles.css"),
    "utf8",
  ),
);

function stripComments(text: string): string {
  return text.replace(/\/\*[\s\S]*?\*\//g, "");
}

function ruleBodies(stylesheet: string, selector: string): string[] {
  const bodies: string[] = [];
  let prelude = "";
  let index = 0;
  while (index < stylesheet.length) {
    const char = stylesheet[index]!;
    if (char === '"' || char === "'") {
      const start = index;
      index += 1;
      while (index < stylesheet.length && stylesheet[index] !== char) {
        index += stylesheet[index] === "\\" ? 2 : 1;
      }
      index += 1;
      prelude += stylesheet.slice(start, index);
    } else if (char === "{") {
      if (prelude.replace(/\s+/g, " ").trim() === selector) {
        const close = stylesheet.indexOf("}", index + 1);
        if (close === -1) throw new Error(`unclosed rule ${selector}`);
        bodies.push(stylesheet.slice(index + 1, close));
        index = close + 1;
      } else {
        index += 1;
      }
      prelude = "";
    } else if (char === "}" || char === ";") {
      prelude = "";
      index += 1;
    } else {
      prelude += char;
      index += 1;
    }
  }
  return bodies;
}

function ruleBody(stylesheet: string, selector: string): string {
  const bodies = ruleBodies(stylesheet, selector);
  expect(bodies, selector).toHaveLength(1);
  return bodies[0]!;
}

function declarations(body: string): Map<string, string> {
  const result = new Map<string, string>();
  for (const match of body.matchAll(/([-\w]+)\s*:\s*([^;]+);/g)) {
    result.set(match[1]!, match[2]!.trim());
  }
  return result;
}

function declaredValue(
  stylesheet: string,
  selector: string,
  property: string,
): string | undefined {
  return ruleBodies(stylesheet, selector)
    .map((body) => declarations(body).get(property))
    .filter((value): value is string => value !== undefined)
    .at(-1);
}

function borderColor(body: string): string | undefined {
  const found = declarations(body);
  const explicit = found.get("border-color");
  if (explicit !== undefined) return explicit.split(/\s+/)[0];
  const shorthand = found.get("border");
  if (shorthand === undefined) return undefined;
  return shorthand.match(/var\(--[\w-]+\)|#[0-9a-fA-F]{3,8}/)?.[0];
}

function tokens(body: string): Map<string, string> {
  const result = new Map<string, string>();
  for (const match of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) {
    result.set(match[1]!, match[2]!.trim());
  }
  return result;
}

function resolve(value: string, scheme: Map<string, string>): string {
  const variable = /^var\((--[\w-]+)\)$/.exec(value.trim());
  if (variable === null) return value.trim();
  const resolved = scheme.get(variable[1]!);
  if (resolved === undefined) throw new Error(`unresolved token ${value}`);
  return resolve(resolved, scheme);
}

function luminance(hex: string): number {
  const channels = [1, 3, 5].map((index) => {
    const channel = Number.parseInt(hex.slice(index, index + 2), 16) / 255;
    return channel <= 0.04045
      ? channel / 12.92
      : ((channel + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!;
}

function contrast(first: string, second: string): number {
  const [high, low] = [luminance(first), luminance(second)].sort(
    (a, b) => b - a,
  );
  return (high! + 0.05) / (low! + 0.05);
}

const darkMediaRoot =
  /@media \(prefers-color-scheme: dark\)\s*\{\s*:root\s*\{([^}]*)\}/.exec(
    uiCss,
  )?.[1];
if (darkMediaRoot === undefined) throw new Error("missing dark :root tokens");

const baseRoot = ruleBodies(uiCss, ":root")[0];
if (baseRoot === undefined) throw new Error("missing :root tokens");
const lightBase = tokens(baseRoot);
const schemes = {
  light: lightBase,
  dark: new Map([...lightBase, ...tokens(darkMediaRoot)]),
  explicitLight: new Map([
    ...lightBase,
    ...tokens(ruleBody(uiCss, ':root[data-theme="light"]')),
  ]),
  explicitDark: new Map([
    ...lightBase,
    ...tokens(ruleBody(uiCss, ':root[data-theme="dark"]')),
  ]),
};

const formRestBorder = borderColor(ruleBody(uiCss, ".dui-select"));
const formFocusBorder = borderColor(
  ruleBody(uiCss, ".dui-select:focus-visible"),
);
if (formRestBorder === undefined || formFocusBorder === undefined) {
  throw new Error("missing .dui-select border colors");
}

const topbarRestBorder =
  ruleBodies(css, ".topbar-language .dui-select")
    .map(borderColor)
    .filter((value): value is string => value !== undefined)
    .at(-1) ?? formRestBorder;

const topbarFocusBorder = ruleBodies(css, ".topbar-language .dui-select")
  .map(borderColor)
  .some((value) => value !== undefined)
  ? topbarRestBorder
  : formFocusBorder;

const topbarSurface = declaredValue(uiCss, ".dui-topbar", "background");
const selectSurface = declaredValue(uiCss, ".dui-select", "background");
const formSurface = declaredValue(css, ".section", "background");
if (
  topbarSurface === undefined ||
  selectSurface === undefined ||
  formSurface === undefined
) {
  throw new Error("missing surrounding surface backgrounds");
}

describe("top bar language selector border contrast", () => {
  test("uses the same control border and focus boundary as the form selector", () => {
    expect(topbarRestBorder).toBe(formRestBorder);
    expect(topbarFocusBorder).toBe(formFocusBorder);
  });

  test.each(Object.entries(schemes))(
    "keeps at least 3:1 contrast in %s",
    (_name, scheme) => {
      const select = resolve(selectSurface, scheme);
      const form = resolve(formSurface, scheme);
      const topbar = resolve(topbarSurface, scheme);
      const rest = resolve(topbarRestBorder, scheme);
      const focus = resolve(topbarFocusBorder, scheme);

      expect(select).toBe(form);
      expect(topbar).toBe(form);
      expect(contrast(rest, topbar)).toBeGreaterThanOrEqual(3);
      expect(contrast(rest, form)).toBeGreaterThanOrEqual(3);
      expect(contrast(focus, topbar)).toBeGreaterThanOrEqual(3);
      expect(contrast(focus, form)).toBeGreaterThanOrEqual(3);
    },
  );
});
