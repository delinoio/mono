// SPDX-License-Identifier: Apache-2.0

/**
 * The text that the browser shows for a name in an option, table cell or link:
 * runs of whitespace collapse to one space, the ends are trimmed, and
 * canonically equivalent spellings render the same. The API accepts and stores
 * names unchanged, so "Atlas Team" and "Atlas  Team" are two names with one
 * visible text.
 */
export function renderedText(text: string): string {
  return text.normalize("NFC").replace(/\s+/g, " ").trim();
}
