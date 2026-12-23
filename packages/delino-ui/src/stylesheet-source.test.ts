// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";

import {
  beforeAfterSelectors,
  block,
  effectiveDeclaration,
  findAtRuleBlock,
  findRuleBlock,
  topLevelPreludes,
} from "./stylesheet-source.ts";

describe("stylesheet source helper", () => {
  test("finds a rule by its complete selector", () => {
    const source = ".a { color: red; }\n.b {\n  color: blue;\n}";
    expect(findRuleBlock(source, ".a")).toBe("color: red;");
    expect(findRuleBlock(source, ".b")).toBe("color: blue;");
  });

  test("does not match the suffix of a descendant selector", () => {
    const source = ".parent .child { color: red; }";
    expect(findRuleBlock(source, ".child")).toBeNull();
    expect(findRuleBlock(source, ".parent .child")).toBe("color: red;");
  });

  test("does not match the suffix of a compound selector", () => {
    const source = ".a.b { color: red; }\n.a > .b { color: blue; }";
    expect(findRuleBlock(source, ".b")).toBeNull();
    expect(findRuleBlock(source, ".a.b")).toBe("color: red;");
    expect(findRuleBlock(source, ".a > .b")).toBe("color: blue;");
  });

  test("keeps an escaped semicolon inside a selector", () => {
    const source = ".x\\;.y { color: red; }\n.y { color: blue; }";
    expect(findRuleBlock(source, ".x\\;.y")).toBe("color: red;");
    expect(findRuleBlock(source, ".y")).toBe("color: blue;");
  });

  test("keeps an escaped semicolon in a selector of an extracted at-rule", () => {
    const body = findAtRuleBlock(
      "@media print { .x/**/.y\\;.z { color: red; } }",
      "@media print",
    );
    expect(body).not.toBeNull();
    expect(findRuleBlock(body ?? "", ".x.y\\;.z")).toBe("color: red;");
  });

  test("does not match one member of a grouped selector", () => {
    const source = ".a, .b { color: red; }\n.b { color: blue; }";
    expect(findRuleBlock(source, ".b")).toBe("color: blue;");
    expect(findRuleBlock(".a, .b { color: red; }", ".b")).toBeNull();
    expect(findRuleBlock(".a,\n.b { color: red; }", ".a, .b")).toBe(
      "color: red;",
    );
  });

  test("ignores rules and selectors inside comments", () => {
    const source =
      "/* .ghost { color: red; } */\n.real { color: blue; }\n/* .real { color: green; } */";
    expect(findRuleBlock(source, ".ghost")).toBeNull();
    expect(findRuleBlock(source, ".real")).toBe("color: blue;");
    expect(findRuleBlock("/* .x */ .y { top: 0; }", ".x")).toBeNull();
  });

  test("treats a comment between selector tokens as no whitespace", () => {
    const source = [
      ".control/**/.checked { color: red; }",
      ".parent /**/ .child { color: blue; }",
      ".a/**/ > /**/.b { color: green; }",
      "a/**/b { color: gray; }",
    ].join("\n");
    expect(findRuleBlock(source, ".control.checked")).toBe("color: red;");
    expect(findRuleBlock(source, ".control .checked")).toBeNull();
    expect(findRuleBlock(source, ".parent .child")).toBe("color: blue;");
    expect(findRuleBlock(source, ".parent.child")).toBeNull();
    expect(findRuleBlock(source, ".a > .b")).toBe("color: green;");
    // A comment between identifier characters still separates two tokens.
    expect(findRuleBlock(source, "ab")).toBeNull();
    expect(findRuleBlock(source, "a b")).toBeNull();
    expect(findRuleBlock(source, "a/**/b")).toBe("color: gray;");
  });

  test("keeps the comment rule for selectors inside an at-rule body", () => {
    const media = "@media (forced-colors: active)";
    const source = `${media} { .control/**/.checked { color: Highlight; } }`;
    const body = findAtRuleBlock(source, media);
    expect(body).not.toBeNull();
    expect(findRuleBlock(body ?? "", ".control.checked")).toBe(
      "color: Highlight;",
    );
    expect(findRuleBlock(body ?? "", ".control .checked")).toBeNull();
    expect(findRuleBlock(source, ".control.checked")).toBe("color: Highlight;");
  });

  test("treats a comment in a declaration as a token separator", () => {
    const source = ".a { margin: 1px/**/2px; color:/* c */red; }";
    expect(findRuleBlock(source, ".a")).toBe("margin: 1px 2px; color: red;");
    const wrapped = `@media print { ${source} }`;
    expect(findAtRuleBlock(wrapped, "@media print")).toContain(
      "margin: 1px 2px;",
    );
  });

  test("finds rules nested in at-rules and skips the at-rule blocks", () => {
    const source = [
      "@layer ui {",
      "  :root { color: black; }",
      "  @media (prefers-color-scheme: dark) {",
      "    :root { color: white; }",
      "    .a:is(.x, .y){ color: gray; }",
      "  }",
      "  @keyframes spin { from { opacity: 0; } to { opacity: 1; } }",
      "}",
    ].join("\n");
    expect(findRuleBlock(source, ":root")).toBe("color: black;");
    expect(findRuleBlock(source, ".a:is(.x, .y)")).toBe("color: gray;");
    expect(findRuleBlock(source, "from")).toBe("opacity: 0;");
    expect(findRuleBlock(source, "@media (prefers-color-scheme: dark)")).toBe(
      null,
    );
    expect(findRuleBlock(source, "@layer ui")).toBeNull();
  });

  test("returns the first rule in source order", () => {
    const source =
      "@media (min-width: 1px) { .a { top: 1px; } }\n.a { top: 2px; }";
    expect(findRuleBlock(source, ".a")).toBe("top: 1px;");
  });

  test("limits rule lookup to the complete matching at-rule body", () => {
    const media = "@media (forced-colors: active)";
    const source = [
      "@layer delino-ui {",
      `  /* ${media} { .ghost { color: red; } } */`,
      `  ${media} and (min-width: 1px) { .inside { color: red; } }`,
      "  @media (forced-colors: active) {",
      "    .first { color: Canvas; }",
      "    /* Ignore these braces: } { */",
      "    @supports (color: Highlight) {",
      "      .inside { color: Highlight; }",
      "    }",
      "  }",
      "  .outside { color: Highlight; }",
      "}",
    ].join("\n");

    const body = findAtRuleBlock(source, media);
    expect(body).not.toBeNull();
    expect(findRuleBlock(body ?? "", ".first")).toBe("color: Canvas;");
    expect(findRuleBlock(body ?? "", ".inside")).toBe("color: Highlight;");
    expect(findRuleBlock(body ?? "", ".outside")).toBeNull();
  });

  test("returns null for a missing or unclosed at-rule block", () => {
    const media = "@media (forced-colors: active)";
    expect(findAtRuleBlock(`/* ${media} {} */ .outside {}`, media)).toBeNull();
    expect(findAtRuleBlock(`${media} { .inside {}`, media)).toBeNull();
  });

  test("treats structural characters inside quoted values as text", () => {
    const source = [
      '[data-x="a;b"] { color: red; }',
      "[data-y='{'] { color: blue; }",
      '[data-z="}"] { color: green; }',
      ".after { color: gray; }",
    ].join("\n");
    expect(findRuleBlock(source, '[data-x="a;b"]')).toBe("color: red;");
    expect(findRuleBlock(source, "[data-y='{']")).toBe("color: blue;");
    expect(findRuleBlock(source, '[data-z="}"]')).toBe("color: green;");
    expect(findRuleBlock(source, ".after")).toBe("color: gray;");
  });

  test("keeps whitespace inside quoted selector values", () => {
    const source =
      '[data-x="a  b"] { color: red; }\n[data-x="a b"] { color: blue; }';
    expect(findRuleBlock(source, '[data-x="a  b"]')).toBe("color: red;");
    expect(findRuleBlock(source, '[data-x="a b"]')).toBe("color: blue;");
    expect(findRuleBlock(source, '[data-x="a   b"]')).toBeNull();
    expect(
      findRuleBlock(
        '[data-x="a ,  b"],\n.c { top: 0; }',
        '[data-x="a ,  b"], .c',
      ),
    ).toBe("top: 0;");
  });

  test("does not treat comment markers in strings as comments", () => {
    const source = '.a::after { content: "/*"; }\n.b { top: 1px; } /* x */';
    expect(findRuleBlock(source, ".a::after")).toBe('content: "/*";');
    expect(findRuleBlock(source, ".b")).toBe("top: 1px;");
  });

  test("limits a direct-child lookup to the top level of the source", () => {
    const gated = "@media (min-width: 768px) { .a { top: 1px; } }";
    expect(findRuleBlock(gated, ".a")).toBe("top: 1px;");
    expect(findRuleBlock(gated, ".a", { directChild: true })).toBeNull();
    expect(
      findRuleBlock(`${gated}\n.a { top: 2px; }`, ".a", { directChild: true }),
    ).toBe("top: 2px;");
  });

  test("lists the top-level preludes without their children", () => {
    const source =
      "/* .c {} */ .a { top: 0; }\n@media print { .b { top: 0; } }";
    expect(topLevelPreludes(source)).toEqual([".a", "@media print"]);
  });

  test.each([
    ".x::after { top: 0; }",
    ".x:before { top: 0; }",
    '.x[data-side="top"]::before { top: 0; }',
    "@media print { .other, .x:after { top: 0; } }",
    "@layer ui { @media print { .parent > .x.y::AFTER { top: 0; } } }",
    ".x:is(.a, .b)::after { top: 0; }",
    ".x/**/::after { top: 0; }",
  ])("finds a ::before or ::after on the class in %j", (source) => {
    expect(beforeAfterSelectors(source, "x")).toHaveLength(1);
  });

  test.each([
    "/* .x::after */ .y { top: 0; }",
    ".x, .other:after { top: 0; }",
    ".x .other::before { top: 0; }",
    ".x-title::after { top: 0; }",
    '.x[data-label=":after"] { top: 0; }',
    ".y { content: '.x::after'; }",
  ])("ignores %j", (source) => {
    expect(beforeAfterSelectors(source, "x")).toEqual([]);
  });

  test("block() reads the packaged stylesheet by complete selector", () => {
    expect(block(".dui-button")).toContain("display:");
    expect(() => block(".dui-selector-that-does-not-exist")).toThrow();
  });
});

