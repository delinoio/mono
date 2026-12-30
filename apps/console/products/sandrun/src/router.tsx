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

/** Stable route IDs of the console contract. */
export enum RouteId {
  Organizations = "organizations",
  Invitation = "invitation",
  Callback = "callback",
  GitHubSetup = "github-setup",
  Overview = "overview",
  Requests = "requests",
  Runners = "runners",
  Profiles = "profiles",
  Integrations = "integrations",
  Members = "members",
  DevSessions = "dev-sessions",
  ApiKeys = "api-keys",
  Audit = "audit",
  Settings = "settings",
  NotFound = "not-found",
}

/** Routes below `/orgs/:organizationId/<section>`. */
export type OrgSectionId =
  | RouteId.Requests
  | RouteId.Runners
  | RouteId.Profiles
  | RouteId.Integrations
  | RouteId.Members
  | RouteId.DevSessions
  | RouteId.ApiKeys
  | RouteId.Audit
  | RouteId.Settings;

export type OrgRouteId = RouteId.Overview | OrgSectionId;

export type Route =
  | { id: RouteId.Organizations }
  | { id: RouteId.Invitation }
  | { id: RouteId.Callback }
  | { id: RouteId.GitHubSetup }
  | { id: RouteId.NotFound }
  | { id: OrgRouteId; organizationId: string };

// A Map keeps inherited Object.prototype names such as "constructor" or
// "__proto__" from resolving as sections.
const ORG_SECTIONS: ReadonlyMap<string, OrgSectionId> = new Map<
  string,
  OrgSectionId
>([
  ["requests", RouteId.Requests],
  ["runners", RouteId.Runners],
  ["profiles", RouteId.Profiles],
  ["integrations", RouteId.Integrations],
  ["members", RouteId.Members],
  ["dev-sessions", RouteId.DevSessions],
  ["api-keys", RouteId.ApiKeys],
  ["audit", RouteId.Audit],
  ["settings", RouteId.Settings],
]);

/** Parses a path into a route. */
export function parseRoute(pathname: string): Route {
  const segments = pathname.split("/");
  let parts: string[];
  try {
    parts = segments.filter((p) => p !== "").map(decodeURIComponent);
  } catch {
    // decodeURIComponent throws URIError on malformed percent escapes; treat
    // such a path as an unknown route instead of crashing the app.
    return { id: RouteId.NotFound };
  }
  if (parts.length === 0) return { id: RouteId.Organizations };
  if (parts.length === 2 && parts[0] === "invitations" && parts[1] === "accept")
    return { id: RouteId.Invitation };
  if (parts.length === 2 && parts[0] === "github" && parts[1] === "setup")
    return { id: RouteId.GitHubSetup };
  if (parts.length === 1 && parts[0] === "callback")
    return { id: RouteId.Callback };
  // `parts` has no empty segments, so read the ID position from `segments`.
  // Otherwise `/orgs//requests` takes the section name as the organization ID.
  const idPosition = segments.findIndex((p) => p !== "") + 1;
  if (
    parts[0] === "orgs" &&
    parts[1] !== undefined &&
    segments[idPosition] !== ""
  ) {
    const organizationId = parts[1];
    if (parts.length === 2) return { id: RouteId.Overview, organizationId };
    if (parts.length === 3) {
      const section = ORG_SECTIONS.get(parts[2]!);
      if (section !== undefined) return { id: section, organizationId };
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
    case RouteId.GitHubSetup:
      return "/github/setup";
    case RouteId.Overview:
      return `/orgs/${e(route.organizationId)}`;
    default:
      return `/orgs/${e(route.organizationId)}/${route.id}`;
  }
}

/** The path of an organization route. */
export function orgPath(id: OrgRouteId, organizationId: string): string {
  return routePath({ id, organizationId });
}

export type Mount = { organizationPath: string; organizationId: string };

function isConsolePath(path: string, mount: Mount) {
  return (
    path === `${mount.organizationPath}/` ||
    path === `${mount.organizationPath}/ownsand/devices`
  );
}

export function mountedPath(path: string, mount?: Mount) {
  if (!mount || isConsolePath(path, mount)) return path;
  const prefix = `${mount.organizationPath}/sandrun`;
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
  if (path === "/github/setup") return { id: RouteId.GitHubSetup };
  const prefix = `${mount.organizationPath}/sandrun`;
  if (path === prefix || path === prefix + "/")
    return { id: RouteId.Overview, organizationId: mount.organizationId };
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
  navigate: (
    path: string,
    options?: { replace?: boolean; preserveScroll?: boolean },
  ) => void;
  isCurrentVisit: () => boolean;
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
    id: 0,
  }));
  const [search, setSearch] = useState(() => window.location.search);
  const currentVisit = useRef(visit);
  const updateLocation = useCallback((pathname: string, nextSearch: string) => {
    setSearch(nextSearch);
    if (pathname === currentVisit.current.pathname) return;
    // Record each transition before React can batch a leave and return.
    const nextVisit = { pathname, id: currentVisit.current.id + 1 };
    currentVisit.current = nextVisit;
    setVisit(nextVisit);
  }, []);
  useEffect(() => {
    const onPop = () =>
      updateLocation(window.location.pathname, window.location.search);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [updateLocation]);
  const navigate = useCallback(
    (
      path: string,
      options: { replace?: boolean; preserveScroll?: boolean } = {},
    ) => {
      const url = new URL(mountedPath(path, mount), window.location.origin);
      if (mount && window.location.pathname === "/github/setup") {
        window.location.replace(url.href);
        return;
      }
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
      // The shell owns the catalog and links to other products.
      if (mount && isConsolePath(url.pathname, mount))
        window.dispatchEvent(new PopStateEvent("popstate"));
      else updateLocation(url.pathname, url.search);
      if (!options.preserveScroll) {
        window.scrollTo?.(0, 0);
      }
    },
    [updateLocation, mount],
  );
  const isCurrentVisit = useCallback(
    () =>
      currentVisit.current === visit &&
      window.location.pathname === visit.pathname,
    [visit],
  );
  const value = useMemo(
    () => ({
      route: mountedRoute(visit.pathname, mount),
      search,
      mount,
      visitId: visit.id,
      navigate,
      isCurrentVisit,
    }),
    [visit, search, navigate, isCurrentVisit, mount],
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
