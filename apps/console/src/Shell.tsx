// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import {
  OrganizationKind,
  OrganizationRole,
  type Organization,
} from "@delino/accounts-protos/v1/organization_pb";
import {
  AppSidebar,
  AppSidebarContextHeader,
  AppSidebarGroup,
  AppTopBar,
  DelinoLogoMark,
  DelinoProduct,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Drawer,
  DrawerClose,
  DrawerContent,
  DrawerTitle,
} from "delino-ui/drawer";
import {
  BillingIcon,
  ChevronDownIcon as DelinoChevronDownIcon,
  ExternalLinkIcon,
  LockIcon as DelinoLockIcon,
  MailIcon as DelinoMailIcon,
  MembersIcon,
  MoreHorizontalIcon as DelinoMoreHorizontalIcon,
  OrgPersonalIcon,
  OrgTeamIcon,
  OverviewIcon,
  PlusIcon as DelinoPlusIcon,
  SecurityIcon,
  ShieldAlertIcon as DelinoShieldAlertIcon,
} from "delino-ui/icons";
import { LanguageSelect as DelinoLanguageSelect } from "delino-ui/language-select";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "delino-ui/menu";
import { Fragment, useEffect, useRef, useState } from "react";
import {
  access,
  organizationPath,
  products,
  type ProductEntry,
} from "./catalog.ts";
import { type MessageKey, useI18n } from "./i18n.ts";
import { followConsoleLink, navigateConsole } from "./navigation.ts";
import { useMediaQuery } from "./shared/use-media-query.ts";

export {
  CreateOrganizationDialog,
  type CreateOrganizationDialogProps,
} from "./CreateOrganizationDialog.tsx";

export const ACCOUNTS_ORIGIN = "https://accounts.delino.io";
export const ACCOUNTS_BILLING_URL = `${ACCOUNTS_ORIGIN}/billing`;

function productActivationDescriptionId(
  scope: "menu" | "sidebar",
  path: ProductEntry["path"],
) {
  return `console-${scope}-product-activation-${path}`;
}

function timestampDate(timestamp: Timestamp | undefined): Date | undefined {
  if (!timestamp) return undefined;
  const millis =
    Number(timestamp.seconds) * 1000 + Math.floor(timestamp.nanos / 1_000_000);
  if (!Number.isFinite(millis) || millis <= 0) return undefined;
  return new Date(millis);
}

export function formatTimestamp(
  timestamp: Timestamp | undefined,
  lang: string,
): string | undefined {
  const date = timestampDate(timestamp);
  if (!date) return undefined;
  return new Intl.DateTimeFormat(lang, { dateStyle: "medium" }).format(date);
}

