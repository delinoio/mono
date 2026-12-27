// SPDX-License-Identifier: Apache-2.0
import {
  OrganizationKind,
  Product as AccountsProduct,
} from "@delino/accounts-protos/v1/organization_pb";
import {
  AppShell,
  AppSidebar,
  AppSidebarGroup,
  AppTopBar,
  DelinoBrand,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerTitle,
} from "delino-ui/drawer";
import { Select, SelectOption } from "delino-ui/select";
import { Skeleton } from "delino-ui/skeleton";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { type ReactNode, useState } from "react";
import { formatCredits } from "../api.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { CommandPalette } from "./command-palette.tsx";

export enum NavSection {
  Inbox = "inbox",
  Sessions = "sessions",
  Workflows = "workflows",
  Compute = "compute",
  Environments = "environments",
  Gateway = "gateway",
  Admin = "admin",
  Billing = "billing",
  Settings = "settings",
}

const WORK_ITEMS: readonly {
  id: NavSection;
  title: MessageKey;
  product?: AccountsProduct;
}[] = [
  { id: NavSection.Inbox, title: "nav.inbox" },
  {
    id: NavSection.Sessions,
    title: "nav.sessions",
    product: AccountsProduct.SANDCREW,
  },
  {
    id: NavSection.Workflows,
    title: "nav.workflows",
    product: AccountsProduct.SANDFLOW,
  },
];

const INFRA_ITEMS: readonly {
  id: NavSection;
  title: MessageKey;
  product?: AccountsProduct;
}[] = [
  {
    id: NavSection.Compute,
    title: "nav.compute",
    product: AccountsProduct.SANDRUN,
  },
  {
    id: NavSection.Environments,
    title: "nav.environments",
    product: AccountsProduct.OWNSAND,
  },
  {
    id: NavSection.Gateway,
    title: "nav.gateway",
    product: AccountsProduct.GATEWAY,
  },
];

const MOBILE_MORE_ITEMS: readonly { id: NavSection; title: MessageKey }[] = [
  { id: NavSection.Workflows, title: "nav.workflows" },
  { id: NavSection.Gateway, title: "nav.gateway" },
  { id: NavSection.Admin, title: "nav.admin" },
  { id: NavSection.Billing, title: "nav.billing" },
  { id: NavSection.Settings, title: "settings.title" },
];

