// SPDX-License-Identifier: Apache-2.0
import { useSyncExternalStore } from "react";

/** Viewport query matching the mobile layout breakpoint in `index.css`. */
export const MOBILE_TABLE_QUERY = "(max-width: 760px)";

/**
 * Whether `mediaQuery` matches the current viewport. Returns `false` when
 * `matchMedia` is unavailable (for example, server rendering or unit tests).
 */
export function useMediaQuery(mediaQuery: string): boolean {
  return useSyncExternalStore(
    (notify) => {
      if (
        typeof window === "undefined" ||
        typeof window.matchMedia !== "function"
      ) {
        return () => {};
      }
      const query = window.matchMedia(mediaQuery);
      query.addEventListener("change", notify);
      return () => query.removeEventListener("change", notify);
    },
    () =>
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia(mediaQuery).matches,
    () => false,
  );
}

/** Whether wide data tables should render as stacked mobile cards. */
export function useMobileTableLayout(): boolean {
  return useMediaQuery(MOBILE_TABLE_QUERY);
}
