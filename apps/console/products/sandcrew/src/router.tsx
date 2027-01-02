// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  type MouseEvent,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useAppShellNav } from "delino-ui/app-shell";
import { isOpenChatMessage, OPEN_CHAT_PROTOCOL } from "./push-click.ts";

/** Stable route IDs of the console contract. */
export enum RouteId {
  OrganizationPick = "ORGANIZATION_PICK",
  SessionList = "SESSION_LIST",
  SessionNew = "SESSION_NEW",
  SessionChat = "SESSION_CHAT",
  SettingsUser = "SETTINGS_USER",
  SettingsOrg = "SETTINGS_ORG",
  SignInCallback = "SIGN_IN_CALLBACK",
  NotFound = "NOT_FOUND",
}

/** Routes below `/orgs/:organizationId/`. */
export type OrgRouteId =
  | RouteId.SessionList
  | RouteId.SessionNew
  | RouteId.SettingsUser
  | RouteId.SettingsOrg;

export type Route =
  | { id: RouteId.OrganizationPick }
  | { id: RouteId.SignInCallback }
  | { id: RouteId.NotFound }
  | { id: OrgRouteId; organizationId: string }
  | { id: RouteId.SessionChat; organizationId: string; sessionId: string };

/** Parses a path into a route. */
export function parseRoute(pathname: string): Route {
  let parts: string[];
  try {
    parts = pathname
      .split("/")
      .filter((p) => p !== "")
      .map(decodeURIComponent);
  } catch {
    // decodeURIComponent throws URIError on malformed percent escapes; treat
    // such a path as an unknown route instead of crashing the app.
    return { id: RouteId.NotFound };
  }
  if (parts.length === 0) return { id: RouteId.OrganizationPick };
  if (parts.length === 1 && parts[0] === "callback")
    return { id: RouteId.SignInCallback };
  const [orgs, organizationId, section, item, extra] = parts;
  if (
    orgs !== "orgs" ||
    organizationId === undefined ||
    organizationId === "" ||
    extra !== undefined
  ) {
    return { id: RouteId.NotFound };
  }
  if (section === "sessions") {
    if (item === undefined) return { id: RouteId.SessionList, organizationId };
    if (item === "new") return { id: RouteId.SessionNew, organizationId };
    return { id: RouteId.SessionChat, organizationId, sessionId: item };
  }
  if (section === "settings") {
    if (item === undefined) return { id: RouteId.SettingsUser, organizationId };
    if (item === "organization")
      return { id: RouteId.SettingsOrg, organizationId };
  }
  return { id: RouteId.NotFound };
}

/** Builds the path of a route. */
export function routePath(route: Route): string {
  const e = encodeURIComponent;
  switch (route.id) {
    case RouteId.OrganizationPick:
    case RouteId.NotFound:
      return "/";
    case RouteId.SignInCallback:
      return "/callback";
    case RouteId.SessionList:
      return `/orgs/${e(route.organizationId)}/sessions`;
    case RouteId.SessionNew:
      return `/orgs/${e(route.organizationId)}/sessions/new`;
    case RouteId.SessionChat:
      return `/orgs/${e(route.organizationId)}/sessions/${e(route.sessionId)}`;
    case RouteId.SettingsUser:
      return `/orgs/${e(route.organizationId)}/settings`;
    case RouteId.SettingsOrg:
      return `/orgs/${e(route.organizationId)}/settings/organization`;
  }
}

/** The path of an organization route. */
export function orgPath(id: OrgRouteId, organizationId: string): string {
  return routePath({ id, organizationId });
}

/** The path of a session's chat view. */
export function sessionPath(organizationId: string, sessionId: string): string {
  return routePath({ id: RouteId.SessionChat, organizationId, sessionId });
}

export type Mount = { organizationPath: string; organizationId: string };

