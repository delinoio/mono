// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type ConnectQueryKey,
  createConnectQueryKey,
} from "@connectrpc/connect-query";
import {
  type BillingAccountRole,
  BillingAccountService,
  type GetBillingAccountResponse,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type QueryKey, useQueryClient } from "@tanstack/react-query";
import {
  AppShell,
  AppSidebar,
  AppSidebarGroup,
  AppSwitcher,
  AppTopBar,
  DelinoBrand,
} from "delino-ui/app-shell";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  BillingIcon,
  ConnectionsIcon,
  DangerIcon,
  HomeIcon,
  InvoicesIcon,
  MembersIcon,
  OrganizationsIcon,
  OverviewIcon,
  PreferencesIcon,
  ProfileIcon,
  SecurityIcon,
  SessionsIcon,
  SettingsIcon,
  UsageIcon,
} from "delino-ui/icons";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuTrigger,
} from "delino-ui/menu";
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { billingAccountLabel, sharedNameAccountIds } from "../account-names.ts";
import { useAuth } from "../auth.tsx";
import { suiteAppUrls } from "../config.ts";
import { errorMessage } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { useAllPages } from "../paging.ts";
import { can, Permission } from "../roles.ts";
import {
  AccountSection,
  BillingSection,
  Link,
  RouteId,
  routePath,
  useRouter,
} from "../router.tsx";
import type { MessageKey } from "../text.ts";
import { sameBillingAccountId } from "../uuid.ts";
import { LanguageSelect } from "./language-select.tsx";

/** Small minimal monochrome line icons matching the Delino Suite shell. */
function NavIcon({ kind }: { kind: string }) {
  switch (kind) {
    case "home":
      return <HomeIcon />;
    case "billing":
      return <BillingIcon />;
    case "overview":
      return <OverviewIcon />;
    case "usage":
      return <UsageIcon />;
    case "organizations":
      return <OrganizationsIcon />;
    case "members":
      return <MembersIcon />;
    case "invoices":
      return <InvoicesIcon />;
    case "profile":
      return <ProfileIcon />;
    case "security":
      return <SecurityIcon />;
    case "sessions":
      return <SessionsIcon />;
    case "connections":
      return <ConnectionsIcon />;
    case "preferences":
      return <PreferencesIcon />;
    case "danger":
      return <DangerIcon />;
    default:
      return <SettingsIcon />;
  }
}

export const ACCOUNT_SECTIONS: readonly {
  id: AccountSection;
  title: MessageKey;
}[] = [
  { id: AccountSection.Profile, title: "nav.profile" },
  { id: AccountSection.Security, title: "nav.security" },
  { id: AccountSection.Sessions, title: "nav.sessions" },
  { id: AccountSection.Connections, title: "nav.connections" },
  { id: AccountSection.Preferences, title: "nav.preferences" },
  { id: AccountSection.Danger, title: "nav.danger" },
];

export const BILLING_SECTIONS: readonly {
  id: BillingSection;
  title: MessageKey;
  permission?: Permission;
}[] = [
  { id: BillingSection.Overview, title: "billingAccount.tab.overview" },
  { id: BillingSection.Usage, title: "billingAccount.tab.usage" },
  {
    id: BillingSection.Organizations,
    title: "billingAccount.tab.organizations",
  },
  { id: BillingSection.Members, title: "billingAccount.tab.members" },
  {
    id: BillingSection.Invoices,
    title: "billingAccount.tab.invoices",
    permission: Permission.ReadInvoices,
  },
  { id: BillingSection.Settings, title: "billingAccount.tab.settings" },
];

/** How long the switcher shows its list before a reopen reads it again. */
const SWITCHER_LIST_STALE_MS = 30_000;

enum SwitcherAction {
  Retry = "__retry",
  RetryContinuation = "__retry_continuation",
  SignIn = "__sign_in",
}

function isUnauthenticated(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unauthenticated;
}

