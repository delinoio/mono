// SPDX-License-Identifier: Apache-2.0
// Source rules of the OwnSand TypeScript SDK that the type checker does not
// cover (docs/packages-ownsand-sdk-foundation.md):
// - every hand-written source starts with the Apache-2.0 SPDX header;
// - the SDK logs nothing by default, so sources do not call `console`;
// - `.test.ts` is the only test suffix: Rstest discovers `src/**/*.test.ts`
//   only, so `.test.mts`, `.test.cts` and `.test.tsx` files would never run.
import { readdirSync, readFileSync } from "node:fs";
import { join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

// URL.pathname is a URL path (percent-encoded, with a leading slash before a
// Windows drive letter), not a filesystem path, so convert the file URL.
// An optional first argument replaces the default source root so that tests
// can lint fixture trees.
const sourceRoot = fileURLToPath(new URL("../src/", import.meta.url));
const root = process.argv[2] ? resolve(process.argv[2]) : sourceRoot;
// The header line ends in LF or CRLF: a checkout with `core.autocrlf=true`
// converts every source to CRLF.
const spdxHeader = /^\/\/ SPDX-License-Identifier: Apache-2\.0\r?\n/;
const failures = [];
// Check .ts, .mts, .cts and .tsx sources, including .d.ts, .d.mts and .d.cts
// declaration files.
const sourceFile = /\.(?:[mc]?ts|tsx)$/;
const testFile = /\.test\.ts$/;
// Rstest skips these, so a test written under one of these suffixes would pass
// lint and never run. They get no test exemption and fail with a rename hint
// instead.
const unsupportedTestFile = /\.test\.(?:[mc]ts|tsx)$/;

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

walk(root);
if (failures.length > 0) {
  for (const failure of failures) console.error(failure);
  process.exit(1);
}
console.log("ownsand-sdk: lint passed");
