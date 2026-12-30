// SPDX-License-Identifier: Apache-2.0
import type { MouseEvent } from "react";

// Only the directory can link back to / when no organization resolved.
// Handoffs such as /github/setup must discard their in-memory parameters.
export function navigateConsole(path: string) {
  const { pathname, search, hash } = window.location;
  const base = path.match(/^\/orgs\/[^/]+\//)?.[0];
  const sameOrganization =
    base && (pathname === "/" || (pathname + "/").startsWith(base));
  const returnHome = path === "/" && pathname !== "/github/setup";
  if (!sameOrganization && !returnHome) {
    window.location.assign(path);
    return;
  }
  if (pathname + search + hash === path) return;
  window.history.pushState(null, "", path);
  // pushState does not notify the mounted product router or the mobile drawer.
  window.dispatchEvent(new PopStateEvent("popstate"));
  window.scrollTo(0, 0);
}

export function followConsoleLink(event: MouseEvent<HTMLAnchorElement>) {
  const link = event.currentTarget;
  if (
    event.defaultPrevented ||
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    link.target ||
    link.hasAttribute("download") ||
    link.origin !== window.location.origin
  )
    return;
  event.preventDefault();
  navigateConsole(link.pathname + link.search + link.hash);
}
