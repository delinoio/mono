// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from "node:fs";

import { maskMarkdownCodeAndDestinations } from "./markdown-translation.mjs";

/** One word per concept and language, shared by every app and guide. */
export const glossary = JSON.parse(
  readFileSync(new URL("./glossary.json", import.meta.url), "utf8"),
);

// Text in which a word is not prose of the reader's language. A rule must not
// reject a command, an identifier, a link target or a product name.
const notProse = [
  /^[ \t]*link:.*$/gmu,
  /^[ \t]*\[[^\]\n]+\]:[ \t]*\S.*$/gmu,
  /(`+)[^\n]*?\1/gu,
  /\]\([^)\n]*\)/gu,
  /<[^>\n]*>/gu,
  /\{[^{}\n]*\}/gu,
  /https?:\/\/[^\s)]+/gu,
  /Delino Gateway(?: Cloud)?|Gateway Cloud|Delino Accounts/gu,
];
// The Markdown scanner finds the code and the link destinations of a page, so
// that a fence in a block quote or with a longer closing run, or a destination
// on the line after its link text, is read here as the renderer reads it.
const prose = (text, markdown) =>
  notProse.reduce(
    (rest, pattern) => rest.replace(pattern, " "),
    markdown ? maskMarkdownCodeAndDestinations(text) : text,
  );

// Identifiers such as delino-gateway. Only translations drop them, because
// English terms such as "top-up" have the same shape.
const identifiers = /[A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)+/gu;

/**
 * Lists the avoided words that a translation uses for a term of its English
 * source. A page or message without the term is not checked for it. A catalog
 * message is not Markdown, so `markdown` is false for it.
 */
export function glossaryViolations(
  source,
  translation,
  lang,
  { markdown = true } = {},
) {
  const english = prose(source, markdown);
  const translated = prose(translation, markdown).replace(identifiers, " ");
  const violations = [];
  for (const entry of glossary) {
    const avoided = entry.avoid?.[lang];
    if (!avoided || !new RegExp(entry.match, "iu").test(english)) continue;
    const rest = (entry.allow?.[lang] ?? []).reduce(
      (text, word) => text.replaceAll(word, " "),
      translated,
    );
    const haystack = entry.caseSensitive ? rest : rest.toLowerCase();
    for (const word of avoided)
      if (haystack.includes(entry.caseSensitive ? word : word.toLowerCase()))
        violations.push({ en: entry.en, word, preferred: entry.terms[lang] });
  }
  return violations;
}
