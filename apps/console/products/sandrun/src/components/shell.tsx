// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createQueryOptions,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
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
import {
  KeyIcon,
  MembersIcon,
  OverviewIcon,
  SecurityIcon,
  SettingsIcon,
  TerminalIcon,
} from "delino-ui/icons";
import { Select, SelectOption } from "delino-ui/select";
import { OwnSandLinkState, Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  type GetOrganizationResponse,
  type Organization,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  useQuery as useReactQuery,
  useQueryClient,
} from "@tanstack/react-query";
import {
  createContext,
  type ReactNode,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useAuth } from "../auth.tsx";
import {
  ACCOUNTS_URL,
  OWNSAND_CONSOLE_URL,
  suiteAppUrls,
} from "../../../../src/shared/suite-urls.ts";
import { enumLabel, labels } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { useOrganizations } from "../organizations.ts";
import { keepNewestSettings } from "../organization-settings-revision.ts";
import { can, Permission } from "../roles.ts";
import {
  Link,
  type OrgRouteId,
  orgPath,
  RouteId,
  useRouter,
} from "../router.tsx";
import { LanguageSelect } from "./language-select.tsx";
import {
  ErrorNotice,
  RefreshFailedNotice,
  showsFullError,
  usableQueryData,
  WorkspaceHiddenProvider,
} from "./ui.tsx";

interface OrgContextValue {
  organizationId: string;
  name: string;
  role: Role;
  /**
   * Reads the caller's role that the query cache holds now, which can be newer
   * than `role` of the current render. A confirmation callback uses it to
   * check the caller again just before it sends a request. Returns `undefined`
   * when the cache has no usable organization.
   */
  currentRole: () => Role | undefined;
  organization: Organization;
  /** The Logto user ID of the signed-in user. */
  userId: string | undefined;
}

const OrgContext = createContext<OrgContextValue | undefined>(undefined);

/** The organization of the current route and the caller's role in it. */
export function useOrg(): OrgContextValue {
  const value = useContext(OrgContext);
  if (value === undefined)
    throw new Error("useOrg needs an organization route");
  return value;
}

enum NavGroup {
  Operations = "operations",
  Configuration = "configuration",
  Organization = "organization",
}

const NAV_GROUPS: readonly { id: NavGroup; label: MessageKey }[] = [
  { id: NavGroup.Operations, label: "nav.group.operations" },
  { id: NavGroup.Configuration, label: "nav.group.configuration" },
  { id: NavGroup.Organization, label: "nav.group.organization" },
];

const SECTIONS: {
  id: OrgRouteId;
  title: MessageKey;
  permission: Permission;
  group: NavGroup;
}[] = [
  {
    id: RouteId.Overview,
    title: "overview.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Operations,
  },
  {
    id: RouteId.Requests,
    title: "requests.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Operations,
  },
  {
    id: RouteId.Runners,
    title: "runners.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Operations,
  },
  {
    id: RouteId.DevSessions,
    title: "nav.devSessions",
    permission: Permission.ReadOrganization,
    group: NavGroup.Operations,
  },
  {
    id: RouteId.Profiles,
    title: "nav.profiles",
    permission: Permission.ReadOrganization,
    group: NavGroup.Configuration,
  },
  {
    id: RouteId.Integrations,
    title: "integrations.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Configuration,
  },
  {
    id: RouteId.Members,
    title: "members.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Organization,
  },
  {
    id: RouteId.ApiKeys,
    title: "nav.apiKeys",
    permission: Permission.ManageOwnApiKeys,
    group: NavGroup.Organization,
  },
  {
    id: RouteId.Audit,
    title: "audit.title",
    permission: Permission.ReadOrganization,
    group: NavGroup.Organization,
  },
  {
    id: RouteId.Settings,
    title: "settings.title",
    permission: Permission.ChangeSettings,
    group: NavGroup.Organization,
  },
];

