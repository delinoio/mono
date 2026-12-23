// SPDX-License-Identifier: Apache-2.0
import { mergeProps } from "@ui-sdk/react/primitive";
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

/**
 * The element that has focus, looking into same-origin iframes. A document
 * reports only the iframe element when the focus is inside its document, so
 * follow each `contentDocument`. The browser does not expose the document of a
 * cross-origin iframe, so the iframe element is the result there.
 */
export function getFocusedElement(): Element | null {
  let focused = document.activeElement;
  while (focused) {
    const view = focused.ownerDocument.defaultView;
    if (!view || !(focused instanceof view.HTMLIFrameElement)) {
      break;
    }
    const inner = focused.contentDocument?.activeElement;
    if (!inner) {
      break;
    }
    focused = inner;
  }
  return focused;
}

/**
 * Report whether the element is one that focus can return to or leave: an
 * HTML element other than the body of its document. The element can belong to
 * an iframe document, so check it with the constructors of its own view.
 */
export function isFocusHolder(element: Element | null): element is HTMLElement {
  const view = element?.ownerDocument.defaultView;
  return (
    !!view &&
    element instanceof view.HTMLElement &&
    element !== element.ownerDocument.body
  );
}

/**
 * Keep focus where it was while a panel opens with `initialFocus="none"`.
 * The SDK leaves focus alone for `"none"`, but React focuses a mounting field
 * with `autoFocus` itself. Delino fields defer to the SDK in the `Deferred`
 * mode, which `PanelAutoFocusContext` selects here. A native control with
 * `autoFocus` is outside that context, so the layout effect puts focus back on
 * the element that had it before the content mounted. Children run their
 * layout effects first, so the effect sees the focus that React moved. The
 * panel ref is not set yet at that point, so the effect does not check that
 * focus moved into the panel. The panel and the opener can be in a same-origin
 * iframe, so both readings look through iframe documents.
 * Remove this workaround when the SDK keeps focus in place for `"none"`
 * regardless of React autofocus.
 */
export function KeepFocusOnOpen({ children }: { children?: React.ReactNode }) {
  const [previous] = React.useState(() =>
    typeof document === "undefined" ? null : getFocusedElement(),
  );

  React.useLayoutEffect(() => {
    const active = getFocusedElement();
    if (!isFocusHolder(active) || active === previous) {
      return;
    }
    if (isFocusHolder(previous) && previous.isConnected) {
      previous.focus({ preventScroll: true });
    } else {
      active.blur();
    }
  }, [previous]);

  return React.createElement(
    PanelAutoFocusContext,
    { value: PanelAutoFocus.Deferred },
    children,
  );
}

// Workaround: the UI SDK patch looks for popover parts through this component
// only when it says it renders its children. Scope: `initialFocus="none"`
// popovers. Remove it with the popover part of that patch.
Object.assign(KeepFocusOnOpen, {
  [Symbol.for("ui-sdk.renders-children")]: true,
});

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

enum EditableState {
  Editable,
  NotEditable,
  Inherit,
}

/**
 * The state that the element's own `contenteditable` attribute sets. A missing
 * or invalid keyword inherits the parent state, so it does not create an
 * editing host by itself. Keywords are ASCII case-insensitive.
 */
function getEditableState(element: Element) {
  switch (element.getAttribute("contenteditable")?.toLowerCase()) {
    case "":
    case "true":
    case "plaintext-only":
      return EditableState.Editable;
    case "false":
      return EditableState.NotEditable;
    default:
      return EditableState.Inherit;
  }
}

/**
 * Report whether the element takes part in sequential focus. DOM `tabIndex` is
 * -1 for an editing host without a `tabindex` attribute in Chromium, although
 * the host accepts focus and Tab reaches it. Read the attribute so only an
 * explicit negative value removes the host. A host nested in another editing
 * host is not a separate focus target, so it stays ineligible.
 */
function isSequentiallyFocusable(element: HTMLElement) {
  if (element.tabIndex >= 0) {
    return true;
  }
  if (
    !Number.isNaN(Number.parseInt(element.getAttribute("tabindex") ?? "", 10))
  ) {
    return false;
  }
  if (getEditableState(element) !== EditableState.Editable) {
    return false;
  }
  // The nearest ancestor with a valid keyword decides: a `false` one makes
  // this element its own editing host again.
  let ancestor = element.parentElement;
  while (ancestor && getEditableState(ancestor) === EditableState.Inherit) {
    ancestor = ancestor.parentElement;
  }
  return !ancestor || getEditableState(ancestor) === EditableState.NotEditable;
}

