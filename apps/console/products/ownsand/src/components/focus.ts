// SPDX-License-Identifier: Apache-2.0

import {
  type RefObject,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

/**
 * Focus fallback for a dialog whose opener is gone. A controlled dialog has
 * no trigger, so after a confirmed action removes its opener (a removed
 * member row, a revoked key, a billing section that changes its buttons) or
 * after the console navigates to another page, the UI SDK has no element to
 * return focus to and the keyboard focus falls back to the page body. A
 * keyboard or screen reader user then starts again from the top of the
 * document without knowing where they are.
 *
 * `focusPageHeading` moves the focus to the page heading (`main h1`, which
 * has `tabindex="-1"`, so it is a focus target and not a Tab stop) only while
 * nothing holds the focus. An opener that still exists got the focus back
 * from the SDK, and a field or button that the user focused keeps it.
 */
export function focusPageHeading(): void {
  if (isHoldingFocus(document.activeElement)) return;
  // The heading is a landmark for the keyboard position, not a scroll target.
  document
    .querySelector<HTMLElement>("main h1")
    ?.focus({ preventScroll: true });
}

/**
 * Whether `active` is something the user is working with. Nothing is, when
 * the page body holds the focus, and neither is an element inside a dialog
 * that has finished closing: the UI SDK removes `data-open` from a dialog
 * when it closes, and a browser that has not yet moved the focus out of the
 * hidden dialog (happy-dom never does) still reports its button as active.
 */
function isHoldingFocus(active: Element | null): boolean {
  if (active === null || active === document.body) return false;
  const popup = active.closest('[role="dialog"], [role="alertdialog"]');
  return popup === null || popup.hasAttribute("data-open");
}

/** Whether a navigation still waits for its page heading to render. */
let headingFocusPending = false;

/**
 * Moves the focus to the heading of the page that an in-console navigation
 * opened, when nothing holds the focus. A page that renders its heading only
 * after its data arrived (for example a new organization's pages) is focused
 * when its heading mounts, through `focusPendingPageHeading`.
 */
export function focusPageHeadingAfterNavigation(): void {
  const heading = document.querySelector<HTMLElement>("main h1");
  // Wait only while the page has no heading; a page that has one either gets
  // the focus now or keeps what holds it.
  headingFocusPending = heading === null;
  focusNavigatedPageHeading(heading);
}

/** Called when a page heading mounts; completes a pending navigation focus. */
export function focusPendingPageHeading(): void {
  if (!headingFocusPending) return;
  headingFocusPending = false;
  focusNavigatedPageHeading(document.querySelector<HTMLElement>("main h1"));
}

/** Reveals and focuses a heading reached by navigation, if nothing else holds focus. */
function focusNavigatedPageHeading(heading: HTMLElement | null): void {
  if (heading && !isHoldingFocus(document.activeElement)) {
    // Page navigation resets scroll. Focus below prevents another scroll, so
    // reveal the target here in either direction before moving focus.
    heading.scrollIntoView({ block: "nearest" });
  }
  focusPageHeading();
}

/**
 * Brings the section that an in-console link names into view and moves the
 * focus to its heading, which needs `tabindex="-1"`. Call it right after the
 * navigation: the page that it opened has rendered and run its own focus
 * fallbacks by the next frame. The link can also name the section that is
 * already shown, so this does not depend on a change of the address.
 */
export function revealSection(headingId: string): void {
  requestAnimationFrame(() => {
    const heading = document.getElementById(headingId);
    // The scroll padding of the document keeps the heading below the top bar.
    heading?.scrollIntoView({ block: "start" });
    heading?.focus({ preventScroll: true });
  });
}

/**
 * The `onOpenChangeComplete` handler of the dialogs: when a dialog has
 * finished closing, fall back to the page heading if nothing holds the focus.
 */
export function focusPageHeadingAfterClose(open: boolean): void {
  if (!open) focusPageHeading();
}

/**
 * The opener of a confirmed action while the console waits for a list refresh
 * to remove it, as `useOpenerRemovalFocus` tracks it.
 */
interface WatchedOpener {
  opener: Element;
  /** Whether the dialog has finished closing. */
  closed: boolean;
}

/** What a page calls to keep the keyboard position after a removed opener. */
export interface OpenerRemovalFocus {
  /**
   * Watches `opener` after a confirmed action. Call it while the dialog that
   * the opener opened is still the current opening.
   */
  watch(opener: Element | null): void;
  /**
   * Reports that the dialog finished closing. An opener that was already
   * removed was handled by `focusPageHeadingAfterClose`, so the watch ends.
   */
  closed(): void;
}

/**
 * Focus fallback for an opener that a list refresh removes after its dialog
 * closed. The refresh of a confirmed deletion can finish after the dialog
 * exit: the UI SDK then returns the focus to the opener, and the later
 * refresh removes the opener and drops the focus to the page body, where no
 * `onOpenChangeComplete` runs again.
 *
 * The page calls `watch` when the action succeeds and `closed` when the dialog
 * has finished closing. When a later commit finds the opener disconnected,
 * the focus moves once to the page heading, through `focusPageHeading`, so an
 * element or dialog that holds the focus keeps it. The watch ends when the
 * focus moves to another element, when `resetKey` changes and when the page
 * unmounts, so a response that arrives after the user moved on moves nothing.
 * A removal before the dialog finished closing is left to
 * `focusPageHeadingAfterClose`.
 */
export function useOpenerRemovalFocus(resetKey: unknown): OpenerRemovalFocus {
  const watched = useRef<WatchedOpener | null>(null);
  useEffect(() => {
    const onFocusIn = (event: FocusEvent) => {
      const current = watched.current;
      if (current?.closed && event.target !== current.opener) {
        watched.current = null;
      }
    };
    document.addEventListener("focusin", onFocusIn);
    return () => {
      document.removeEventListener("focusin", onFocusIn);
      watched.current = null;
    };
  }, [resetKey]);
  // Runs after every commit: the refresh that removes the opener commits
  // before the browser paints, and the check is a single comparison.
  useLayoutEffect(() => {
    const current = watched.current;
    if (!current?.closed || current.opener.isConnected) return;
    watched.current = null;
    focusPageHeading();
  });
  const api = useRef<OpenerRemovalFocus>({
    watch(opener) {
      watched.current = opener ? { opener, closed: false } : null;
    },
    closed() {
      const current = watched.current;
      if (!current) return;
      if (current.opener.isConnected) current.closed = true;
      else watched.current = null;
    },
  });
  return api.current;
}

/**
 * A ref callback for the mutually exclusive action buttons that a control
 * swaps as its state changes (Pause and Resume on the sandbox detail page).
 * A click focuses a button, so removing the focused action lets the keyboard
 * focus fall back to the page body and the user loses their position.
 *
 * When the action holds the focus as it leaves, the focus moves after the
 * commit to the action that replaced it, or to the page heading when the
 * control has no action left. A focus on another element stays. Keep the
 * returned callback stable: React detaches and attaches a changed callback
 * on every render.
 */
export function useReplacedActionFocus(): (action: HTMLElement | null) => void {
  const mounted = useRef<HTMLElement | null>(null);
  const callback = useRef((action: HTMLElement | null) => {
    if (action === null) return;
    mounted.current = action;
    return () => {
      if (mounted.current === action) mounted.current = null;
      // Ref cleanup runs before React removes the element.
      if (document.activeElement !== action) return;
      // Choose the target after the commit, which mounts the replacement.
      queueMicrotask(() => {
        const active = document.activeElement;
        if (active !== null && active.isConnected && isHoldingFocus(active)) {
          return;
        }
        const next = mounted.current;
        if (next !== null && next.isConnected) next.focus();
        else focusPageHeading();
      });
    };
  });
  return callback.current;
}

/**
 * A ref callback for a row action that the row removes once its request
 * succeeds (Export on Snapshots). Such an inline update opens no dialog and
 * navigates nowhere, so nothing restores the focus. When the action holds the
 * focus as it leaves the row, the focus moves to the row's element that has
 * `data-row-focus`, or to its first link. A focus on any other element stays.
 * Keep it a module-level function: a new identity on each render would detach
 * and attach it again.
 */
export function keepRowFocus(action: HTMLElement | null) {
  if (!action) return;
  const row = action.closest("li");
  return () => {
    // Ref cleanup runs before React removes the element.
    if (document.activeElement !== action) return;
    // Choose the target after the commit, which can remove several actions.
    queueMicrotask(() => {
      if (!row?.isConnected || isHoldingFocus(document.activeElement)) return;
      (
        row.querySelector<HTMLElement>("[data-row-focus]") ??
        row.querySelector<HTMLElement>("a[href]")
      )?.focus();
    });
  };
}

/**
 * A ref callback for a snapshot row that can disappear during a refresh.
 * The export response can move focus within the row before the list refresh
 * removes it. Check which row holds focus before React removes its children.
 */
export function focusHeadingAfterRowRemoval(row: HTMLLIElement | null) {
  if (!row) return;
  return () => {
    if (!row.contains(document.activeElement)) return;
    queueMicrotask(() => {
      if (!row.isConnected) focusPageHeading();
    });
  };
}

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

/** Elements in `root` that a Tab press can reach, in DOM order. */
function tabbableElements(root: ParentNode): HTMLElement[] {
  return Array.from(
    root.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

interface PendingPageLoad {
  /** Number of loaded rows when the request started. */
  rows: number;
  /** The rows list when the request started. */
  list: HTMLElement | null;
  /** The last tabbable control of the rows loaded before the request. */
  anchor: HTMLElement | null;
  /** Whether focus was in the rows or their pagination when the request started. */
  focusOwned: boolean;
}

/** What Show more calls to keep the keyboard position across a page load. */
export interface ShowMoreFocus {
  /** Records the keyboard position before requesting another page. */
  start(): void;
  /**
   * Reports that the request settled, so the focus effect runs even when the
   * response changed none of its other dependencies.
   */
  finish(): void;
}

/**
 * Focus retention for a **Show more** control. While the continuation runs,
 * the control stays focusable so a browser does not drop the focus to the page
 * body. When the page arrives and the user's focus was in the list or its
 * pagination, the focus moves to the last tabbable control of the previously
 * loaded rows, so the next Tab reaches the first newly loaded row. A failed
 * continuation moves the focus to **Try again**, and a focus that the user
 * moved outside the list stays there.
 */
export function useShowMoreFocus({
  listRef,
  wrapperRef,
  rows,
  loading,
  failed,
}: {
  listRef: RefObject<HTMLElement | null>;
  wrapperRef: RefObject<HTMLElement | null>;
  rows: number;
  loading: boolean;
  failed: boolean;
}): ShowMoreFocus {
  const pendingLoad = useRef<PendingPageLoad | null>(null);
  const [settled, setSettled] = useState(0);

  useLayoutEffect(() => {
    const pending = pendingLoad.current;
    if (pending === null || loading) return;
    pendingLoad.current = null;
    if (!pending.focusOwned) return;
    const active = document.activeElement;
    const wrapper = wrapperRef.current;
    const focusStillInList =
      active === null ||
      active === document.body ||
      (wrapper?.contains(active) ?? false) ||
      (pending.list?.contains(active) ?? false);
    if (!focusStillInList) return;
    if (failed) {
      const retry = wrapper ? tabbableElements(wrapper)[0] : undefined;
      retry?.focus();
      return;
    }
    if (rows > pending.rows) {
      const anchor = pending.anchor;
      if (anchor?.isConnected && anchor.tabIndex >= 0) {
        anchor.focus();
        return;
      }
    }
    const fallback =
      (wrapper ? tabbableElements(wrapper)[0] : undefined) ??
      (pending.list?.isConnected
        ? tabbableElements(pending.list).at(-1)
        : undefined);
    if (fallback !== undefined) fallback.focus();
    else focusPageHeading();
  }, [failed, listRef, loading, rows, settled, wrapperRef]);

  return {
    start() {
      const listElement = listRef.current;
      const wrapper = wrapperRef.current;
      const active = document.activeElement;
      const focusOwned =
        active !== null &&
        active !== document.body &&
        ((wrapper?.contains(active) ?? false) ||
          (listElement?.contains(active) ?? false));
      const focusable = listElement ? tabbableElements(listElement) : [];
      pendingLoad.current = {
        rows,
        list: listElement,
        anchor: focusable.at(-1) ?? null,
        focusOwned,
      };
    },
    finish() {
      setSettled((count) => count + 1);
    },
  };
}
