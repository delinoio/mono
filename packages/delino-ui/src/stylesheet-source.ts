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

// Splits CSS text into alternating unquoted and quoted segments (also used by
// `declaration-source.ts`). A quoted
// segment includes its quotes and honors backslash escapes. An unterminated
// string runs to the end of the text.
export function splitStrings(
  text: string,
): { text: string; quoted: boolean }[] {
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

// Private-use marker that stands for one comment between `stripComments` and
// the point where the context of the comment is known. A comment is not
// whitespace in a selector (`.a/**/.b` is the compound `.a.b`) but it
// separates tokens in a declaration value (`1px/**/2px` is two lengths), so
// the right replacement depends on where the comment sits.
const COMMENT_MARKER = "\uE000";

// Replaces comments with `COMMENT_MARKER`. Comment markers inside strings are
// text.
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
      result += COMMENT_MARKER;
      index = close === -1 ? text.length : close + 2;
    } else {
      result += char;
      index += 1;
    }
  }
  return result;
}

// Characters that continue a CSS identifier or number, including escapes and
// non-ASCII code points.
const IDENTIFIER_CHARACTER = /[\w\-\\\u0080-\uFFFF]/;

// Resolves comments in a selector prelude. A comment adds no whitespace, so
// `.a/**/.b` stays compound and `.a/**/ .b` stays a descendant. A comment
// between two identifier characters still separates two tokens, so it is kept
// as a literal comment that no requested selector matches.
function resolveSelectorComments(text: string): string {
  return mapUnquoted(text, (part) =>
    // Only the markers are replaced. A match must not consume the characters
    // around them, because one of them can also be next to the following
    // comment.
    part.replace(
      new RegExp(`${COMMENT_MARKER}+`, "g"),
      (markers: string, offset: number) =>
        IDENTIFIER_CHARACTER.test(part.charAt(offset - 1)) &&
        IDENTIFIER_CHARACTER.test(part.charAt(offset + markers.length))
          ? "/**/"
          : "",
    ),
  );
}

// Resolves comments in declarations. A comment separates tokens like a space.
function resolveDeclarationComments(text: string): string {
  return mapUnquoted(text, (part) => part.replaceAll(COMMENT_MARKER, " "));
}