function NavIcon({ id }: { id: OrgRouteId }) {
  const props = {
    viewBox: "0 0 20 20",
    width: 18,
    height: 18,
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.65,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    "aria-hidden": true as const,
  };
  switch (id) {
    case RouteId.Overview:
      return <OverviewIcon />;
    case RouteId.Requests:
      return (
        <svg {...props}>
          <path d="M3.5 5.5h13M3.5 10h13M3.5 14.5h8.5" />
        </svg>
      );
    case RouteId.Runners:
      return (
        <svg {...props}>
          <rect x="5" y="5" width="10" height="10" rx="1.5" />
          <path d="M8 2.5V5M12 2.5V5M8 15v2.5M12 15v2.5M2.5 8H5M2.5 12H5M15 8h2.5M15 12h2.5" />
        </svg>
      );
    case RouteId.DevSessions:
      return <TerminalIcon />;
    case RouteId.Profiles:
      return (
        <svg {...props}>
          <path d="M10 3 16.5 6.8 10 10.5 3.5 6.8 10 3z" />
          <path d="M3.5 10.5 10 14.2l6.5-3.7M3.5 13.8 10 17.5l6.5-3.7" />
        </svg>
      );
    case RouteId.Integrations:
      return (
        <svg {...props}>
          <path d="M7.5 3.5v3.5M12.5 3.5v3.5M5 7h10v2.5a5 5 0 0 1-10 0V7zM10 14.5v2.5" />
        </svg>
      );
    case RouteId.Members:
      return <MembersIcon />;
    case RouteId.ApiKeys:
      return <KeyIcon />;
    case RouteId.Audit:
      return <SecurityIcon />;
    default:
      return <SettingsIcon />;
  }
}

/** Sections of the navigation that a role may see. */
export function visibleSections(role: Role | undefined) {
  return SECTIONS.filter((s) => can(role, s.permission));
}

/**
 * Whether a role may open a section. The organization switcher keeps the
 * current section and a bookmark can name any section, so the shell checks
 * the role of the destination organization, not only the navigation.
 */
export function canOpenSection(role: Role | undefined, id: RouteId): boolean {
  const section = SECTIONS.find((s) => s.id === id);
  return section === undefined || can(role, section.permission);
}

/** The top bar: app switcher, product brand, organization switcher and utility links. */
export function TopBar({ organizationId }: { organizationId?: string }) {
  const auth = useAuth();
  const { t } = useI18n();
  const { route, navigate } = useRouter();
  const orgs = useOrganizations(organizationId !== undefined);
  const section: OrgRouteId =
    "organizationId" in route ? route.id : RouteId.Overview;
  let switcher: ReactNode;
  if (organizationId !== undefined) {
    if (showsFullError(orgs)) {
      switcher = (
        <ErrorNotice error={orgs.error} onRetry={() => void orgs.refetch()} />
      );
    } else if (orgs.data !== undefined) {
      const normalizedId = organizationId.toLowerCase();
      const selectedOrganization = orgs.data.find(
        (org) => org.organizationId.toLowerCase() === normalizedId,
      );
      switcher = (
        <>
          {orgs.error ? <RefreshFailedNotice query={orgs} /> : null}
          <Select
            label={t("nav.group.organization")}
            value={selectedOrganization?.organizationId ?? organizationId}
            onValueChange={(value) => {
              if (value === null) return;
              navigate(orgPath(section, value));
            }}
          >
            {orgs.data.map((org) => (
              <SelectOption key={org.organizationId} value={org.organizationId}>
                {org.name}
              </SelectOption>
            ))}
          </Select>
        </>
      );
    }
  }

  const urls = suiteAppUrls();
  return (
    <AppTopBar
      className="topbar"
      left={
        <>
          <AppSwitcher
            label={t("topBar.switchProduct")}
            groupLabel={t("topBar.delinoApps")}
            apps={[
              {
                id: "ownsand",
                name: "OwnSand",
                description: t("topBar.apps.ownsand"),
                href: urls.ownsand,
              },
              {
                id: "sandrun",
                name: "SandRun",
                description: t("topBar.apps.sandrun"),
                href: urls.sandrun,
                current: true,
              },
              {
                id: "sandcrew",
                name: "SandCrew",
                description: t("topBar.apps.sandcrew"),
                href: urls.sandcrew,
              },
              {
                id: "accounts",
                name: "Delino Accounts",
                description: t("topBar.apps.accounts"),
                href: urls.accounts,
              },
            ]}
          />
          <Link to="/" className="brand" aria-label="SandRun">
            <DelinoBrand product="SandRun" />
          </Link>
          {switcher ? <div className="org-switcher">{switcher}</div> : null}
        </>
      }
      right={
        <nav className="topbar-links" aria-label={t("topBar.account")}>
          <LanguageSelect />
          <a
            className="topbar-link"
            href={OWNSAND_CONSOLE_URL}
            target="_blank"
            rel="noreferrer"
          >
            {t("topBar.ownSandConsole")}
          </a>
          <a
            className="topbar-link"
            href={ACCOUNTS_URL}
            target="_blank"
            rel="noreferrer"
          >
            {t("topBar.accountSettings")}
          </a>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            pendingAnnouncement={t("common.loading")}
            onClick={() => auth.signOut()}
          >
            {t("topBar.signOut")}
          </Button>
        </nav>
      }
    />
  );
}

