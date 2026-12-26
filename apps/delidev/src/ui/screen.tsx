// SPDX-License-Identifier: Apache-2.0
import {
  AppShell,
  AppSidebar,
  AppSidebarGroup,
  AppTopBar,
  DelinoBrand,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Skeleton } from "delino-ui/skeleton";
import type { ReactNode } from "react";
import { type MessageKey, useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";

export enum NavSection {
  Sessions = "sessions",
  Inbox = "inbox",
  Runs = "runs",
  Environments = "environments",
  Settings = "settings",
}

const WORKSPACE_ITEMS: readonly { id: NavSection; title: MessageKey }[] = [
  { id: NavSection.Sessions, title: "nav.sessions" },
  { id: NavSection.Inbox, title: "nav.inbox" },
  { id: NavSection.Runs, title: "nav.runs" },
  { id: NavSection.Environments, title: "nav.environments" },
];

/** Monochrome 18px line icons matching the Delino Suite sidebar. */
export function NavIcon({ id }: { id: NavSection }) {
  switch (id) {
    case NavSection.Sessions:
      return (
        <svg
          className="nav-icon"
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
          <path d="M4 5.5A2.5 2.5 0 0 1 6.5 3h7A2.5 2.5 0 0 1 16 5.5v6A2.5 2.5 0 0 1 13.5 14H8l-4 3v-3.5V5.5Z" />
        </svg>
      );
    case NavSection.Inbox:
      return (
        <svg
          className="nav-icon"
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
          <path d="M3.5 11.5 5 4.5h10l1.5 7v4a1.5 1.5 0 0 1-1.5 1.5H5a1.5 1.5 0 0 1-1.5-1.5v-4Z" />
          <path d="M3.5 11.5h4l1 2h3l1-2h4" />
        </svg>
      );
    case NavSection.Runs:
      return (
        <svg
          className="nav-icon"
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
          <circle cx="10" cy="10" r="7" />
          <path d="m8.5 7 4.5 3-4.5 3V7Z" />
        </svg>
      );
    case NavSection.Environments:
      return (
        <svg
          className="nav-icon"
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
          <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5Z" />
          <path d="M10 10v7.5M10 10 16.5 6M10 10 3.5 6" />
        </svg>
      );
    case NavSection.Settings:
      return (
        <svg
          className="nav-icon"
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

export function ChevronIcon() {
  return (
    <svg
      className="list-chevron"
      viewBox="0 0 20 20"
      width="18"
      height="18"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="m7.5 4.5 5.5 5.5-5.5 5.5" />
    </svg>
  );
}

/** Unified Delino Suite shell for every signed-in and signed-out DeliDev screen. */
export function ShellFrame({
  active,
  orgSwitcher,
  topBarActions,
  sidebarOrg,
  narrow = false,
  children,
}: {
  active?: NavSection;
  orgSwitcher?: ReactNode;
  topBarActions?: ReactNode;
  sidebarOrg?: { name: string; product: string };
  narrow?: boolean;
  children: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <AppShell
      narrow={narrow}
      topBar={
        <AppTopBar
          className="delidev-topbar"
          left={
            <>
              <Link
                to={hrefOf(NavSection.Sessions)}
                className="delidev-brand-link"
                aria-label="DeliDev"
              >
                <DelinoBrand product="DeliDev" />
              </Link>
              {orgSwitcher ? (
                <div className="org-switcher">{orgSwitcher}</div>
              ) : null}
            </>
          }
          right={
            topBarActions ? (
              <div className="topbar-actions">{topBarActions}</div>
            ) : undefined
          }
        />
      }
      sidebar={
        <AppSidebar
          aria-label={t("app.navigation")}
          header={
            sidebarOrg ? (
              <div className="sidenav-org">
                <span className="sidenav-org-name">{sidebarOrg.name}</span>
                <Badge variant={BadgeVariant.Neutral}>
                  {sidebarOrg.product}
                </Badge>
              </div>
            ) : undefined
          }
        >
          <AppSidebarGroup label={t("nav.group.workspace")}>
            {WORKSPACE_ITEMS.map((item) => (
              <li key={item.id}>
                <Link
                  to={hrefOf(item.id)}
                  aria-current={active === item.id ? "page" : undefined}
                >
                  <NavIcon id={item.id} />
                  <span>{t(item.title)}</span>
                </Link>
              </li>
            ))}
          </AppSidebarGroup>
          <AppSidebarGroup label={t("nav.group.preferences")}>
            <li>
              <Link
                to={hrefOf(NavSection.Settings)}
                aria-current={
                  active === NavSection.Settings ? "page" : undefined
                }
              >
                <NavIcon id={NavSection.Settings} />
                <span>{t("settings.title")}</span>
              </Link>
            </li>
          </AppSidebarGroup>
        </AppSidebar>
      }
    >
      {children}
    </AppShell>
  );
}

/** Standalone Delino Suite frame without a sidebar (onboarding & browser notice). */
export function StandaloneFrame({ children }: { children: ReactNode }) {
  return (
    <AppShell
      narrow
      topBar={
        <AppTopBar
          minimal
          className="delidev-topbar"
          left={<DelinoBrand product="DeliDev" />}
        />
      }
    >
      <div className="centered-stage">{children}</div>
    </AppShell>
  );
}

export function SectionCard({
  title,
  count,
  action,
  children,
}: {
  title: string;
  count?: number;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="section">
      <div className="section-header">
        <div className="section-title-group">
          <h2 className="section-title">{title}</h2>
          {count !== undefined ? (
            <Badge variant={BadgeVariant.Neutral}>{count}</Badge>
          ) : null}
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

export function LoadingList({ rows = 3 }: { rows?: number }) {
  const { t } = useI18n();
  return (
    <div className="loading-card" aria-busy="true">
      <span className="sr-only">{t("common.loading")}</span>
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} className="loading-row">
          <div className="loading-row-lines">
            <Skeleton width={index % 2 === 0 ? "58%" : "46%"} height="16px" />
            <Skeleton width="28%" height="13px" />
          </div>
          <Skeleton width="76px" height="24px" />
        </div>
      ))}
    </div>
  );
}

/** Names and values of one item in a Delino Suite details grid. */
export function Facts({
  items,
}: {
  items: readonly (readonly [name: string, value: ReactNode])[];
}) {
  return (
    <dl className="details">
      {items
        .filter(([, value]) => value !== null && value !== undefined)
        .map(([name, value]) => (
          <div key={name} className="detail">
            <dt>{name}</dt>
            <dd>{value}</dd>
          </div>
        ))}
    </dl>
  );
}
