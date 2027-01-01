// SPDX-License-Identifier: Apache-2.0
import { type RefObject, useLayoutEffect, useRef } from "react";

/** A focused control and the nearest chat row around it when it got focus. */
interface FocusedControl {
  control: Element;
  row: HTMLElement | null;
}

/**
 * Keeps the keyboard position in the chat when a streamed update removes the
 * focused control, for example a permission option, the Stop button or a tool
 * details trigger. The browser moves focus to the page body when a focused
 * element leaves the DOM.
 *
 * The chat page records the focused control and the nearest `[data-chat-row]`
 * element from `focusin`. After every commit, when that control is gone and
 * no other element holds focus, focus moves to the surviving row, or to the
 * transcript (`[data-chat-transcript]`) when the row is gone or the control
 * had none. A control that stays in the DOM keeps its focus, and a focus that
 * moved to another element keeps that element.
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
      if (!(target instanceof Element)) return;
      focused.current = {
        control: target,
        row: target.closest<HTMLElement>("[data-chat-row]"),
      };
    };
    container.addEventListener("focusin", onFocusIn);
    return () => {
      container.removeEventListener("focusin", onFocusIn);
      focused.current = null;
    };
  }, [containerRef]);

  // Runs after each commit: the update that removes the control commits before
  // the browser paints, and the check is a few DOM comparisons.
  useLayoutEffect(() => {
    const current = focused.current;
    if (current === null) return;
    const active = document.activeElement;
    if (current.control.isConnected) {
      // Focus moved elsewhere, for example to the page body or a dialog
      // outside this container. Drop the record so a later removal of the old
      // control moves nothing.
      if (active !== current.control) focused.current = null;
      return;
    }
    focused.current = null;
    // Another element already received the focus in this commit, such as the
    // restart field of an ended session that replaced the composer.
    if (
      active !== null &&
      active !== document.body &&
      active !== document.documentElement &&
      active.isConnected
    ) {
      return;
    }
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
