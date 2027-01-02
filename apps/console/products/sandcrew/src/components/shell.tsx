// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import {
  type Organization,
  OrganizationService,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { useQueryClient } from "@tanstack/react-query";
import {
  AppMainSkeleton,
  AppShell,
  AppSidebar,
  AppSidebarContextHeader,
  AppSidebarGroup,
  AppSwitcher,
  AppTopBar,
  DelinoBrand,
  DelinoProduct,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { ChatIcon, SecurityIcon, SettingsIcon } from "delino-ui/icons";
import { Select, SelectOption } from "delino-ui/select";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
} from "react";
import { invalidateServices, useAllPages } from "../api.ts";
import { useAuth } from "../auth.tsx";
import { LEFT_ORGANIZATION_PARAM } from "../../../../src/shared/organization-loss.ts";
import {
  ACCOUNTS_URL,
  SANDRUN_CONSOLE_URL,
  suiteAppUrls,
} from "../../../../src/shared/suite-urls.ts";
import { labels } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  Link,
  type Mount,
  mountedPath,
  mountedRoute,
  type OrgRouteId,
  orgPath,
  RouteId,
  useRouter,
} from "../router.tsx";
import {
  readSelectedOrganization,
  writeSelectedOrganization,
} from "../storage.ts";
import { LanguageSelect } from "./language-select.tsx";
import {
  ErrorNotice,
  OrganizationLossContext,
  RefreshFailedNotice,
  showsFullError,
  SignOutFailureNotice,
} from "./ui.tsx";

/** Whether a role changes SandCrew organization settings. */
export function canManageOrganization(role: Role | undefined): boolean {
  return role === Role.OWNER || role === Role.ADMIN;
}

/** Every organization of the caller, from all pages. */
export function useOrganizations() {
  return useAllPages(OrganizationService.method.listOrganizations, {}, (r) => ({
    items: r.organizations,
    nextPageToken: r.nextPageToken,
  }));
}

interface OrgContextValue {
  organizationId: string;
  organization: Organization;
  role: Role;
  /** The Logto user ID of the signed-in user. */
  userId: string | undefined;
  /**
   * Returns to the organization picker when an error says that the caller
   * no longer belongs to the organization. Returns true when it did.
   */
  leaveOnNotFound: (error: unknown) => boolean;
}

const OrgContext = createContext<OrgContextValue | undefined>(undefined);

/** The organization of the current route and the caller's role in it. */
export function useOrg(): OrgContextValue {
  const value = useContext(OrgContext);
  if (value === undefined)
    throw new Error("useOrg needs an organization route");
  return value;
}

/** Provides an organization context; tests use it to render one page. */
export function OrgContextProvider({
  value,
  children,
}: {
  value: OrgContextValue;
  children: ReactNode;
}) {
  return (
    <OrgContext.Provider value={value}>
      <OrganizationLossContext.Provider value={value.leaveOnNotFound}>
        {children}
      </OrganizationLossContext.Provider>
    </OrgContext.Provider>
  );
}

enum NavGroup {
  Workspace = "workspace",
  Preferences = "preferences",
}

const NAV_GROUPS: readonly { id: NavGroup; label: MessageKey }[] = [
  { id: NavGroup.Workspace, label: "nav.group.workspace" },
  { id: NavGroup.Preferences, label: "nav.group.preferences" },
];

const SECTIONS: {
  id: OrgRouteId;
  title: MessageKey;
  /** Also current for these routes. */
  covers: RouteId[];
  managersOnly: boolean;
  group: NavGroup;
}[] = [
  {
    id: RouteId.SessionList,
    title: "nav.sessions",
    covers: [RouteId.SessionChat],
    managersOnly: false,
    group: NavGroup.Workspace,
  },
  {
    id: RouteId.SessionNew,
    title: "nav.newSession",
    covers: [],
    managersOnly: false,
    group: NavGroup.Workspace,
  },
  {
    id: RouteId.SettingsUser,
    title: "nav.settings",
    covers: [],
    managersOnly: false,
    group: NavGroup.Preferences,
  },
  {
    id: RouteId.SettingsOrg,
    title: "nav.organizationSettings",
    covers: [],
    managersOnly: true,
    group: NavGroup.Preferences,
  },
];

