// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@connectrpc/connect-query";
import {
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
import { Select, SelectOption } from "delino-ui/select";
import { Skeleton } from "delino-ui/skeleton";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createContext, type ReactNode, useContext } from "react";
import { useAuth } from "../auth.tsx";
import { ACCOUNTS_URL, suiteAppUrls } from "../config.ts";
import { labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { useOrganizations } from "../organizations.ts";
import { can, Permission } from "../roles.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import { enumText, type MessageKey } from "../text.ts";
import { BillingBanner } from "./billing.tsx";
import { LanguageSelect } from "./language-select.tsx";
import {
  ErrorNotice,
  isTerminalError,
  RefreshFailedNotice,
  showsFullError,
} from "./ui.tsx";

interface OrgContextValue {
  mockBilling: boolean;
  organizationId: string;
  name: string;
  role: Role;
}

const OrgContext = createContext<OrgContextValue | undefined>(undefined);

/** The organization of the current route and the caller's role in it. */
export function useOrg(): OrgContextValue {
  const value = useContext(OrgContext);
  if (value === undefined)
    throw new Error("useOrg needs an organization route");
  return value;
}

enum SidebarGroupId {
  Compute = "compute",
  Infrastructure = "infrastructure",
  Organization = "organization",
}

const SECTIONS: {
  id: RouteId;
  group: SidebarGroupId;
  title: MessageKey;
  permission: Permission;
}[] = [
  {
    id: RouteId.Sandboxes,
    group: SidebarGroupId.Compute,
    title: "nav.sandboxes",
    permission: Permission.UseSandboxes,
  },
  {
    id: RouteId.Snapshots,
    group: SidebarGroupId.Compute,
    title: "nav.snapshots",
    permission: Permission.UseSandboxes,
  },
  {
    id: RouteId.Devices,
    group: SidebarGroupId.Infrastructure,
    title: "nav.devices",
    permission: Permission.ReadOrganization,
  },
  {
    id: RouteId.EnrollmentTokens,
    group: SidebarGroupId.Infrastructure,
    title: "nav.enrollmentTokens",
    permission: Permission.ManageEnrollmentTokens,
  },
  {
    id: RouteId.Members,
    group: SidebarGroupId.Organization,
    title: "nav.members",
    permission: Permission.ReadOrganization,
  },
  {
    id: RouteId.ApiKeys,
    group: SidebarGroupId.Organization,
    title: "nav.apiKeys",
    permission: Permission.ManageApiKeys,
  },
  {
    id: RouteId.Settings,
    group: SidebarGroupId.Organization,
    title: "nav.settings",
    permission: Permission.ReadOrganization,
  },
];

const SIDEBAR_GROUPS: readonly { id: SidebarGroupId; label: MessageKey }[] = [
  { id: SidebarGroupId.Compute, label: "nav.group.compute" },
  { id: SidebarGroupId.Infrastructure, label: "nav.group.infrastructure" },
  { id: SidebarGroupId.Organization, label: "nav.group.organization" },
];

function NavIcon({ id }: { id: RouteId }) {
  switch (id) {
    case RouteId.Sandboxes:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5z" />
          <path d="M10 10v7.5M10 10 16.5 6M10 10 3.5 6" />
        </svg>
      );
    case RouteId.Snapshots:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <rect x="3" y="4.5" width="14" height="11" rx="2" />
          <circle cx="10" cy="10" r="2.75" />
        </svg>
      );
    case RouteId.Devices:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <rect x="3" y="3.5" width="14" height="5" rx="1.2" />
          <rect x="3" y="11.5" width="14" height="5" rx="1.2" />
          <circle cx="6.2" cy="6" r="0.8" fill="currentColor" stroke="none" />
          <circle cx="6.2" cy="14" r="0.8" fill="currentColor" stroke="none" />
        </svg>
      );
    case RouteId.EnrollmentTokens:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="M11.5 8.5 16.5 3.5M14 6l2 2M12.5 7.5l1.5 1.5" />
          <circle cx="7" cy="13" r="3.5" />
        </svg>
      );
    case RouteId.Members:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <circle cx="7.5" cy="7" r="2.75" />
          <path d="M2.5 16c0-2.5 2.2-4 5-4s5 1.5 5 4" />
          <circle cx="14" cy="7.5" r="2" />
          <path d="M14 11.8c1.9.2 3.5 1.4 3.5 3.7" />
        </svg>
      );
    case RouteId.ApiKeys:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="m7 6-3.5 4L7 14M13 6l3.5 4L13 14M10.8 4.5 9.2 15.5" />
        </svg>
      );
    default:
      return (
        <svg
          viewBox="0 0 20 20"
          width="18"
          height="18"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <circle cx="10" cy="10" r="2.5" />
          <path d="M10 3.2v1.6M10 15.2v1.6M3.2 10h1.6M15.2 10h1.6M5.2 5.2l1.1 1.1M13.7 13.7l1.1 1.1M14.8 5.2l-1.1 1.1M6.3 13.7l-1.1 1.1" />
        </svg>
      );
  }
}

