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
 * escape are each one token, so a brace or a semicolon inside them does not
 * open or close anything. Every other character is a token by itself.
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

/** Whether any selector of a comma-separated list starts with the `a` element. */
function targetsAnchor(selectorList: string): boolean {
  let depth = 0;
  let start = 0;
  const parts: string[] = [];
  for (let i = 0; i < selectorList.length; i += 1) {
    const char = selectorList[i];
    if (char === "(" || char === "[") depth += 1;
    else if (char === ")" || char === "]") depth -= 1;
    else if (char === "," && depth === 0) {
      parts.push(selectorList.slice(start, i));
      start = i + 1;
    }
  }
  parts.push(selectorList.slice(start));
  return parts.some((part) => /^a(?![\w-])/.test(part.trim()));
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
    ];
    for (const [rule, expected] of variants) {
      expect(anchorSelectors(`.x { color: blue; }\n${rule}\n`)).toEqual([
        expected,
      ]);
    }
  });

  test("ignore selectors in comments, nested rules and non-anchor names", () => {
    const source = [
      "/* a { color: red; } */",
      "@media (min-width: 40em) {",
      "  a { color: red; }",
      "}",
      "@layer base { a:hover { color: red; } }",
      "article { color: red; }",
      "a-b { color: red; }",
      ".a { color: red; }",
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
});