function BillingAccountSwitcher({
  currentId,
  currentName,
  section,
}: {
  currentId: string;
  currentName?: string;
  section: BillingSection;
}) {
  const auth = useAuth();
  const queryClient = useQueryClient();
  const { navigate } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const [opened, setOpened] = useState(false);
  const menuContent = useRef<HTMLDivElement>(null);
  const detachedFocusedRow = useRef<HTMLDivElement>(null);
  const trackTransientRow = useCallback((row: HTMLDivElement | null) => {
    if (!row) return;
    return () => {
      if (row.ownerDocument.activeElement === row) {
        detachedFocusedRow.current = row;
      }
    };
  }, []);
  useLayoutEffect(() => {
    const row = detachedFocusedRow.current;
    detachedFocusedRow.current = null;
    const menu = menuContent.current;
    if (
      !row ||
      row.isConnected ||
      !menu?.hasAttribute("data-open") ||
      menu.ownerDocument.activeElement !== menu.ownerDocument.body
    )
      return;
    const firstItem = menu.querySelector<HTMLElement>(
      '[role="menuitem"]:not([aria-disabled="true"])',
    );
    (firstItem ?? menu).focus();
  });
  const accounts = useAllPages(
    BillingAccountService.method.listBillingAccounts,
    {},
    (page) => ({
      items: page.billingAccounts,
      nextPageToken: page.nextPageToken,
    }),
    (account) => account.billingAccountId,
    {
      enabled: opened,
      staleTime: SWITCHER_LIST_STALE_MS,
      refetchOnMount: false,
      refetchOnWindowFocus: false,
    },
  );
  const items = accounts.items;
  const sharedNameIds = sharedNameAccountIds(items);
  const currentItem = items.find((item) =>
    sameBillingAccountId(item.billingAccountId, currentId),
  );
  const currentItemUpdatedAt =
    currentItem === undefined
      ? 0
      : (accounts.itemUpdatedAt.get(currentItem.billingAccountId) ?? 0);
  useLayoutEffect(() => {
    if (
      currentItem === undefined ||
      currentName === undefined ||
      currentItem.name === currentName
    )
      return;
    const detailQueries = queryClient.getQueryCache().findAll({
      queryKey: createConnectQueryKey({
        schema: BillingAccountService.method.getBillingAccount,
        cardinality: undefined,
      }),
      exact: false,
      predicate: ({ queryKey }) => {
        const { input } = (queryKey as ConnectQueryKey)[1];
        const cachedId =
          input === "skipped" ? undefined : input?.billingAccountId;
        return (
          typeof cachedId === "string" &&
          sameBillingAccountId(cachedId, currentId)
        );
      },
    });
    for (const detailQuery of detailQueries) {
      // A cached switcher page can be older than an account read. Only a
      // page read newer than that account read updates the name shown by the
      // trigger and the page header.
      if (currentItemUpdatedAt <= detailQuery.state.dataUpdatedAt) continue;
      const data = detailQuery.state.data as
        GetBillingAccountResponse | { gone: unknown } | undefined;
      if (data === undefined || "gone" in data) continue;
      const billingAccount = data.billingAccount;
      if (
        billingAccount === undefined ||
        billingAccount.name === currentItem.name
      )
        continue;
      // Keep the account query's status and error so a failed background
      // refresh keeps its retry notice; this update changes only the name.
      detailQuery.setState({
        data: {
          ...data,
          billingAccount: { ...billingAccount, name: currentItem.name },
        },
      });
    }
  }, [currentId, currentItem, currentItemUpdatedAt, currentName, queryClient]);
  const name = currentName ?? currentItem?.name;
  if (name === undefined) {
    return null;
  }
  const label = billingAccountLabel({ name, billingAccountId: currentId });
  const listError = accounts.error ?? accounts.refreshError;
  return (
    <div className="account-switcher">
      <Menu
        onOpenChange={(open) => {
          if (!open) return;
          if (!opened) {
            setOpened(true);
            return;
          }
          if (
            (accounts.error !== undefined &&
              !isUnauthenticated(accounts.error)) ||
            (accounts.refreshError !== undefined &&
              !isUnauthenticated(accounts.refreshError))
          ) {
            void accounts.refetch();
          } else if (
            accounts.continuationError !== undefined &&
            !isUnauthenticated(accounts.continuationError)
          ) {
            void accounts.retryContinuation();
          } else if (
            accounts.error === undefined &&
            accounts.refreshError === undefined &&
            accounts.continuationError === undefined &&
            Date.now() - accounts.updatedAt > SWITCHER_LIST_STALE_MS
          ) {
            // The menu never refetches by itself, so a rename in another tab
            // shows only after this read. The loaded rows stay meanwhile.
            void accounts.refetch();
          }
        }}
        onAction={(value) => {
          if (value === SwitcherAction.SignIn) {
            return auth.signIn();
          }
          if (value === SwitcherAction.Retry) {
            void accounts.refetch();
            return;
          }
          if (value === SwitcherAction.RetryContinuation) {
            void accounts.retryContinuation();
            return;
          }
          if (sameBillingAccountId(value, currentId)) return;
          const next = items.find((item) =>
            sameBillingAccountId(item.billingAccountId, value),
          );
          const nextSection =
            section === BillingSection.Invoices &&
            next !== undefined &&
            !can(next.callerRole, Permission.ReadInvoices)
              ? BillingSection.Overview
              : section;
          navigate(
            routePath({
              id: RouteId.BillingAccount,
              billingAccountId: value,
              section: nextSection,
            }),
          );
        }}
      >
        <MenuTrigger
          variant={ButtonVariant.Secondary}
          size={ButtonSize.Small}
          aria-label={`${label}, ${t("nav.billingAccountSwitcher")}`}
          className="account-switcher-trigger"
        >
          <span className="account-switcher-label">{label}</span>
          <span aria-hidden="true">▾</span>
        </MenuTrigger>
        <MenuContent align="start" ref={menuContent}>
          <MenuGroup>
            <MenuGroupLabel>{t("nav.billingAccounts")}</MenuGroupLabel>
            {accounts.isPending ||
            (accounts.error !== undefined && accounts.isFetching) ? (
              <MenuItem value="__loading" disabled ref={trackTransientRow}>
                {t("billingAccounts.loading")}
              </MenuItem>
            ) : (
              <>
                {listError !== undefined ? (
                  <>
                    <MenuItem value="__error" disabled ref={trackTransientRow}>
                      {errorMessage(listError, i18n)}
                    </MenuItem>
                    {isUnauthenticated(listError) ? (
                      <MenuItem
                        value={SwitcherAction.SignIn}
                        ref={trackTransientRow}
                      >
                        {t("auth.signInWithDelino")}
                      </MenuItem>
                    ) : (
                      <MenuItem
                        value={SwitcherAction.Retry}
                        closeOnSelect={false}
                        ref={trackTransientRow}
                      >
                        {t("common.tryAgain")}
                      </MenuItem>
                    )}
                  </>
                ) : null}
                {items.map((account) => {
                  const current = sameBillingAccountId(
                    account.billingAccountId,
                    currentId,
                  );
                  return (
                    <MenuItem
                      key={account.billingAccountId}
                      value={account.billingAccountId}
                      className="account-switcher-item"
                      data-current={current ? "" : undefined}
                      aria-current={current ? "true" : undefined}
                    >
                      {billingAccountLabel(account)}
                      {current ? (
                        <span
                          className="account-switcher-current-dot"
                          aria-hidden="true"
                        />
                      ) : null}
                      {sharedNameIds.has(account.billingAccountId) ? (
                        <span className="account-switcher-id">
                          {t("billingAccounts.accountId", {
                            id: account.billingAccountId,
                          })}
                        </span>
                      ) : null}
                    </MenuItem>
                  );
                })}
                {accounts.isLoadingMore ||
                (accounts.continuationError !== undefined &&
                  accounts.isFetching) ? (
                  <MenuItem
                    value="__loading_more"
                    disabled
                    ref={trackTransientRow}
                  >
                    {t("common.loadingMore")}
                  </MenuItem>
                ) : accounts.continuationError !== undefined ? (
                  isUnauthenticated(accounts.continuationError) ? (
                    <MenuItem
                      value={SwitcherAction.SignIn}
                      ref={trackTransientRow}
                    >
                      {t("auth.signInWithDelino")}
                    </MenuItem>
                  ) : (
                    <MenuItem
                      value={SwitcherAction.RetryContinuation}
                      closeOnSelect={false}
                      ref={trackTransientRow}
                    >
                      {t("common.tryAgain")}
                    </MenuItem>
                  )
                ) : null}
              </>
            )}
          </MenuGroup>
        </MenuContent>
      </Menu>
    </div>
  );
}

