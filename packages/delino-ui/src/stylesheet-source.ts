// SPDX-License-Identifier: Apache-2.0
// Test-only helper (not exported from the package). happy-dom computes no
// layout and no cascade, so stylesheet-only behavior is checked against the
// stylesheet source.
import { readFileSync } from "node:fs";
import { expect } from "@rstest/core";

/** The raw text of `styles.css`. */
export const css = readFileSync(
  new URL("./styles.css", import.meta.url),
  "utf8",
);

// Splits CSS text into alternating unquoted and quoted segments. A quoted
// segment includes its quotes and honors backslash escapes. An unterminated
// string runs to the end of the text.
function splitStrings(text: string): { text: string; quoted: boolean }[] {
  const segments: { text: string; quoted: boolean }[] = [];
  let start = 0;
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (char !== '"' && char !== "'") {
      index += 1;
      continue;
    }
    if (index > start) {
      segments.push({ text: text.slice(start, index), quoted: false });
    }
    const quoteStart = index;
    index += 1;
    while (index < text.length && text[index] !== char) {
      index += text[index] === "\\" ? 2 : 1;
    }
    index = Math.min(index + 1, text.length);
    segments.push({ text: text.slice(quoteStart, index), quoted: true });
    start = index;
  }
  if (start < text.length) {
    segments.push({ text: text.slice(start), quoted: false });
  }
  return segments;
}

// Applies `transform` to the unquoted parts of `text` only, so quoted values
// (for example attribute selector values) stay byte-for-byte intact.
function mapUnquoted(
  text: string,
  transform: (part: string) => string,
): string {
  return splitStrings(text)
    .map((segment) => (segment.quoted ? segment.text : transform(segment.text)))
    .join("");
}

// Replaces comments with a space. Comment markers inside strings are text.
function stripComments(text: string): string {
  let result = "";
  let index = 0;
  while (index < text.length) {
    const char = text[index];
    if (char === '"' || char === "'") {
      const end = splitStrings(text.slice(index))[0]?.text.length ?? 1;
      result += text.slice(index, index + end);
      index += end;
    } else if (char === "/" && text[index + 1] === "*") {
      const close = text.indexOf("*/", index + 2);
      result += " ";
      index = close === -1 ? text.length : close + 2;
    } else {
      result += char;
      index += 1;
    }
  }
  return result;
}

// Collapse formatter line wraps (including wrapped selectors and values) so
// text compares as a single line. Whitespace inside quoted strings is kept.
function compact(text: string): string {
  return mapUnquoted(text, (part) =>
    part.replace(/\s+/g, " ").replace(/\( /g, "(").replace(/ \)/g, ")"),
  ).trim();
}

// Compares selector lists regardless of the whitespace around commas.
function normalizeSelector(selector: string): string {
  return mapUnquoted(compact(selector), (part) => part.replace(/ ?, ?/g, ", "));
}

type OpenBlock = { prelude: string; bodyStart: number; hasChild: boolean };

// Braces, semicolons and comment markers inside CSS strings are text, not
// syntax. url() without quotes is not tracked; styles.css does not put those
// characters in an unquoted url().
function findBlock(
  source: string,
  matches: (block: OpenBlock) => boolean,
): string | null {
  const text = stripComments(source);
  const open: OpenBlock[] = [];
  let preludeStart = 0;
  for (let index = 0; index < text.length; index += 1) {
    const char = text[index];
    if (char === '"' || char === "'") {
      index += (splitStrings(text.slice(index))[0]?.text.length ?? 1) - 1;
    } else if (char === "{") {
      const parent = open[open.length - 1];
      if (parent) {
        parent.hasChild = true;
      }
      open.push({
        prelude: text.slice(preludeStart, index).trim(),
        bodyStart: index + 1,
        hasChild: false,
      });
      preludeStart = index + 1;
    } else if (char === "}") {
      const closed = open.pop();
      if (closed && matches(closed)) {
        return text.slice(closed.bodyStart, index);
      }
      preludeStart = index + 1;
    } else if (char === ";") {
      preludeStart = index + 1;
    }
  }
  return null;
}

/**
 * Returns the declarations of the first style rule with the complete selector.
 * This includes style rules nested in at-rules. The declarations are collapsed
 * to one line. Returns `null` when no rule matches.
 */
export function findRuleBlock(source: string, selector: string): string | null {
  const wanted = normalizeSelector(selector);
  const body = findBlock(
    source,
    ({ prelude, hasChild }) =>
      !hasChild &&
      !prelude.startsWith("@") &&
      normalizeSelector(prelude) === wanted,
  );
  return body === null ? null : compact(body);
}

/**
 * Returns the comment-free body of a complete at-rule with the given prelude,
 * including its nested rules. Returns `null` when no complete block matches.
 */
export function findAtRuleBlock(source: string, atRule: string): string | null {
  const wanted = compact(atRule);
  return findBlock(
    source,
    ({ prelude }) => prelude.startsWith("@") && compact(prelude) === wanted,
  );
}

/**
 * Returns the declarations of the first rule of `styles.css` whose complete
 * selector is exactly `selector`, collapsed to one line.
 */
export function block(selector: string): string {
  const declarations = findRuleBlock(css, selector);
  expect(declarations).not.toBeNull();
  return declarations ?? "";
}