function NavIcon({ id }: { id: OrgRouteId }) {
  switch (id) {
    case RouteId.SessionList:
      return <ChatIcon />;
    case RouteId.SessionNew:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.65"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <circle cx="10" cy="10" r="7" />
          <path d="M10 6.8v6.4M6.8 10h6.4" />
        </svg>
      );
    case RouteId.SettingsOrg:
      return <SecurityIcon />;
    default:
      return <SettingsIcon />;
  }
}

/** The sections of the navigation that a role sees. */
export function visibleSections(role: Role | undefined) {
  return SECTIONS.filter((s) => !s.managersOnly || canManageOrganization(role));
}

/**
 * The top bar of every signed-out page, including a failed sign-in callback,
 * so that signed-out visitors can switch the language too. `AppTopBar` also
 * publishes `--topbar-height` for scroll padding.
 */
export function SignedOutTopBar() {
  return (
    <AppTopBar
      className="topbar topbar-signed-out"
      left={
        <span className="brand brand-static">
          <DelinoBrand product="SandCrew" />
        </span>
      }
      right={
        <div className="topbar-links">
          <LanguageSelect />
        </div>
      }
    />
  );
}

/** Organization ids are UUIDs, which are equal when only the hex case differs. */
export function sameOrganizationId(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}

/** The top bar: app switcher, product brand, organization switcher and account links. */
export function TopBar({
  organizationSwitcher,
}: {
  organizationSwitcher?: {
    organizationId: string;
    organizations: Organization[];
  };
}) {
  const auth = useAuth();
  const { t } = useI18n();
  const { route, navigate } = useRouter();
  const urls = suiteAppUrls();
  const section: OrgRouteId =
    route.id === RouteId.SessionList ||
    route.id === RouteId.SessionNew ||
    route.id === RouteId.SettingsUser ||
    route.id === RouteId.SettingsOrg
      ? route.id
      : RouteId.SessionList;
  let switcher: ReactNode;
  if (organizationSwitcher !== undefined) {
    const { organizationId, organizations } = organizationSwitcher;
    switcher = (
      <Select
        label={t("shell.organization")}
        value={organizationId}
        onValueChange={(value) => {
          if (value === null || sameOrganizationId(value, organizationId))
            return;
          const next = organizations.find((o) =>
            sameOrganizationId(o.organizationId, value),
          );
          // Members cannot open the organization settings of another
          // organization, so they land on its sessions.
          const target =
            section === RouteId.SettingsOrg &&
            !canManageOrganization(next?.callerRole)
              ? RouteId.SessionList
              : section;
          navigate(orgPath(target, value));
        }}
      >
        {organizations.map((org) => (
          <SelectOption key={org.organizationId} value={org.organizationId}>
            {org.name}
          </SelectOption>
        ))}
      </Select>
    );
  }

  return (
    <>
      <AppTopBar
        className="topbar"
        left={
          <>
            <AppSwitcher
              label={t("shell.switchProduct")}
              groupLabel={t("shell.delinoApps")}
              apps={[
                {
                  id: "ownsand",
                  name: "OwnSand",
                  description: t("shell.apps.ownsand"),
                  href: urls.ownsand,
                },
                {
                  id: "sandrun",
                  name: "SandRun",
                  description: t("shell.apps.sandrun"),
                  href: urls.sandrun,
                },
                {
                  id: "sandcrew",
                  name: "SandCrew",
                  description: t("shell.apps.sandcrew"),
                  href: urls.sandcrew,
                  current: true,
                },
                {
                  id: "accounts",
                  name: "Delino Accounts",
                  description: t("shell.apps.accounts"),
                  href: urls.accounts,
                },
              ]}
            />
            <Link to="/" className="brand" aria-label="SandCrew">
              <DelinoBrand product="SandCrew" />
            </Link>
            {switcher ? <div className="org-switcher">{switcher}</div> : null}
          </>
        }
        right={
          <nav className="topbar-links" aria-label={t("shell.account")}>
            <LanguageSelect />
            <a
              className="topbar-link"
              href={ACCOUNTS_URL}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t("shell.accountSettings")}
            </a>
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              pendingAnnouncement={t("common.loading")}
              onClick={() => auth.signOut()}
            >
              {t("shell.signOut")}
            </Button>
          </nav>
        }
      />
      <SignOutFailureNotice />
    </>
  );
}

