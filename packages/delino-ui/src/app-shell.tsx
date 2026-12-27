// SPDX-License-Identifier: Apache-2.0
import { type ReactNode, type RefObject, useLayoutEffect, useRef } from "react";
import {
  DelinoLogoMark,
  DelinoProduct,
  type DelinoLogoMarkProps,
  resolveDelinoProduct,
} from "./brand-logos.tsx";
import { ButtonSize, ButtonVariant } from "./button.tsx";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuTrigger,
} from "./menu.tsx";

export {
  DelinoLogoMark,
  DelinoProduct,
  resolveDelinoProduct,
  type DelinoLogoMarkProps,
};

function joinClassName(base: string, className: string | undefined): string {
  return className ? `${base} ${className}` : base;
}

/** Publishes the sticky top bar height as `--topbar-height` on `<html>`. */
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

export interface AppTopBarProps {
  left?: ReactNode;
  right?: ReactNode;
  minimal?: boolean;
  className?: string;
}

/**
 * Unified sticky Delino Suite top bar. Publishes `--topbar-height` so scroll
 * targets stay visible below the bar even when controls wrap on small screens.
 */
export function AppTopBar({
  left,
  right,
  minimal = false,
  className,
}: AppTopBarProps) {
  const barRef = useRef<HTMLElement>(null);
  useTopBarHeight(barRef);
  return (
    <header
      ref={barRef}
      className={joinClassName(
        minimal ? "dui-topbar dui-topbar-minimal" : "dui-topbar",
        className,
      )}
    >
      {left ? <div className="dui-topbar-left">{left}</div> : null}
      {right ? <div className="dui-topbar-right">{right}</div> : null}
    </header>
  );
}

export interface DelinoBrandProps {
  /** Product name displayed after "Delino /", for example "Accounts". */
  product?: string;
  className?: string;
}

/** Brand lockup: service or Delino mark, "Delino" wordmark, and optional product label. */
export function DelinoBrand({ product, className }: DelinoBrandProps) {
  return (
    <span className={joinClassName("dui-brand", className)}>
      <DelinoLogoMark product={product} />
      <span className="dui-brand-wordmark">Delino</span>
      {product ? (
        <>
          <span className="dui-brand-divider" aria-hidden="true">
            /
          </span>
          <span className="dui-brand-product">{product}</span>
        </>
      ) : null}
    </span>
  );
}

export interface SuiteAppLink {
  id: string;
  name: string;
  description?: string;
  href: string;
  current?: boolean;
}

export interface AppSwitcherProps {
  label: string;
  groupLabel: string;
  apps: readonly SuiteAppLink[];
  onSelectApp?: (app: SuiteAppLink) => void;
}

/**
 * 9-dot Delino Suite product switcher built on `delino-ui/menu` (UI SDK Menu)
 * so keyboard navigation, Escape dismissal, and focus return work consistently.
 */
export function AppSwitcher({
  label,
  groupLabel,
  apps,
  onSelectApp,
}: AppSwitcherProps) {
  return (
    <Menu
      onAction={(value) => {
        const app = apps.find((item) => item.id === value);
        if (!app) return;
        if (onSelectApp) {
          onSelectApp(app);
        } else if (!app.current) {
          window.location.assign(app.href);
        }
      }}
    >
      <MenuTrigger
        variant={ButtonVariant.Secondary}
        size={ButtonSize.Small}
        className="dui-app-switcher-trigger"
        aria-label={label}
      >
        <svg
          viewBox="0 0 16 16"
          width="16"
          height="16"
          fill="currentColor"
          aria-hidden="true"
        >
          <circle cx="3" cy="3" r="1.4" />
          <circle cx="8" cy="3" r="1.4" />
          <circle cx="13" cy="3" r="1.4" />
          <circle cx="3" cy="8" r="1.4" />
          <circle cx="8" cy="8" r="1.4" />
          <circle cx="13" cy="8" r="1.4" />
          <circle cx="3" cy="13" r="1.4" />
          <circle cx="8" cy="13" r="1.4" />
          <circle cx="13" cy="13" r="1.4" />
        </svg>
      </MenuTrigger>
      <MenuContent align="start" className="dui-app-switcher-menu">
        <MenuGroup>
          <MenuGroupLabel>{groupLabel}</MenuGroupLabel>
          {apps.map((app) => (
            <MenuItem
              key={app.id}
              value={app.id}
              data-current={app.current ? "" : undefined}
              aria-current={app.current ? "true" : undefined}
            >
              <span className="dui-app-switcher-row">
                <DelinoLogoMark
                  product={app.id}
                  size={20}
                  className="dui-app-switcher-icon"
                />
                <span className="dui-app-switcher-item">
                  <span className="dui-app-switcher-name">
                    {app.name}
                    {app.current ? (
                      <span
                        className="dui-app-switcher-dot"
                        aria-hidden="true"
                      />
                    ) : null}
                  </span>
                  {app.description ? (
                    <span className="dui-app-switcher-desc">
                      {app.description}
                    </span>
                  ) : null}
                </span>
              </span>
            </MenuItem>
          ))}
        </MenuGroup>
      </MenuContent>
    </Menu>
  );
}

export interface AppSidebarProps {
  "aria-label": string;
  header?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
}

/**
 * Grouped left sidebar on desktop (`>= 761px`) that collapses into a clean
 * horizontal scrollable navigation strip on compact viewports (`<= 760px`).
 */
export function AppSidebar({
  "aria-label": ariaLabel,
  header,
  footer,
  children,
  className,
}: AppSidebarProps) {
  return (
    <nav
      className={joinClassName("dui-sidebar", className)}
      aria-label={ariaLabel}
    >
      {header ? <div className="dui-sidebar-header">{header}</div> : null}
      <div className="dui-sidebar-groups">{children}</div>
      {footer ? <div className="dui-sidebar-footer">{footer}</div> : null}
    </nav>
  );
}

export interface AppSidebarGroupProps {
  label?: string;
  children: ReactNode;
  className?: string;
}

/** One labeled group of navigation items inside `AppSidebar`. */
export function AppSidebarGroup({
  label,
  children,
  className,
}: AppSidebarGroupProps) {
  return (
    <div className={joinClassName("dui-sidebar-group", className)}>
      {label ? <p className="dui-sidebar-group-label">{label}</p> : null}
      <ul className="dui-sidebar-list" role="list">
        {children}
      </ul>
    </div>
  );
}

export interface AppShellProps {
  topBar: ReactNode;
  sidebar?: ReactNode;
  /** Optional full-width alert rendered directly below the top bar. */
  belowTopBar?: ReactNode;
  narrow?: boolean;
  children: ReactNode;
  className?: string;
}

/**
 * Unified Delino Suite application frame: sticky top bar, optional grouped
 * sidebar, and centered main content region.
 */
export function AppShell({
  topBar,
  sidebar,
  belowTopBar,
  narrow = false,
  children,
  className,
}: AppShellProps) {
  return (
    <div className={joinClassName("dui-app-shell", className)}>
      {topBar}
      {belowTopBar}
      {sidebar ? (
        <div className="dui-app-body">
          {sidebar}
          <main
            className={
              narrow ? "dui-app-main dui-app-main-narrow" : "dui-app-main"
            }
          >
            {children}
          </main>
        </div>
      ) : (
        <main
          className={
            narrow
              ? "dui-app-main dui-app-main-standalone dui-app-main-narrow"
              : "dui-app-main dui-app-main-standalone"
          }
        >
          {children}
        </main>
      )}
    </div>
  );
}