/** The unified Delino Suite top bar for Delino Accounts. */
export function TopBar({
  billingAccount,
}: {
  billingAccount?: {
    id: string;
    name?: string;
    section: BillingSection;
  };
}) {
  const auth = useAuth();
  const { route } = useRouter();
  const { t } = useI18n();
  const urls = suiteAppUrls();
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
                description: t("home.services.ownsand"),
                href: urls.ownsand,
              },
              {
                id: "sandrun",
                name: "SandRun",
                description: t("home.services.sandrun"),
                href: urls.sandrun,
              },
              {
                id: "sandcrew",
                name: "SandCrew",
                description: t("home.services.sandcrew"),
                href: urls.sandcrew,
              },
              {
                id: "accounts",
                name: "Delino Accounts",
                description: t("home.description"),
                href: urls.accounts,
                current: true,
              },
            ]}
          />
          <Link
            to={routePath({ id: RouteId.Home })}
            className="brand"
            aria-label="Delino Accounts"
          >
            <DelinoBrand product="Accounts" />
          </Link>
          {billingAccount !== undefined && auth.isAuthenticated ? (
            <BillingAccountSwitcher
              currentId={billingAccount.id}
              currentName={billingAccount.name}
              section={billingAccount.section}
            />
          ) : null}
        </>
      }
      right={
        <nav className="topbar-links" aria-label={t("nav.main")}>
          {!auth.isAuthenticated ? (
            <Link
              to={routePath({ id: RouteId.Billing })}
              aria-current={route.id === RouteId.Billing ? "page" : undefined}
            >
              {t("nav.billing")}
            </Link>
          ) : null}
          <LanguageSelect />
          {auth.isAuthenticated && !auth.signOutFailed ? (
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              pendingAnnouncement={t("common.loading")}
              onClick={() => auth.signOut()}
            >
              {t("nav.signOut")}
            </Button>
          ) : null}
        </nav>
      }
    />
  );
}

