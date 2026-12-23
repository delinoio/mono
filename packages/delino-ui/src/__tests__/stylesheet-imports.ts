// SPDX-License-Identifier: Apache-2.0
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import ts from "typescript";

const testDirectories = new Set([
  "__fixtures__",
  "__tests__",
  "fixtures",
  "test",
  "tests",
]);

function* implementationSources(
  packageRoot: string,
  directory = "src",
): Generator<string> {
  for (const entry of readdirSync(join(packageRoot, directory), {
    withFileTypes: true,
  })) {
    const path = `${directory}/${entry.name}`;
    if (entry.isDirectory() && !testDirectories.has(entry.name)) {
      yield* implementationSources(packageRoot, path);
    } else if (
      entry.isFile() &&
      /\.([cm]?ts|tsx|css)$/.test(entry.name) &&
      !/\.(test|spec|fixture)\.([cm]?ts|tsx|css)$/.test(entry.name)
    ) {
      yield path;
    }
  }
}

function isUiSdkStylesheet(specifier: string): boolean {
  return /^@ui-sdk\/[^?#]+\.css(?:[?#].*)?$/.test(specifier);
}

const cssComment = String.raw`\/\*[\s\S]*?(?:\*\/|$)`;
const cssString = String.raw`"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'`;
const cssTrivia = String.raw`(?:\s|${cssComment})*`;
// A hex escape may consume one CSS whitespace character (CRLF counts as one).
const cssHexEscape = String.raw`[0-9a-fA-F]{1,6}(?:\r\n|[ \t\r\n\f])?`;
const cssSimpleEscape = String.raw`[^0-9a-fA-F\r\n\f]`;
const cssEscape = String.raw`\\(?:${cssHexEscape}|${cssSimpleEscape})`;
// An identifier may contain escapes, so `@\69mport` is the `@import` keyword.
const cssIdentifier = String.raw`(?:[-\w\u0080-￿]|${cssEscape})+`;
const cssUnquotedUrl = String.raw`(?:${cssEscape}|[^\s"'()\\])+`;
// Each letter of `url` may be literal or escaped, so `u\72l(` is also `url(`.
// The arguments are the hex code points of the two cases without the last digit
// and that digit, for example `7` and `5` for `U` (0x55) and `u` (0x75).
const cssLetter = (letter: string, hexHigh: string, hexLow: string) => {
  const either = `[${letter}${letter.toUpperCase()}]`;
  return String.raw`(?:${either}|\\${either}|\\0{0,4}${hexHigh}${hexLow}(?:\r\n|[ \t\r\n\f])?)`;
};
const cssUrlName = [
  cssLetter("u", "[57]", "5"),
  cssLetter("r", "[57]", "2"),
  cssLetter("l", "[46]", "[cC]"),
].join("");
// A complete unquoted url token is one token: its body may contain `[` or
// `]`, which must not change the block depth. The function name must not
// continue an identifier, so `foo-url(...)` is not matched.
const cssUnquotedUrlToken = String.raw`(?<![-\w\u0080-\uFFFF\\])${cssUrlName}\(\s*${cssUnquotedUrl}\s*\)`;
const cssToken = new RegExp(
  String.raw`${cssComment}|${cssString}|${cssUnquotedUrlToken}|@${cssIdentifier}|<!--|-->|\\[\s\S]|\s+|.`,
  "gs",
);
// The import target is either a string or a function; the function name may
// contain escapes, so it is decoded and checked before its body is parsed.
const cssImportTarget = new RegExp(
  String.raw`${cssTrivia}(?:(${cssString})|(${cssIdentifier})\()`,
  "y",
);
const cssUrlBody = new RegExp(
  String.raw`${cssTrivia}(?:(${cssString})|(${cssUnquotedUrl}))${cssTrivia}\)`,
  "y",
);

const cssTargetEscape = new RegExp(
  String.raw`\\(?:(${cssHexEscape})|(${cssSimpleEscape})|\r\n|[\r\n\f])`,
  "gu",
);

function decodeCssTarget(target: string): string {
  return target.replace(cssTargetEscape, (_, hex, character) => {
    if (hex === undefined) {
      // An escaped newline in a quoted target is a line continuation.
      return character ?? "";
    }
    const codePoint = Number.parseInt(hex, 16);
    if (
      codePoint === 0 ||
      codePoint > 0x10ffff ||
      (codePoint >= 0xd800 && codePoint <= 0xdfff)
    ) {
      return "\uFFFD";
    }
    return String.fromCodePoint(codePoint);
  });
}

function cssImportSpecifier(source: string, start: number): string | undefined {
  cssImportTarget.lastIndex = start;
  const target = cssImportTarget.exec(source);
  if (!target) {
    return undefined;
  }
  let quoted = target[1];
  let unquoted: string | undefined;
  if (quoted === undefined) {
    if (decodeCssTarget(target[2]).toLowerCase() !== "url") {
      return undefined;
    }
    cssUrlBody.lastIndex = cssImportTarget.lastIndex;
    const body = cssUrlBody.exec(source);
    if (!body) {
      return undefined;
    }
    quoted = body[1];
    unquoted = body[2];
  }
  return decodeCssTarget(
    quoted === undefined ? unquoted! : quoted.slice(1, -1),
  );
}

function cssImportsUiSdkStylesheet(source: string): boolean {
  let depth = 0;
  let atRuleStart = true;
  for (const match of source.matchAll(cssToken)) {
    const token = match[0];
    if (token.startsWith("/*") || /^\s/.test(token)) {
      continue;
    }
    // CSS Syntax discards CDO and CDC while it looks for the next top-level
    // rule, so they leave the rule-start state unchanged there. Anywhere else
    // they are ordinary tokens.
    if (atRuleStart && depth === 0 && (token === "<!--" || token === "-->")) {
      continue;
    }
    if (
      atRuleStart &&
      token.startsWith("@") &&
      decodeCssTarget(token).toLowerCase() === "@import"
    ) {
      const specifier = cssImportSpecifier(source, match.index + token.length);
      if (specifier !== undefined && isUiSdkStylesheet(specifier)) {
        return true;
      }
    }
    // A CSS import starts a rule at the stylesheet's top level. Track
    // blocks and functions so punctuation inside them cannot start a rule.
    if (token === "{" || token === "(" || token === "[") {
      depth += 1;
    } else if (token === "}" || token === ")" || token === "]") {
      depth -= 1;
    }
    atRuleStart = depth === 0 && (token === ";" || token === "}");
  }
  return false;
}

export function importsUiSdkStylesheet(path: string, source: string): boolean {
  if (path.endsWith(".css")) {
    return cssImportsUiSdkStylesheet(source);
  }
  const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest);
  return file.statements.some((statement) => {
    if (
      !ts.isImportDeclaration(statement) &&
      !ts.isExportDeclaration(statement)
    ) {
      return false;
    }
    const { moduleSpecifier } = statement;
    return (
      moduleSpecifier !== undefined &&
      ts.isStringLiteral(moduleSpecifier) &&
      isUiSdkStylesheet(moduleSpecifier.text)
    );
  });
}

export function findUiSdkStylesheetImports(packageRoot: string): string[] {
  return Array.from(implementationSources(packageRoot))
    .filter((path) =>
      importsUiSdkStylesheet(
        path,
        readFileSync(join(packageRoot, path), "utf8"),
      ),
    )
    .sort();
}