/**
 * Keeps the keyboard on the page that browser Back or Forward restored. The
 * sidebar stays mounted, so the link that left that page still has the focus,
 * and Enter would leave the page again. The focus moves to the sidebar link of
 * the restored page, or to the page heading when no link opens exactly that
 * page (a chat is listed under Sessions, and the Settings link opens All while
 * Back can restore a category query). Without either, nothing keeps it.
 * Any other focused element, such as an auto-focused field, keeps the focus.
 * When leaving the previous page unmounted its focused link and the browser
 * dropped the focus to the document body, the focus returns to the link in the
 * restored page that opens the page the user left, such as the session row of
 * an opened chat or metadata view.
 */
function focusRestoredPage(
  route: RouteId,
  mount: Mount | undefined,
  previousPathname: string | undefined,
) {
  const focused = document.activeElement;
  if (focused instanceof HTMLAnchorElement) {
    const sidebar = focused.closest(".sidenav");
    // The sidebar footer holds an external link, which is not a section.
    if (sidebar !== null && focused.closest("li") !== null) {
      const opensRestoredPage = (link: HTMLAnchorElement) =>
        mountedRoute(link.pathname, mount).id === route &&
        link.search === window.location.search &&
        link.hash === window.location.hash;
      if (opensRestoredPage(focused)) return;
      const target =
        [...sidebar.querySelectorAll<HTMLAnchorElement>("li a")].find(
          opensRestoredPage,
        ) ?? document.querySelector<HTMLElement>("main h1");
      // The browser restores the scroll position of a history entry itself.
      if (target) target.focus({ preventScroll: true });
      else focused.blur();
    }
    return;
  }
  if (focused !== document.body && focused !== null) return;
  if (previousPathname === undefined) return;
  const target = [
    ...document.querySelectorAll<HTMLAnchorElement>("main a[href]"),
  ].find((link) => link.pathname === previousPathname);
  // Keep the restored scroll position of the history entry.
  if (target) target.focus({ preventScroll: true });
}

/**
 * Moves the keyboard focus to the heading of the page that an in-console
 * navigation opened. A navigation leaves the focus on the link that was
 * activated, which sits in the sidebar or in the page that is gone, so the
 * next Tab would start from the old place. A focus that already lies inside
 * `main`, such as an automatically focused field of the new page, is kept.
 * Returns false while the page has no heading yet, because a page that loads
 * its data renders the heading later.
 */
function focusPageHeading(): boolean {
  const main = document.querySelector("main");
  if (main === null) return false;
  const focused = document.activeElement;
  if (focused !== null && focused !== document.body && main.contains(focused)) {
    return true;
  }
  const heading = main.querySelector<HTMLElement>("h1");
  if (heading === null) return false;
  heading.focus({ preventScroll: true });
  return true;
}

/** How long a page may take to render its heading before the focus stays put. */
const PAGE_HEADING_WAIT_MS = 5000;

