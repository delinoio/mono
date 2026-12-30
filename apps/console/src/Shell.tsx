// SPDX-License-Identifier: Apache-2.0
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  OrganizationKind,
  OrganizationRole,
  type Organization,
} from "@delino/accounts-protos/v1/organization_pb";
import {
  AppSidebar,
  AppSidebarGroup,
  AppTopBar,
  DelinoLogoMark,
  DelinoProduct,
} from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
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
  DrawerClose,
  DrawerContent,
  DrawerTitle,
} from "delino-ui/drawer";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuSeparator,
  MenuTrigger,
} from "delino-ui/menu";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { useEffect, useRef, useState } from "react";
import {
  access,
  organizationPath,
  products,
  type ProductEntry,
} from "./catalog.ts";
import { type MessageKey, useI18n } from "./i18n.ts";
import { followConsoleLink, navigateConsole } from "./navigation.ts";

export const ACCOUNTS_ORIGIN = "https://accounts.delino.io";
export const ACCOUNTS_BILLING_URL = `${ACCOUNTS_ORIGIN}/billing`;

export function formatTimestamp(
  timestamp: Timestamp | undefined,
  lang: string,
): string | undefined {
  if (!timestamp) return undefined;
  const millis =
    Number(timestamp.seconds) * 1000 + Math.floor(timestamp.nanos / 1_000_000);
  if (!Number.isFinite(millis) || millis <= 0) return undefined;
  return new Intl.DateTimeFormat(lang, { dateStyle: "medium" }).format(
    new Date(millis),
  );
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

function slugify(value: string): string {
  return (
    value
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+/, "")
      .slice(0, 63)
      // Strip after truncating, which can expose a separator at the end.
      .replace(/-+$/, "")
  );
}