/** Sections of the navigation that a role may see. */
export function visibleSections(role: Role | undefined, shared = false) {
  return SECTIONS.filter((s) => canOpenSection(role, s.id, shared));
}

/**
 * Whether a role may open a section. The organization switcher keeps the
 * current section and a bookmark can name any section, so the shell checks
 * the role of the destination organization, not only the navigation.
 */
export function canOpenSection(
  role: Role | undefined,
  id: RouteId,
  shared = false,
): boolean {
  if (id === RouteId.Enrollment) return can(role, Permission.ManageDevices);
  if (shared && id === RouteId.Members) return false;
  if (shared && id === RouteId.ApiKeys)
    return can(role, Permission.ReadOrganization);
  const section = SECTIONS.find((s) => s.id === id);
  return section === undefined || can(role, section.permission);
}

/**
 * The value of the switcher entry that reports an incomplete organization
 * list. It is not an organization ID, so it never navigates.
 */
const RETRY_ORGANIZATIONS = "retry-organizations";

/**
 * The top bar of the signed-out pages and the invitation flow: the product
 * name and the language menu. `brand` false leaves out the product name, for
 * a page whose heading already shows it.
 */
export function PublicTopBar({ brand = true }: { brand?: boolean }) {
  return (
    <AppTopBar
      className="topbar"
      left={
        brand ? (
          <span className="brand">
            <DelinoBrand product="OwnSand" />
          </span>
        ) : undefined
      }
      right={<LanguageSelect className="topbar-language" />}
    />
  );
}

/**
 * The unified Delino Suite top bar: app switcher, Delino / OwnSand brand,
 * organization switcher, language menu and account links.
 */
export function TopBar({ organizationId }: { organizationId?: string }) {
  const auth = useAuth();
  const { t } = useI18n();
  const { route, navigate } = useRouter();
  const orgs = useOrganizations();
  const urls = suiteAppUrls();
  const normalizedOrganizationId = organizationId?.toLowerCase();
  const selectedOrganization =
    normalizedOrganizationId === undefined
      ? undefined
      : orgs.organizations.find(
          (org) =>
            org.organizationId.toLowerCase() === normalizedOrganizationId,
        );
  const section =
    "organizationId" in route &&
    route.id !== RouteId.Sandbox &&
    route.id !== RouteId.Device
      ? route.id
      : route.id === RouteId.Sandbox
        ? RouteId.Sandboxes
        : RouteId.Devices;
  return (
    <AppTopBar
      className="topbar"
      left={
        <>
          <AppSwitcher
            label={t("nav.switchApp")}
            groupLabel={t("nav.delinoApps")}
            apps={[
              {
                id: "ownsand",
                name: "OwnSand",
                description: t("nav.apps.ownsand"),
                href: urls.ownsand,
                current: true,
              },
              {
                id: "sandrun",
                name: "SandRun",
                description: t("nav.apps.sandrun"),
                href: urls.sandrun,
              },
              {
                id: "sandcrew",
                name: "SandCrew",
                description: t("nav.apps.sandcrew"),
                href: urls.sandcrew,
              },
              {
                id: "accounts",
                name: "Delino Accounts",
                description: t("nav.apps.accounts"),
                href: urls.accounts,
              },
            ]}
          />
          <Link to="/" className="brand" aria-label="OwnSand">
            <DelinoBrand product="OwnSand" />
          </Link>
          {organizationId !== undefined &&
          orgs.isLoaded &&
          !isTerminalError(orgs.error) &&
          orgs.terminalLoadMoreError === null ? (
            <div className="org-switcher">
              <Select
                label={t("topBar.organization")}
                placeholder={t("topBar.chooseOrganization")}
                value={
                  selectedOrganization?.organizationId ??
                  // A later page can still contain the route organization.
                  (orgs.isIncomplete ? organizationId : null)
                }
                onValueChange={(value) => {
                  if (value === null) return;
                  if (value === RETRY_ORGANIZATIONS) {
                    orgs.retryLoadMore();
                    return;
                  }
                  navigate(
                    routePath({
                      id: section,
                      organizationId: value,
                    } as Parameters<typeof routePath>[0]),
                  );
                }}
              >
                {orgs.organizations.map((org) => (
                  <SelectOption
                    key={org.organizationId}
                    value={org.organizationId}
                  >
                    {org.name}
                  </SelectOption>
                ))}
                {orgs.loadMoreError ? (
                  <SelectOption value={RETRY_ORGANIZATIONS}>
                    {t("topBar.organizationsFailed")}
                  </SelectOption>
                ) : orgs.isIncomplete ? (
                  <SelectOption value={RETRY_ORGANIZATIONS} disabled>
                    {t("topBar.organizationsLoading")}
                  </SelectOption>
                ) : null}
              </Select>
            </div>
          ) : null}
        </>
      }
      right={
        <>
          <LanguageSelect className="topbar-language" />
          <nav className="topbar-links" aria-label={t("topBar.account")}>
            <a href={ACCOUNTS_URL} target="_blank" rel="noreferrer">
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
        </>
      }
    />
  );
}