/**
 * The top bar of the pages before sign-in: product mark and language menu, so
 * the signed-out pages match the Delino Suite shell and can switch language.
 */
export function SignedOutTopBar() {
  return (
    <AppTopBar
      className="topbar topbar-signed-out"
      left={
        <span className="brand brand-static">
          <DelinoBrand product="SandRun" />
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

/**
 * The banner of every organization route while the OwnSand link is
 * `INVALID`: OwnSand rejected the stored API key and dispatch has stopped.
 */
export function InvalidLinkBanner({
  organizationId,
}: {
  organizationId: string;
}) {
  const { t } = useI18n();
  const link = useQuery(OwnSandLinkService.method.getOwnSandLink, {
    organizationId,
  });
  if (
    showsFullError(link) ||
    link.data?.link?.state !== OwnSandLinkState.INVALID
  )
    return null;
  return (
    <section
      className="link-banner"
      role="alert"
      aria-label={t("enum.auditTargetKind.ownSandLink")}
    >
      <div className="link-banner-body">
        <h2>{t("linkBanner.title")}</h2>
        <p>{t("linkBanner.description")}</p>
      </div>
      <div className="link-banner-actions">
        <Link
          className="link-banner-cta"
          to={orgPath(RouteId.Integrations, organizationId)}
        >
          {t("common.goToIntegrations")}
        </Link>
      </div>
    </section>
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
  const { route, mount, visitId, isCurrentVisit } = useRouter();
  const auth = useAuth();
  const { t } = useI18n();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const pendingHeadingFocus = useRef<{
    visitId: number;
    activeElement: Element | null;
  } | null>(null);
  const completedHeadingFocusVisit = useRef<number | null>(null);
  const method = OrganizationService.method.getOrganization;
  const input = { organizationId: organizationId.toLowerCase() };
  const queryOptions = createQueryOptions(method, input, { transport });
  const org = useReactQuery({
    ...queryOptions,
    queryFn: async ({ signal }) => {
      const response = await callUnaryMethod(transport, method, input, {
        signal,
      });
      if (response.organization === undefined) {
        throw new ConnectError(
          "GetOrganization omitted the organization",
          Code.Internal,
        );
      }
      return response;
    },
    // A read that started before a settings save committed can reach the
    // cache after the console applied that save. Compare where the reply is
    // written: `queryFn` returns before that write, and a save can be applied
    // between the two, so a comparison there can miss it.
    structuralSharing: (previous, next) => {
      const read = next as GetOrganizationResponse;
      const cached = previous as GetOrganizationResponse | undefined;
      const organization =
        read.organization &&
        keepNewestSettings(read.organization, cached?.organization);
      return queryOptions.structuralSharing(
        previous,
        organization === read.organization ? read : { ...read, organization },
      );
    },
  });
  const organization = org.data?.organization;
  const mountedReadFailed =
    mount !== undefined &&
    org.isError &&
    organization !== undefined &&
    !showsFullError(org);
  const retainedRole = useRef<Role | undefined>(undefined);
  const [workspaceGeneration, setWorkspaceGeneration] = useState(0);
  useLayoutEffect(() => {
    if (mountedReadFailed) {
      retainedRole.current = organization?.callerRole;
      return;
    }
    const retained = retainedRole.current;
    if (retained === undefined) return;
    retainedRole.current = undefined;
    if (organization !== undefined && organization.callerRole !== retained) {
      setWorkspaceGeneration((value) => value + 1);
    }
  }, [mountedReadFailed, organization]);
  useLayoutEffect(() => {
    if (visitId === 0 || !isCurrentVisit()) {
      pendingHeadingFocus.current = null;
      return;
    }
    if (completedHeadingFocusVisit.current === visitId) return;

    let pending = pendingHeadingFocus.current;
    if (pending?.visitId !== visitId) {
      pending = { visitId, activeElement: document.activeElement };
      pendingHeadingFocus.current = pending;
    }

    const heading = document.querySelector<HTMLElement>(
      "main h1[tabindex='-1']",
    );
    if (heading === null) return;

    const activeElement = document.activeElement;
    const focusStayedAtOrigin =
      activeElement === pending.activeElement ||
      (activeElement === document.body &&
        pending.activeElement !== null &&
        !pending.activeElement.isConnected);
    if (focusStayedAtOrigin && isCurrentVisit()) heading.focus();
    pendingHeadingFocus.current = null;
    completedHeadingFocusVisit.current = visitId;
  }, [isCurrentVisit, organization, visitId]);
  const topBar = mount ? null : <TopBar organizationId={organizationId} />;
  let sidebar: ReactNode;
  let narrow = false;
  let body: ReactNode;
  if (showsFullError(org)) {
    narrow = true;
    body = <ErrorNotice error={org.error} onRetry={() => void org.refetch()} />;
  } else if (organization === undefined) {
    body = <AppMainSkeleton label={t("orgShell.loading")} />;
  } else {
    const role = organization.callerRole;
    // The embedded workspace stays mounted behind the error notice so that a
    // successful retry can restore its unsaved input. Keeping the same wrapper
    // element across the hidden and visible states preserves its child state,
    // and the sidebar placeholder keeps AppShell on the same layout branch.
    if (mountedReadFailed) {
      sidebar = <div hidden />;
      narrow = true;
    } else {
      const sections = visibleSections(role).filter(
        (item) => !mount || item.id !== RouteId.Members,
      );
      sidebar = (
        <AppSidebar
          className="sidenav"
          aria-label={t("nav.group.organization")}
          header={
            <AppSidebarContextHeader
              product={DelinoProduct.SandRun}
              title="SandRun"
              subtitle={organization.name}
              trailing={
                <Badge
                  variant={
                    role === Role.OWNER
                      ? BadgeVariant.AccentSubtle
                      : BadgeVariant.Neutral
                  }
                >
                  {t(enumLabel(labels.role, role))}
                </Badge>
              }
            />
          }
        >
          {NAV_GROUPS.map((group) => {
            const items = sections.filter((s) => s.group === group.id);
            if (items.length === 0) return null;
            return (
              <AppSidebarGroup key={group.id} label={t(group.label)}>
                {items.map((s) => (
                  <li key={s.id}>
                    <Link
                      to={orgPath(s.id, organizationId)}
                      aria-current={route.id === s.id ? "page" : undefined}
                    >
                      <NavIcon id={s.id} />
                      <span>{t(s.title)}</span>
                    </Link>
                  </li>
                ))}
              </AppSidebarGroup>
            );
          })}
        </AppSidebar>
      );
    }
    const workspace = (
      <div
        hidden={mountedReadFailed}
        key={`${organization.organizationId}:${workspaceGeneration}`}
      >
        <WorkspaceHiddenProvider hidden={mountedReadFailed}>
          <OrgContext.Provider
            value={{
              organizationId: organization.organizationId,
              name: organization.name,
              role,
              currentRole: () =>
                usableQueryData(
                  queryClient.getQueryState<GetOrganizationResponse>(
                    queryOptions.queryKey,
                  ),
                )?.organization?.callerRole,
              organization,
              userId: auth.userId,
            }}
          >
            {org.error ? <RefreshFailedNotice query={org} /> : null}
            {!mount && (
              <InvalidLinkBanner organizationId={organization.organizationId} />
            )}
            {canOpenSection(role, route.id) ? (
              children
            ) : (
              <div className="notice notice-error" role="alert">
                <p>{t("orgShell.noPermission")}</p>
                <Link to={orgPath(RouteId.Overview, organizationId)}>
                  {t("orgShell.goToOverview")}
                </Link>
              </div>
            )}
          </OrgContext.Provider>
        </WorkspaceHiddenProvider>
      </div>
    );
    body = (
      <>
        {workspace}
        {mountedReadFailed ? (
          <ErrorNotice error={org.error} onRetry={() => void org.refetch()} />
        ) : null}
      </>
    );
  }

  return (
    <AppShell
      topBar={topBar}
      sidebar={sidebar}
      narrow={narrow}
      className={mountedReadFailed ? "sandrun-read-error" : undefined}
    >
      {body}
    </AppShell>
  );
}
