// SPDX-License-Identifier: Apache-2.0

/** Find labels shared by two or more distinct rows. */
export function repeatedLabels(labels: readonly string[]): Set<string> {
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const label of labels) {
    if (seen.has(label)) repeated.add(label);
    seen.add(label);
  }
  return repeated;
}
