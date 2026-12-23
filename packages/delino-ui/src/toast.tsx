// SPDX-License-Identifier: Apache-2.0
import {
  Toast,
  ToastAction,
  ToastClose,
  ToastDescription,
  ToastRegion as ToastRegionPart,
  ToastTitle,
} from "@ui-sdk/react/toast";
import type * as React from "react";
import { mergeClassName } from "./class-name.ts";

export { createToaster, toast } from "@ui-sdk/react/toast";
export type { ToastData, Toaster, ToastType } from "@ui-sdk/react/toast";

export type ToastRegionProps = Omit<
  React.ComponentProps<typeof ToastRegionPart>,
  "children"
>;

/**
 * Scrolls the expanded region until the whole focused toast is visible.
 *
 * Workaround: the UI SDK notification shortcut (F6) focuses the newest toast
 * with `preventScroll: true`, so in a short viewport that toast can stay below
 * the scrollport of the region. It only covers a toast root that is visibly
 * focused, which the shortcut and keyboard focus are and pointer and touch
 * focus are not. Remove it when the UI SDK scrolls the toast that its shortcut
 * focuses into view.
 */
async function revealFocusedToast(toast: HTMLElement) {
  const region = toast.closest(".dui-toast-region");
  if (region === null) return;
  // Focus also expands the region, so wait until the layout stopped moving.
  // The UI SDK can start another height transition after the first one ends.
  for (;;) {
    await new Promise((resolve) => requestAnimationFrame(resolve));
    if (!toast.contains(toast.ownerDocument.activeElement)) return;
    const moving = region
      .getAnimations({ subtree: true })
      .filter(
        (animation) =>
          "transitionProperty" in animation &&
          animation.playState !== "finished",
      );
    if (moving.length === 0) break;
    await Promise.allSettled(moving.map((animation) => animation.finished));
  }
  // `nearest` leaves a visible toast where it is. The region is fixed, so this
  // does not scroll the document.
  toast.scrollIntoView({ block: "nearest" });
}

function revealOnVisibleFocus(event: React.FocusEvent<HTMLElement>) {
  const toast = event.currentTarget;
  // Focus of a control inside the toast is scrolled into view by the browser.
  if (event.target !== toast || !toast.matches(":focus-visible")) return;
  void revealFocusedToast(toast);
}

/**
 * Shows the toasts added with `toast()`, stacked at the bottom of the page
 * by default. Render it once near the app root. Each toast shows its title,
 * description, action and cancel button, and closes with Escape or a swipe.
 */
export function ToastRegion({
  className,
  side = "bottom",
  align = "center",
  ...props
}: ToastRegionProps) {
  return (
    <ToastRegionPart
      className={mergeClassName("dui-toast-region", className)}
      side={side}
      align={align}
      {...props}
    >
      {(item) => (
        <Toast className="dui-toast" onFocus={revealOnVisibleFocus}>
          <div className="dui-toast-text">
            {item.title == null ? null : (
              <ToastTitle className="dui-toast-title" />
            )}
            {item.description == null ? null : (
              <ToastDescription className="dui-toast-description" />
            )}
          </div>
          {item.action ? (
            <ToastAction
              className="dui-button dui-toast-button"
              data-variant="primary"
              data-size="small"
            />
          ) : null}
          {item.cancel ? (
            <ToastClose
              className="dui-button dui-toast-button"
              data-variant="secondary"
              data-size="small"
              action={item.cancel.onCancel}
            >
              {item.cancel.label}
            </ToastClose>
          ) : null}
        </Toast>
      )}
    </ToastRegionPart>
  );
}
