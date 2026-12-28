// SPDX-License-Identifier: Apache-2.0

/**
 * The initials of a name for an avatar fallback: the first character of the
 * first two words, or the first two characters of a single word, in upper
 * case. A character is a Unicode code point, so a supplementary character
 * such as an emoji stays whole. Returns an empty string for a blank name.
 */
export function initialsOf(name: string): string {
  const words = name.trim().split(/\s+/).filter(Boolean);
  const characters = (word: string) => Array.from(word);
  if (words.length >= 2) {
    return `${characters(words[0]!)[0]}${characters(words[1]!)[0]}`.toUpperCase();
  }
  return characters(words[0] ?? "")
    .slice(0, 2)
    .join("")
    .toUpperCase();
}
