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
import { Card, CardHeader } from "delino-ui/card";
import {
  DetailItem,
  DetailList,
  DetailListVariant,
} from "delino-ui/detail-list";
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
import {
  BillingIcon,
  ChevronRightIcon,
  DevicesIcon,
  InboxIcon,
  MembersIcon,
  MoreHorizontalIcon,
  SandboxesIcon,
  SettingsIcon,
  TerminalIcon,
  WorkflowsIcon,
} from "delino-ui/icons";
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
];

const MOBILE_MORE_ITEMS: readonly { id: NavSection; title: MessageKey }[] = [
  { id: NavSection.Workflows, title: "nav.workflows" },
  { id: NavSection.Admin, title: "nav.admin" },
  { id: NavSection.Billing, title: "nav.billing" },
  { id: NavSection.Settings, title: "settings.title" },
];

/** Monochrome 18px line icons matching the Delino Suite sidebar. */
export function NavIcon({ id }: { id: NavSection }) {
  switch (id) {
    case NavSection.Inbox:
      return <InboxIcon className="nav-icon" />;
    case NavSection.Sessions:
      return <TerminalIcon className="nav-icon" />;
    case NavSection.Workflows:
      return <WorkflowsIcon className="nav-icon" />;
    case NavSection.Compute:
      return <DevicesIcon className="nav-icon" />;
    case NavSection.Environments:
      return <SandboxesIcon className="nav-icon" />;
    case NavSection.Admin:
      return <MembersIcon className="nav-icon" />;
    case NavSection.Billing:
      return <BillingIcon className="nav-icon" />;
    case NavSection.Settings:
      return <SettingsIcon className="nav-icon" />;
  }
}

export function ChevronIcon() {
  return <ChevronRightIcon className="list-chevron" />;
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
    ? hrefOf("sessions", "new")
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
          <MoreHorizontalIcon className="nav-icon" />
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
  count?: number | string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <Card className="section">
      <CardHeader
        className="section-header"
        title={title}
        count={count}
        action={action}
      />
      {children}
    </Card>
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
    <DetailList variant={DetailListVariant.Flat} className="details">
      {items
        .filter(([, value]) => value !== null && value !== undefined)
        .map(([name, value]) => (
          <DetailItem key={name} className="detail" term={name}>
            {value}
          </DetailItem>
        ))}
    </DetailList>
  );
}