export function formatDateTime(
  timestamp: Timestamp | undefined,
  lang: string,
): string | undefined {
  const date = timestampDate(timestamp);
  if (!date) return undefined;
  return new Intl.DateTimeFormat(lang, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

export function orgRoleKey(role: OrganizationRole): MessageKey {
  switch (role) {
    case OrganizationRole.OWNER:
      return "owner";
    case OrganizationRole.ADMIN:
      return "admin";
    default:
      return "member";
  }
}

export function userInitials(userId: string): string {
  const cleaned = userId.replace(/^usr_/i, "").replace(/[^a-zA-Z0-9]/g, "");
  if (cleaned.length >= 2) return cleaned.slice(0, 2).toUpperCase();
  if (cleaned.length === 1) return cleaned.toUpperCase();
  return "?";
}

function ChevronDownIcon() {
  return <DelinoChevronDownIcon className="console-chevron" />;
}

export function ExternalArrowIcon() {
  return <ExternalLinkIcon size={13} />;
}

function OrgKindIcon({ kind }: { kind: OrganizationKind }) {
  return kind === OrganizationKind.PERSONAL ? (
    <OrgPersonalIcon size={15} />
  ) : (
    <OrgTeamIcon size={15} />
  );
}

function NavIcon({
  kind,
}: {
  kind: "overview" | "members" | "permissions" | "billing";
}) {
  switch (kind) {
    case "overview":
      return <OverviewIcon size={17} />;
    case "members":
      return <MembersIcon size={17} />;
    case "permissions":
      return <SecurityIcon size={17} />;
    case "billing":
      return <BillingIcon size={17} />;
  }
}

export function LockIcon() {
  return <DelinoLockIcon size={12} />;
}

export function MailIcon() {
  return <DelinoMailIcon size={24} />;
}

export function ShieldAlertIcon() {
  return <DelinoShieldAlertIcon size={22} />;
}

export function PlusIcon() {
  return <DelinoPlusIcon size={14} />;
}

function MoreHorizontalIcon() {
  return <DelinoMoreHorizontalIcon />;
}

function LanguageSelect({
  showLabel = false,
  failedLanguage,
  onLanguageChange,
}: {
  showLabel?: boolean;
  failedLanguage: string | null;
  onLanguageChange: (language: string) => void;
}) {
  const { t, lang, locales, pendingLanguage } = useI18n();
  const failedLabel =
    locales.find((locale) => locale.lang === failedLanguage)?.label ??
    failedLanguage;
  return (
    <DelinoLanguageSelect
      className={
        showLabel
          ? "topbar-language topbar-language-labeled"
          : "topbar-language"
      }
      label={t("language")}
      showLabel={showLabel}
      locales={locales}
      value={pendingLanguage ?? lang}
      error={
        failedLabel
          ? t("languageLoadFailed", { language: failedLabel })
          : undefined
      }
      errorClassName="topbar-language-error"
      onValueChange={onLanguageChange}
    />
  );
}

const CREATE_ORG_VALUE = "__create_organization__";
const PRODUCT_OVERVIEW_VALUE = "__overview__";
const PRODUCT_SETTINGS_VALUE = "__settings__";

type SwitcherMenu = "organization" | "product";

interface ConsoleTopBarProps {
  onHomeClick?: typeof followConsoleLink;
  organizations?: readonly Organization[];
  currentOrg?: Organization;
  selectedProduct?: ProductEntry;
  onCreateOrganization?: () => void;
  showAccountActions?: boolean;
  onSignOut?: () => void;
  minimal?: boolean;
  /**
   * Keeps the language menu in the top bar on compact viewports, beside the
   * account menu trigger, instead of inside the account drawer.
   */
  languageInTopBar?: boolean;
}

/**
 * Single-row sticky Delino Console top bar:
 * - Minimal / standalone: `[DelinoLogoMark]` on left
 * - Directory / Settings: `[DelinoLogoMark] / [Organization Switcher ▾]`
 * - Embedded Product: `[DelinoLogoMark] / [Organization Switcher ▾] / [Product Switcher ▾]`
 */
export function ConsoleTopBar({
  onHomeClick,
  organizations,
  currentOrg,
  selectedProduct,
  onCreateOrganization,
  showAccountActions = false,
  onSignOut,
  minimal = false,
  languageInTopBar = false,
}: ConsoleTopBarProps) {
  const { t, setLanguage } = useI18n();
  const isCompact = useMediaQuery("(max-width: 900px)");
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [openSwitcher, setOpenSwitcher] = useState<SwitcherMenu | null>(null);
  const [failedLanguage, setFailedLanguage] = useState<string | null>(null);
  const latestLanguageSelection = useRef(0);
  const selectLanguage = (language: string) => {
    const selection = ++latestLanguageSelection.current;
    setFailedLanguage(null);
    void setLanguage(language).catch(() => {
      if (selection === latestLanguageSelection.current)
        setFailedLanguage(language);
    });
  };
  useEffect(() => {
    if (!isCompact) {
      setAccountMenuOpen(false);
    }
  }, [isCompact]);
  useEffect(() => {
    const dismissSwitcher = () => setOpenSwitcher(null);
    window.addEventListener("popstate", dismissSwitcher);
    return () => window.removeEventListener("popstate", dismissSwitcher);
  }, []);
  const homeHref = currentOrg ? `${organizationPath(currentOrg.slug)}/` : "/";
  const personalOrgs =
    organizations?.filter((item) => item.kind === OrganizationKind.PERSONAL) ??
    [];
  const teamOrgs =
    organizations?.filter((item) => item.kind === OrganizationKind.TEAM) ?? [];
  const membership = currentOrg?.membership;
  const grantedProducts =
    currentOrg && membership
      ? products.filter((item) => Boolean(access(membership, item.product)))
      : [];
  const hasProductSwitcher = Boolean(!minimal && currentOrg && selectedProduct);

  return (
    <>
      <AppTopBar
        compactSingleRow
        minimal={minimal}
        menuLabel={t("openMenu")}
        closeMenuLabel={t("closeMenu")}
        left={
          <div
            className={
              hasProductSwitcher
                ? "console-breadcrumb-bar console-breadcrumb-has-product"
                : "console-breadcrumb-bar"
            }
          >
            <a
              href={homeHref}
              onClick={currentOrg ? followConsoleLink : onHomeClick}
              className="console-logo-link"
              aria-label="Delino Console"
            >
              <DelinoLogoMark product={DelinoProduct.Console} size={24} />
            </a>

            {!minimal && organizations && organizations.length > 0 ? (
              <>
                <span className="console-breadcrumb-sep" aria-hidden="true">
                  /
                </span>
                <Menu
                  open={openSwitcher === "organization"}
                  onOpenChange={(open) => {
                    setOpenSwitcher((current) =>
                      open
                        ? "organization"
                        : current === "organization"
                          ? null
                          : current,
                    );
                  }}
                  onAction={(value) => {
                    if (value === CREATE_ORG_VALUE) {
                      onCreateOrganization?.();
                      return;
                    }
                    const target = organizations.find(
                      (item) => item.slug === value,
                    );
                    if (target && target.slug !== currentOrg?.slug) {
                      window.location.assign(
                        `${organizationPath(target.slug)}/`,
                      );
                    }
                  }}
                >
                  <MenuTrigger
                    variant={ButtonVariant.Secondary}
                    size={ButtonSize.Small}
                    className="console-switcher-trigger"
                    aria-label={
                      currentOrg
                        ? `${t("organization")}: ${currentOrg.name}`
                        : t("switchOrganization")
                    }
                  >
                    {currentOrg ? (
                      <>
                        <OrgKindIcon kind={currentOrg.kind} />
                        <span className="console-switcher-name">
                          {currentOrg.name}
                        </span>
                        <span className="console-switcher-kind">
                          {t(
                            currentOrg.kind === OrganizationKind.PERSONAL
                              ? "personal"
                              : "team",
                          )}
                        </span>
                      </>
                    ) : (
                      <span className="console-switcher-name">
                        {t("organizations")}
                      </span>
                    )}
                    <ChevronDownIcon />
                  </MenuTrigger>
                  <MenuContent align="start" className="console-switcher-menu">
                    {personalOrgs.length > 0 ? (
                      <MenuGroup>
                        <MenuGroupLabel>{t("personal")}</MenuGroupLabel>
                        {personalOrgs.map((item) => (
                          <MenuItem
                            key={item.organizationId}
                            value={item.slug}
                            data-current={
                              item.slug === currentOrg?.slug ? "" : undefined
                            }
                            aria-current={
                              item.slug === currentOrg?.slug
                                ? "true"
                                : undefined
                            }
                          >
                            <span className="console-menu-org-row">
                              <OrgKindIcon kind={item.kind} />
                              <span className="console-menu-org-text">
                                <span className="console-menu-org-name">
                                  {item.name}
                                </span>
                                <span
                                  className="console-menu-org-slug"
                                  title={organizationPath(item.slug)}
                                >
                                  {organizationPath(item.slug)}
                                </span>
                              </span>
                              {item.slug === currentOrg?.slug ? (
                                <span
                                  className="console-menu-current-dot"
                                  aria-hidden="true"
                                />
                              ) : null}
                            </span>
                          </MenuItem>
                        ))}
                      </MenuGroup>
                    ) : null}
                    {teamOrgs.length > 0 ? (
                      <>
                        {personalOrgs.length > 0 ? <MenuSeparator /> : null}
                        <MenuGroup>
                          <MenuGroupLabel>{t("teams")}</MenuGroupLabel>
                          {teamOrgs.map((item) => (
                            <MenuItem
                              key={item.organizationId}
                              value={item.slug}
                              data-current={
                                item.slug === currentOrg?.slug ? "" : undefined
                              }
                              aria-current={
                                item.slug === currentOrg?.slug
                                  ? "true"
                                  : undefined
                              }
                            >
                              <span className="console-menu-org-row">
                                <OrgKindIcon kind={item.kind} />
                                <span className="console-menu-org-text">
                                  <span className="console-menu-org-name">
                                    {item.name}
                                  </span>
                                  <span
                                    className="console-menu-org-slug"
                                    title={organizationPath(item.slug)}
                                  >
                                    {organizationPath(item.slug)}
                                  </span>
                                </span>
                                {item.slug === currentOrg?.slug ? (
                                  <span
                                    className="console-menu-current-dot"
                                    aria-hidden="true"
                                  />
                                ) : null}
                              </span>
                            </MenuItem>
                          ))}
                        </MenuGroup>
                      </>
                    ) : null}
                    {onCreateOrganization ? (
                      <>
                        <MenuSeparator />
                        <MenuItem value={CREATE_ORG_VALUE}>
                          <span className="console-menu-create-row">
                            <PlusIcon />
                            <span>{t("create")}</span>
                          </span>
                        </MenuItem>
                      </>
                    ) : null}
                  </MenuContent>
                </Menu>
              </>
            ) : null}

            {!minimal && currentOrg && selectedProduct ? (
              <>
                <span className="console-breadcrumb-sep" aria-hidden="true">
                  /
                </span>
                <Menu
                  open={openSwitcher === "product"}
                  onOpenChange={(open) => {
                    setOpenSwitcher((current) =>
                      open ? "product" : current === "product" ? null : current,
                    );
                  }}
                  onAction={(value) => {
                    const base = organizationPath(currentOrg.slug);
                    if (value === PRODUCT_OVERVIEW_VALUE) {
                      navigateConsole(`${base}/`);
                      return;
                    }
                    if (value === PRODUCT_SETTINGS_VALUE) {
                      navigateConsole(`${base}/settings/members`);
                      return;
                    }
                    const target = grantedProducts.find(
                      (item) => item.path === value,
                    );
                    if (!target) return;
                    // Reselecting the current product away from its root goes
                    // back there, so a missing page or a hashed product route
                    // has a way out.
                    const root = `${base}/${target.path}`;
                    const location = window.location;
                    if (
                      location.pathname.replace(/\/$/, "") +
                        location.search +
                        location.hash !==
                      root
                    ) {
                      navigateConsole(root);
                    }
                  }}
                >
                  <MenuTrigger
                    variant={ButtonVariant.Secondary}
                    size={ButtonSize.Small}
                    className="console-switcher-trigger console-product-trigger"
                    aria-label={`${t("switchProduct")}: ${selectedProduct.name}`}
                  >
                    <DelinoLogoMark product={selectedProduct.path} size={18} />
                    <span className="console-switcher-name">
                      {selectedProduct.name}
                    </span>
                    <ChevronDownIcon />
                  </MenuTrigger>
                  <MenuContent align="start" className="console-switcher-menu">
                    <MenuItem value={PRODUCT_OVERVIEW_VALUE}>
                      <span className="console-menu-product-row">
                        <NavIcon kind="overview" />
                        <span>{t("overview")}</span>
                      </span>
                    </MenuItem>
                    <MenuSeparator />
                    <MenuGroup>
                      <MenuGroupLabel>{t("products")}</MenuGroupLabel>
                      {grantedProducts.map((item) => {
                        const active = currentOrg.activations.some(
                          (entry) => entry.product === item.product,
                        );
                        const current = item.path === selectedProduct.path;
                        const activationId = productActivationDescriptionId(
                          "menu",
                          item.path,
                        );
                        return (
                          <Fragment key={item.path}>
                            <MenuItem
                              value={item.path}
                              data-current={current ? "" : undefined}
                              aria-current={current ? "true" : undefined}
                              aria-describedby={activationId}
                            >
                              <span className="console-menu-product-row">
                                <DelinoLogoMark product={item.path} size={18} />
                                <span className="console-menu-product-name">
                                  {item.name}
                                </span>
                                {current ? (
                                  <span
                                    className="console-menu-current-dot"
                                    aria-hidden="true"
                                  />
                                ) : null}
                                {active ? (
                                  <span
                                    className="console-active-dot"
                                    aria-hidden="true"
                                  />
                                ) : null}
                              </span>
                            </MenuItem>
                            <span id={activationId} className="visually-hidden">
                              {t(active ? "active" : "notActivated")}
                            </span>
                          </Fragment>
                        );
                      })}
                    </MenuGroup>
                    <MenuSeparator />
                    <MenuItem value={PRODUCT_SETTINGS_VALUE}>
                      <span className="console-menu-product-row">
                        <NavIcon kind="members" />
                        <span>{t("organizationSettings")}</span>
                      </span>
                    </MenuItem>
                  </MenuContent>
                </Menu>
              </>
            ) : null}
          </div>
        }
        right={
          <div className="console-topbar-right">
            {isCompact && showAccountActions ? (
              <>
                {languageInTopBar ? (
                  <LanguageSelect
                    failedLanguage={failedLanguage}
                    onLanguageChange={selectLanguage}
                  />
                ) : null}
                <Button
                  type="button"
                  variant={ButtonVariant.Secondary}
                  size={ButtonSize.Small}
                  className="console-mobile-account-trigger"
                  aria-label={t("accountMenu")}
                  aria-expanded={accountMenuOpen}
                  onClick={() => setAccountMenuOpen(true)}
                >
                  <MoreHorizontalIcon />
                </Button>
              </>
            ) : (
              <>
                <LanguageSelect
                  failedLanguage={failedLanguage}
                  onLanguageChange={selectLanguage}
                />
                {showAccountActions ? (
                  <>
                    <a href={ACCOUNTS_ORIGIN} className="console-accounts-link">
                      <span>Delino Accounts</span>
                      <ExternalArrowIcon />
                    </a>
                    {onSignOut ? (
                      <Button
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={onSignOut}
                      >
                        {t("signOut")}
                      </Button>
                    ) : null}
                  </>
                ) : null}
              </>
            )}
          </div>
        }
      />
      {isCompact && showAccountActions ? (
        <Drawer
          side="bottom"
          open={accountMenuOpen}
          onOpenChange={setAccountMenuOpen}
        >
          <DrawerContent className="console-account-drawer">
            <div className="console-account-drawer-header">
              <DrawerTitle>{t("accountMenu")}</DrawerTitle>
              <DrawerClose
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
              >
                {t("cancel")}
              </DrawerClose>
            </div>
            <div className="console-account-drawer-body">
              {languageInTopBar ? null : (
                <LanguageSelect
                  showLabel
                  failedLanguage={failedLanguage}
                  onLanguageChange={selectLanguage}
                />
              )}
              <a
                href={ACCOUNTS_ORIGIN}
                className="dui-button console-account-drawer-link"
                data-variant="secondary"
                data-size="medium"
                data-full-width=""
              >
                <span>Delino Accounts</span>
                <ExternalArrowIcon />
              </a>
              {onSignOut ? (
                <Button
                  variant={ButtonVariant.Secondary}
                  size={ButtonSize.Medium}
                  fullWidth
                  onClick={() => {
                    setAccountMenuOpen(false);
                    onSignOut();
                  }}
                >
                  {t("signOut")}
                </Button>
              ) : null}
            </div>
          </DrawerContent>
        </Drawer>
      ) : null}
    </>
  );
}

interface ConsoleSidebarProps {
  org: Organization;
  activeSection:
    | "overview"
    | "members"
    | "permissions"
    | "billing"
    | ProductEntry["path"]
    | null;
  onCreateOrganization: () => void;
}

export function ConsoleSidebar({
  org,
  activeSection,
  onCreateOrganization,
}: ConsoleSidebarProps) {
  const { t } = useI18n();
  const membership = org.membership;
  if (!membership) return null;
  const base = organizationPath(org.slug);
  const grantedProducts = products.filter((item) =>
    Boolean(access(membership, item.product)),
  );

  return (
    <AppSidebar
      aria-label={t("consoleNavigation")}
      closeLabel={t("closeMenu")}
      header={
        <AppSidebarContextHeader
          className="console-sidebar-org"
          title={org.name}
          subtitle={base}
          trailing={
            <Badge
              variant={
                membership.role === OrganizationRole.OWNER
                  ? BadgeVariant.AccentSubtle
                  : BadgeVariant.Neutral
              }
            >
              {t(orgRoleKey(membership.role))}
            </Badge>
          }
        />
      }
      footer={
        <button
          type="button"
          className="console-sidebar-create"
          onClick={onCreateOrganization}
        >
          <PlusIcon />
          <span>{t("create")}</span>
        </button>
      }
    >
      <AppSidebarGroup>
        <li>
          <a
            href={`${base}/`}
            onClick={followConsoleLink}
            aria-current={activeSection === "overview" ? "page" : undefined}
          >
            <NavIcon kind="overview" />
            <span>{t("overview")}</span>
          </a>
        </li>
      </AppSidebarGroup>

      {grantedProducts.length > 0 ? (
        <AppSidebarGroup label={t("products")}>
          {grantedProducts.map((item) => {
            const activated = org.activations.some(
              (entry) => entry.product === item.product,
            );
            const activationId = productActivationDescriptionId(
              "sidebar",
              item.path,
            );
            return (
              <li key={item.path}>
                <a
                  href={`${base}/${item.path}`}
                  onClick={followConsoleLink}
                  aria-current={
                    activeSection === item.path ? "page" : undefined
                  }
                  aria-describedby={activationId}
                >
                  <DelinoLogoMark product={item.path} size={18} />
                  <span className="console-sidebar-item-label">
                    {item.name}
                  </span>
                  {activated ? (
                    <span className="console-active-dot" aria-hidden="true" />
                  ) : null}
                </a>
                <span id={activationId} className="visually-hidden">
                  {t(activated ? "active" : "notActivated")}
                </span>
              </li>
            );
          })}
        </AppSidebarGroup>
      ) : null}

      <AppSidebarGroup label={t("settings")}>
        {(["members", "permissions", "billing"] as const).map((key) => (
          <li key={key}>
            <a
              href={`${base}/settings/${key}`}
              onClick={followConsoleLink}
              aria-current={activeSection === key ? "page" : undefined}
            >
              <NavIcon kind={key} />
              <span>{t(key)}</span>
            </a>
          </li>
        ))}
      </AppSidebarGroup>
    </AppSidebar>
  );
}
