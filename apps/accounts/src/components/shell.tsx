// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import type { QueryKey } from "@tanstack/react-query";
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
import { sharedNameAccountIds } from "../account-names.ts";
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
          <path d="M3 9.5 10 3l7 6.5" />
          <path d="M5 8.5V17h10V8.5" />
        </svg>
      );
    case "billing":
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
          <rect x="2.5" y="4.5" width="15" height="11" rx="2" />
          <path d="M2.5 8.5h15" />
        </svg>
      );
    case "overview":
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
          <rect x="3" y="3" width="6" height="6" rx="1.2" />
          <rect x="11" y="3" width="6" height="6" rx="1.2" />
          <rect x="3" y="11" width="6" height="6" rx="1.2" />
          <rect x="11" y="11" width="6" height="6" rx="1.2" />
        </svg>
      );
    case "usage":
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
          <path d="M4 15.5V9.5M10 15.5V4.5M16 15.5V12" />
        </svg>
      );
    case "organizations":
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
          <rect x="7" y="3" width="6" height="4" rx="1" />
          <rect x="2.5" y="13" width="5" height="4" rx="1" />
          <rect x="12.5" y="13" width="5" height="4" rx="1" />
          <path d="M10 7v3M5 13v-2a1 1 0 0 1 1-1h8a1 1 0 0 1 1 1v2" />
        </svg>
      );
    case "members":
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
    case "invoices":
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
          <path d="M5 3h10v14l-2.5-1.5L10 17l-2.5-1.5L5 17V3z" />
          <path d="M7.5 7.5h5M7.5 11h5" />
        </svg>
      );
    case "profile":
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
          <circle cx="10" cy="7" r="3" />
          <path d="M4.5 16.5c0-2.7 2.5-4.5 5.5-4.5s5.5 1.8 5.5 4.5" />
        </svg>
      );
    case "security":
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
          <path d="M10 2.5 16 5v4.5c0 3.7-2.5 6.8-6 8-3.5-1.2-6-4.3-6-8V5l6-2.5z" />
          <path d="m7.5 10 1.8 1.8 3.4-3.6" />
        </svg>
      );
    case "sessions":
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
          <rect x="3" y="4" width="14" height="9.5" rx="1.5" />
          <path d="M2 16h16" />
        </svg>
      );
    case "connections":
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
          <path d="M8.5 11.5 11.5 8.5" />
          <path d="M7.5 8.5 6 10a2.8 2.8 0 0 0 4 4l1.5-1.5" />
          <path d="M12.5 11.5 14 10a2.8 2.8 0 0 0-4-4L8.5 7.5" />
        </svg>
      );
    case "preferences":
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
          <path d="M3 6h14M3 10h14M3 14h14" />
          <circle cx="7" cy="6" r="1.5" fill="currentColor" />
          <circle cx="13" cy="10" r="1.5" fill="currentColor" />
          <circle cx="8" cy="14" r="1.5" fill="currentColor" />
        </svg>
      );
    case "danger":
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
          <path d="M10 3.2 17 16H3L10 3.2z" />
          <path d="M10 8v3.5M10 14h.01" />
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
  const label =
    currentName ??
    items.find((item) => sameBillingAccountId(item.billingAccountId, currentId))
      ?.name;
  if (!label) {
    return null;
  }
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
            ) : accounts.error !== undefined ? (
              <>
                <MenuItem value="__error" disabled ref={trackTransientRow}>
                  {errorMessage(accounts.error, i18n)}
                </MenuItem>
                {isUnauthenticated(accounts.error) ? (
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
            ) : (
              <>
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
                      {account.name}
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
  // On a narrow viewport the sidebar is a horizontally scrolling strip that a
  // page load leaves at its start, so bring the selected item into view. Only
  // the strip moves: `scrollIntoView` could also scroll the page. The billing
  // account items appear after the role loads, and a language switch changes
  // the item widths.
  useLayoutEffect(() => {
    const strip = homeItem.current?.closest(".dui-sidebar-groups");
    const selected = strip?.querySelector('a[aria-current="page"]');
    if (!strip || !selected) return;
    const visible = strip.getBoundingClientRect();
    const item = selected.getBoundingClientRect();
    if (item.left < visible.left) {
      strip.scrollLeft -= visible.left - item.left;
    } else if (item.right > visible.right) {
      strip.scrollLeft += item.right - visible.right;
    }
  }, [route, billingAccount?.role, billingAccount?.section, lang]);
  return (
    <AppSidebar
      aria-label={t(
        billingAccount === undefined
          ? "nav.accountSections"
          : "billingAccount.sections",
      )}
    >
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

export interface BillingAccountContextValue {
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
