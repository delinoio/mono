// SPDX-License-Identifier: Apache-2.0

/**
 * Resolves the `aria-labelledby` value for a labeled field control so that a
 * caller accessible name wins over the visible label, in this order: a
 * non-blank caller `aria-labelledby`, then a non-blank caller `aria-label`,
 * then the visible label.
 *
 * Workaround: the UI SDK `Field` adds an `aria-labelledby` reference to the
 * visible label on the control whenever none is given. `aria-labelledby`
 * outranks `aria-label` in the accessible name computation, so a caller
 * `aria-label` would never name the control. An explicit empty reference
 * stops the SDK from adding its own and lets `aria-label` name the control.
 * `undefined` keeps the SDK behavior, which names the control from the visible
 * label. Remove this when the UI SDK leaves a caller `aria-label` in charge.
 */
export function resolveAriaLabelledBy(
  ariaLabel: string | undefined,
  ariaLabelledBy: string | undefined,
): string | undefined {
  if (ariaLabelledBy?.trim()) {
    return ariaLabelledBy;
  }
  return ariaLabel?.trim() ? "" : undefined;
}