export function ChevronDownIcon() {
  return (
    <svg
      className="console-chevron"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M4 6l4 4 4-4"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function ExternalArrowIcon() {
  return (
    <svg
      viewBox="0 0 16 16"
      width="13"
      height="13"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M5 11 11 5M6.5 5H11v4.5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function OrgKindIcon({ kind }: { kind: OrganizationKind }) {
  if (kind === OrganizationKind.PERSONAL) {
    return (
      <svg
        viewBox="0 0 16 16"
        width="15"
        height="15"
        fill="none"
        aria-hidden="true"
      >
        <circle
          cx="8"
          cy="5.5"
          r="2.5"
          stroke="currentColor"
          strokeWidth="1.5"
        />
        <path
          d="M3.5 13.5c0-2.2 2-3.7 4.5-3.7s4.5 1.5 4.5 3.7"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
        />
      </svg>
    );
  }
  return (
    <svg
      viewBox="0 0 16 16"
      width="15"
      height="15"
      fill="none"
      aria-hidden="true"
    >
      <rect
        x="2.5"
        y="3"
        width="11"
        height="10.5"
        rx="2"
        stroke="currentColor"
        strokeWidth="1.5"
      />
      <path
        d="M5.5 6.5h1M9.5 6.5h1M5.5 9.5h1M9.5 9.5h1M7 13.5v-2h2v2"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function NavIcon({
  kind,
}: {
  kind: "overview" | "members" | "permissions" | "billing";
}) {
  switch (kind) {
    case "overview":
      return (
        <svg
          viewBox="0 0 18 18"
          width="17"
          height="17"
          fill="none"
          aria-hidden="true"
        >
          <rect
            x="2.5"
            y="2.5"
            width="5.2"
            height="5.2"
            rx="1.3"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <rect
            x="10.3"
            y="2.5"
            width="5.2"
            height="5.2"
            rx="1.3"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <rect
            x="2.5"
            y="10.3"
            width="5.2"
            height="5.2"
            rx="1.3"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <rect
            x="10.3"
            y="10.3"
            width="5.2"
            height="5.2"
            rx="1.3"
            stroke="currentColor"
            strokeWidth="1.5"
          />
        </svg>
      );
    case "members":
      return (
        <svg
          viewBox="0 0 18 18"
          width="17"
          height="17"
          fill="none"
          aria-hidden="true"
        >
          <circle
            cx="7"
            cy="6.2"
            r="2.4"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <path
            d="M2.5 14.5c0-2.2 2-3.6 4.5-3.6s4.5 1.4 4.5 3.6"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinecap="round"
          />
          <path
            d="M12.2 4.5a2.1 2.1 0 0 1 0 3.8M13.5 11.2c1.4.4 2.4 1.5 2.4 3.3"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinecap="round"
          />
        </svg>
      );
    case "permissions":
      return (
        <svg
          viewBox="0 0 18 18"
          width="17"
          height="17"
          fill="none"
          aria-hidden="true"
        >
          <path
            d="M9 2.3 14.5 4.6v4.3c0 3.4-2.3 5.8-5.5 6.9-3.2-1.1-5.5-3.5-5.5-6.9V4.6L9 2.3Z"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinejoin="round"
          />
          <path
            d="m6.7 9.1 1.6 1.6 3.1-3.3"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "billing":
      return (
        <svg
          viewBox="0 0 18 18"
          width="17"
          height="17"
          fill="none"
          aria-hidden="true"
        >
          <rect
            x="2.3"
            y="4"
            width="13.4"
            height="10"
            rx="2"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <path
            d="M2.5 7.5h13M5.5 11h3"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeLinecap="round"
          />
        </svg>
      );
  }
}

export function LockIcon() {
  return (
    <svg
      viewBox="0 0 14 14"
      width="12"
      height="12"
      fill="none"
      aria-hidden="true"
    >
      <rect
        x="2.8"
        y="6.2"
        width="8.4"
        height="5.8"
        rx="1.5"
        stroke="currentColor"
        strokeWidth="1.4"
      />
      <path
        d="M4.8 6.2V4.7a2.2 2.2 0 1 1 4.4 0v1.5"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function MailIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="24"
      height="24"
      fill="none"
      aria-hidden="true"
    >
      <rect
        x="3"
        y="5"
        width="18"
        height="14"
        rx="3"
        stroke="currentColor"
        strokeWidth="1.8"
      />
      <path
        d="m4.5 7.5 7.5 5.2 7.5-5.2"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function ShieldAlertIcon() {
  return (
    <svg
      viewBox="0 0 24 24"
      width="22"
      height="22"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M12 3 19.5 6.2v5.6c0 4.5-3.1 7.8-7.5 9.2-4.4-1.4-7.5-4.7-7.5-9.2V6.2L12 3Z"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinejoin="round"
      />
      <path
        d="M12 8.5v4.2M12 15.8h.01"
        stroke="currentColor"
        strokeWidth="1.9"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function PlusIcon() {
  return (
    <svg
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M8 3.2v9.6M3.2 8h9.6"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return false;
    }
    return window.matchMedia(query).matches;
  });

  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const list = window.matchMedia(query);
    const update = () => setMatches(list.matches);
    update();
    list.addEventListener("change", update);
    return () => list.removeEventListener("change", update);
  }, [query]);

  return matches;
}

export function MoreHorizontalIcon() {
  return (
    <svg
      viewBox="0 0 18 18"
      width="18"
      height="18"
      fill="currentColor"
      aria-hidden="true"
    >
      <circle cx="4" cy="9" r="1.4" />
      <circle cx="9" cy="9" r="1.4" />
      <circle cx="14" cy="9" r="1.4" />
    </svg>
  );
}

export function LanguageSelect({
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
    <div
      className={
        showLabel
          ? "topbar-language topbar-language-labeled"
          : "topbar-language"
      }
    >
      <Select
        label={
          showLabel ? (
            t("language")
          ) : (
            <span className="visually-hidden">{t("language")}</span>
          )
        }
        value={pendingLanguage ?? lang}
        onValueChange={(next) => {
          if (next !== null) onLanguageChange(next);
        }}
      >
        {locales.map((locale) => (
          <SelectOption
            key={locale.lang}
            value={locale.lang}
            lang={locale.lang}
          >
            {locale.label}
          </SelectOption>
        ))}
      </Select>
      {failedLabel ? (
        <p role="alert" className="topbar-language-error">
          {t("languageLoadFailed", { language: failedLabel })}
        </p>
      ) : null}
    </div>
  );
}

const CREATE_ORG_VALUE = "__create_organization__";
const PRODUCT_OVERVIEW_VALUE = "__overview__";
const PRODUCT_SETTINGS_VALUE = "__settings__";

export interface ConsoleTopBarProps {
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
                    // back there, so a missing page has a way out.
                    const root = `${base}/${target.path}`;
                    if (window.location.pathname.replace(/\/$/, "") !== root) {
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
                        return (
                          <MenuItem
                            key={item.path}
                            value={item.path}
                            data-current={
                              item.path === selectedProduct.path
                                ? ""
                                : undefined
                            }
                            aria-current={
                              item.path === selectedProduct.path
                                ? "true"
                                : undefined
                            }
                          >
                            <span className="console-menu-product-row">
                              <DelinoLogoMark product={item.path} size={18} />
                              <span className="console-menu-product-name">
                                {item.name}
                              </span>
                              {item.path === selectedProduct.path ? (
                                <span
                                  className="console-menu-current-dot"
                                  aria-hidden="true"
                                />
                              ) : active ? (
                                <span
                                  className="console-active-dot"
                                  aria-hidden="true"
                                />
                              ) : null}
                            </span>
                          </MenuItem>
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

export interface ConsoleSidebarProps {
  org: Organization;
  activeSection:
    "overview" | "members" | "permissions" | "billing" | ProductEntry["path"];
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
        <div className="console-sidebar-org">
          <div className="console-sidebar-org-text">
            <span className="console-sidebar-org-name">{org.name}</span>
            <span className="console-sidebar-org-slug">{base}</span>
          </div>
          <Badge
            variant={
              membership.role === OrganizationRole.OWNER
                ? BadgeVariant.AccentSubtle
                : BadgeVariant.Neutral
            }
          >
            {t(orgRoleKey(membership.role))}
          </Badge>
        </div>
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
            return (
              <li key={item.path}>
                <a
                  href={`${base}/${item.path}`}
                  onClick={followConsoleLink}
                  aria-current={
                    activeSection === item.path ? "page" : undefined
                  }
                >
                  <DelinoLogoMark product={item.path} size={18} />
                  <span className="console-sidebar-item-label">
                    {item.name}
                  </span>
                  {activated ? (
                    <span className="console-active-dot" aria-hidden="true" />
                  ) : null}
                </a>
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

export interface CreateOrganizationDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  /** The failure of the last creation request. */
  error: Error | null;
  onSubmit: (values: { name: string; slug: string }) => void;
}

export function CreateOrganizationDialog({
  open,
  onOpenChange,
  pending,
  error,
  onSubmit,
}: CreateOrganizationDialogProps) {
  const { t } = useI18n();
  const formRef = useRef<HTMLFormElement>(null);
  const errorBannerRef = useRef<HTMLElement>(null);
  const [name, setName] = useState("");
  const [nameBlank, setNameBlank] = useState(false);
  const [slug, setSlug] = useState("");
  const [slugTouched, setSlugTouched] = useState(false);
  const [submittedSlug, setSubmittedSlug] = useState("");
  const slugTaken =
    error !== null && ConnectError.from(error).code === Code.AlreadyExists;
  // The Accounts API keeps this prefix for personal organizations. A team name
  // such as "Personal Team" fills the URL with it.
  const slugReserved = slug.trim().startsWith("personal-");

  useEffect(() => {
    if (!error) return;
    if (slugTaken) {
      const field = formRef.current?.elements.namedItem("slug");
      if (field instanceof HTMLInputElement) field.focus();
      return;
    }
    errorBannerRef.current?.focus();
  }, [error, slugTaken]);

  function handleOpenChange(next: boolean) {
    if (!next) {
      setName("");
      setNameBlank(false);
      setSlug("");
      setSlugTouched(false);
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent>
        <DialogTitle>{t("create")}</DialogTitle>
        <DialogDescription>{t("createDescription")}</DialogDescription>
        {error && !slugTaken ? (
          <Banner
            variant={BannerVariant.Danger}
            role="alert"
            tabIndex={-1}
            ref={errorBannerRef}
            className="console-dialog-banner"
          >
            {t("failed")}
          </Banner>
        ) : null}
        <form
          ref={formRef}
          className="console-dialog-form"
          onSubmit={(event) => {
            event.preventDefault();
            if (slugReserved) {
              const field = event.currentTarget.elements.namedItem("slug");
              (field as HTMLInputElement).focus();
              return;
            }
            const trimmedName = name.trim();
            if (!trimmedName) {
              setNameBlank(true);
              const field = event.currentTarget.elements.namedItem("name");
              (field as HTMLInputElement).focus();
              return;
            }
            setNameBlank(false);
            setSubmittedSlug(slug.trim());
            onSubmit({ name: trimmedName, slug: slug.trim() });
          }}
        >
          <TextField
            label={t("name")}
            name="name"
            required
            autoFocus
            placeholder={t("namePlaceholder")}
            error={nameBlank ? t("nameBlank") : undefined}
            value={name}
            disabled={pending}
            onChange={(event) => {
              const nextName = event.currentTarget.value;
              setName(nextName);
              if (nextName.trim()) setNameBlank(false);
              if (!slugTouched) setSlug(slugify(nextName));
            }}
          />
          <TextField
            label={t("slug")}
            name="slug"
            required
            minLength={3}
            maxLength={63}
            pattern="[a-z0-9][a-z0-9\-]{1,61}[a-z0-9]"
            placeholder={t("slugPlaceholder")}
            description={t("slugDescription", {
              path: organizationPath(slug || t("slugPlaceholder")),
            })}
            error={
              slugReserved ? (
                t("slugReserved")
              ) : slugTaken && slug.trim() === submittedSlug ? (
                <span role="alert">
                  {t("slugTaken", { slug: submittedSlug })}
                </span>
              ) : undefined
            }
            value={slug}
            disabled={pending}
            onChange={(event) => {
              setSlugTouched(true);
              setSlug(event.currentTarget.value);
            }}
          />
          <DialogActions>
            <DialogClose variant={ButtonVariant.Secondary} disabled={pending}>
              {t("cancel")}
            </DialogClose>
            <Button
              type="submit"
              disabled={pending}
              data-pending={pending ? "" : undefined}
              pendingAnnouncement={t("loading")}
            >
              {t("create")}
            </Button>
          </DialogActions>
        </form>
      </DialogContent>
    </Dialog>
  );
}