/** The layout of every organization page. */
export function OrgShell({
  mockBilling = false,
  organizationId,
  children,
}: {
  mockBilling?: boolean;
  organizationId: string;
  children: ReactNode;
}) {
  const { route, mount } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const org = useQuery(OrganizationService.method.getOrganization, {
    organizationId,
  });
  const topBar = mount ? null : <TopBar organizationId={organizationId} />;
  let sidebar: ReactNode;
  let narrow = false;
  let body: ReactNode;

  if (org.isPending) {
    body = (
      <div
        className="dui-shell-skeleton-main"
        role="status"
        aria-busy="true"
        aria-label={t("orgShell.loading")}
      >
        <Skeleton height="28px" width="220px" style={{ maxWidth: "100%" }} />
        <Skeleton height="16px" width="320px" style={{ maxWidth: "100%" }} />
        <div className="dui-shell-skeleton-grid">
          <Skeleton height="96px" />
          <Skeleton height="96px" />
          <Skeleton height="96px" />
        </div>
        <Skeleton height="180px" />
      </div>
    );
  } else if (
    org.data === undefined ||
    (mount && org.isError) ||
    showsFullError(org)
  ) {
    // No loaded organization, or an error that a retry cannot fix
    // (`not_found`, `permission_denied`, `unauthenticated`): replace the
    // layout. A transient failure of a refetch keeps the layout mounted, so
    // open dialogs and typed values survive; the notice below reports it.
    narrow = true;
    body = (
      <ErrorNotice error={org.error} onRetry={() => void org.refetch()}>
        <Link to="/">{t("common.goToOrganizations")}</Link>
      </ErrorNotice>
    );
  } else {
    const organization = org.data.organization!;
    const role = organization.callerRole;
    const current =
      route.id === RouteId.Sandbox
        ? RouteId.Sandboxes
        : route.id === RouteId.Device
          ? RouteId.Devices
          : route.id;
    const allowed = visibleSections(role, !!mount);
    sidebar = (
      <AppSidebar
        className="sidenav"
        aria-label={t("orgShell.navigation")}
        header={
          <AppSidebarContextHeader
            className="sidenav-org"
            product={DelinoProduct.OwnSand}
            title="OwnSand"
            subtitle={organization.name}
            trailing={
              <Badge
                variant={
                  role === Role.OWNER
                    ? BadgeVariant.AccentSubtle
                    : BadgeVariant.Neutral
                }
              >
                {enumText(i18n, labels.role, role)}
              </Badge>
            }
          />
        }
      >
        {SIDEBAR_GROUPS.map((group) => {
          const items = allowed.filter((s) => s.group === group.id);
          if (items.length === 0) return null;
          return (
            <AppSidebarGroup key={group.id} label={t(group.label)}>
              {items.map((s) => (
                <li key={s.id}>
                  <Link
                    to={routePath({
                      id: s.id,
                      organizationId,
                    } as Parameters<typeof routePath>[0])}
                    aria-current={current === s.id ? "page" : undefined}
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
    body = (
      <OrgContext.Provider
        value={{ organizationId, name: organization.name, role, mockBilling }}
      >
        {org.error ? <RefreshFailedNotice query={org} /> : null}
        <BillingBanner
          mockBilling={mockBilling}
          organizationId={organizationId}
          role={role}
        />
        {canOpenSection(role, current, !!mount) ? (
          children
        ) : (
          <div className="notice notice-error" role="alert">
            <p>{t("orgShell.noPermission")}</p>
            <Link
              to={routePath({
                id: RouteId.Sandboxes,
                organizationId,
              })}
            >
              {t("orgShell.goToSandboxes")}
            </Link>
          </div>
        )}
      </OrgContext.Provider>
    );
  }

  return (
    <AppShell topBar={topBar} sidebar={sidebar} narrow={narrow}>
      {body}
    </AppShell>
  );
}
