// SPDX-License-Identifier: Apache-2.0
import { type RefObject, useLayoutEffect, useRef } from "react";

/** A focused control and the nearest chat row around it when it got focus. */
interface FocusedControl {
  control: HTMLElement;
  row: HTMLElement | null;
}

/** Whether an element other than the page body or document holds the focus. */
function hasFocus(element: Element | null): boolean {
  return (
    element !== null &&
    element !== document.body &&
    element !== document.documentElement &&
    element.isConnected
  );
}

/**
 * Keeps the keyboard position in the chat when a streamed update removes or
 * moves the focused control, for example a permission option, the Stop button
 * or a tool details trigger. The browser moves focus to the page body when a
 * focused element leaves the DOM, and also when a reordered list moves it.
 *
 * The chat page records the focused control and the nearest `[data-chat-row]`
 * element from `focusin`. After every commit, when that control is gone and
 * no other element holds focus, focus moves to the surviving row, or to the
 * transcript (`[data-chat-transcript]`) when the row is gone or the control
 * had none. When the commit moves the control in the document and the browser
 * drops the focus, the control gets the focus again before the next paint. A
 * control that stays in place keeps its focus, and a focus that moved to
 * another element keeps that element.
 */
export function useRemovedControlFocus(
  containerRef: RefObject<HTMLElement | null>,
): void {
  const focused = useRef<FocusedControl | null>(null);

  useLayoutEffect(() => {
    const container = containerRef.current;
    if (container === null) return;
    const onFocusIn = (event: FocusEvent) => {
      const target = event.target;
      if (!(target instanceof HTMLElement)) return;
      focused.current = {
        control: target,
        row: target.closest<HTMLElement>("[data-chat-row]"),
      };
    };
    // A reordered list moves the focused element with insertBefore, which
    // drops its focus to the page body before the layout effects run. The
    // observer callback runs after the commit and before the microtask that
    // releases a record whose focus really left, so it restores only a
    // control that this commit moved.
    const observer = new MutationObserver((records) => {
      const current = focused.current;
      if (current === null || !current.control.isConnected) return;
      if (hasFocus(document.activeElement)) return;
      const moved = records.some((record) => {
        for (const node of record.addedNodes) {
          if (node === current.control || node.contains(current.control)) {
            return true;
          }
        }
        return false;
      });
      if (moved) current.control.focus({ preventScroll: true });
    });
    observer.observe(container, { childList: true, subtree: true });
    container.addEventListener("focusin", onFocusIn);
    return () => {
      observer.disconnect();
      container.removeEventListener("focusin", onFocusIn);
      focused.current = null;
    };
  }, [containerRef]);

  // Runs after each commit: the update that removes or moves the control
  // commits before the browser paints, and the check is a few DOM comparisons.
  useLayoutEffect(() => {
    const current = focused.current;
    if (current === null) return;
    const active = document.activeElement;
    if (current.control.isConnected) {
      if (active !== current.control && hasFocus(active)) {
        // Focus moved to another element, for example in a dialog outside
        // this container. Drop the record so a later removal of the old
        // control moves nothing.
        focused.current = null;
      } else if (active !== current.control) {
        // Focus went to the page body. A commit may have moved the control,
        // which the observer restores; release the record after the observer
        // had its turn when the focus left for another reason.
        queueMicrotask(() => {
          if (
            focused.current === current &&
            document.activeElement !== current.control
          ) {
            focused.current = null;
          }
        });
      }
      return;
    }
    focused.current = null;
    // Another element already received the focus in this commit, such as the
    // restart field of an ended session that replaced the composer.
    if (hasFocus(active)) return;
    const row = current.row;
    if (row?.isConnected) {
      row.focus({ preventScroll: true });
      return;
    }
    containerRef.current
      ?.querySelector<HTMLElement>("[data-chat-transcript]")
      ?.focus({ preventScroll: true });
  });
}
