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
  Account = "account",
  Billing = "billing",
  BillingAccount = "billing-account",
  BillingInvitation = "billing-invitation",
  Callback = "callback",
  NotFound = "not-found",
}

/** Sections of the account management center, mapped to `/account/*`. */
export enum AccountSection {
  Profile = "profile",
  Security = "security",
  Sessions = "sessions",
  Connections = "connections",
  Preferences = "preferences",
  Danger = "danger",
}

const ACCOUNT_SECTION_SEGMENTS: ReadonlyMap<string, AccountSection> = new Map([
  ["profile", AccountSection.Profile],
  ["security", AccountSection.Security],
  ["sessions", AccountSection.Sessions],
  ["connections", AccountSection.Connections],
  ["preferences", AccountSection.Preferences],
  ["danger", AccountSection.Danger],
]);

/** Sections of a billing account, mapped to URL paths under `/billing/:id/`. */
export enum BillingSection {
  Overview = "overview",
  Usage = "usage",
  Organizations = "organizations",
  Members = "members",
  Invoices = "invoices",
  Settings = "settings",
}

const SECTION_SEGMENTS: ReadonlyMap<string, BillingSection> = new Map([
  ["usage", BillingSection.Usage],
  ["organizations", BillingSection.Organizations],
  ["members", BillingSection.Members],
  ["invoices", BillingSection.Invoices],
  ["settings", BillingSection.Settings],
]);

export type Route =
  | { id: RouteId.Home }
  | { id: RouteId.Account; section: AccountSection }
  | { id: RouteId.Billing }
  | {
      id: RouteId.BillingAccount;
      billingAccountId: string;
      section: BillingSection;
    }
  | { id: RouteId.BillingInvitation }
  | { id: RouteId.Callback }
  | { id: RouteId.NotFound };

/** Route argument accepted by `routePath` (`section` defaults to `Overview` or `Profile`). */
export type RouteTarget =
  | Exclude<Route, { id: RouteId.BillingAccount } | { id: RouteId.Account }>
  | {
      id: RouteId.Account;
      section?: AccountSection;
    }
  | {
      id: RouteId.BillingAccount;
      billingAccountId: string;
      section?: BillingSection;
    };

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
  if (parts[0] === "account") {
    if (parts.length === 1) {
      return { id: RouteId.Account, section: AccountSection.Profile };
    }
    if (parts.length === 2) {
      const section = ACCOUNT_SECTION_SEGMENTS.get(parts[1]!);
      if (section !== undefined) {
        return { id: RouteId.Account, section };
      }
    }
    return { id: RouteId.NotFound };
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
  if (parts[1] !== "invitations") {
    if (parts.length === 2) {
      return {
        id: RouteId.BillingAccount,
        billingAccountId: parts[1]!,
        section: BillingSection.Overview,
      };
    }
    if (parts.length === 3) {
      const section = SECTION_SEGMENTS.get(parts[2]!);
      if (section !== undefined) {
        return {
          id: RouteId.BillingAccount,
          billingAccountId: parts[1]!,
          section,
        };
      }
    }
  }
  return { id: RouteId.NotFound };
}

/** Builds the path of a route. */
export function routePath(route: RouteTarget): string {
  switch (route.id) {
    case RouteId.Home:
    case RouteId.NotFound:
      return "/";
    case RouteId.Account: {
      const section = route.section ?? AccountSection.Profile;
      return section === AccountSection.Profile
        ? "/account"
        : `/account/${section}`;
    }
    case RouteId.Billing:
      return "/billing";
    case RouteId.BillingAccount: {
      const base = `/billing/${encodeURIComponent(route.billingAccountId)}`;
      const section = route.section ?? BillingSection.Overview;
      return section === BillingSection.Overview ? base : `${base}/${section}`;
    }
    case RouteId.BillingInvitation:
      return "/billing/invitations/accept";
    case RouteId.Callback:
      return "/callback";
  }
}

interface RouterValue {
  route: Route;
  /** The query of the shown address, including its leading `?`. */
  search: string;
  navigate: (
    path: string,
    options?: {
      replace?: boolean;
      preserveScroll?: boolean;
      /**
       * Keeps the keyboard focus where it is instead of moving it to the
       * heading of the new page, for an automatic URL correction that is not
       * a user navigation.
       */
      preserveFocus?: boolean;
    },
  ) => void;
  /**
   * Returns a function that tells whether no navigation (in-app or a history
   * traversal to another path or query) has happened since this call. A delayed result, such as a
   * finished sign-in exchange, uses it to leave the selected route alone.
   */
  beginVisit: () => () => boolean;
}

const RouterContext = createContext<RouterValue | undefined>(undefined);

/** The heading of a page, which takes the focus after an in-app navigation. */
const PAGE_HEADING = 'main h1[tabindex="-1"]';

