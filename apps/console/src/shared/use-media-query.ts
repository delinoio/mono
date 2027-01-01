// SPDX-License-Identifier: Apache-2.0
import { useSyncExternalStore } from "react";

/** Whether `query` matches now. It is `false` where `matchMedia` is missing. */
export function matchesMedia(query: string): boolean {
  if (
    typeof window === "undefined" ||
    typeof window.matchMedia !== "function"
  ) {
    return false;
  }
  return window.matchMedia(query).matches;
}

/** Subscribes to a CSS media query and returns whether it currently matches. */
export function useMediaQuery(query: string): boolean {
  return useSyncExternalStore(
    (onStoreChange) => {
      if (
        typeof window === "undefined" ||
        typeof window.matchMedia !== "function"
      ) {
        return () => {};
      }
      const media = window.matchMedia(query);
      if (typeof media.addEventListener === "function") {
        media.addEventListener("change", onStoreChange);
        return () => media.removeEventListener("change", onStoreChange);
      }
      // Safari before 14 and other older webviews have only `addListener`.
      // Remove this branch when the Console supports none of them.
      media.addListener(onStoreChange);
      return () => media.removeListener(onStoreChange);
    },
    () => matchesMedia(query),
    () => false,
  );
}

/** Compact or coarse-pointer media query where autoFocus opens a soft keyboard. */
export const COARSE_OR_COMPACT_QUERY = "(max-width: 760px), (pointer: coarse)";

/**
 * Returns whether an input should auto-focus on mount. Disabled on compact
 * viewports and coarse pointers so opening a session does not cover the page
 * with a mobile soft keyboard.
 */
export function shouldAutoFocus(): boolean {
  return !matchesMedia(COARSE_OR_COMPACT_QUERY);
}
