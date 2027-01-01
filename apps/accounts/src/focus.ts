// SPDX-License-Identifier: Apache-2.0

/**
 * Whether `element` is something the user is working with. The page body and
 * an element inside a dialog that has finished closing hold no focus: the UI
 * SDK removes `data-open` from a dialog when it closes, and a test DOM that
 * has not yet moved the focus out of the hidden dialog still reports its
 * button as active.
 */
export function isHoldingFocus(element: Element | null): boolean {
  if (element === null || element === document.body || !element.isConnected) {
    return false;
  }
  const popup = element.closest('[role="dialog"], [role="alertdialog"]');
  return popup === null || popup.hasAttribute("data-open");
}

/** The first control of a list row that can take keyboard focus. */
function firstRowControl(row: Element): HTMLElement | null {
  const controls = row.querySelectorAll<HTMLElement>(
    "button, a[href], input, select, textarea, [tabindex]",
  );
  for (const control of controls) {
    if (
      control.tabIndex >= 0 &&
      !control.matches(":disabled") &&
      control.getAttribute("aria-hidden") !== "true" &&
      control.closest("[inert]") === null
    ) {
      return control;
    }
  }
  return null;
}

/**
 * The control of the row next to a removed row in a list: the row that takes
 * the removed row's place first, then the rows after it, then the rows before
 * it. `fallback` is the target when no remaining row has a control.
 */
export function adjacentRowControl(
  list: HTMLElement | null,
  removedIndex: number,
  fallback: HTMLElement | null,
): HTMLElement | null {
  if (list === null || !list.isConnected) return fallback;
  const rows = Array.from(list.children).filter(
    (child) => child.tagName === "LI",
  ) as HTMLElement[];
  const start = Math.max(0, Math.min(removedIndex, rows.length));
  for (let index = start; index < rows.length; index++) {
    const control = firstRowControl(rows[index]!);
    if (control !== null) return control;
  }
  for (let index = Math.min(start - 1, rows.length - 1); index >= 0; index--) {
    const control = firstRowControl(rows[index]!);
    if (control !== null) return control;
  }
  return fallback;
}
