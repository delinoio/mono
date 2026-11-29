// SPDX-License-Identifier: Apache-2.0
import * as React from "react";

export enum PanelAutoFocus {
  Default,
  Deferred,
  DialogOpening,
  DialogOpen,
}

export const PanelAutoFocusContext = React.createContext(
  PanelAutoFocus.Default,
);

/**
 * The SDK selects initial focus by querying for `[autofocus], [data-autofocus]`.
 * React normally calls focus() at mount without emitting that attribute. During
 * opening, the marker lets the SDK select the field after capturing the opener.
 * Remove this workaround when the SDK can use React autofocus and still capture
 * the opener and honor its initial focus policy.
 */
export function useFieldAutoFocus(
  autoFocus: boolean | undefined,
  disabled: boolean | undefined,
) {
  const mode = React.useContext(PanelAutoFocusContext);

  return {
    autoFocus:
      mode === PanelAutoFocus.Default ||
      (mode === PanelAutoFocus.DialogOpen && !disabled)
        ? autoFocus
        : undefined,
    // AlertDialog and Drawer use the SDK's first-marker lookup. A disabled
    // control could hide the next eligible target. Callers can supply a marker.
    marker:
      autoFocus && (mode === PanelAutoFocus.Default || !disabled)
        ? ""
        : undefined,
  };
}

// Match the SDK's fallback candidates, including controls with a positive
// tabindex. Initial focus uses DOM order, unlike sequential keyboard focus.
const tabbableSelector = [
  "a[href]",
  "area[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "iframe",
  "summary",
  "audio[controls]",
  "video[controls]",
  "[contenteditable]:not([contenteditable='false'])",
  "[tabindex]",
].join(",");

function isTabbable(element: Element): element is HTMLElement {
  if (
    !(element instanceof HTMLElement) ||
    element.tabIndex < 0 ||
    element.matches(":disabled") ||
    element.closest("[inert]")
  ) {
    return false;
  }

  if (
    element instanceof HTMLInputElement &&
    element.type === "radio" &&
    element.name &&
    !element.checked
  ) {
    const group =
      element.form?.elements ??
      (element.getRootNode() as Document | ShadowRoot).querySelectorAll(
        'input[type="radio"]',
      );
    if (
      Array.from(group).some(
        (radio) =>
          radio instanceof HTMLInputElement &&
          radio.type === "radio" &&
          radio.name === element.name &&
          radio.form === element.form &&
          radio.checked &&
          isTabbable(radio),
      )
    ) {
      return false;
    }
  }

  if (typeof element.checkVisibility === "function") {
    return element.checkVisibility({ visibilityProperty: true });
  }
  return (
    element.getClientRects().length > 0 &&
    getComputedStyle(element).visibility !== "hidden"
  );
}

/**
 * The SDK checks only the first marker. Resolve automatic focus until the SDK
 * checks all markers itself. Returning no target from an initialFocus callback
 * focuses the panel, so look for the first tabbable descendant here as well.
 */
export function getDialogAutoFocusTarget(content: HTMLElement | null) {
  if (!content) {
    return;
  }

  return (
    Array.from(content.querySelectorAll("[autofocus], [data-autofocus]")).find(
      isTabbable,
    ) ??
    Array.from(content.querySelectorAll(tabbableSelector)).find(isTabbable) ??
    content
  );
}
