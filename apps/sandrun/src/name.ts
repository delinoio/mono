// SPDX-License-Identifier: Apache-2.0

export const API_KEY_NAME_LIMIT = 64;
export const AGENT_INTEGRATION_NAME_LIMIT = 64;
export const ORGANIZATION_NAME_LIMIT = 100;

export enum DisplayNameError {
  Length,
  ControlCharacter,
}

const SURROUNDING_WHITE_SPACE = /^\p{White_Space}+|\p{White_Space}+$/gu;

/**
 * Trims Unicode White_Space from both edges of a display name. `String.trim`
 * keeps U+0085, which is White_Space but not ECMAScript WhiteSpace, so the
 * control-character check would reject names that the server accepts after Go
 * `strings.TrimSpace`.
 */
export function trimDisplayName(name: string): string {
  return name.replace(SURROUNDING_WHITE_SPACE, "");
}

/** Checks the length and control characters of a trimmed display name. */
export function validateDisplayName(
  name: string,
  limit: number,
): DisplayNameError | undefined {
  let count = 0;
  for (const _ of name) {
    if (++count > limit) return DisplayNameError.Length;
  }
  if (count === 0) return DisplayNameError.Length;
  if (/\p{Cc}/u.test(name)) return DisplayNameError.ControlCharacter;
}