/**
 * Report whether the element is inert. A browser applies `inert` through the
 * flat tree, while `closest` follows DOM ancestors only, so walk from the
 * assigned slot, else the parent element, else the host of the shadow root.
 * Script cannot read the assigned slot of a closed shadow tree, so `inert`
 * inside such a tree is not detected.
 */
function isInert(element: Element) {
  let node: Element | null | undefined = element;
  while (node) {
    if (node.hasAttribute("inert")) {
      return true;
    }
    node =
      node.assignedSlot ??
      node.parentElement ??
      // Only a shadow root has a `host` among the possible parent nodes here.
      (node.parentNode as ShadowRoot | null)?.host;
  }
  return false;
}

/**
 * Report whether the element can receive automatic focus. A panel can render
 * into another same-origin document, such as an iframe, whose elements are
 * instances of that window's constructors, not of the global ones. Resolve the
 * constructors and `getComputedStyle` from the element's own document view.
 * An element in a document without a view cannot be checked, so it is not a
 * target.
 */
function isTabbable(element: Element): element is HTMLElement {
  const view = element.ownerDocument.defaultView;
  if (
    !view ||
    !(element instanceof view.HTMLElement) ||
    !isSequentiallyFocusable(element) ||
    element.matches(":disabled") ||
    isInert(element)
  ) {
    return false;
  }

  if (
    element instanceof view.HTMLInputElement &&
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
          radio instanceof view.HTMLInputElement &&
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
    view.getComputedStyle(element).visibility !== "hidden"
  );
}

const markerSelector = "[autofocus], [data-autofocus]";

/**
 * The attribute `AlertDialogClose` sets so the automatic focus fallback can
 * find the answer buttons. The SDK picks the first tabbable one itself when no
 * marked field is eligible, but a callback result replaces that fallback.
 */
export const alertDialogCloseAttribute = "data-alert-dialog-close";

/**
 * The SDK checks only the first marker. Resolve automatic focus until the SDK
 * checks all markers itself. Returning no target from an initialFocus callback
 * focuses the panel, so look for the first tabbable descendant here as well.
 * `nativeTarget` is a native control with `autoFocus` that React focused when
 * the panel opened. It comes after the marked fields and before the first
 * tabbable descendant, and only while it is still inside the panel and
 * tabbable.
 */
export function getDialogAutoFocusTarget(
  content: HTMLElement | null,
  nativeTarget?: HTMLElement | null,
) {
  if (!content) {
    return;
  }

  return (
    Array.from(content.querySelectorAll(markerSelector)).find(isTabbable) ??
    (nativeTarget && content.contains(nativeTarget) && isTabbable(nativeTarget)
      ? nativeTarget
      : undefined) ??
    Array.from(content.querySelectorAll(tabbableSelector)).find(isTabbable) ??
    content
  );
}

/**
 * Resolve automatic opening focus for `AlertDialogContent`, `DrawerContent`
 * and `PopoverContent` with the order the SDK uses for `"auto"`: the first
 * tabbable marked field, the first tabbable `AlertDialogClose` (alert
 * dialogs only), the first tabbable descendant, then the panel itself. The
 * SDK stops at an ineligible first marker, so a later eligible marker would
 * lose to a close button that comes first. Remove this workaround when the SDK
 * checks every marker for these panels.
 */
export function getPanelAutoFocusTarget(
  content: HTMLElement | null,
  { alert = false }: { alert?: boolean } = {},
) {
  if (!content) {
    return;
  }

  return (
    Array.from(content.querySelectorAll(markerSelector)).find(isTabbable) ??
    (alert
      ? Array.from(
          content.querySelectorAll(`[${alertDialogCloseAttribute}]`),
        ).find(isTabbable)
      : undefined) ??
    Array.from(content.querySelectorAll(tabbableSelector)).find(isTabbable) ??
    content
  );
}

/**
 * Give a panel content part a ref and an `initialFocus` that selects the
 * first eligible marked field. An explicit `initialFocus` other than `"auto"`
 * and the caller `ref` are kept as they are.
 */
export function usePanelInitialFocus<Setting>(
  initialFocus: Setting | "auto" | undefined,
  ref: React.Ref<HTMLDivElement> | undefined,
  options?: { alert?: boolean },
) {
  const contentRef = React.useRef<HTMLDivElement>(null);
  const alert = options?.alert;
  return {
    ref: mergeProps({ ref }, { ref: contentRef }).ref,
    initialFocus:
      initialFocus === undefined || initialFocus === "auto"
        ? () => getPanelAutoFocusTarget(contentRef.current, { alert })
        : (initialFocus as Exclude<Setting, "auto">),
  };
}