// Resolves the comments of a block body that can hold nested rules: text that
// ends in `{` is a prelude, all other text is declarations.
function resolveBodyComments(text: string): string {
  let result = "";
  let segmentStart = 0;
  for (let index = 0; index < text.length; index += 1) {
    const char = text[index];
    if (char === "\\") {
      // An escaped character is part of an identifier, not a delimiter.
      index += 1;
    } else if (char === '"' || char === "'") {
      index += (splitStrings(text.slice(index))[0]?.text.length ?? 1) - 1;
    } else if (char === "{") {
      result += resolveSelectorComments(text.slice(segmentStart, index)) + char;
      segmentStart = index + 1;
    } else if (char === "}" || char === ";") {
      result +=
        resolveDeclarationComments(text.slice(segmentStart, index)) + char;
      segmentStart = index + 1;
    }
  }
  return result + resolveDeclarationComments(text.slice(segmentStart));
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

type OpenBlock = {
  prelude: string;
  bodyStart: number;
  hasChild: boolean;
  /** The number of blocks that enclose this block in the searched text. */
  depth: number;
};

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
    if (char === "\\") {
      // An escaped character is part of an identifier, not a delimiter.
      index += 1;
    } else if (char === '"' || char === "'") {
      index += (splitStrings(text.slice(index))[0]?.text.length ?? 1) - 1;
    } else if (char === "{") {
      const parent = open[open.length - 1];
      if (parent) {
        parent.hasChild = true;
      }
      open.push({
        prelude: resolveSelectorComments(
          text.slice(preludeStart, index),
        ).trim(),
        bodyStart: index + 1,
        hasChild: false,
        depth: open.length,
      });
      preludeStart = index + 1;
    } else if (char === "}") {
      const closed = open.pop();
      if (closed && matches(closed)) {
        return resolveBodyComments(text.slice(closed.bodyStart, index));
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
 *
 * With `directChild`, only a rule at the top level of `source` matches, so a
 * rule that an at-rule inside `source` restricts does not count.
 */
export function findRuleBlock(
  source: string,
  selector: string,
  { directChild = false }: { directChild?: boolean } = {},
): string | null {
  const wanted = normalizeSelector(selector);
  const body = findBlock(
    source,
    ({ prelude, hasChild, depth }) =>
      !hasChild &&
      (!directChild || depth === 0) &&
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
 * Returns the preludes of the blocks at the top level of `source` (style rules
 * and at-rules), in source order and without comments.
 */
export function topLevelPreludes(source: string): string[] {
  const preludes: string[] = [];
  findBlock(source, ({ prelude, depth }) => {
    if (depth === 0) {
      preludes.push(compact(prelude));
    }
    return false;
  });
  return preludes;
}

// Splits selector text at the characters that `separator` matches outside
// parentheses, brackets and quoted strings.
function splitSelector(selector: string, separator: RegExp): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  for (let index = 0; index < selector.length; index += 1) {
    const char = selector[index] ?? "";
    if (char === '"' || char === "'") {
      index += (splitStrings(selector.slice(index))[0]?.text.length ?? 1) - 1;
    } else if (char === "(" || char === "[") {
      depth += 1;
    } else if (char === ")" || char === "]") {
      depth = Math.max(0, depth - 1);
    } else if (depth === 0 && separator.test(char)) {
      parts.push(selector.slice(start, index));
      start = index + 1;
    }
  }
  parts.push(selector.slice(start));
  return parts.map((part) => part.trim()).filter((part) => part !== "");
}

/**
 * Returns every selector of a style rule in `source`, including rules inside
 * at-rules, that puts a `::before` or `::after` pseudo-element (in either colon
 * spelling) on a compound selector with the class `className`. Comments are not
 * selectors.
 */
export function beforeAfterSelectors(
  source: string,
  className: string,
): string[] {
  const hasClass = new RegExp(`\\.${className}(?![\\w-])`);
  const found: string[] = [];
  findBlock(source, ({ prelude }) => {
    if (prelude.startsWith("@")) {
      return false;
    }
    for (const selector of splitSelector(prelude, /,/)) {
      const matches = splitSelector(selector, /[\s>+~]/).some((compound) => {
        // Quoted attribute values are text, not class or pseudo names.
        const names = splitStrings(compound)
          .filter((segment) => !segment.quoted)
          .map((segment) => segment.text)
          .join("");
        return (
          hasClass.test(names) && /:(?:before|after)(?![\w-])/i.test(names)
        );
      });
      if (matches) {
        found.push(compact(selector));
      }
    }
    return false;
  });
  return found;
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

// Splits a declaration list at the semicolons that are not inside quoted
// strings or parentheses, so `url(a;b)` and `content: ";"` stay whole.
function splitDeclarations(body: string): string[] {
  const declarations: string[] = [];
  let depth = 0;
  let start = 0;
  for (let index = 0; index < body.length; index += 1) {
    const char = body[index];
    if (char === '"' || char === "'") {
      index += (splitStrings(body.slice(index))[0]?.text.length ?? 1) - 1;
    } else if (char === "(") {
      depth += 1;
    } else if (char === ")") {
      depth = Math.max(0, depth - 1);
    } else if (char === ";" && depth === 0) {
      declarations.push(body.slice(start, index));
      start = index + 1;
    }
  }
  declarations.push(body.slice(start));
  return declarations;
}

/**
 * Returns the effective value of the exact property `name` in the declaration
 * list of one rule, as the cascade resolves it inside that rule: the last
 * declaration wins, except that an `!important` declaration beats every
 * declaration without it. The value is trimmed and has no `!important` flag.
 * Custom properties (`--max-height`) never match a standard property name, and
 * names compare case-sensitively because styles.css writes them lowercase.
 * Returns `null` when the rule does not declare the property.
 */
export function effectiveDeclaration(
  declarations: string,
  name: string,
): string | null {
  let normal: string | null = null;
  let important: string | null = null;
  for (const declaration of splitDeclarations(declarations)) {
    const colon = declaration.indexOf(":");
    if (colon === -1 || declaration.slice(0, colon).trim() !== name) {
      continue;
    }
    const value = declaration.slice(colon + 1).trim();
    const flag = /\s*!\s*important$/i.exec(value);
    if (flag) {
      important = value.slice(0, flag.index).trim();
    } else {
      normal = value;
    }
  }
  return important ?? normal;
}
