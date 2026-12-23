// SPDX-License-Identifier: Apache-2.0
import * as React from "react";

type ElementProps = Record<string, unknown>;

function isNonblank(value: unknown): boolean {
  return typeof value === "string" && value.trim() !== "";
}

/**
 * Returns `element` so that its own accessible name is not masked by the
 * generated `labelId` reference. `fallback` is the `aria-labelledby` value that
 * gives the visible label back to an element with a blank custom reference.
 */
function keepElementName(
  element: React.ReactElement<ElementProps>,
  labelId: string,
  fallback: string | undefined,
): React.ReactElement<ElementProps> {
  const labelledBy = element.props["aria-labelledby"];
  if (isNonblank(labelledBy) && labelledBy !== labelId) {
    return element;
  }
  if (isNonblank(element.props["aria-label"])) {
    return React.cloneElement(element, { "aria-labelledby": "" });
  }
  if ("aria-labelledby" in element.props && labelledBy !== labelId) {
    return React.cloneElement(element, { "aria-labelledby": fallback });
  }
  return element;
}

/**
 * Wraps a caller `render` so that a nonblank `aria-label` or `aria-labelledby`
 * of the custom element names it, instead of the generated reference to the
 * visible label with the id `labelId`. Use it only when the wrapper has no
 * accessible name prop of its own. Only names on the render element, or on the
 * element that a render callback returns, can be seen.
 *
 * Workaround: the Progress, Meter and range Slider wrappers must pass the
 * label reference before the UI SDK renders `render`, and `aria-labelledby`
 * outranks `aria-label` in the accessible name computation. Remove this when
 * the UI SDK names these roots from their label in server markup and leaves a
 * custom element name in charge.
 */
export function keepRenderName<Render>(
  render: Render,
  labelId: string,
): Render {
  if (typeof render === "function") {
    return ((props: ElementProps, state: unknown) => {
      const element: unknown = render(props, state);
      return React.isValidElement<ElementProps>(element)
        ? keepElementName(element, labelId, labelId)
        : element;
    }) as Render;
  }
  // The UI SDK merges the element's props over its own and skips `undefined`
  // values, so `undefined` gives the element the label reference again.
  return React.isValidElement<ElementProps>(render)
    ? (keepElementName(render, labelId, undefined) as Render)
    : render;
}
