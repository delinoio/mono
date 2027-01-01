// SPDX-License-Identifier: Apache-2.0

/**
 * The continuation token of a list page, unless the chain already used it. A
 * repeated token ends paging, so the control stops offering the next page
 * instead of sending the same token again.
 */
export function nextPageTokenUnlessRepeated(
  last: { nextPageToken: string },
  _pages: readonly unknown[],
  _lastPageParam: unknown,
  pageParams: readonly unknown[],
): string | undefined {
  return last.nextPageToken !== "" && !pageParams.includes(last.nextPageToken)
    ? last.nextPageToken
    : undefined;
}

/** Whether the loaded pages end with a continuation token that the chain used. */
export function hasRepeatedContinuation(
  data:
    | {
        pages: readonly { nextPageToken: string }[];
        pageParams: readonly unknown[];
      }
    | undefined,
): boolean {
  if (data === undefined) return false;
  const last = data.pages.at(-1);
  return (
    last !== undefined &&
    last.nextPageToken !== "" &&
    data.pageParams.includes(last.nextPageToken)
  );
}

/**
 * Lists each loaded row once, at its first position, with the last loaded copy
 * of its data.
 */
export function uniqueRows<Page, Row>(
  pages: readonly Page[] | undefined,
  rowsOf: (page: Page) => readonly Row[],
  idOf: (row: Row) => string,
): Row[] {
  const rows = new Map<string, Row>();
  for (const page of pages ?? []) {
    for (const row of rowsOf(page)) rows.set(idOf(row), row);
  }
  return [...rows.values()];
}