/** The layout of every organization page. */
export function OrgShell({
  organizationId,
  children,
}: {
  organizationId: string;
  children: ReactNode;
}) {
  const { route, navigate, mount, restoredVisit } = useRouter();
  const auth = useAuth();
  const { t, rich } = useI18n();
  const queryClient = useQueryClient();
  const orgs = useOrganizations();
  const {
    data: organizations,
    isSuccess,
    isFetching,
    isFetchedAfterMount,
    refetch,
  } = orgs;
  // A list that this mount did not read itself, such as a cache entry from an
  // earlier visit, can predate the caller's membership. Only a successful read
  // that this mount observed confirms that the organization is missing.
  const confirmed = isSuccess && isFetchedAfterMount && !isFetching;
  const refetchRequested = useRef(false);
  // Set when an error reported that the caller lost this organization. Effects
  // of children run before the effects of this component in the same commit,
  // so a loss that a child reports while it mounts (from a cached error) is
  // known before the selection effect below runs.
  const lostOrganization = useRef(false);
  // UUID spellings differ only in hex case, so the route's spelling can differ
  // from the API row's. Everything below uses the row's API id.
  const organization = organizations?.find((o) =>
    sameOrganizationId(o.organizationId, organizationId),
  );
  const apiOrganizationId = organization?.organizationId ?? organizationId;

  const leave = useCallback(() => {
    void invalidateServices(queryClient, OrganizationService);
    if (mount) {
      // Membership was lost. Discard the shell's cached directory before
      // showing the catalog or any other product for this organization. Keep
      // the marker so the directory explains why the user left.
      window.location.replace(
        mountedPath(`/?${LEFT_ORGANIZATION_PARAM}=1`, mount),
      );
      return;
    }
    navigate(`/?${LEFT_ORGANIZATION_PARAM}=1`, { replace: true });
  }, [mount, navigate, queryClient]);
  const leaveOnNotFound = useCallback(
    (error: unknown) => {
      if (error instanceof ConnectError && error.code === Code.NotFound) {
        lostOrganization.current = true;
        const saved = readSelectedOrganization();
        if (saved !== undefined && sameOrganizationId(saved, organizationId)) {
          writeSelectedOrganization(undefined);
        }
        leave();
        return true;
      }
      return false;
    },
    [leave, organizationId],
  );

  useEffect(() => {
    if (organizations === undefined || organization !== undefined) return;
    if (isFetching) return;
    if (!isFetchedAfterMount) {
      // The cached list lacks the organization and nothing has re-read it
      // since this mount, so a list inside the freshness window would
      // otherwise stand unchallenged. Ask once; a failure is shown below.
      if (!refetchRequested.current) {
        refetchRequested.current = true;
        void refetch();
      }
      return;
    }
    // A failed current read leaves the organization unconfirmed.
    if (!confirmed) return;
    const selected = readSelectedOrganization();
    if (
      selected !== undefined &&
      !organizations.some((org) =>
        sameOrganizationId(org.organizationId, selected),
      )
    ) {
      writeSelectedOrganization(undefined);
    }
    leave();
  }, [
    confirmed,
    isFetchedAfterMount,
    isFetching,
    leave,
    organization,
    organizations,
    refetch,
  ]);
  useEffect(() => {
    // A lost organization stays cleared: the loss watcher already cleared the
    // selection, and this route is leaving.
    if (organization !== undefined && !lostOrganization.current) {
      writeSelectedOrganization(organization.organizationId);
    }
  }, [organization]);

  // A layout effect runs after the restored page mounted and focused its own
  // field, and before a key press can reach the link that left the page.
  const previousPathname = useRef(window.location.pathname);
  useLayoutEffect(() => {
    const pathname = window.location.pathname;
    const leftPathname = previousPathname.current;
    previousPathname.current = pathname;
    if (restoredVisit) focusRestoredPage(route.id, mount, leftPathname);
  }, [restoredVisit, route, mount]);

  // An in-console navigation moves the focus to the new page's heading. The
  // first route is the page load, which keeps the browser's own focus, and a
  // restored visit is handled above.
  const shownRoute = useRef(route);
  useLayoutEffect(() => {
    if (shownRoute.current === route) return;
    shownRoute.current = route;
    if (restoredVisit) return;
    if (focusPageHeading()) return;
    const main = document.querySelector("main");
    if (main === null) return;
    // The page renders its heading after its data loads. Wait for it, and stop
    // as soon as the user or the page moved the focus.
    const leftFocus = document.activeElement;
    const observer = new MutationObserver(() => {
      if (document.activeElement !== leftFocus || focusPageHeading()) {
        observer.disconnect();
      }
    });
    observer.observe(main, { childList: true, subtree: true });
    const timer = window.setTimeout(
      () => observer.disconnect(),
      PAGE_HEADING_WAIT_MS,
    );
    return () => {
      observer.disconnect();
      window.clearTimeout(timer);
    };
  }, [route, restoredVisit]);

  const value = useMemo(
    () =>
      organization === undefined
        ? undefined
        : {
            organizationId: apiOrganizationId,
            organization,
            role: organization.callerRole,
            userId: auth.userId,
            leaveOnNotFound,
          },
    [organization, apiOrganizationId, auth.userId, leaveOnNotFound],
  );

  // Without a confirmed organization, a failed read cannot fall back to the
  // cached list, so it gets the full error with a retry.
  const fullError =
    showsFullError(orgs) || (value === undefined && orgs.error != null);
  const topBar = mount ? null : (
    <TopBar
      organizationSwitcher={
        fullError || organizations === undefined
          ? undefined
          : { organizationId: apiOrganizationId, organizations }
      }
    />
  );
  let sidebar: ReactNode;
  let narrow = false;
  let body: ReactNode;
  if (fullError) {
    narrow = true;
    body = (
      <ErrorNotice error={orgs.error} onRetry={() => void orgs.refetch()} />
    );
  } else if (value === undefined) {
    body = <AppMainSkeleton label={t("shell.loadingOrganization")} />;
  } else {
    const allowed =
      route.id !== RouteId.SettingsOrg || canManageOrganization(value.role);
    const sections = visibleSections(value.role);
    sidebar = (
      <AppSidebar
        className="sidenav"
        aria-label={t("shell.organization")}
        header={
          <AppSidebarContextHeader
            className="sidenav-org"
            product={DelinoProduct.SandCrew}
            title="SandCrew"
            subtitle={value.organization.name}
            trailing={
              <Badge
                variant={
                  value.role === Role.OWNER
                    ? BadgeVariant.AccentSubtle
                    : BadgeVariant.Neutral
                }
              >
                {t(labels.role[value.role] ?? "enum.unknown")}
              </Badge>
            }
          />
        }
        footer={
          mount ? undefined : (
            <p className="sidenav-footer muted">
              {rich("shell.managedInSandRun", {
                link: (
                  <a
                    href={SANDRUN_CONSOLE_URL}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {t("shell.sandrunConsole")}
                  </a>
                ),
              })}
            </p>
          )
        }
      >
        {NAV_GROUPS.map((group) => {
          const items = sections.filter((s) => s.group === group.id);
          if (items.length === 0) return null;
          return (
            <AppSidebarGroup key={group.id} label={t(group.label)}>
              {items.map((s) => {
                const current =
                  route.id === s.id || s.covers.includes(route.id);
                return (
                  <li key={s.id}>
                    <Link
                      to={orgPath(s.id, apiOrganizationId)}
                      aria-current={current ? "page" : undefined}
                    >
                      <NavIcon id={s.id} />
                      <span>{t(s.title)}</span>
                    </Link>
                  </li>
                );
              })}
            </AppSidebarGroup>
          );
        })}
      </AppSidebar>
    );
    body = (
      <OrgContextProvider value={value}>
        {orgs.error ? <RefreshFailedNotice query={orgs} /> : null}
        {allowed ? (
          children
        ) : (
          <div className="notice notice-error" role="alert">
            <p>{t("shell.managersOnly")}</p>
            <Link to={orgPath(RouteId.SessionList, apiOrganizationId)}>
              {t("shell.goToSessions")}
            </Link>
          </div>
        )}
      </OrgContextProvider>
    );
  }
  return (
    <AppShell topBar={topBar} sidebar={sidebar} narrow={narrow}>
      {body}
    </AppShell>
  );
}
