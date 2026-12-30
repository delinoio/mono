// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";

// Guards the global anchor rules in index.css. They are unlayered, so they
// beat the layered `delino-ui` button colors. An anchor that renders a
// `delino-ui` Button (the toast action "Open billing") must stay outside
// them, or its text takes the link color and disappears on the accent
// background. The exclusion sits in `:where()` so that the rules keep the
// specificity of the plain `a` rules. With `a:not(.dui-button)` they would
// have one class more, beat one-class rules such as `.list-link` and
// `.button-link`, and recolor those links.
const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

/**
 * A comment, a quoted string (a raw newline ends an unterminated one) and an
 * escape are each one token, so a brace, semicolon, bracket or comma inside
 * them has no structural meaning. Every other character is a token by itself.
 */
const cssToken =
  /\/\*[\s\S]*?(?:\*\/|$)|"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?|\\[\s\S]|[\s\S]/g;

/**
 * The normalized selector list of every top-level rule that targets the `a`
 * element. A small scanner replaces a line-anchored regular expression so
 * that indentation, an opening brace on its own line, comments, quoted strings
 * and nested rules (inside `@media` or `@layer`) are handled the same way as
 * the standard formatting.
 */
function anchorSelectors(source: string): string[] {
  const selectors: string[] = [];
  let depth = 0;
  let prelude = "";
  for (const [token] of source.matchAll(cssToken)) {
    if (token === "{") {
      if (depth === 0) {
        const normalized = prelude.replace(/\s+/g, " ").trim();
        if (!normalized.startsWith("@") && targetsAnchor(normalized)) {
          selectors.push(normalized);
        }
      }
      depth += 1;
      prelude = "";
    } else if (token === "}") {
      depth = Math.max(0, depth - 1);
      prelude = "";
    } else if (depth === 0) {
      if (token === ";") {
        prelude = "";
      } else if (!token.startsWith("/*")) {
        prelude += token;
      }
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
 * match, so an unlayered `:is(a)` rule styles Button anchors too. HTML type
 * selectors ignore ASCII case, so `A` names the same element.
 */
function targetsAnchor(selectorList: string): boolean {
  return splitSelectorList(selectorList).some((part) => {
    const selector = part.trim();
    if (/^a(?![\w-])/i.test(selector)) return true;
    const argument = leadingIsArgument(selector);
    return argument !== null && targetsAnchor(argument);
  });
}

describe("global anchor rules", () => {
  test("exclude anchors that render a delino-ui Button", () => {
    expect(anchorSelectors(css)).toEqual([
      "a:where(:not(.dui-button))",
      "a:where(:not(.dui-button)):hover",
      "a:where(:not(.dui-button)):focus-visible",
    ]);
  });

  test("leave the inline link underline to a class rule", () => {
    // A class rule beats the zero-specificity `:where()` rules, so the link in
    // running text keeps its underline without a hover and without a new
    // top-level `a` selector.
    const rule = /(?:^|\n)\.inline-link\s*\{([^}]*)\}/.exec(css);
    expect(rule).not.toBeNull();
    expect(rule![1]).toMatch(/text-decoration:\s*underline\s*;/);
  });

  test("preserves delino-ui sidebar navigation link colors without underlines", () => {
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