describe("effective declaration helper", () => {
  test("reads the value of a declared property", () => {
    expect(
      effectiveDeclaration("width: 1px; max-height: 5px;", "max-height"),
    ).toBe("5px");
  });

  test("lets the last declaration of a property win", () => {
    expect(
      effectiveDeclaration(
        "overflow-y: auto; overflow-y: visible;",
        "overflow-y",
      ),
    ).toBe("visible");
  });

  test("does not match a custom property or a longer property name", () => {
    expect(effectiveDeclaration("--max-height: 5px;", "max-height")).toBeNull();
    expect(
      effectiveDeclaration(
        "--overflow-y: auto; overflow-y-x: auto;",
        "overflow-y",
      ),
    ).toBeNull();
  });

  test("lets an important declaration beat a later normal one", () => {
    expect(
      effectiveDeclaration("height: 1px !important; height: 2px;", "height"),
    ).toBe("1px");
  });

  test("keeps semicolons inside strings and parentheses", () => {
    expect(
      effectiveDeclaration(
        'content: ";"; background: url(a;b); color: red',
        "color",
      ),
    ).toBe("red");
    expect(
      effectiveDeclaration("background: url(a;b); color: red", "background"),
    ).toBe("url(a;b)");
  });

  test("returns null for an undeclared property", () => {
    expect(effectiveDeclaration("width: 1px;", "height")).toBeNull();
  });
});
