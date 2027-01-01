// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// Guards the global anchor rules in index.css. They are unlayered, so they
// beat the layered `delino-ui` styles. Anchors owned by `delino-ui` components
// must stay outside them: an anchor that renders a `delino-ui` Button (the
// toast action "Open billing") loses its text color on the accent background,
// and sidebar navigation links lose their muted, hover, selected and
// forced-colors colors (the selected link paints the link color over the
// system `Highlight` fill instead of `HighlightText`). The exclusions sit in
// `:where()` so that the rules keep the specificity of the plain `a` rules.
// With `a:not(.dui-button, .dui-sidebar a)` they would have one class more,
// beat one-class rules such as `.list-link` and `.button-link`, and recolor
// those links.
const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

/**
 * What a `{` block opens. Only a `Transparent` group keeps the rules inside it
 * unlayered, so only the style rules directly inside transparent groups count.
 */
enum BlockKind {
  /** A conditional group rule such as `@media`: its rules are not layered. */
  Transparent = "transparent",
  /** A layer, `@keyframes`, `@font-face`, a style rule and similar blocks. */
  Excluded = "excluded",
}

/**
 * Conditional group rules. They only decide when their rules apply and do not
 * put them in a cascade layer, so an anchor rule inside them is still
 * unlayered and beats the layered `delino-ui` button colors.
 */
const transparentAtRules = new Set([
  "media",
  "supports",
  "container",
  "document",
  "-moz-document",
  "scope",
  "starting-style",
]);

function blockKind(prelude: string): BlockKind {
  const atRule = /^@([\w-]+)/.exec(prelude);
  return atRule !== null && transparentAtRules.has(atRule[1].toLowerCase())
    ? BlockKind.Transparent
    : BlockKind.Excluded;
}

/**
 * A comment, a quoted string (a raw newline ends an unterminated one) and an
 * escape are each one token, so a brace, semicolon, bracket or comma inside
 * them has no structural meaning. Every other character is a token by itself.
 */
const cssToken =
  /\/\*[\s\S]*?(?:\*\/|$)|"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?|\\[\s\S]|[\s\S]/g;

/**
 * The normalized selector list of every unlayered rule that targets the `a`
 * element, at the top level or inside conditional group rules such as `@media`
 * (nested to any depth). A small scanner replaces a line-anchored regular
 * expression so that indentation, an opening brace on its own line, comments,
 * quoted strings and nested rules are handled the same way as the standard formatting. Rules
 * under `@layer`, `@keyframes`, `@font-face` and other non-style groups, and
 * rules nested in another style rule, are not reported.
 */
function anchorSelectors(source: string): string[] {
  const selectors: string[] = [];
  const stack: BlockKind[] = [];
  let prelude = "";
  for (const [token] of source.matchAll(cssToken)) {
    if (token === "{") {
      const normalized = prelude.replace(/\s+/g, " ").trim();
      if (normalized.startsWith("@")) {
        stack.push(blockKind(normalized));
      } else {
        if (
          stack.every((kind) => kind === BlockKind.Transparent) &&
          targetsAnchor(normalized)
        ) {
          selectors.push(normalized);
        }
        stack.push(BlockKind.Excluded);
      }
      prelude = "";
    } else if (token === "}") {
      stack.pop();
      prelude = "";
    } else if (token === ";") {
      prelude = "";
    } else if (!token.startsWith("/*")) {
      prelude += token;
    }
  }
  return selectors;
}

/** The selectors of a comma-separated list, not split inside brackets. */
function splitSelectorList(selectorList: string): string[] {
  let depth = 0;
  let start = 0;
  const parts: string[] = [];
  for (const match of selectorList.matchAll(cssToken)) {
    const token = match[0];
    if (token === "(" || token === "[") depth += 1;
    else if (token === ")" || token === "]") depth -= 1;
    else if (token === "," && depth === 0) {
      parts.push(selectorList.slice(start, match.index));
      start = match.index + 1;
    }
  }
  parts.push(selectorList.slice(start));
  return parts;
}

/** The argument of an `:is()` that starts `selector`, or `null` without one. */
function leadingIsArgument(selector: string): string | null {
  const open = /^:is\(/i.exec(selector);
  if (open === null) return null;
  let depth = 1;
  for (const match of selector.slice(open[0].length).matchAll(cssToken)) {
    if (match[0] === "(") depth += 1;
    else if (match[0] === ")") {
      depth -= 1;
      if (depth === 0) {
        return selector.slice(open[0].length, open[0].length + match.index);
      }
    }
  }
  return null;
}

/**
 * Whether any selector of a comma-separated list starts with the `a` element,
 * or with an `:is()` whose own list does. `:is()` matches what its arguments
 * match, so an unlayered `:is(a)` rule styles Button anchors too.
 */
function targetsAnchor(selectorList: string): boolean {
  return splitSelectorList(selectorList).some((part) => {
    const selector = part.trim();
    // HTML type selectors match ASCII case-insensitively, so `A:hover` styles
    // anchors too.
    if (/^a(?![\w-])/i.test(selector)) return true;
    const argument = leadingIsArgument(selector);
    return argument !== null && targetsAnchor(argument);
  });
}

describe("global anchor rules", () => {
  test("exclude delino-ui Button anchors and sidebar navigation links", () => {
    expect(anchorSelectors(css)).toEqual([
      "a:where(:not(.dui-button, .dui-sidebar a))",
      "a:where(:not(.dui-button, .dui-sidebar a)):hover",
      "a:where(:not(.dui-button, .dui-sidebar a)):focus-visible",
    ]);
  });
});
