// SPDX-License-Identifier: Apache-2.0

/**
 * The shortest suffix of `id`, marked with a leading `…`, that no other ID in
 * `ids` ends with. The full ID when no shorter suffix is unique.
 */
export function distinguishingIdSuffix(
  id: string,
  ids: readonly string[],
): string {
  for (let length = 1; length < id.length; length++) {
    const suffix = id.slice(-length);
    if (ids.every((other) => other === id || !other.endsWith(suffix))) {
      return `…${suffix}`;
    }
  }
  return id;
}
