// SPDX-License-Identifier: Apache-2.0
import {
  type AnchorHTMLAttributes,
  useEffect,
  useRef,
  useSyncExternalStore,
} from "react";

/**
 * Routes are in the URL fragment. The webviews serve the app from different
 * origins and without a fallback for unknown paths. The history of the webview
 * also makes the back button of Android work.
 */
function subscribe(listener: () => void) {
  window.addEventListener("hashchange", listener);
  return () => window.removeEventListener("hashchange", listener);
}

/** Decodes the segments of a fragment such as `#/c/ID/issues`. */
export function parseRoute(hash: string): string[] {
  return hash
    .replace(/^#?\/?/, "")
    .split("/")
    .filter((segment) => segment !== "")
    .map((segment) => {
      try {
        return decodeURIComponent(segment);
      } catch {
        return segment;
      }
    });
}

/** Encodes the segments, because IDs of a service can contain a slash. */
export function hrefOf(...segments: string[]): string {
  return `#/${segments.map(encodeURIComponent).join("/")}`;
}

export function navigate(href: string, options?: { replace?: boolean }) {
  if (options?.replace) window.location.replace(href);
  else window.location.hash = href;
}

export function useHash(): string {
  return useSyncExternalStore(subscribe, () => window.location.hash);
}

export function Link({
  to,
  ...props
}: Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & { to: string }) {
  return <a href={to} {...props} />;
}

/** Whether the layout shows the element. */
function isVisible(element: Element): boolean {
  return element.checkVisibility?.() ?? true;
}

/**
 * Moves the focus after a navigation, so that a screen reader and the keyboard
 * continue there: to the item that the user leaves, or to the title of the new
 * screen. The first screen keeps the focus of the page.
 */
export function useScreenFocus(hash: string) {
  const previous = useRef(hash);
  useEffect(() => {
    const left = previous.current;
    if (left === hash) return;
    previous.current = hash;
    const main = document.querySelector("main");
    const active = document.activeElement;
    // A list next to its item keeps the focus, and so does a form that takes
    // it.
    if (
      active &&
      main?.contains(active) &&
      isVisible(active) &&
      !active.matches(".detail-pane")
    ) {
      return;
    }
    // Not the link back, which also names the screen that the user leaves.
    const item = [
      ...(main?.querySelectorAll<HTMLElement>("a:is(.row, .tool)") ?? []),
    ].find((link) => link.getAttribute("href") === left && isVisible(link));
    const title = [
      ...document.querySelectorAll<HTMLElement>("[data-screen-title]"),
    ]
      .filter(isVisible)
      .at(-1);
    (item ?? title)?.focus();
  }, [hash]);
}
