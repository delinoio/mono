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

/** Stable route IDs of the web app contract. */
export enum RouteId {
  Home = "home",
  Billing = "billing",
  BillingAccount = "billing-account",
  BillingInvitation = "billing-invitation",
  Callback = "callback",
  NotFound = "not-found",
}

export type Route =
  | { id: RouteId.Home }
  | { id: RouteId.Billing }
  | { id: RouteId.BillingAccount; billingAccountId: string }
  | { id: RouteId.BillingInvitation }
  | { id: RouteId.Callback }
  | { id: RouteId.NotFound };

/**
 * Whether a route belongs to the invitation flow: the invitation page and
 * the Logto sign-in callback that returns to it. A pending invitation token
 * may exist only while the app shows one of these routes.
 */
export function isInvitationFlowRoute(route: Route): boolean {
  return (
    route.id === RouteId.BillingInvitation || route.id === RouteId.Callback
  );
}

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
  if (parts.length === 0) return { id: RouteId.Home };
  if (parts.length === 1 && parts[0] === "callback") {
    return { id: RouteId.Callback };
  }
  if (parts[0] !== "billing") return { id: RouteId.NotFound };
  if (parts.length === 1) return { id: RouteId.Billing };
  if (
    parts.length === 3 &&
    parts[1] === "invitations" &&
    parts[2] === "accept"
  ) {
    return { id: RouteId.BillingInvitation };
  }
  // `invitations` is the invitation path segment, never a billing account
  // ID (accounts-api generates UUID v7 IDs).
  if (parts.length === 2 && parts[1] !== "invitations") {
    return { id: RouteId.BillingAccount, billingAccountId: parts[1]! };
  }
  return { id: RouteId.NotFound };
}

/** Builds the path of a route. */
export function routePath(route: Route): string {
  switch (route.id) {
    case RouteId.Home:
    case RouteId.NotFound:
      return "/";
    case RouteId.Billing:
      return "/billing";
    case RouteId.BillingAccount:
      return `/billing/${encodeURIComponent(route.billingAccountId)}`;
    case RouteId.BillingInvitation:
      return "/billing/invitations/accept";
    case RouteId.Callback:
      return "/callback";
  }
}

interface RouterValue {
  route: Route;
  navigate: (path: string, options?: { replace?: boolean }) => void;
  /**
   * Returns a function that tells whether no navigation (in-app or a history
   * traversal to another path or query) has happened since this call. A delayed result, such as a
   * finished sign-in exchange, uses it to leave the selected route alone.
   */
  beginVisit: () => () => boolean;
}

const RouterContext = createContext<RouterValue | undefined>(undefined);

/** Listeners that run before every in-app navigation. */
type NavigationListener = (from: Route, to: Route) => void;

/**
 * A small history-API router. The app has a fixed set of routes, so a
 * routing library is not needed.
 */
export function RouterProvider({
  children,
  onNavigate,
}: {
  children: ReactNode;
  onNavigate?: NavigationListener;
}) {
  const [pathname, setPathname] = useState(() => window.location.pathname);
  // Counts every navigation, including history traversals, so a delayed
  // result can tell that the user already moved on.
  const visits = useRef(0);
  // The path and query of the route entry that the page shows. A traversal
  // that changes only the fragment (an invitation link opened on the page, or
  // Back to the entry before it) stays on the same route visit.
  const shownLocation = useRef(
    window.location.pathname + window.location.search,
  );
  useEffect(() => {
    const onPop = () => {
      const location = window.location.pathname + window.location.search;
      if (location !== shownLocation.current) {
        visits.current += 1;
        shownLocation.current = location;
      }
      const to = window.location.pathname;
      onNavigate?.(parseRoute(pathname), parseRoute(to));
      setPathname(to);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [onNavigate, pathname]);
  const navigate = useCallback(
    (path: string, options: { replace?: boolean } = {}) => {
      visits.current += 1;
      const from = parseRoute(window.location.pathname);
      const url = new URL(path, window.location.origin);
      shownLocation.current = url.pathname + url.search;
      onNavigate?.(from, parseRoute(url.pathname));
      const target = url.pathname + url.search + url.hash;
      if (options.replace) {
        window.history.replaceState(null, "", target);
      } else {
        window.history.pushState(null, "", target);
      }
      setPathname(url.pathname);
      window.scrollTo?.(0, 0);
    },
    [onNavigate],
  );
  const beginVisit = useCallback(() => {
    const started = visits.current;
    return () => visits.current === started;
  }, []);
  const value = useMemo(
    () => ({ route: parseRoute(pathname), navigate, beginVisit }),
    [pathname, navigate, beginVisit],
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

/** An in-app link that navigates without a page load. */
export function Link({
  to,
  children,
  className,
  "aria-current": ariaCurrent,
}: {
  to: string;
  children: ReactNode;
  className?: string;
  "aria-current"?: "page" | undefined;
}) {
  const { navigate } = useRouter();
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
      href={to}
      onClick={onClick}
      className={className}
      aria-current={ariaCurrent}
    >
      {children}
    </a>
  );
}