export function mountedPath(path: string, mount?: Mount) {
  if (!mount) return path;
  const prefix = `${mount.organizationPath}/sandcrew`;
  const original = `/orgs/${mount.organizationId}/`;
  if (path.startsWith(original))
    return `${prefix}/${path.slice(original.length)}`;
  if (path.startsWith(`${prefix}/`) || path === prefix) return path;
  const { search, hash } = new URL(path, "http://console.invalid");
  return `${mount.organizationPath}/${search}${hash}`;
}

export function mountedRoute(path: string, mount?: Mount): Route {
  if (!mount) return parseRoute(path);
  const prefix = `${mount.organizationPath}/sandcrew`;
  if (path === prefix || path === `${prefix}/`)
    return { id: RouteId.SessionList, organizationId: mount.organizationId };
  if (!path.startsWith(`${prefix}/`)) return { id: RouteId.NotFound };
  return parseRoute(
    `/orgs/${mount.organizationId}${path.slice(prefix.length)}`,
  );
}

interface RouterValue {
  mount?: Mount;
  route: Route;
  search: string;
  navigate: (
    path: string,
    options?: { replace?: boolean; scroll?: boolean },
  ) => void;
  isCurrentVisit: () => boolean;
  /**
   * The current visit when browser Back or Forward opened it, and undefined
   * when an in-console navigation did. The identity changes with each visit.
   */
  restoredVisit?: object;
}

const RouterContext = createContext<RouterValue | undefined>(undefined);

/**
 * A small history-API router. The console has a fixed set of routes, so a
 * routing library is not needed.
 */
