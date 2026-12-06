// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { Role } from "@delino/sandcrew-protos/v1/common_pb";
import {
  type Organization,
  OrganizationService,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import {
  createContext,
  type ReactNode,
  type RefObject,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
} from "react";
import { invalidateServices, useAllPages } from "../api.ts";
import { useAuth } from "../auth.tsx";
import { ACCOUNTS_URL, SANDRUN_CONSOLE_URL } from "../config.ts";
import { labels } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  Link,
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
  Loading,
  OrganizationLossContext,
  RefreshFailedNotice,
  showsFullError,
  SignOutFailureNotice,
} from "./ui.tsx";

/** The query string that tells the picker why the console returned to it. */
export const LEFT_ORGANIZATION_PARAM = "left";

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

const SECTIONS: {
  id: OrgRouteId;
  title: MessageKey;
  /** Also current for these routes. */
  covers: RouteId[];
  managersOnly: boolean;
}[] = [
  {
    id: RouteId.SessionList,
    title: "nav.sessions",
    covers: [RouteId.SessionChat],
    managersOnly: false,
  },
  {
    id: RouteId.SessionNew,
    title: "nav.newSession",
    covers: [],
    managersOnly: false,
  },
  {
    id: RouteId.SettingsUser,
    title: "nav.settings",
    covers: [],
    managersOnly: false,
  },
  {
    id: RouteId.SettingsOrg,
    title: "nav.organizationSettings",
    covers: [],
    managersOnly: true,
  },
];

/** The sections of the navigation that a role sees. */
export function visibleSections(role: Role | undefined) {
  return SECTIONS.filter((s) => !s.managersOnly || canManageOrganization(role));
}

/**
 * Publishes the rendered height of the sticky top bar as `--topbar-height`
 * on the document element. `index.css` uses it as the scroll padding of the
 * page, so that an element that the browser scrolls into view (a Markdown
 * footnote or its return link) stays below the bar. The bar wraps, so its
 * height depends on the width and the language and a fixed offset would be
 * wrong.
 */
function useTopBarHeight(ref: RefObject<HTMLElement | null>) {
  useLayoutEffect(() => {
    const bar = ref.current;
    if (!bar) return;
    const root = document.documentElement;
    const publish = () =>
      root.style.setProperty(
        "--topbar-height",
        `${bar.getBoundingClientRect().height}px`,
      );
    publish();
    // Environments without ResizeObserver keep the height of the first render.
    const observer =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(publish);
    observer?.observe(bar, { box: "border-box" });
    return () => {
      observer?.disconnect();
      root.style.removeProperty("--topbar-height");
    };
  }, [ref]);
}

/**
 * The top bar of every signed-out page, including a failed sign-in callback,
 * so that signed-out visitors can switch the language too.
 */
export function SignedOutTopBar() {
  const barRef = useRef<HTMLElement>(null);
  useTopBarHeight(barRef);
  return (
    <header ref={barRef} className="topbar topbar-signed-out">
      <LanguageSelect />
    </header>
  );
}

/** Organization ids are UUIDs, which are equal when only the hex case differs. */
export function sameOrganizationId(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}

/** The top bar: product name, organization switcher and account links. */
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
  const barRef = useRef<HTMLElement>(null);
  useTopBarHeight(barRef);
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
      <header ref={barRef} className="topbar">
        <Link to="/" className="brand">
          SandCrew
        </Link>
        {switcher ? <div className="org-switcher">{switcher}</div> : null}
        <nav className="topbar-links" aria-label={t("shell.account")}>
          <LanguageSelect />
          <a href={ACCOUNTS_URL} target="_blank" rel="noopener noreferrer">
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
      </header>
      <SignOutFailureNotice />
    </>
  );
}

/** The layout of every organization page. */
export function OrgShell({
  organizationId,
  children,
}: {
  organizationId: string;
  children: ReactNode;
}) {
  const { route, navigate } = useRouter();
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
    navigate(`/?${LEFT_ORGANIZATION_PARAM}=1`, { replace: true });
  }, [navigate, queryClient]);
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
  let body: ReactNode;
  if (fullError) {
    body = (
      <main className="content content-narrow">
        <ErrorNotice error={orgs.error} onRetry={() => void orgs.refetch()} />
      </main>
    );
  } else if (value === undefined) {
    body = <Loading label={t("shell.loadingOrganization")} />;
  } else {
    const allowed =
      route.id !== RouteId.SettingsOrg || canManageOrganization(value.role);
    body = (
      <OrgContextProvider value={value}>
        <div className="org-layout">
          <nav className="sidenav" aria-label={t("shell.organization")}>
            <p className="sidenav-org">
              {value.organization.name}
              <span className="muted">
                {" "}
                · {t(labels.role[value.role] ?? "enum.unknown")}
              </span>
            </p>
            <ul>
              {visibleSections(value.role).map((s) => {
                const current =
                  route.id === s.id || s.covers.includes(route.id);
                return (
                  <li key={s.id}>
                    <Link
                      to={orgPath(s.id, apiOrganizationId)}
                      aria-current={current ? "page" : undefined}
                    >
                      {t(s.title)}
                    </Link>
                  </li>
                );
              })}
            </ul>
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
          </nav>
          <main className="content">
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
          </main>
        </div>
      </OrgContextProvider>
    );
  }
  return (
    <>
      <TopBar
        organizationSwitcher={
          fullError || organizations === undefined
            ? undefined
            : { organizationId: apiOrganizationId, organizations }
        }
      />
      {body}
    </>
  );
}
