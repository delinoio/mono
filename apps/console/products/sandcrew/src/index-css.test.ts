// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { describe, expect, test } from "@rstest/core";

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");
const uiCss = readFileSync(
  createRequire(import.meta.url).resolve("delino-ui/styles.css"),
  "utf8",
);

const COMPACT_QUERY = "(max-width: 760px)";

describe("responsive navigation", () => {
  test("leaves the sticky navigation offset to delino-ui", () => {
    // The top bar wraps, so a fixed app offset would let it cover the
    // navigation. delino-ui offsets `.dui-sidebar` by the measured height.
    for (const [, body] of css.matchAll(
      /\.sidenav(?![-\w])[^{}]*\{([^}]*)\}/g,
    )) {
      expect(body).not.toMatch(/(?:^|[\s;])(?:position|top|inset[\w-]*)\s*:/);
    }
    // The sticky range is the exact complement of the compact query. A
    // min-width bound would leave fractional widths without a sticky navigation.
    expect(css).toContain(`@media ${COMPACT_QUERY} {`);
    const sticky =
      /@media ([^{]+) \{\s*\.dui-sidebar \{\s*position: sticky;\s*top: calc\(var\(--topbar-height/.exec(
        uiCss,
      );
    expect(sticky?.[1]).toBe(`not all and ${COMPACT_QUERY}`);
  });
});

describe("inline links", () => {
  const prose =
    /:where\(([^)]*)\)\s*a:where\(:not\(\.dui-button\)\)\s*\{([^}]*)\}/.exec(
      css,
    );
  const containers =
    prose?.[1]?.split(",").map((selector) => selector.trim()) ?? [];

  test("underlines links inside running text at rest", () => {
    // Link and surrounding text differ by color only (about 1.3:1), so an
    // underline must identify the link without hover.
    expect(prose?.[2]).toMatch(/text-decoration:\s*underline/);
  });

  test("includes Markdown list items and table cells", () => {
    // A tight list item and a table cell hold running text without a
    // paragraph wrapper, so the prose rule must reach them directly.
    for (const selector of [".markdown li", ".markdown td", ".markdown th"]) {
      expect(containers).toContain(selector);
    }
  });

  test("keeps navigation links plain at rest", () => {
    const base = /\na:where\(:not\(\.dui-button\)\) \{([^}]*)\}/.exec(css);
    expect(base?.[1]).toMatch(/text-decoration:\s*none/);
    // The prose rule must not reach the navigation classes.
    for (const name of ["brand", "topbar-link", "list-link", "sidenav"]) {
      expect(containers).not.toContain(`.${name}`);
    }
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\s*\{[^}]*color:\s*var\(--dui-color-text-muted\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a:hover\s*\{[^}]*color:\s*var\(--dui-color-text\);[^}]*text-decoration:\s*none;/,
    );
    expect(css).toMatch(
      /\.sidenav\s+\.dui-sidebar-list\s+a\[aria-current="page"\]\s*\{[^}]*color:\s*var\(--dui-color-accent-graphic\);/,
    );
  });
});

type Rgb = readonly [number, number, number];

function hexToRgb(hex: string): Rgb {
  return [
    Number.parseInt(hex.slice(1, 3), 16),
    Number.parseInt(hex.slice(3, 5), 16),
    Number.parseInt(hex.slice(5, 7), 16),
  ];
}

function luminance([red, green, blue]: Rgb): number {
  const channels = [red, green, blue].map((channel) => {
    const value = channel / 255;
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!;
}

function contrast(first: Rgb, second: Rgb): number {
  const [high, low] = [luminance(first), luminance(second)].sort(
    (a, b) => b - a,
  );
  return (high! + 0.05) / (low! + 0.05);
}

function declarations(body: string): Map<string, string> {
  const result = new Map<string, string>();
  for (const match of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) {
    result.set(match[1]!, match[2]!.trim());
  }
  return result;
}

function rootTokens(
  cssText: string,
): Record<"light" | "dark", Map<string, string>> {
  const text = cssText.replace(/\/\*[\s\S]*?\*\//g, "");
  const lightBody = /:root\s*\{([^}]*)\}/.exec(text)?.[1];
  if (lightBody === undefined) throw new Error("missing :root tokens");
  const light = declarations(lightBody);
  const darkBody =
    /@media \(prefers-color-scheme: dark\)\s*\{\s*:root\s*\{([^}]*)\}/.exec(
      text,
    )?.[1];
  if (darkBody === undefined) throw new Error("missing dark :root tokens");
  const dark = new Map([...light, ...declarations(darkBody)]);
  return { light, dark };
}

function resolveToken(value: string, maps: Map<string, string>[]): string {
  const variable = /^var\((--[\w-]+)\)$/.exec(value.trim());
  if (variable === null) return value.trim();
  for (const map of maps) {
    const found = map.get(variable[1]!);
    if (found !== undefined) return resolveToken(found, maps);
  }
  throw new Error(`unresolved token ${value}`);
}

describe("session secret checkbox contrast", () => {
  test("keeps the unchecked box border at 3:1 against the inset background in light and dark modes", () => {
    const text = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const rule =
      /\.checkbox-inset \.dui-checkbox\[data-unchecked\]\s*\{([^}]*)\}/.exec(
        text,
      );
    expect(rule?.[1]).toMatch(
      /border-color:\s*var\(--checkbox-inset-border\);/,
    );

    const sandcrew = rootTokens(css);
    const ui = rootTokens(uiCss);
    for (const theme of ["light", "dark"] as const) {
      const maps = [sandcrew[theme], ui[theme]];
      const border = hexToRgb(
        resolveToken("var(--checkbox-inset-border)", maps),
      );
      const inset = hexToRgb(resolveToken("var(--app-background)", maps));
      const surface = hexToRgb(resolveToken("var(--dui-color-surface)", maps));
      expect(
        contrast(border, inset),
        `${theme} unchecked border against the inset`,
      ).toBeGreaterThanOrEqual(3);
      expect(
        contrast(border, surface),
        `${theme} unchecked border against the checkbox surface`,
      ).toBeGreaterThanOrEqual(3);
    }
  });
});
