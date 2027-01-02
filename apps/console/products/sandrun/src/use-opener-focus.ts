// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef } from "react";

/**
 * Returns keyboard focus to the control that opened a dialog which unmounts
 * when it closes. The UI SDK returns focus only when a mounted dialog receives
 * `open={false}`, so an unmounted dialog leaves focus on the page body.
 *
 * Call the returned function with the control before you open the dialog, and
 * pass `open` as the state that keeps the dialog mounted. Every way of closing
 * is covered: Cancel, Escape, a successful submit and a close that a refresh
 * forces. When the control is no longer in the page, the page heading (which
 * has `tabindex="-1"`) takes the focus and comes into view. Another element
 * that already holds the focus keeps it, and nothing moves when the page itself
 * unmounts.
 */
export function useOpenerFocus(open: boolean): (opener: HTMLElement) => void {
  const opener = useRef<HTMLElement | null>(null);
  const wasOpen = useRef(open);
  useEffect(() => {
    if (open) {
      wasOpen.current = true;
      return;
    }
    if (!wasOpen.current) return;
    wasOpen.current = false;
    const target = opener.current;
    // Restore after the modal layer of the unmounted dialog is gone.
    const frame = requestAnimationFrame(() => {
      const active = document.activeElement;
      if (active && active !== document.body && active.isConnected) return;
      if (target?.isConnected) {
        target.focus();
      } else {
        const heading = document.querySelector<HTMLElement>("main h1");
        heading?.scrollIntoView?.({ block: "nearest" });
        heading?.focus({ preventScroll: true });
      }
    });
    return () => cancelAnimationFrame(frame);
  }, [open]);
  return (element) => {
    opener.current = element;
  };
}