/** Monochrome 18px line icons matching the Delino Suite sidebar. */
export function NavIcon({ id }: { id: NavSection }) {
  const common = {
    className: "nav-icon",
    viewBox: "0 0 20 20",
    width: 18,
    height: 18,
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.7,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    "aria-hidden": true as const,
  };
  switch (id) {
    case NavSection.Inbox:
      return (
        <svg {...common}>
          <path d="M3.5 11.5 5 4.5h10l1.5 7v4a1.5 1.5 0 0 1-1.5 1.5H5a1.5 1.5 0 0 1-1.5-1.5v-4Z" />
          <path d="M3.5 11.5h4l1 2h3l1-2h4" />
        </svg>
      );
    case NavSection.Sessions:
      return (
        <svg {...common}>
          <rect x="3" y="4" width="14" height="12" rx="2.5" />
          <path d="m6.5 8.5 2.5 2-2.5 2M10.5 12.5h3" />
        </svg>
      );
    case NavSection.Workflows:
      return (
        <svg {...common}>
          <circle cx="5" cy="5.5" r="2" />
          <circle cx="15" cy="5.5" r="2" />
          <circle cx="10" cy="14.5" r="2" />
          <path d="M7 5.5h6M6.2 7.2 8.8 12.8M13.8 7.2l-2.6 5.6" />
        </svg>
      );
    case NavSection.Compute:
      return (
        <svg {...common}>
          <rect x="3.5" y="4" width="13" height="5" rx="1.5" />
          <rect x="3.5" y="11" width="13" height="5" rx="1.5" />
          <circle cx="6.5" cy="6.5" r="0.8" fill="currentColor" stroke="none" />
          <circle
            cx="6.5"
            cy="13.5"
            r="0.8"
            fill="currentColor"
            stroke="none"
          />
        </svg>
      );
    case NavSection.Environments:
      return (
        <svg {...common}>
          <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5Z" />
          <path d="M10 10v7.5M10 10 16.5 6M10 10 3.5 6" />
        </svg>
      );
    case NavSection.Gateway:
      return (
        <svg {...common}>
          <path d="M10 3v4M10 13v4M3 10h4M13 10h4M5.5 5.5l2.2 2.2M12.3 12.3l2.2 2.2M14.5 5.5l-2.2 2.2M7.7 12.3l-2.2 2.2" />
          <circle cx="10" cy="10" r="2.2" />
        </svg>
      );
    case NavSection.Admin:
      return (
        <svg {...common}>
          <circle cx="8" cy="7" r="2.5" />
          <path d="M3.5 16a4.5 4.5 0 0 1 9 0" />
          <circle cx="14.5" cy="8" r="1.8" />
          <path d="M13.5 16a3.5 3.5 0 0 1 3.5-3.3" />
        </svg>
      );
    case NavSection.Billing:
      return (
        <svg {...common}>
          <rect x="2.8" y="4.8" width="14.4" height="10.4" rx="2" />
          <path d="M2.8 8.5h14.4M6 12h3" />
        </svg>
      );
    case NavSection.Settings:
      return (
        <svg {...common}>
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

/** Unified DeliDev 2.0 cockpit shell: zero external browser links, global org switcher, ⌘K search, and mobile 5-tab bar. */
export function ShellFrame({
  active,
  narrow = false,
  fullBleed = false,
  children,
}: {
  active?: NavSection;
  narrow?: boolean;
  fullBleed?: boolean;
  children: ReactNode;
}) {
  const { t, lang } = useI18n();
  const workspace = useWorkspace();
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const [createOrgOpen, setCreateOrgOpen] = useState(false);
  const [orgName, setOrgName] = useState("");
  const [orgSlug, setOrgSlug] = useState("");

  const activeOrg = workspace.selectedOrg;
  const creditPill =
    workspace.creditBalanceMicros !== undefined
      ? t("billing.creditsShort", {
          amount: formatCredits(workspace.creditBalanceMicros, lang),
        })
      : undefined;

  const newSessionTarget = activeOrg
    ? hrefOf("sessions", activeOrg.organizationId, "new")
    : hrefOf("sessions");

  const renderOrgSwitcher = (options?: {
    className?: string;
    onSelected?: () => void;
    onCreateOrg?: () => void;
  }) =>
    workspace.session && workspace.organizations.length > 0 && activeOrg ? (
      <div
        className={
          options?.className
            ? `sidebar-org-box ${options.className}`
            : "sidebar-org-box"
        }
      >
        <div className="sidebar-org-select-wrap">
          <Select
            label={t("shell.organization")}
            value={activeOrg.organizationId}
            onValueChange={(value) => {
              if (!value || value === activeOrg.organizationId) return;
              workspace.selectOrg(value);
              options?.onSelected?.();
            }}
          >
            {workspace.organizations.map((org) => (
              <SelectOption
                key={org.organizationId}
                value={org.organizationId}
                label={org.name}
              >
                {org.name}
              </SelectOption>
            ))}
          </Select>
        </div>
        <div className="sidebar-org-meta">
          <Badge variant={BadgeVariant.Neutral}>
            {activeOrg.kind === OrganizationKind.PERSONAL
              ? t("org.kind.personal")
              : t("org.kind.team")}
          </Badge>
          <button
            type="button"
            className="text-action-btn"
            onClick={() => {
              if (options?.onCreateOrg) {
                options.onCreateOrg();
              } else {
                setCreateOrgOpen(true);
              }
            }}
          >
            + {t("org.new")}
          </button>
        </div>
      </div>
    ) : undefined;

  const orgSwitcher = renderOrgSwitcher();

  return (
    <>
      <AppShell
        narrow={narrow}
        className={
          fullBleed ? "delidev-shell delidev-shell-bleed" : "delidev-shell"
        }
        topBar={
          <AppTopBar
            className="delidev-topbar"
            left={
              <Link
                to={hrefOf(NavSection.Sessions)}
                className="delidev-brand-link"
                aria-label="DeliDev"
              >
                <DelinoBrand product="DeliDev" />
              </Link>
            }
            right={
              <div className="topbar-controls">
                <button
                  type="button"
                  className="topbar-search-btn"
                  onClick={() => setPaletteOpen(true)}
                  aria-label={t("palette.open")}
                >
                  <span className="topbar-search-text">
                    {t("palette.placeholder")}
                  </span>
                  <kbd className="topbar-kbd">⌘K</kbd>
                </button>
                <div className="topbar-actions">
                  {workspace.session ? (
                    <span className="sync-pill" aria-live="polite">
                      <span className="sync-dot" aria-hidden="true" />
                      <span>{t("shell.synced")}</span>
                    </span>
                  ) : null}
                  <Link
                    to={hrefOf(NavSection.Inbox)}
                    className="topbar-icon-link"
                    aria-label={t("nav.inbox")}
                  >
                    <NavIcon id={NavSection.Inbox} />
                    {workspace.inboxCount > 0 ? (
                      <span className="topbar-badge-dot" aria-hidden="true" />
                    ) : null}
                  </Link>
                  {workspace.session ? (
                    <>
                      <Button
                        size={ButtonSize.Small}
                        onClick={() => navigate(newSessionTarget)}
                      >
                        + {t("nav.newSession")}
                      </Button>
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() => void workspace.signOut()}
                      >
                        {t("shell.signOut")}
                      </Button>
                    </>
                  ) : null}
                </div>
              </div>
            }
          />
        }
        sidebar={
          <AppSidebar
            aria-label={t("app.navigation")}
            className="delidev-sidebar"
            header={orgSwitcher}
            footer={
              <ul className="dui-sidebar-list sidebar-footer-list" role="list">
                <li>
                  <Link
                    to={hrefOf(NavSection.Admin)}
                    aria-current={
                      active === NavSection.Admin ? "page" : undefined
                    }
                  >
                    <NavIcon id={NavSection.Admin} />
                    <span>{t("nav.admin")}</span>
                  </Link>
                </li>
                <li>
                  <Link
                    to={hrefOf(NavSection.Billing)}
                    aria-current={
                      active === NavSection.Billing ? "page" : undefined
                    }
                  >
                    <NavIcon id={NavSection.Billing} />
                    <span className="sidebar-item-label">
                      <span>{t("nav.billing")}</span>
                      {creditPill ? (
                        <Badge variant={BadgeVariant.Neutral}>
                          {creditPill}
                        </Badge>
                      ) : null}
                    </span>
                  </Link>
                </li>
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
              </ul>
            }
          >
            <AppSidebarGroup label={t("nav.group.work")}>
              {WORK_ITEMS.filter(
                (item) =>
                  !workspace.session ||
                  !item.product ||
                  workspace.hasProductAccess(item.product),
              ).map((item) => (
                <li key={item.id}>
                  <Link
                    to={hrefOf(item.id)}
                    aria-current={active === item.id ? "page" : undefined}
                  >
                    <NavIcon id={item.id} />
                    <span className="sidebar-item-label">
                      <span>{t(item.title)}</span>
                      {item.id === NavSection.Inbox &&
                      workspace.inboxCount > 0 ? (
                        <Badge variant={BadgeVariant.Warning}>
                          {workspace.inboxCount}
                        </Badge>
                      ) : null}
                    </span>
                  </Link>
                </li>
              ))}
            </AppSidebarGroup>
            <AppSidebarGroup label={t("nav.group.infrastructure")}>
              {INFRA_ITEMS.filter(
                (item) =>
                  !workspace.session ||
                  !item.product ||
                  workspace.hasProductAccess(item.product),
              ).map((item) => (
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
          </AppSidebar>
        }
      >
        {children}
      </AppShell>

      {/* Mobile 5-tab bottom bar (<= 760px) */}
      <nav className="mobile-tabbar" aria-label={t("app.navigation")}>
        <Link
          to={hrefOf(NavSection.Inbox)}
          className="mobile-tab"
          aria-current={active === NavSection.Inbox ? "page" : undefined}
        >
          <span className="mobile-tab-icon-wrap">
            <NavIcon id={NavSection.Inbox} />
            {workspace.inboxCount > 0 ? (
              <span className="mobile-tab-badge">{workspace.inboxCount}</span>
            ) : null}
          </span>
          <span>{t("nav.inbox")}</span>
        </Link>
        <Link
          to={hrefOf(NavSection.Sessions)}
          className="mobile-tab"
          aria-current={active === NavSection.Sessions ? "page" : undefined}
        >
          <NavIcon id={NavSection.Sessions} />
          <span>{t("nav.sessions")}</span>
        </Link>
        <Link
          to={hrefOf(NavSection.Compute)}
          className="mobile-tab"
          aria-current={active === NavSection.Compute ? "page" : undefined}
        >
          <NavIcon id={NavSection.Compute} />
          <span>{t("nav.compute")}</span>
        </Link>
        <Link
          to={hrefOf(NavSection.Environments)}
          className="mobile-tab"
          aria-current={active === NavSection.Environments ? "page" : undefined}
        >
          <NavIcon id={NavSection.Environments} />
          <span>{t("nav.envsShort")}</span>
        </Link>
        <button
          type="button"
          className="mobile-tab"
          aria-expanded={moreOpen}
          onClick={() => setMoreOpen(true)}
        >
          <svg
            className="nav-icon"
            viewBox="0 0 20 20"
            width="18"
            height="18"
            fill="currentColor"
            aria-hidden="true"
          >
            <circle cx="5" cy="10" r="1.5" />
            <circle cx="10" cy="10" r="1.5" />
            <circle cx="15" cy="10" r="1.5" />
          </svg>
          <span>{t("nav.more")}</span>
        </button>
      </nav>

      <Drawer open={moreOpen} onOpenChange={setMoreOpen} side="bottom">
        <DrawerContent>
          <DrawerTitle>{t("nav.more")}</DrawerTitle>
          <DrawerDescription>{t("nav.moreDescription")}</DrawerDescription>
          {renderOrgSwitcher({
            className: "more-sheet-org-box",
            onSelected: () => setMoreOpen(false),
            onCreateOrg: () => {
              setMoreOpen(false);
              setCreateOrgOpen(true);
            },
          })}
          <ul className="list more-sheet-list">
            {MOBILE_MORE_ITEMS.map((item) => (
              <li key={item.id} className="list-row list-row-link">
                <Link
                  to={hrefOf(item.id)}
                  className="list-link"
                  onClick={() => setMoreOpen(false)}
                >
                  <span className="more-sheet-row">
                    <NavIcon id={item.id} />
                    <span>{t(item.title)}</span>
                  </span>
                  <ChevronIcon />
                </Link>
              </li>
            ))}
          </ul>
        </DrawerContent>
      </Drawer>

      <Dialog open={createOrgOpen} onOpenChange={setCreateOrgOpen}>
        <DialogContent>
          <DialogTitle>{t("org.createTitle")}</DialogTitle>
          <DialogDescription>{t("org.createDescription")}</DialogDescription>
          <form
            className="form"
            onSubmit={(event) => {
              event.preventDefault();
              if (!orgName.trim() || !orgSlug.trim()) return;
              void workspace
                .createOrganization({
                  name: orgName.trim(),
                  slug: orgSlug.trim().toLowerCase(),
                })
                .then(() => {
                  setOrgName("");
                  setOrgSlug("");
                  setCreateOrgOpen(false);
                  toast.success(t("org.created"));
                })
                .catch(() => toast.error(t("error.internal")));
            }}
          >
            <TextField
              label={t("org.name")}
              value={orgName}
              onValueChange={(value) => {
                setOrgName(value);
                if (!orgSlug) {
                  setOrgSlug(
                    value
                      .toLowerCase()
                      .replace(/[^a-z0-9]+/g, "-")
                      .replace(/^-|-$/g, ""),
                  );
                }
              }}
              required
              autoFocus
            />
            <TextField
              label={t("org.slug")}
              value={orgSlug}
              onValueChange={setOrgSlug}
              required
              description={t("org.slugHelp")}
            />
            <DialogActions>
              <DialogClose variant={ButtonVariant.Secondary}>
                {t("common.cancel")}
              </DialogClose>
              <Button
                type="submit"
                disabled={
                  workspace.creatingOrganization ||
                  !orgName.trim() ||
                  !orgSlug.trim()
                }
              >
                {t("org.create")}
              </Button>
            </DialogActions>
          </form>
        </DialogContent>
      </Dialog>

      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} />
    </>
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
