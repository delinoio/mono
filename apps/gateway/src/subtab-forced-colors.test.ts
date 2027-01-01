// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

const forcedMedia = "@media (forced-colors: active)";

type ForcedBlock = { body: string; end: number };

function forcedColorsBlock(): ForcedBlock {
  expect(css.split(forcedMedia)).toHaveLength(2);
  const start = css.indexOf(forcedMedia);
  const open = css.indexOf("{", start);
  let depth = 0;
  for (let index = open; index < css.length; index += 1) {
    if (css[index] === "{") depth += 1;
    else if (css[index] === "}") {
      depth -= 1;
      if (depth === 0)
        return { body: css.slice(open + 1, index), end: index + 1 };
    }
  }
  throw new Error("unterminated forced-colors block");
}

function splitSelectors(list: string): string[] {
  const selectors: string[] = [];
  let depth = 0;
  let current = "";
  for (const char of list) {
    if (char === "(") depth += 1;
    else if (char === ")") depth -= 1;
    if (char === "," && depth === 0) {
      selectors.push(current.replace(/\s+/g, " ").trim());
      current = "";
      continue;
    }
    current += char;
  }
  if (current.trim()) selectors.push(current.replace(/\s+/g, " ").trim());
  return selectors;
}

type Rule = { selectors: string[]; declarations: string };

function rules(block: string): Rule[] {
  const stripped = block.replace(/\/\*[\s\S]*?\*\//g, "");
  return [...stripped.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((match) => ({
    selectors: splitSelectors(match[1]!),
    declarations: match[2]!,
  }));
}

function declarationsFor(block: string, selector: string): string {
  return rules(block)
    .filter((rule) => rule.selectors.includes(selector))
    .map((rule) => rule.declarations)
    .join("\n");
}

// happy-dom does not compute forced colors, so this pins the forced-colors
// rules in console.css. Verified in Chromium at 1280 and 390 px with the
// Configured and Preset catalog tabs on Providers, focus moved to the search
// input: before the fix the transparent idle underline was forced to
// CanvasText, so both tabs showed the same underline; after the fix only the
// selected tab shows a 2px Highlight underline, immediately when forced
// colors turn on.
test("the selected tab keeps a visible underline in forced colors", () => {
  const { body, end } = forcedColorsBlock();
  // The forced block comes last, so its rules win over the base subtab rules
  // of equal specificity.
  expect(css.slice(end).trim()).toBe("");
  for (const idle of [".subtab", ".subtab:hover:not(:disabled)"]) {
    expect(declarationsFor(body, idle), idle).toMatch(
      /border-bottom-color:\s*Canvas;/,
    );
  }
  for (const selected of [
    ".subtab-active",
    ".subtab-active:hover:not(:disabled)",
  ]) {
    const declarations = declarationsFor(body, selected);
    expect(declarations, selected).toMatch(/border-bottom-color:\s*Highlight;/);
    expect(declarations, selected).toMatch(/(^|[;\s])color:\s*Highlight;/);
  }
  // The base button rule transitions color and border-color. Without this
  // reset, switching forced colors on paints both tabs CanvasText for 150 ms
  // before the selected tab shows its Highlight underline.
  expect(declarationsFor(body, ".subtab")).toMatch(/transition:\s*none;/);
});