export function RouterProvider({
  children,
  mount,
}: {
  children: ReactNode;
  mount?: Mount;
}) {
  const [visit, setVisit] = useState(() => ({
    pathname: window.location.pathname,
    restored: false,
  }));
  const [search, setSearch] = useState(() => window.location.search);
  const closeNavigation = useAppShellNav()?.setOpen;
  const currentVisit = useRef(visit);
  const updateVisit = useCallback((pathname: string, restored = false) => {
    // A restored visit is a new visit even when only its query changed, such
    // as Back between two categories of the settings page.
    if (pathname === currentVisit.current.pathname && !restored) return;
    const nextVisit = { pathname, restored };
    currentVisit.current = nextVisit;
    setVisit(nextVisit);
  }, []);
  useEffect(() => {
    const onPop = () => {
      updateVisit(window.location.pathname, true);
      setSearch(window.location.search);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [updateVisit]);
  const navigate = useCallback(
    (path: string, options: { replace?: boolean; scroll?: boolean } = {}) => {
      const url = new URL(mountedPath(path, mount), window.location.origin);
      const target = url.pathname + url.search + url.hash;
      // Opening the URL that is already shown adds no history entry, so Back
      // still leaves for the preceding distinct page.
      const showsTarget =
        target ===
        window.location.pathname +
          window.location.search +
          window.location.hash;
      if (options.replace || showsTarget) {
        window.history.replaceState(null, "", target);
      } else {
        window.history.pushState(null, "", target);
      }
      if (mount && url.pathname === `${mount.organizationPath}/`) {
        window.dispatchEvent(new PopStateEvent("popstate"));
      } else {
        updateVisit(url.pathname);
        setSearch(url.search);
      }
      if (options.scroll !== false) window.scrollTo?.(0, 0);
    },
    [updateVisit, mount],
  );
  // A notification click asks this tab to open a chat in-app, because the
  // browser reports a tab by the URL it was loaded with, not where it is now.
  useEffect(() => {
    const container = navigator.serviceWorker;
    if (container === undefined) return;
    const onMessage = (event: MessageEvent) => {
      if (!isOpenChatMessage(event.data)) return;
      const port = event.ports[0];
      let target: URL;
      try {
        target = new URL(event.data.url, window.location.origin);
      } catch {
        return;
      }
      if (target.origin !== window.location.origin) return;
      const path = target.pathname + target.search + target.hash;
      // The worker sends the organization form of the chat path, but a mounted
      // console shows the mounted form, so compare what `navigate` would push.
      const targetRoute = parseRoute(target.pathname);
      const showsPath = () => {
        const currentUrl =
          window.location.pathname +
          window.location.search +
          window.location.hash;
        if (mountedPath(path, mount) === currentUrl) return true;
        // A trailing slash, query or fragment does not change which chat the
        // tab shows, so a click on that chat adds no history entry.
        if (targetRoute.id !== RouteId.SessionChat) return false;
        const shown = mountedRoute(window.location.pathname, mount);
        return (
          shown.id === RouteId.SessionChat &&
          shown.organizationId === targetRoute.organizationId &&
          shown.sessionId === targetRoute.sessionId
        );
      };
      if (port === undefined) return;
      // A tab that completes the sign-in callback holds a pending destination
      // in its recovery flow. Navigating it away would drop that destination,
      // so it declines and the worker offers the chat to another tab or
      // opens a new window.
      if (
        parseRoute(window.location.pathname).id === RouteId.SignInCallback ||
        (mount &&
          !target.pathname.startsWith(
            `/orgs/${mount.organizationId}/sessions/`,
          ))
      ) {
        port.postMessage({ ready: false });
        port.close();
        return;
      }
      // Answer ready without navigating. The worker commits only the tab that
      // it selects in time; a stale tab never gets the commit and stays put.
      // After the commit, this tab claims the click without navigating. The
      // worker answers a claim with `go` only while the claim is current, and
      // this tab navigates only then. This way a tab that navigated can never
      // look like a tab that closed, so the worker never opens a second
      // destination when the confirmation is late.
      port.onmessage = (commitEvent) => {
        const commit = commitEvent.data as {
          commit?: unknown;
          protocol?: unknown;
        } | null;
        if (commit?.commit !== true || commit.protocol !== OPEN_CHAT_PROTOCOL) {
          port.onmessage = null;
          port.close();
          return;
        }
        port.onmessage = (goEvent) => {
          if ((goEvent.data as { go?: unknown } | null)?.go !== true) return;
          port.onmessage = null;
          // A committed notification navigation opens the chat while the
          // compact navigation drawer can cover it and make the page inert.
          closeNavigation?.(false);
          if (!showsPath()) navigate(path);
          // Confirm the navigation. The worker has already stopped looking for
          // another destination; the confirmation only lets it release the
          // channel.
          port.postMessage({ committed: true });
          port.close();
        };
        port.postMessage({ claimed: true });
      };
      port.postMessage({ ready: true, protocol: OPEN_CHAT_PROTOCOL });
    };
    container.addEventListener("message", onMessage);
    return () => container.removeEventListener("message", onMessage);
  }, [navigate, mount, closeNavigation]);
  const route = useMemo(
    () => mountedRoute(visit.pathname, mount),
    [visit, mount],
  );
  const isCurrentVisit = useCallback(
    () =>
      currentVisit.current === visit &&
      window.location.pathname === visit.pathname,
    [visit],
  );
  const restoredVisit = visit.restored ? visit : undefined;
  const value = useMemo(
    () => ({
      route,
      mount,
      search,
      navigate,
      isCurrentVisit,
      restoredVisit,
    }),
    [route, search, navigate, isCurrentVisit, mount, restoredVisit],
  );
  return (
    <RouterContext.Provider value={value}>{children}</RouterContext.Provider>
  );
}

export function useRouter(): RouterValue {
  const value = useContext(RouterContext);
  if (value === undefined) {
    throw new Error("useRouter needs a RouterProvider");
  }
  return value;
}

/** An in-console link that navigates without a page load. */
export function Link({
  to,
  children,
  className,
  "aria-current": ariaCurrent,
  "aria-label": ariaLabel,
}: {
  to: string;
  children: ReactNode;
  className?: string;
  "aria-current"?: "page" | undefined;
  "aria-label"?: string;
}) {
  const { navigate, mount } = useRouter();
  const onClick = (event: MouseEvent<HTMLAnchorElement>) => {
    if (
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    event.preventDefault();
    navigate(to);
  };
  return (
    <a
      href={mountedPath(to, mount)}
      onClick={onClick}
      className={className}
      aria-current={ariaCurrent}
      aria-label={ariaLabel}
    >
      {children}
    </a>
  );
}
