// SPDX-License-Identifier: Apache-2.0
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { expect, test } from "@rstest/core";
import { findUiSdkStylesheetImports } from "./stylesheet-imports.ts";

test("reports each UI SDK stylesheet import with its package-relative path", () => {
  const packageRoot = mkdtempSync(join(tmpdir(), "delino-ui-source-"));
  const violations = {
    "src/import.tsx": 'import\n"@ui-sdk/core/web.css";',
    "src/re-export.tsx": 'export * from\n"@ui-sdk/core/web.css";',
    "src/nested/component.tsx": 'import "@ui-sdk/core/web.css";',
    "src/nested/deeper/re-export.ts":
      "export { default as sheet }\nfrom '@ui-sdk/core/web.css';",
    "src/module.mts": 'import "@ui-sdk/core/web.css";',
    "src/nested/commonjs.cts": "export * from '@ui-sdk/core/web.css';",
    "src/nested/style.css": '@import "@ui-sdk/core/web.css";',
    "src/nested/deeper/quoted.css":
      '@layer ui-sdk;\n@import /* theme */\nURL(\n"@ui-sdk/core/web.css"\n) layer(ui-sdk);',
    "src/nested/deeper/unquoted.css": "@import url(\n@ui-sdk/core/web.css\n);",
    "src/escaped-string.css": String.raw`@import "\40 ui-sdk/core/web\2e css";`,
    "src/escaped-quoted-url.css": String.raw`@import url('@ui-sdk/core/web.cs\s');`,
    "src/escaped-unquoted-url.css": String.raw`@import url(\@ui-sdk/core/web\00002e css);`,
    "src/escaped-unquoted-crlf.css":
      "@import url(@ui-sdk/core/web\\2E\r\ncss);",
    "src/escaped-keyword-hex.css": String.raw`@\69mport "@ui-sdk/core/web.css";`,
    "src/escaped-keyword-terminator.css": String.raw`@impo\72 t "@ui-sdk/core/web.css";`,
    "src/escaped-keyword-simple.css": String.raw`@impo\rt "@ui-sdk/core/web.css";`,
    "src/uppercase-keyword.css": '@IMPORT "@ui-sdk/core/web.css";',
    "src/escaped-url-name.css": String.raw`@import u\72l("@ui-sdk/core/web.css");`,
    "src/escaped-string-continuation.css":
      '@import "@ui-\\\nsdk/core/web.css";',
    "src/bracketed-url-before-import.css":
      '@import url(./theme[1.css);\n@import "@ui-sdk/core/web.css";',
    "src/closing-bracket-url-before-import.css":
      '@import URL( ./theme]1.css );\n@import "@ui-sdk/core/web.css";',
    "src/ordinary-url-before-import.css":
      '@import url(./theme.css);\n@import "@ui-sdk/core/web.css";',
    "src/quoted-url-before-import.css":
      '@import url("./theme[1.css");\n@import "@ui-sdk/core/web.css";',
    "src/escaped-url-opening-bracket-before-import.css": String.raw`@import u\72l(./theme[1.css);
@import "@ui-sdk/core/web.css";`,
    "src/escaped-url-closing-bracket-before-import.css": String.raw`@import u\72l(./theme]1.css);
@import "@ui-sdk/core/web.css";`,
    "src/hex-escaped-url-before-import.css": String.raw`@import \75 \52\00006C (./theme[1.css);
@import "@ui-sdk/core/web.css";`,
    "src/simple-escaped-url-before-import.css": String.raw`@import \u\R\l(./theme]1.css);
@import "@ui-sdk/core/web.css";`,
    "src/cdo-before-import.css": '<!-- @import "@ui-sdk/core/web.css";',
    "src/cdc-before-import.css": '--> @import "@ui-sdk/core/web.css";',
    "src/markers-around-import.css": '<!-- @import "@ui-sdk/core/web.css"; -->',
    "src/markers-adjacent-import.css": '<!--@import "@ui-sdk/core/web.css";-->',
    "src/markers-after-statement.css":
      '@layer ui-sdk;\n<!-- --> @import "@ui-sdk/core/web.css";',
    "src/marker-after-block.css":
      '.a { color: red; }\n--> @import "@ui-sdk/core/web.css";',
    "src/marker-after-comment.css":
      '/* theme */ <!-- /* more */ @import "@ui-sdk/core/web.css";',
  };
  const allowed = {
    "src/components.tsx": [
      'import { Toast } from "@ui-sdk/react/toast";',
      'export { createToaster } from "@ui-sdk/react/toast";',
      "export { Toast };",
      '// import "@ui-sdk/core/web.css";',
      "const fixture = 'export * from \"@ui-sdk/core/web.css\";';",
      'const style = () => import("@ui-sdk/core/web.css");',
    ].join("\n"),
    "src/styles.css": [
      "@layer ui-sdk, delino-ui;",
      '/* @import "@ui-sdk/core/web.css"; */',
      ".toast::before { content: '@import \"@ui-sdk/core/web.css\";'; }",
      '@import "./other.css" layer(ui-sdk);',
    ].join("\n"),
    "src/escaped-controls.css": [
      String.raw`@\69mportx "@ui-sdk/core/web.css";`,
      String.raw`@\69mport "@other-sdk/core/web.css";`,
      String.raw`@media screen { @\69mport "@ui-sdk/core/web.css"; }`,
      String.raw`@import u\72lx("@ui-sdk/core/web.css");`,
      String.raw`/* @import "\40 ui-sdk/core/web\2e css"; */`,
      String.raw`"@import url(\40 ui-sdk/core/web\2e css);";`,
      String.raw`@media screen { @import url(\40 ui-sdk/core/web\2e css); }`,
      String.raw`@import url(\40 other-sdk/core/web\2e css);`,
      String.raw`@import "@ui-sdk/core/web\2ecss";`,
      String.raw`@import url(@ui-sdk/core/web\2e  css);`,
    ].join("\n"),
    "src/marker-controls.css": [
      '.a <!-- @import "@ui-sdk/core/web.css"; { color: red; }',
      '.b { --> @import "@ui-sdk/core/web.css"; }',
      '@media screen { <!-- @import "@ui-sdk/core/web.css"; }',
      '/* <!-- @import "@ui-sdk/core/web.css"; --> */',
      ".c::before { content: '<!-- @import \"@ui-sdk/core/web.css\"; -->'; }",
      '<!-- @import "./other.css"; -->',
    ].join("\n"),
    "src/bracketed-url-without-ui-sdk-import.css":
      '@import url(./theme[1.css);\n@import "./other.css";',
    "src/escaped-url-in-block.css": String.raw`.a { background: u\72l(./image}.png); @import "@ui-sdk/core/web.css"; }`,
    "src/bracketed-url-in-block.css":
      '.a { background: url(./image[1].png); }\n.b { content: "@import \\"@ui-sdk/core/web.css\\";"; }',
    "src/nested/guard.test.ts": violations["src/import.tsx"],
    "src/nested/guard.test.tsx": violations["src/import.tsx"],
    "src/nested/guard.test.mts": violations["src/import.tsx"],
    "src/nested/guard.spec.cts": violations["src/import.tsx"],
    "src/nested/unrelated.mts": 'import "@ui-sdk/react/toast";',
    "src/nested/guard.spec.ts": violations["src/import.tsx"],
    "src/nested/style.fixture.css": violations["src/nested/style.css"],
    "src/nested/__tests__/helper.ts": violations["src/import.tsx"],
    "src/nested/__fixtures__/style.css": violations["src/nested/style.css"],
    "src/nested/tests/fixtures/component.tsx": violations["src/import.tsx"],
  };
  try {
    for (const [path, source] of Object.entries({
      ...violations,
      ...allowed,
    })) {
      const filename = join(packageRoot, path);
      mkdirSync(dirname(filename), { recursive: true });
      writeFileSync(filename, source);
    }
    expect(findUiSdkStylesheetImports(packageRoot)).toEqual(
      Object.keys(violations).sort(),
    );
  } finally {
    rmSync(packageRoot, { recursive: true, force: true });
  }
});
