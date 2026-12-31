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
