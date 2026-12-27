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
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  window.addEventListener("hashchange", listener);
  return () => {
    listeners.delete(listener);
    window.removeEventListener("hashchange", listener);
  };
}

/** Decodes the segments of a fragment such as `#/sessions/ORG/ID`. */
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
  for (const listener of listeners) listener();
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
    // A form or control that already took focus inside main keeps it.
    if (active && main?.contains(active) && isVisible(active)) {
      return;
    }
    const item = [
      ...(main?.querySelectorAll<HTMLElement>("a.list-link") ?? []),
    ].find((link) => link.getAttribute("href") === left && isVisible(link));
    const title = [
      ...document.querySelectorAll<HTMLElement>(
        "[data-screen-title], .dui-page-title",
      ),
    ]
      .filter(isVisible)
      .at(-1);
    (item ?? title)?.focus();
  }, [hash]);
}
