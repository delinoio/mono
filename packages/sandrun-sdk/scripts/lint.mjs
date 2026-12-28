// SPDX-License-Identifier: Apache-2.0
// Source rules of the SandRun TypeScript SDK that the type checker does not
// cover (docs/packages-sandrun-sdk-foundation.md):
// - every hand-written source starts with the Apache-2.0 SPDX header;
// - the SDK does not log, so sources do not call `console`;
// - the SDK never imports code from `servers/`;
// - the SDK runs in browsers too, so runtime sources do not import Node.js
//   built-ins (tests and the test helpers under `testing/` may);
// - `.test.ts` is the only test suffix: Rstest discovers `src/**/*.test.ts`
//   only, so `.test.mts` and `.test.cts` files would never run.
import { readdirSync, readFileSync } from "node:fs";
import { isBuiltin } from "node:module";
import { dirname, isAbsolute, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

// URL.pathname is a URL path (percent-encoded, with a leading slash before a
// Windows drive letter), not a filesystem path, so convert the file URL.
const sourceRoot = fileURLToPath(new URL("../src/", import.meta.url));
const root = process.argv[2] ? resolve(process.argv[2]) : sourceRoot;
const serversRoot = fileURLToPath(
  new URL("../../../servers/", import.meta.url),
);
const spdxHeader = /^\/\/ SPDX-License-Identifier: Apache-2\.0\r?\n/;
const failures = [];
// NodeNext compiles .ts, .mts, .cts and .tsx sources (a .d.ts, .d.mts or
// .d.cts declaration file matches too), so the same rules cover every
// extension.
const sourceFile = /\.(?:[mc]?ts|tsx)$/;
const testFile = /\.test\.(?:ts|tsx)$/;
// Rstest skips these and the build excludes them from its output, so a test
// written under one of these suffixes would pass lint and never run. They get
// no test exemptions and fail with a rename hint instead.
const unsupportedTestFile = /\.test\.[mc]ts$/;

function walk(dir) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      walk(path);
    } else if (sourceFile.test(entry.name)) {
      check(path);
    }
  }
}

function check(path) {
  const name = relative(root, path);
  const source = readFileSync(path, "utf8");
  if (!spdxHeader.test(source)) {
    failures.push(`${name}: missing the Apache-2.0 SPDX header`);
  }
  if (unsupportedTestFile.test(name)) {
    failures.push(
      `${name}: Rstest does not run this test suffix; rename the file to use the .test.ts suffix`,
    );
  }
  const file = ts.createSourceFile(name, source, ts.ScriptTarget.Latest);
  if (!testFile.test(name) && callsConsole(file)) {
    failures.push(`${name}: the SDK must not log through console`);
  }
  const [firstComponent] = name.split(sep, 1);
  const runtime = !testFile.test(name) && firstComponent !== "testing";
  const specifiers = moduleSpecifiers(file);
  if (
    runtime &&
    specifiers.some(
      (specifier) => specifier.startsWith("node:") || isBuiltin(specifier),
    )
  ) {
    failures.push(
      `${name}: runtime sources must not import Node.js built-in modules`,
    );
  }
  // Resolve paths as if the fixture tree were under the SDK source root.
  const sourceDir = dirname(resolve(sourceRoot, name));
  if (
    specifiers.some((specifier) => {
      const normalized = specifier.replaceAll("\\", "/");
      if (
        !normalized.startsWith("./") &&
        !normalized.startsWith("../") &&
        !isAbsolute(normalized)
      ) {
        return false;
      }
      const target = relative(serversRoot, resolve(sourceDir, normalized));
      return (
        target !== ".." && !target.startsWith(`..${sep}`) && !isAbsolute(target)
      );
    })
  ) {
    failures.push(`${name}: the SDK must not import from servers/`);
  }
}

function callsConsole(file) {
  function visit(node) {
    if (ts.isCallExpression(node)) {
      const callee = ts.skipOuterExpressions(node.expression);
      if (ts.isAccessExpression(callee)) {
        const receiver = ts.skipOuterExpressions(callee.expression);
        if (ts.isIdentifier(receiver) && receiver.text === "console") {
          return true;
        }
      }
    }
    return ts.forEachChild(node, visit);
  }

  return visit(file);
}

function moduleSpecifiers(file) {
  const specifiers = [];

  function visit(node) {
    let specifier;
    if (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) {
      specifier = node.moduleSpecifier;
    } else if (
      ts.isImportEqualsDeclaration(node) &&
      ts.isExternalModuleReference(node.moduleReference)
    ) {
      // `import x = require("...")` declarations.
      specifier = node.moduleReference.expression;
    } else if (
      ts.isImportTypeNode(node) &&
      ts.isLiteralTypeNode(node.argument)
    ) {
      specifier = node.argument.literal;
    } else if (ts.isCallExpression(node)) {
      // Dynamic `import("...")` calls and direct `require("...")` calls, which
      // CommonJS sources can use instead of an import form.
      const callee = ts.skipOuterExpressions(node.expression);
      if (
        callee.kind === ts.SyntaxKind.ImportKeyword ||
        (ts.isIdentifier(callee) && callee.text === "require")
      ) {
        specifier = node.arguments[0];
      }
    }

    if (specifier && ts.isStringLiteralLike(specifier)) {
      specifiers.push(specifier.text);
    }
    ts.forEachChild(node, visit);
  }

  visit(file);
  return specifiers;
}

walk(root);
if (failures.length > 0) {
  for (const failure of failures) console.error(failure);
  process.exit(1);
}
console.log("sandrun-sdk: lint passed");
