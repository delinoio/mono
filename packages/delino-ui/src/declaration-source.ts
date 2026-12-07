// SPDX-License-Identifier: Apache-2.0
// Test-only helper (not exported from the package). It reads the declaration
// list of one rule, as `block()` and `findRuleBlock()` return it, and resolves
// the value that the cascade picks inside that rule. A substring check on the
// rule text accepts the expected text inside a custom property, inside a
// longer value (`0.5` contains `0`) and in a declaration that a later
// declaration of the same rule overrides; this module does not.
import { splitStrings } from "./stylesheet-source.ts";

/** One declaration of a rule, in source order. */
export type Declaration = {
  /** The property name, lowercased. Custom properties keep their case. */
  property: string;
  /** The trimmed value without the `!important` flag. */
  value: string;
  important: boolean;
};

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
 * Parses the declaration list of one rule into ordered declarations.
 * Entries without a colon are skipped.
 */
export function parseDeclarations(body: string): Declaration[] {
  const declarations: Declaration[] = [];
  for (const text of splitDeclarations(body)) {
    const colon = text.indexOf(":");
    if (colon === -1) {
      continue;
    }
    const name = text.slice(0, colon).trim();
    const raw = text.slice(colon + 1).trim();
    const flag = /\s*!\s*important$/i.exec(raw);
    declarations.push({
      property: name.startsWith("--") ? name : name.toLowerCase(),
      value: flag ? raw.slice(0, flag.index).trim() : raw,
      important: flag !== null,
    });
  }
  return declarations;
}

// The declaration that wins among `candidates` inside one rule: an
// `!important` declaration beats every declaration without the flag, and the
// last declaration of the same kind wins.
function winner(
  declarations: Declaration[],
  candidates: (property: string) => boolean,
): Declaration | null {
  let normal: Declaration | null = null;
  let important: Declaration | null = null;
  for (const declaration of declarations) {
    if (!candidates(declaration.property)) {
      continue;
    }
    if (declaration.important) {
      important = declaration;
    } else {
      normal = declaration;
    }
  }
  return important ?? normal;
}

/**
 * Returns the effective value of the exact property `property` in the
 * declaration list of one rule, or `null` when the rule does not declare it or
 * when a declaration that `overriddenBy` matches (a shorthand or a longhand
 * that sets the same value) wins over it. Custom properties never match a
 * standard property name. The match is exact, so `padding` does not match
 * `scroll-padding`.
 */
export function effectiveValue(
  body: string,
  property: string,
  overriddenBy?: RegExp,
): string | null {
  const won = winner(
    parseDeclarations(body),
    (candidate) =>
      candidate === property || (overriddenBy?.test(candidate) ?? false),
  );
  return won?.property === property ? won.value : null;
}

const SIDES =
  "(?:-(?:top|right|bottom|left|block|inline|block-start|block-end|inline-start|inline-end))?";

/** Properties that reset part of the `outline` shorthand after it. */
export const OUTLINE_PARTS = /^outline-(?:style|width|color)$/;
/** Properties that reset part of the `border` shorthand after it. */
export const BORDER_PARTS = new RegExp(
  `^border${SIDES}(?:-(?:width|style|color))?$`,
);
/** Properties that reset the border color after a `border-color`. */
export const BORDER_COLOR_PARTS = new RegExp(`^border${SIDES}(?:-color)?$`);
/** Properties that reset part of the `padding` shorthand after it. */
export const PADDING_PARTS = new RegExp(`^padding${SIDES}$`);
/** Properties that reset the `background` shorthand or its color after it. */
export const BACKGROUND_PARTS = /^background(?:-[a-z-]+)?$/;

const NUMBER = /^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i;

// Splits a value at whitespace outside parentheses and quoted strings.
function tokens(value: string): string[] {
  const result: string[] = [];
  let depth = 0;
  let current = "";
  for (const char of value) {
    if (char === "(") {
      depth += 1;
    } else if (char === ")") {
      depth = Math.max(0, depth - 1);
    }
    if (/\s/.test(char) && depth === 0) {
      if (current !== "") {
        result.push(current);
      }
      current = "";
    } else {
      current += char;
    }
  }
  if (current !== "") {
    result.push(current);
  }
  return result;
}

// The flex-shrink factor that a `flex` shorthand sets, or null when it
// cannot be known from the text (CSS-wide keywords, var()).
function flexShorthandShrink(value: string): number | null {
  const parts = tokens(value.toLowerCase());
  if (parts.length === 1) {
    if (parts[0] === "none") {
      return 0;
    }
    if (parts[0] === "auto" || parts[0] === "initial") {
      return 1;
    }
  }
  if (
    parts.some(
      (part) =>
        part.includes("(") ||
        ["inherit", "unset", "revert", "revert-layer"].includes(part),
    )
  ) {
    return null;
  }
  // The unitless numbers of a `flex` value are grow, shrink and, as a
  // unitless zero, the basis, in that order. Anything else is the basis.
  const numbers = parts.filter((part) => NUMBER.test(part)).map(Number);
  if (numbers.length >= 2) {
    return numbers[1] ?? null;
  }
  return 1;
}

/**
 * Returns the flex-shrink factor that one rule resolves to from its
 * `flex-shrink` and `flex` declarations, or `null` when the rule sets none or
 * the factor cannot be known from the text. `0.0` resolves to `0`.
 */
export function effectiveFlexShrink(body: string): number | null {
  const won = winner(
    parseDeclarations(body),
    (property) => property === "flex-shrink" || property === "flex",
  );
  if (!won) {
    return null;
  }
  if (won.property === "flex") {
    return flexShorthandShrink(won.value);
  }
  return NUMBER.test(won.value) ? Number(won.value) : null;
}

/** Returns whether the rule declares one of the exact property names. */
export function declaresAny(body: string, properties: string[]): boolean {
  return parseDeclarations(body).some((declaration) =>
    properties.includes(declaration.property),
  );
}
