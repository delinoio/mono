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
import {
  focusPageHeadingAfterNavigation,
  revealSection,
} from "./components/focus.ts";

/** Stable route IDs of the console contract. */
export enum RouteId {
  Organizations = "organizations",
  Invitation = "invitation",
  Callback = "callback",
  Sandboxes = "sandboxes",
  Sandbox = "sandbox",
  Devices = "devices",
  Device = "device",
  Members = "members",
  Enrollment = "enroll",
  EnrollmentTokens = "enrollment-tokens",
  ApiKeys = "api-keys",
  Snapshots = "snapshots",
  Settings = "settings",
  NotFound = "not-found",
}

export type Route =
  | { id: RouteId.Organizations }
  | { id: RouteId.Invitation }
  | { id: RouteId.Callback }
  | { id: RouteId.NotFound }
  | {
      id:
        | RouteId.Sandboxes
        | RouteId.Devices
        | RouteId.Members
        | RouteId.EnrollmentTokens
        | RouteId.ApiKeys
        | RouteId.Snapshots
        | RouteId.Settings;
      organizationId: string;
    }
  | { id: RouteId.Sandbox; organizationId: string; sandboxId: string }
  | { id: RouteId.Enrollment; organizationId: string; linkCode?: string }
  | { id: RouteId.Device; organizationId: string; deviceId: string };

/**
 * Whether a route belongs to the invitation flow: the invitation page and the
 * sign-in callback that returns to it. The console keeps a pending invitation
 * secret only while the user stays on these routes.
 */
export function isInvitationFlowRoute(route: Route): boolean {
  return route.id === RouteId.Invitation || route.id === RouteId.Callback;
}

// A Map keeps inherited Object.prototype names such as "constructor" or
// "__proto__" from resolving as sections.
const ORG_SECTIONS: ReadonlyMap<string, RouteId> = new Map<string, RouteId>([
  ["sandboxes", RouteId.Sandboxes],
  ["devices", RouteId.Devices],
  ["members", RouteId.Members],
  ["enrollment-tokens", RouteId.EnrollmentTokens],
  ["api-keys", RouteId.ApiKeys],
  ["snapshots", RouteId.Snapshots],
  ["settings", RouteId.Settings],
]);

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
  if (parts.length === 0) return { id: RouteId.Organizations };
  if (
    parts.length === 2 &&
    parts[0] === "invitations" &&
    parts[1] === "accept"
  ) {
    return { id: RouteId.Invitation };
  }
  if (parts.length === 1 && parts[0] === "callback")
    return { id: RouteId.Callback };
  if (parts[0] === "orgs" && parts.length >= 3) {
    const organizationId = parts[1]!;
    if (parts[2] === "enroll") {
      if (parts.length === 3) return { id: RouteId.Enrollment, organizationId };
      if (parts.length === 4 && /^[A-Z2-7]{26,64}$/.test(parts[3]!))
        return { id: RouteId.Enrollment, organizationId, linkCode: parts[3]! };
      return { id: RouteId.NotFound };
    }
    const section = ORG_SECTIONS.get(parts[2]!);
    if (section === undefined) return { id: RouteId.NotFound };
    if (parts.length === 3) {
      return { id: section, organizationId } as Route;
    }
    if (parts.length === 4 && section === RouteId.Sandboxes) {
      return { id: RouteId.Sandbox, organizationId, sandboxId: parts[3]! };
    }
    if (parts.length === 4 && section === RouteId.Devices) {
      return { id: RouteId.Device, organizationId, deviceId: parts[3]! };
    }
  }
  return { id: RouteId.NotFound };
}

/** Builds the path of a route. */
export function routePath(route: Route): string {
  const e = encodeURIComponent;
  switch (route.id) {
    case RouteId.Organizations:
    case RouteId.NotFound:
      return "/";
    case RouteId.Invitation:
      return "/invitations/accept";
    case RouteId.Callback:
      return "/callback";
    case RouteId.Sandbox:
      return `/orgs/${e(route.organizationId)}/sandboxes/${e(route.sandboxId)}`;
    case RouteId.Enrollment:
      return (
        `/orgs/${e(route.organizationId)}/enroll` +
        (route.linkCode ? "/" + e(route.linkCode) : "")
      );
    case RouteId.Device:
      return `/orgs/${e(route.organizationId)}/devices/${e(route.deviceId)}`;
    default:
      return `/orgs/${e(route.organizationId)}/${route.id}`;
  }
}

export type Mount = { organizationPath: string; organizationId: string };

export function mountedPath(path: string, mount?: Mount) {
  if (!mount) return path;
  const prefix = `${mount.organizationPath}/ownsand`;
  const original = `/orgs/${mount.organizationId}`;
  if (
    path === original ||
    path.startsWith(original + "/") ||
    path.startsWith(original + "?")
  )
    return prefix + path.slice(original.length);
  if (path === prefix || path.startsWith(prefix + "/")) return path;
  return `${mount.organizationPath}/`;
}

