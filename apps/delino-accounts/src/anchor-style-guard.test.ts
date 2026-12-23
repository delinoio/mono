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
  test("exclude anchors that render a delino-ui Button", () => {
    expect(anchorSelectors(css)).toEqual([
      "a:where(:not(.dui-button))",
      "a:where(:not(.dui-button)):hover",
      "a:where(:not(.dui-button)):focus-visible",
    ]);
  });

  test("report an extra top-level rule in every formatting variant", () => {
    const variants: Array<[string, string]> = [
      ["a:hover { color: red; }", "a:hover"],
      ["  a:hover { color: red; }", "a:hover"],
      ["a:hover\n{\n  color: red;\n}", "a:hover"],
      ["\ta:hover\n\t{\n\t\tcolor: red;\n\t}", "a:hover"],
      ["b,\n  a:hover { color: red; }", "b, a:hover"],
      ["A:hover { color: red; }", "A:hover"],
      ["A { color: red; }", "A"],
      ["b,\n  A:hover { color: red; }", "b, A:hover"],
    ];
    for (const [rule, expected] of variants) {
      expect(anchorSelectors(`.x { color: blue; }\n${rule}\n`)).toEqual([
        expected,
      ]);
    }
  });

  test("ignore selectors in comments, layers and non-anchor names", () => {
    const source = [
      "/* a { color: red; } */",
      "@layer base { a:hover { color: red; } }",
      "article { color: red; }",
      "a-b { color: red; }",
      "A-b { color: red; }",
      "Abbr { color: red; }",
      ".a { color: red; }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual([]);
  });

  test("report an unlayered rule inside a conditional group rule", () => {
    const source = [
      "@media (min-width: 40em) {",
      "  a { color: red; }",
      "}",
      "@supports (display: grid) { A:hover { color: red; } }",
      "@container card (min-width: 20em) { a:focus-visible { color: red; } }",
      "@media print\n{\n  b,\n  a { color: red; }\n}",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual([
      "a",
      "A:hover",
      "a:focus-visible",
      "b, a",
    ]);
  });

  test("report an unlayered rule inside nested conditional group rules", () => {
    const source = [
      "@media (min-width: 40em) {",
      "  @supports (display: grid) {",
      "    @container (min-width: 20em) { a { color: red; } }",
      "    a:hover { color: red; }",
      "  }",
      "  .x { color: blue; }",
      "  a:focus { color: red; }",
      "}",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual(["a", "a:hover", "a:focus"]);
  });

  test("ignore a conditional group rule inside a layer", () => {
    const source = [
      "@layer base {",
      "  @media (min-width: 40em) { a { color: red; } }",
      "  @media print { @supports (display: grid) { a:hover { color: red; } } }",
      "}",
      "@layer a, b;",
      "a:active { color: red; }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual(["a:active"]);
  });

  test("ignore a layer inside a conditional group rule", () => {
    const source = [
      "@media (min-width: 40em) {",
      "  @layer base { a { color: red; } }",
      "  @layer { a:hover { color: red; } }",
      "  a:focus { color: red; }",
      "}",
      "@supports (display: grid) { @media print { @layer x { a { color: red; } } } }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual(["a:focus"]);
  });

  test("ignore non-style groups and nested rules", () => {
    const source = [
      "@keyframes spin { from { transform: none; } to { transform: rotate(1turn); } }",
      "@font-face { font-family: x; src: url(x.woff2); }",
      "@media print { @keyframes a { a { color: red; } } }",
      ".card { a { color: red; } }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual([]);
  });

  test("report a rule after a quoted brace or comment marker", () => {
    const declarations = [
      "content: '{';",
      'content: "{";',
      "content: '\\'{';",
      "content: '/*';",
    ];
    for (const declaration of declarations) {
      const rules = `.x::before { ${declaration} } a:hover { color: red; } /* */`;
      expect(anchorSelectors(`${css}\n${rules}\n`)).toEqual([
        ...anchorSelectors(css),
        "a:hover",
      ]);
    }
  });

  test("keep braces in escapes and attribute strings out of the nesting", () => {
    const source = [
      ".x\\' { color: red; }",
      ".x\\{ { color: red; }",
      'a[title="{;"] { color: red; }',
      "a:active { color: red; }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual(['a[title="{;"]', "a:active"]);
  });

  test("ignore a nested rule after a quoted closing brace", () => {
    const source = ".card { content: '}'; a { color: red; } }";
    expect(anchorSelectors(source)).toEqual([]);
  });

  test("report a rule that targets anchors through a leading :is()", () => {
    const selectors = [
      ":is(a)",
      "b, :is(a)",
      ":is(b, a):hover",
      ":IS(:is(a):focus-visible)",
      ':is([title=")"], a)',
    ];
    for (const selector of selectors) {
      const source = `${css}\n${selector} { color: red; }\n`;
      expect(anchorSelectors(source)).toEqual([
        ...anchorSelectors(css),
        selector,
      ]);
    }
  });

  test("ignore an :is() that does not list anchors", () => {
    const source = [
      ":is(abbr, .a) { color: red; }",
      ':is([title=", a"]) { color: red; }',
      ":where(:not(:is(a))) { color: red; }",
      ":is(b):not(a) { color: red; }",
    ].join("\n");
    expect(anchorSelectors(source)).toEqual([]);
  });
});
