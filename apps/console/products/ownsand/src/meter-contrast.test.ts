// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// The device allocation meters color their fill from delino-ui tokens and sit
// on a delino-ui neutral track. Resolve those tokens in both color schemes so
// a fill that drops below the 3:1 non-text contrast threshold fails here.
const appCss = readFileSync(
  new URL("./index.css", import.meta.url),
  "utf8",
).replace(/\/\*[\s\S]*?\*\//g, "");
const uiCss = readFileSync(
  new URL("../../../../../packages/delino-ui/src/styles.css", import.meta.url),
  "utf8",
).replace(/\/\*[\s\S]*?\*\//g, "");

function ruleBody(source: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = source.match(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`));
  if (!match) throw new Error(`missing CSS rule for ${selector}`);
  return match[1]!;
}

function blockBody(source: string, pattern: RegExp): string {
  const match = source.match(pattern);
  if (!match) throw new Error(`missing CSS block ${pattern}`);
  return match[1]!;
}

function tokens(body: string): Map<string, string> {
  const values = new Map<string, string>();
  for (const match of body.matchAll(
    /(--[a-z-]+)\s*:\s*(#[0-9a-fA-F]{6})\s*;/g,
  )) {
    values.set(match[1]!, match[2]!);
  }
  return values;
}

function backgroundToken(body: string): string {
  const match = body.match(
    /background(?:-color)?\s*:\s*var\((--[a-z-]+)\)\s*;/,
  );
  if (!match) throw new Error(`rule has no var() background: ${body.trim()}`);
  return match[1]!;
}

function resolve(token: string, scheme: Map<string, string>): string {
  const value = scheme.get(token);
  if (!value) throw new Error(`token ${token} is not defined in this scheme`);
  return value;
}

function luminance(hex: string): number {
  const channels = [1, 3, 5].map((index) => {
    const value = Number.parseInt(hex.slice(index, index + 2), 16) / 255;
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!;
}

function contrast(first: string, second: string): number {
  const [high, low] = [luminance(first), luminance(second)].sort(
    (a, b) => b - a,
  );
  return (high! + 0.05) / (low! + 0.05);
}

const light = tokens(blockBody(uiCss, /(?:^|\s):root\s*\{([^}]*)\}/));
const darkMedia = tokens(
  blockBody(
    uiCss,
    /@media \(prefers-color-scheme: dark\)\s*\{\s*:root\s*\{([^}]*)\}/,
  ),
);
const lightExplicit = tokens(
  blockBody(uiCss, /:root\[data-theme="light"\]\s*\{([^}]*)\}/),
);
const darkExplicit = tokens(
  blockBody(uiCss, /:root\[data-theme="dark"\]\s*\{([^}]*)\}/),
);

describe("device allocation meter contrast", () => {
  test("keeps warning and danger fills at 3:1 on the track in both schemes", () => {
    const tracks = [".meter-bar-track", ".cell-meter-track"].map((selector) =>
      backgroundToken(ruleBody(appCss, selector)),
    );
    const fills = new Map(
      ["warning", "danger"].map((tone) => [
        tone,
        backgroundToken(
          ruleBody(appCss, `.meter-bar-fill[data-tone="${tone}"]`),
        ),
      ]),
    );

    for (const [schemeName, scheme] of [
      ["light", light],
      ["prefers-color-scheme dark", new Map([...light, ...darkMedia])],
      ["data-theme light", new Map([...light, ...lightExplicit])],
      ["data-theme dark", new Map([...light, ...darkExplicit])],
    ] as const) {
      for (const trackToken of tracks) {
        const track = resolve(trackToken, scheme);
        for (const [tone, fillToken] of fills) {
          const fill = resolve(fillToken, scheme);
          expect(
            contrast(fill, track),
            `${tone} ${fill} on ${track} in ${schemeName}`,
          ).toBeGreaterThanOrEqual(3);
        }
      }
    }
  });
});