function AccountsSidebar({
  billingAccount,
}: {
  billingAccount?: {
    id: string;
    role: BillingAccountRole;
    section: BillingSection;
  };
}) {
  const { route } = useRouter();
  const { lang, t } = useI18n();
  const homeItem = useRef<HTMLLIElement>(null);
  // Adjust only the strip. `scrollIntoView` could also scroll the page.
  useLayoutEffect(() => {
    const strip = homeItem.current?.closest<HTMLElement>(".dui-sidebar-groups");
    if (!strip) return;

    const reveal = (element: Element) => {
      const visible = strip.getBoundingClientRect();
      const item = element.getBoundingClientRect();
      if (item.left < visible.left) {
        strip.scrollLeft -= visible.left - item.left;
      } else if (item.right > visible.right) {
        strip.scrollLeft += item.right - visible.right;
      }
    };
    const revealSelected = () => {
      const selected = strip.querySelector('a[aria-current="page"]');
      if (selected) reveal(selected);
    };
    // The browser treats a partially visible link as already in view, so
    // keyboard focus can stop on a clipped link whose label is offscreen.
    const revealFocused = (event: Event) => {
      const target = event.target;
      if (!(target instanceof Element)) return;
      const link = target.closest("a, button");
      if (link) reveal(link);
    };

    revealSelected();
    strip.addEventListener("focusin", revealFocused);
    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== "undefined") {
      // The sidebar can collapse or narrow while the route stays the same.
      observer = new ResizeObserver(revealSelected);
      observer.observe(strip);
    }
    return () => {
      strip.removeEventListener("focusin", revealFocused);
      observer?.disconnect();
    };
  }, [route, billingAccount?.role, billingAccount?.section, lang]);
  return (
    <AppSidebar aria-label={t("nav.accountsNavigation")}>
      <AppSidebarGroup>
        <li ref={homeItem}>
          <Link
            to={routePath({ id: RouteId.Home })}
            aria-current={route.id === RouteId.Home ? "page" : undefined}
          >
            <NavIcon kind="home" />
            <span>{t("nav.home")}</span>
          </Link>
        </li>
      </AppSidebarGroup>
      <AppSidebarGroup label={t("nav.accountGroup")}>
        {ACCOUNT_SECTIONS.map((item) => (
          <li key={item.id}>
            <Link
              to={routePath({ id: RouteId.Account, section: item.id })}
              aria-current={
                route.id === RouteId.Account && route.section === item.id
                  ? "page"
                  : undefined
              }
            >
              <NavIcon kind={item.id} />
              <span>{t(item.title)}</span>
            </Link>
          </li>
        ))}
      </AppSidebarGroup>
      <AppSidebarGroup label={t("nav.billingGroup")}>
        <li>
          <Link
            to={routePath({ id: RouteId.Billing })}
            aria-current={route.id === RouteId.Billing ? "page" : undefined}
          >
            <NavIcon kind="billing" />
            <span>{t("nav.billingAccounts")}</span>
          </Link>
        </li>
      </AppSidebarGroup>
      {billingAccount !== undefined ? (
        <AppSidebarGroup label={t("nav.billingAccountGroup")}>
          {BILLING_SECTIONS.filter(
            (item) =>
              item.permission === undefined ||
              can(billingAccount.role, item.permission),
          ).map((item) => (
            <li key={item.id}>
              <Link
                to={routePath({
                  id: RouteId.BillingAccount,
                  billingAccountId: billingAccount.id,
                  section: item.id,
                })}
                aria-current={
                  billingAccount.section === item.id ? "page" : undefined
                }
              >
                <NavIcon kind={item.id} />
                <span>{t(item.title)}</span>
              </Link>
            </li>
          ))}
        </AppSidebarGroup>
      ) : null}
    </AppSidebar>
  );
}

