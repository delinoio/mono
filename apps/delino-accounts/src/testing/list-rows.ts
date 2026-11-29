// SPDX-License-Identifier: Apache-2.0

// A 200-row render in happy-dom can take several seconds on a busy CI runner.
// Use this timeout for waits that depend on that render until the fixtures can
// use fewer rows or those waits reliably finish within the default timeout.
export const HEAVY_LIST_WAIT_MS = 10_000;

/**
 * The rows of a labelled list, read from the DOM: the `li` children of the
 * `ul` with the `aria-label` `label`, in document order.
 *
 * Tests use this instead of `getAllByRole("listitem")` for the lists of 200
 * rows that the paging tests build. A role query computes the accessible role
 * of every element of the list, which costs tens of milliseconds in the test
 * DOM, and `waitFor` and `findBy*` repeat the query on every DOM mutation
 * while the rows render. On a loaded CI runner that exceeded the 5 s test
 * timeout. The elements are the same ones that the role query returns for
 * these lists.
 */
export function listRows(label: string): HTMLElement[] {
  const list = document.querySelector<HTMLElement>(`ul[aria-label="${label}"]`);
  if (list === null) throw new Error(`no list labelled ${label}`);
  return listItems(list);
}

/** The `li` children of `list`, in document order. */
export function listItems(list: HTMLElement): HTMLElement[] {
  return Array.from(list.querySelectorAll<HTMLElement>(":scope > li"));
}