/**
 * Focuses the page heading once it mounts, unless the user has focused
 * something else meanwhile. Returns the function that stops waiting.
 */
function focusLaterHeading(): () => void {
  let stopped = false;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    observer.disconnect();
    document.removeEventListener("focusin", stop);
  };
  const observer = new MutationObserver(() => {
    const heading = document.querySelector<HTMLElement>(PAGE_HEADING);
    if (heading === null) return;
    stop();
    heading.focus({ preventScroll: true });
  });
  observer.observe(document.body, { childList: true, subtree: true });
  // Workaround: the billing account switcher closes its menu after the
  // navigation starts and returns focus to the top bar in a microtask. That
  // focus move belongs to the navigation, so wait for pending microtasks
  // before treating a focus change as a deliberate move. Scope: the first
  // wait for the billing account heading. Remove it when the switcher no
  // longer returns focus to the top bar while the route changes.
  queueMicrotask(() => {
    if (!stopped) document.addEventListener("focusin", stop);
  });
  return stop;
}

/**
 * Moves the keyboard focus to the heading of the page at `pathname`. Returns
 * the function that stops waiting when a billing account heading mounts
 * later.
 */
function focusPageHeading(pathname: string): (() => void) | undefined {
  const heading = document.querySelector<HTMLElement>(PAGE_HEADING);
  if (heading !== null) {
    heading.focus({ preventScroll: true });
    return undefined;
  }
  // A billing account page shows its heading only after the account loads.
  if (parseRoute(pathname).id !== RouteId.BillingAccount) return undefined;
  return focusLaterHeading();
}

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
  const [search, setSearch] = useState(() => window.location.search);
  // Counts every navigation, including history traversals, so a delayed
  // result can tell that the user already moved on.
  const visits = useRef(0);
  // The path and query of the route entry that the page shows. A traversal
  // that changes only the fragment (an invitation link opened on the page, or
  // Back to the entry before it) stays on the same route visit.
  const shownLocation = useRef(
    window.location.pathname + window.location.search,
  );
  // The app scrolls to the heading itself on a route change, so a history
  // traversal must not restore a deep scroll offset from the page it returns
  // to. Otherwise the focused heading stays off screen above that offset.
  useEffect(() => {
    const previous = window.history.scrollRestoration;
    window.history.scrollRestoration = "manual";
    return () => {
      window.history.scrollRestoration = previous;
    };
  }, []);
  useEffect(() => {
    const onPop = () => {
      const location = window.location.pathname + window.location.search;
      if (location !== shownLocation.current) {
        visits.current += 1;
        shownLocation.current = location;
      }
      const to = window.location.pathname;
      const routeChanged = to !== pathname;
      onNavigate?.(parseRoute(pathname), parseRoute(to));
      setPathname(to);
      setSearch(window.location.search);
      if (routeChanged) window.scrollTo?.(0, 0);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, [onNavigate, pathname]);
  const shownPathname = useRef(pathname);
  const navigate = useCallback(
    (
      path: string,
      options: {
        replace?: boolean;
        preserveScroll?: boolean;
        preserveFocus?: boolean;
      } = {},
    ) => {
      const url = new URL(path, window.location.origin);
      const target = url.pathname + url.search + url.hash;
      const current =
        window.location.pathname +
        window.location.search +
        window.location.hash;
      // Reselecting the current page keeps its history entry and still moves
      // focus to the heading like an in-app navigation.
      if (target === current) {
        if (!options.preserveScroll) {
          if (!options.preserveFocus) {
            focusPageHeading(url.pathname);
          }
          window.scrollTo?.(0, 0);
        }
        return;
      }
      const fromPathname = window.location.pathname;
      visits.current += 1;
      const from = parseRoute(fromPathname);
      shownLocation.current = url.pathname + url.search;
      if (options.preserveFocus) {
        // The pathname effect below sees no new page to focus.
        shownPathname.current = url.pathname;
      }
      onNavigate?.(from, parseRoute(url.pathname));
      if (options.replace) {
        window.history.replaceState(null, "", target);
      } else {
        window.history.pushState(null, "", target);
      }
      setPathname(url.pathname);
      setSearch(url.search);
      if (!options.preserveScroll) {
        window.scrollTo?.(0, 0);
      }
    },
    [onNavigate],
  );
  useEffect(() => {
    if (shownPathname.current === pathname) return;
    shownPathname.current = pathname;
    return focusPageHeading(pathname);
  }, [pathname]);
  const beginVisit = useCallback(() => {
    const started = visits.current;
    return () => visits.current === started;
  }, []);
  const value = useMemo(
    () => ({ route: parseRoute(pathname), search, navigate, beginVisit }),
    [pathname, search, navigate, beginVisit],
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
