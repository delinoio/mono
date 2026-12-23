// SPDX-License-Identifier: Apache-2.0
import {
  type ToastData,
  Toast,
  ToastAction,
  ToastClose,
  ToastDescription,
  ToastRegion as ToastRegionPart,
  ToastTitle,
} from "@ui-sdk/react/toast";
import * as React from "react";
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
 * Tracks whether the content of a toast is taller than the toast, which then
 * scrolls inside itself (`overflow-y: auto` with a height bound).
 *
 * Workaround: the UI SDK sets `touch-action: none` on every dismissible toast,
 * so that its swipe handler gets the pointer moves, and that blocks the native
 * touch pan that scrolls an overflowed toast. CSS cannot see an overflow, so
 * the toast gets `data-overflowing` and the stylesheet allows vertical panning
 * only then. Remove it when the UI SDK lets a toast that scrolls pan natively.
 */
function useOverflowing() {
  const [overflowing, setOverflowing] = React.useState(false);
  const observe = React.useCallback((toast: HTMLElement | null) => {
    if (toast === null || typeof ResizeObserver === "undefined") return;
    const measure = () =>
      setOverflowing(toast.scrollHeight > toast.clientHeight);
    // The content grows without a change of the toast box once the toast
    // reaches its height bound, so the children are observed too.
    const resizes = new ResizeObserver(measure);
    const observeChildren = () => {
      for (const child of toast.children) resizes.observe(child);
    };
    const mutations = new MutationObserver(() => {
      observeChildren();
      measure();
    });
    resizes.observe(toast);
    observeChildren();
    mutations.observe(toast, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    measure();
    return () => {
      resizes.disconnect();
      mutations.disconnect();
    };
  }, []);
  return [overflowing, observe] as const;
}

function ToastView({ item }: { item: ToastData<React.ReactNode> }) {
  const [overflowing, observe] = useOverflowing();
  return (
    <Toast
      className="dui-toast"
      ref={observe}
      data-overflowing={overflowing ? "" : undefined}
      onFocus={revealOnVisibleFocus}
    >
      <div className="dui-toast-text">
        {item.title == null ? null : <ToastTitle className="dui-toast-title" />}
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
  );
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
      {(item) => <ToastView item={item} />}
    </ToastRegionPart>
  );
}