export function mountedRoute(path: string, mount?: Mount): Route {
  if (!mount) return parseRoute(path);
  const prefix = `${mount.organizationPath}/ownsand`;
  if (path === prefix || path === prefix + "/")
    return { id: RouteId.Sandboxes, organizationId: mount.organizationId };
  if (!path.startsWith(prefix + "/")) return { id: RouteId.NotFound };
  const route = parseRoute(
    `/orgs/${mount.organizationId}${path.slice(prefix.length)}`,
  );
  return route.id === RouteId.Members ? { id: RouteId.NotFound } : route;
}

interface RouterValue {
  mount?: Mount;
  route: Route;
  search: string;
  visitId: number;
  isCurrentVisit: () => boolean;
  navigate: (path: string, options?: { replace?: boolean }) => void;
}

const RouterContext = createContext<RouterValue | undefined>(undefined);

/** Listeners that run before every in-console navigation. */
type NavigationListener = (from: Route, to: Route) => void;

/**
 * A small history-API router. The console has a fixed set of routes, so a
 * routing library is not needed.
 */
export function RouterProvider({
  children,
  onNavigate,
  mount,
}: {
  mount?: Mount;
  children: ReactNode;
  onNavigate?: NavigationListener;
}) {
  const [visit, setVisit] = useState(() => ({
    pathname: window.location.pathname,
    route: mountedRoute(window.location.pathname, mount),
    id: 0,
  }));
  const [search, setSearch] = useState(() => window.location.search);
  // Navigation can leave and return before React commits either update.
  const activeVisit = useRef(visit);
  const updateVisit = useCallback(
    (pathname: string, nextSearch: string, route: Route) => {
      setSearch(nextSearch);
      // Query-only and fragment-only history changes belong to the current
      // route visit, so visitId and isCurrentVisit stay stable.
      if (pathname === activeVisit.current.pathname) return;
      const next = { pathname, route, id: activeVisit.current.id + 1 };
      activeVisit.current = next;
      setVisit(next);
    },
    [],
  );
  const { pathname } = visit;
  // The popstate effect below runs once, so it reads the latest listener from
  // a ref instead of capturing a stale one.
  const onNavigateRef = useRef(onNavigate);
  useEffect(() => {
    onNavigateRef.current = onNavigate;
  }, [onNavigate]);
  useEffect(() => {
    // Back and Forward do not go through `navigate()`, so they run the
    // navigation listeners here.
    const onPop = () => {
      const pathname = window.location.pathname;
      const nextSearch = window.location.search;
      const to = mountedRoute(pathname, mount);
      onNavigateRef.current?.(activeVisit.current.route, to);
      updateVisit(pathname, nextSearch, to);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [updateVisit, mount]);
  const navigate = useCallback(
    (path: string, options: { replace?: boolean } = {}) => {
      const from = mountedRoute(window.location.pathname, mount);
      const url = new URL(mountedPath(path, mount), window.location.origin);
      const catalog = mount && url.pathname === `${mount.organizationPath}/`;
      const to = mountedRoute(url.pathname, mount);
      if (!catalog) onNavigate?.(from, to);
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
      const samePathname = url.pathname === activeVisit.current.pathname;
      // The shell owns the catalog. Its popstate also runs our listener.
      if (catalog) window.dispatchEvent(new PopStateEvent("popstate"));
      else updateVisit(url.pathname, url.search, to);
      if (!samePathname || !options.replace) {
        window.scrollTo?.(0, 0);
      }
    },
    [onNavigate, updateVisit, mount],
  );
  // After an in-console navigation, a keyboard user whose focus was in the
  // page that went away (a removed dialog opener, a deleted organization)
  // would start at the top of the document. The first render and a
  // navigation that kept the focus on an element are left alone.
  const shownPathname = useRef(pathname);
  useEffect(() => {
    if (shownPathname.current === pathname) return;
    shownPathname.current = pathname;
    focusPageHeadingAfterNavigation();
  }, [pathname]);
  const isCurrentVisit = useCallback(
    () =>
      activeVisit.current === visit &&
      window.location.pathname === visit.pathname,
    [visit],
  );
  const value = useMemo(
    () => ({
      route: visit.route,
      search,
      mount,
      visitId: visit.id,
      isCurrentVisit,
      navigate,
    }),
    [visit, search, isCurrentVisit, navigate, mount],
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
  revealId,
}: {
  to: string;
  children: ReactNode;
  className?: string;
  "aria-current"?: "page" | undefined;
  "aria-label"?: string;
  /** The heading of the section that the link opens, to bring into view. */
  revealId?: string;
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
    if (revealId !== undefined) revealSection(revealId);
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