/** A page framed in the unified Delino Suite shell. */
export function Page({
  children,
  narrow = false,
  showSidebar = false,
  billingAccount,
}: {
  children: ReactNode;
  narrow?: boolean;
  showSidebar?: boolean;
  billingAccount?: {
    id: string;
    name?: string;
    role?: BillingAccountRole;
    section: BillingSection;
  };
}) {
  const auth = useAuth();
  const { t } = useI18n();
  const sidebar = showSidebar ? (
    <AccountsSidebar
      billingAccount={
        billingAccount !== undefined && billingAccount.role !== undefined
          ? {
              id: billingAccount.id,
              role: billingAccount.role,
              section: billingAccount.section,
            }
          : undefined
      }
    />
  ) : undefined;
  return (
    <AppShell
      topBar={<TopBar billingAccount={billingAccount} />}
      sidebar={sidebar}
      narrow={narrow}
    >
      {auth.signOutFailed ? (
        <div className="notice notice-error" role="alert">
          <p>{t("auth.sharedSignOutFailed")}</p>
          <Button
            variant={ButtonVariant.Secondary}
            pendingAnnouncement={t("common.loading")}
            onClick={auth.signOut}
          >
            {t("auth.retrySignOut")}
          </Button>
        </div>
      ) : null}
      {children}
    </AppShell>
  );
}

interface BillingAccountContextValue {
  billingAccountId: string;
  name: string;
  /** The role of the signed-in user in the billing account. */
  role: BillingAccountRole;
  queryKey: QueryKey;
  readVersion: number;
}

const BillingAccountContext = createContext<
  BillingAccountContextValue | undefined
>(undefined);

export const BillingAccountProvider = BillingAccountContext.Provider;

/** The billing account of the current page and the caller's role in it. */
export function useBillingAccount(): BillingAccountContextValue {
  const value = useContext(BillingAccountContext);
  if (value === undefined) {
    throw new Error("useBillingAccount needs a billing account page");
  }
  return value;
}
