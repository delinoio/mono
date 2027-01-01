// SPDX-License-Identifier: Apache-2.0
import { useRef, useSyncExternalStore } from "react";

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

/**
 * Subscribes to a CSS media query and returns whether it currently matches.
 * `onMediaChange` runs before the returned value updates, so a caller can read
 * the DOM that the query change replaces, for example the active control.
 */
export function useMediaQuery(
  query: string,
  onMediaChange?: () => void,
): boolean {
  const onMediaChangeRef = useRef(onMediaChange);
  onMediaChangeRef.current = onMediaChange;
  return useSyncExternalStore(
    (onStoreChange) => {
      if (
        typeof window === "undefined" ||
        typeof window.matchMedia !== "function"
      ) {
        return () => {};
      }
      const media = window.matchMedia(query);
      const handleChange = () => {
        onMediaChangeRef.current?.();
        onStoreChange();
      };
      if (typeof media.addEventListener === "function") {
        media.addEventListener("change", handleChange);
        return () => media.removeEventListener("change", handleChange);
      }
      // Safari before 14 and other older webviews have only `addListener`.
      // Remove this branch when the Console supports none of them.
      media.addListener(handleChange);
      return () => media.removeListener(handleChange);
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
