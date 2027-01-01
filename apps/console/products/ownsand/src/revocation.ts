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

/** One row that needs a label no other row shares. */
export interface LabeledRow {
  /** The unique ID of the row, such as a Logto user ID. */
  id: string;
  /** The label that the user reads, such as a display name. */
  label: string;
}

/**
 * Give every row a final label that no other row or reserved label shares. A
 * row whose label another row or reserved label shares gets its ID in
 * parentheses after the label. The
 * generated label can again equal the label of another row, for example a
 * member named `Alex (u1)` next to two members named `Alex`, so the check
 * repeats on the final labels until no label is shared. Rows with a unique
 * label keep it unchanged. The rows must have distinct IDs.
 *
 * Each repeat appends a different ID to every row of a shared label, so the
 * rows of one shared label always separate. The repeat count is bounded by
 * the number of rows and reserved labels as a guard, because every repeat
 * moves at least one row to a longer label.
 *
 * `labelKey` derives the text that the reader sees for a label, for callers
 * that compare rendered text such as collapsed whitespace. It defaults to the
 * label itself, so labels compare by exact text. Two rows whose labels map to
 * one key share a label. The returned labels keep their original text and
 * append the ID only where they collide.
 */
export function distinctLabels(
  rows: readonly LabeledRow[],
  reservedLabels: readonly string[] = [],
  labelKey: (label: string) => string = (label) => label,
): Map<string, string> {
  let labels = rows.map(({ label }) => label);
  for (
    let round = 0;
    round <= rows.length + reservedLabels.length;
    round += 1
  ) {
    const shared = repeatedLabels([...labels, ...reservedLabels].map(labelKey));
    if (shared.size === 0) break;
    labels = labels.map((label, index) =>
      shared.has(labelKey(label)) ? `${label} (${rows[index]!.id})` : label,
    );
  }
  return new Map(rows.map(({ id }, index) => [id, labels[index]!]));
}
