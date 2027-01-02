// SPDX-License-Identifier: Apache-2.0
import {
  createContext,
  type ReactNode,
  type RefObject,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Banner, BannerVariant } from "./banner.tsx";
import {
  DelinoBrand,
  type DelinoBrandProps,
  DelinoLogoMark,
  DelinoProduct,
  type DelinoLogoMarkProps,
  resolveDelinoProduct,
} from "./brand-logos.tsx";
import { Button, ButtonSize, ButtonVariant } from "./button.tsx";
import { joinClassNames } from "./class-name.ts";
import { Drawer, DrawerClose, DrawerContent, DrawerTitle } from "./drawer.tsx";
import {
  Menu,
  MenuContent,
  MenuGroup,
  MenuGroupLabel,
  MenuItem,
  MenuTrigger,
} from "./menu.tsx";
import { Skeleton } from "./skeleton.tsx";

export {
  DelinoBrand,
  DelinoLogoMark,
  DelinoProduct,
  resolveDelinoProduct,
  type DelinoBrandProps,
  type DelinoLogoMarkProps,
};

export const MOBILE_NAV_REGISTER_EVENT = "delino:mobile-nav-register";
export const MOBILE_NAV_TOGGLE_EVENT = "delino:mobile-nav-toggle";
export const MOBILE_NAV_STATE_EVENT = "delino:mobile-nav-state";
export const MOBILE_NAV_HOST_READY_EVENT = "delino:mobile-nav-host-ready";

const COMPACT_NAV_MEDIA_QUERY = "(max-width: 900px)";

/** Tracks whether the viewport is in the compact mobile/tablet layout (`<= 900px`). */
function useIsCompactViewport(): boolean {
  const [compact, setCompact] = useState(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return false;
    }
    return window.matchMedia(COMPACT_NAV_MEDIA_QUERY).matches;
  });

  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const query = window.matchMedia(COMPACT_NAV_MEDIA_QUERY);
    const update = () => setCompact(query.matches);
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);

  return compact;
}

export interface AppShellNavContextValue {
  hasSidebar: boolean;
  open: boolean;
  sidebarCloseLabel?: string;
  setOpen: (open: boolean) => void;
  toggle: () => void;
  registerSidebar: () => () => void;
}

const AppShellNavContext = createContext<AppShellNavContextValue | null>(null);

/** Reads the shared mobile navigation drawer state for the nearest `AppShellNavProvider`. */
export function useAppShellNav(): AppShellNavContextValue | null {
  return useContext(AppShellNavContext);
}

/**
 * Coordinates mobile navigation drawer state between an `AppTopBar` and a
 * nested `AppSidebar` (or an embedded product listening to the mobile nav
 * custom events). Mount directly around a shared top bar and embedded product,
 * or pass `mobileNavDrawer` to `AppShell` when a top bar is present.
 */
export function AppShellNavProvider({
  children,
  sidebarCloseLabel,
}: {
  children: ReactNode;
  /** Default accessible label for the close button in nested sidebar drawers. */
  sidebarCloseLabel?: string;
}) {
  const [sidebarCount, setSidebarCount] = useState(0);
  const [externalCount, setExternalCount] = useState(0);
  const [open, setOpen] = useState(false);
  const [externalOpen, setExternalOpen] = useState(false);

  const registerSidebar = useCallback(() => {
    setSidebarCount((count) => count + 1);
    return () => {
      setSidebarCount((count) => Math.max(0, count - 1));
      setOpen(false);
    };
  }, []);

  // Browser Back and Forward change the page under the modal drawer, so close
  // it to make the restored page visible and operable. The product that owns an
  // externally bridged drawer handles this itself.
  useEffect(() => {
    if (typeof window === "undefined") return;
    const close = () => setOpen(false);
    window.addEventListener("popstate", close);
    return () => window.removeEventListener("popstate", close);
  }, []);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onRegister = (event: Event) => {
      const active = Boolean(
        (event as CustomEvent<{ active?: boolean }>).detail?.active,
      );
      // Cancelling the registration tells a product that mounts after the
      // host-ready event that this host shows the trigger.
      if (active) event.preventDefault();
      setExternalCount((count) => Math.max(0, count + (active ? 1 : -1)));
      if (!active) setExternalOpen(false);
    };
    const onState = (event: Event) => {
      const next = Boolean(
        (event as CustomEvent<{ open?: boolean }>).detail?.open,
      );
      setExternalOpen(next);
    };
    window.addEventListener(MOBILE_NAV_REGISTER_EVENT, onRegister);
    window.addEventListener(MOBILE_NAV_STATE_EVENT, onState);
    window.dispatchEvent(new CustomEvent(MOBILE_NAV_HOST_READY_EVENT));
    return () => {
      window.removeEventListener(MOBILE_NAV_REGISTER_EVENT, onRegister);
      window.removeEventListener(MOBILE_NAV_STATE_EVENT, onState);
    };
  }, []);

  const hasSidebar = sidebarCount > 0 || externalCount > 0;
  const effectiveOpen = sidebarCount > 0 ? open : externalOpen;

  const toggle = useCallback(() => {
    if (sidebarCount > 0) {
      setOpen((current) => !current);
    } else if (externalCount > 0 && typeof window !== "undefined") {
      window.dispatchEvent(new CustomEvent(MOBILE_NAV_TOGGLE_EVENT));
    }
  }, [sidebarCount, externalCount]);

  const value = useMemo<AppShellNavContextValue>(
    () => ({
      hasSidebar,
      open: effectiveOpen,
      sidebarCloseLabel,
      setOpen,
      toggle,
      registerSidebar,
    }),
    [hasSidebar, effectiveOpen, sidebarCloseLabel, toggle, registerSidebar],
  );

  return (
    <AppShellNavContext.Provider value={value}>
      {children}
    </AppShellNavContext.Provider>
  );
}

export interface MobileNavTriggerProps {
  label?: string;
  closeLabel?: string;
  className?: string;
}

/**
 * Compact menu button rendered in `AppTopBar` on viewports `<= 900px` when a
 * sidebar or embedded product navigation drawer is registered.
 */
export function MobileNavTrigger({
  label = "Open navigation menu",
  closeLabel = "Close navigation menu",
  className,
}: MobileNavTriggerProps) {
  const nav = useAppShellNav();
  const isCompact = useIsCompactViewport();
  if (!nav || !nav.hasSidebar || !isCompact) return null;

  return (
    <Button
      type="button"
      variant={ButtonVariant.Secondary}
      size={ButtonSize.Small}
      className={joinClassNames("dui-mobile-nav-trigger", className)}
      aria-label={nav.open ? closeLabel : label}
      aria-expanded={nav.open}
      onClick={nav.toggle}
    >
      <svg
        viewBox="0 0 18 18"
        width="18"
        height="18"
        fill="none"
        aria-hidden="true"
      >
        <path
          d="M2.5 4.5h13M2.5 9h13M2.5 13.5h13"
          stroke="currentColor"
          strokeWidth="1.7"
          strokeLinecap="round"
        />
      </svg>
    </Button>
  );
}

/**
 * Publishes the effective sticky top bar height as `--topbar-height` on
 * `<html>`, and returns whether the bar is at least as tall as the viewport.
 * A bar that tall cannot stay sticky because it would cover the whole
 * scrollport, so `--topbar-height` is `0px` while it scrolls away instead.
 */
function useTopBarHeight(ref: RefObject<HTMLElement | null>) {
  const [overflowsViewport, setOverflowsViewport] = useState(false);
  useLayoutEffect(() => {
    const bar = ref.current;
    if (!bar) return;
    const root = document.documentElement;
    const publish = () => {
      const height = bar.getBoundingClientRect().height;
      const overflowing = height > 0 && height >= window.innerHeight;
      setOverflowsViewport(overflowing);
      root.style.setProperty(
        "--topbar-height",
        `${overflowing ? 0 : height}px`,
      );
    };
    publish();
    const observer =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(publish);
    observer?.observe(bar, { box: "border-box" });
    window.addEventListener("resize", publish);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", publish);
      root.style.removeProperty("--topbar-height");
    };
  }, [ref]);
  return overflowsViewport;
}

export interface AppTopBarProps {
  left?: ReactNode;
  right?: ReactNode;
  minimal?: boolean;
  /** Accessible label for the compact mobile navigation trigger button. */
  menuLabel?: string;
  /** Accessible label when the compact mobile navigation drawer is open. */
  closeMenuLabel?: string;
  /** Set to `false` to omit the automatic mobile navigation trigger button. */
  showMobileNavTrigger?: boolean;
  /**
   * Keeps the top bar on a single non-wrapping row at `<= 900px`. Enable only
   * when controls are already collapsed for narrow viewports; otherwise the bar
   * wraps onto additional lines so crowded controls do not overflow or overlap.
   */
  compactSingleRow?: boolean;
  className?: string;
}

/**
 * Unified sticky Delino Suite top bar. Publishes `--topbar-height` so scroll
 * targets stay visible below the bar even when controls wrap on small screens.
 * A bar at least as tall as the viewport scrolls away with the page instead of
 * covering all of it.
 */
export function AppTopBar({
  left,
  right,
  minimal = false,
  menuLabel,
  closeMenuLabel,
  showMobileNavTrigger = true,
  compactSingleRow = false,
  className,
}: AppTopBarProps) {
  const barRef = useRef<HTMLElement>(null);
  const nav = useAppShellNav();
  const isCompact = useIsCompactViewport();
  const overflowsViewport = useTopBarHeight(barRef);
  const renderTrigger =
    showMobileNavTrigger && !minimal && Boolean(nav?.hasSidebar) && isCompact;
  const baseClass = [
    "dui-topbar",
    minimal ? "dui-topbar-minimal" : undefined,
    compactSingleRow ? "dui-topbar-compact-single-row" : undefined,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <header
      ref={barRef}
      className={joinClassNames(baseClass, className)}
      data-overflows-viewport={overflowsViewport ? "" : undefined}
    >
      {renderTrigger || left ? (
        <div className="dui-topbar-left">
          {renderTrigger ? (
            <MobileNavTrigger label={menuLabel} closeLabel={closeMenuLabel} />
          ) : null}
          {left}
        </div>
      ) : null}
      {right ? <div className="dui-topbar-right">{right}</div> : null}
    </header>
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
  /** Accessible label for the close button inside the compact mobile drawer. */
  closeLabel?: string;
  children: ReactNode;
  className?: string;
}

/**
 * Grouped left sidebar on desktop that collapses into a slide-in left `Drawer`
 * on compact viewports (`<= 900px`) when mounted inside an `AppShellNavProvider`
 * (or an `AppShell` with `mobileNavDrawer` and a `topBar`). Otherwise keeps the
 * default inline layout (240px vertical column above `760px` and horizontal
 * scrollable strip at `<= 760px`).
 */
export function AppSidebar({
  "aria-label": ariaLabel,
  header,
  footer,
  closeLabel,
  children,
  className,
}: AppSidebarProps) {
  const nav = useAppShellNav();
  const isCompact = useIsCompactViewport();
  const registerSidebar = nav?.registerSidebar;

  useEffect(() => {
    if (!registerSidebar) return;
    return registerSidebar();
  }, [registerSidebar]);

  // The drawer is only mounted at compact widths, but its open state lives in
  // the provider. Without this reset, an open drawer would reopen when the
  // viewport returns to the compact layout after a desktop round trip.
  const closeNav = nav?.setOpen;
  useEffect(() => {
    if (!isCompact) closeNav?.(false);
  }, [isCompact, closeNav]);

  if (isCompact && nav) {
    return (
      <Drawer side="left" open={nav.open} onOpenChange={nav.setOpen}>
        <DrawerContent className="dui-sidebar-drawer">
          <DrawerTitle className="dui-sr-only">{ariaLabel}</DrawerTitle>
          <div className="dui-sidebar-drawer-top">
            <div className="dui-sidebar-drawer-header">{header}</div>
            <DrawerClose
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              className="dui-sidebar-drawer-close"
              aria-label={
                closeLabel ?? nav.sidebarCloseLabel ?? "Close navigation menu"
              }
            >
              <svg
                viewBox="0 0 16 16"
                width="16"
                height="16"
                fill="none"
                aria-hidden="true"
              >
                <path
                  d="M4 4l8 8M12 4l-8 8"
                  stroke="currentColor"
                  strokeWidth="1.6"
                  strokeLinecap="round"
                />
              </svg>
            </DrawerClose>
          </div>
          <nav
            className={joinClassNames(
              "dui-sidebar dui-sidebar-in-drawer",
              className,
            )}
            aria-label={ariaLabel}
            onClick={(event) => {
              // A link or a sidebar-list choice moves to the content behind
              // the drawer, so the drawer closes. Other controls in the
              // sidebar, such as Load more and Retry, keep it open.
              const target = event.target as Element | null;
              if (target?.closest("a, .dui-sidebar-list button")) {
                nav.setOpen(false);
              }
            }}
          >
            <div className="dui-sidebar-groups">{children}</div>
            {footer ? <div className="dui-sidebar-footer">{footer}</div> : null}
          </nav>
        </DrawerContent>
      </Drawer>
    );
  }

  return (
    <nav
      className={joinClassNames("dui-sidebar", className)}
      aria-label={ariaLabel}
    >
      {header ? <div className="dui-sidebar-header">{header}</div> : null}
      <div className="dui-sidebar-groups">{children}</div>
      {footer ? <div className="dui-sidebar-footer">{footer}</div> : null}
    </nav>
  );
}

export interface AppSidebarContextHeaderProps {
  /** Optional product identifier or name rendered as a leading `DelinoLogoMark`. */
  product?: DelinoProduct | string;
  /** Primary title (usually the product or organization name). */
  title: ReactNode;
  /** Secondary context line (usually the organization name or URL path). */
  subtitle?: ReactNode;
  /** Optional trailing badge or compact action aligned opposite the title. */
  trailing?: ReactNode;
  className?: string;
}

/**
 * Standardized header block at the top of `AppSidebar` (and its compact slide-in
 * drawer), presenting consistent product/organization identity and optional
 * trailing badge or action across Delino Console surfaces.
 */
export function AppSidebarContextHeader({
  product,
  title,
  subtitle,
  trailing,
  className,
}: AppSidebarContextHeaderProps) {
  return (
    <div className={joinClassNames("dui-sidebar-context-header", className)}>
      <div className="dui-sidebar-context-top">
        <span className="dui-sidebar-context-identity">
          {product !== undefined ? (
            <DelinoLogoMark product={product} size={18} />
          ) : null}
          <span className="dui-sidebar-context-title">{title}</span>
        </span>
        {trailing ? (
          <span className="dui-sidebar-context-trailing">{trailing}</span>
        ) : null}
      </div>
      {subtitle ? (
        <div className="dui-sidebar-context-subtitle">{subtitle}</div>
      ) : null}
    </div>
  );
}

export interface HostLanguageBannerProps {
  message: ReactNode;
  retryLabel: string;
  pendingAnnouncement?: string;
  onRetry: () => void | Promise<unknown>;
  className?: string;
}

/**
 * Container-aligned error banner shown above an embedded product workspace when
 * its translation catalog fails to download.
 */
export function HostLanguageBanner({
  message,
  retryLabel,
  pendingAnnouncement,
  onRetry,
  className,
}: HostLanguageBannerProps) {
  const [retrying, setRetrying] = useState(false);
  const retry = useCallback(() => {
    const result = onRetry();
    if (!result || typeof (result as PromiseLike<unknown>).then !== "function")
      return result;
    setRetrying(true);
    return Promise.resolve(result).finally(() => setRetrying(false));
  }, [onRetry]);
  const loading = retrying && Boolean(pendingAnnouncement);
  return (
    <div className={joinClassNames("dui-host-banner", className)}>
      <Banner
        variant={loading ? BannerVariant.Info : BannerVariant.Danger}
        role={loading ? "status" : "alert"}
        aria-busy={loading ? "true" : undefined}
        className={loading ? "host-language-retrying" : "host-language-failed"}
        actions={
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            pendingAnnouncement={loading ? "" : pendingAnnouncement}
            onClick={retry}
          >
            {retryLabel}
          </Button>
        }
      >
        {loading ? pendingAnnouncement : message}
      </Banner>
    </div>
  );
}

export interface AppMainSkeletonProps {
  /** Accessible status label announced while the main workspace loads. */
  label: string;
  /** Number of summary cards in the placeholder grid. Defaults to `3`. */
  cards?: number;
  className?: string;
}

/**
 * Main-column loading placeholder for use inside an existing `AppShell` while
 * organization or workspace context loads.
 */
export function AppMainSkeleton({
  label,
  cards = 3,
  className,
}: AppMainSkeletonProps) {
  return (
    <div
      className={joinClassNames("dui-shell-skeleton-main", className)}
      role="status"
      aria-busy="true"
      aria-label={label}
    >
      <Skeleton height="28px" width="220px" style={{ maxWidth: "100%" }} />
      <Skeleton height="16px" width="320px" style={{ maxWidth: "100%" }} />
      <div className="dui-shell-skeleton-grid">
        {Array.from({ length: cards }, (_, index) => (
          <Skeleton key={index} height="96px" />
        ))}
      </div>
      <Skeleton height="180px" />
    </div>
  );
}

export interface AppShellSkeletonProps {
  /** Accessible status label announced while the shell is loading. */
  label: string;
  /** Render the 240px sidebar column placeholder on desktop. Defaults to `true`. */
  sidebar?: boolean;
  className?: string;
}

/**
 * Standard loading placeholder matching `AppShell`'s two-column grid (`240px`
 * sidebar + fluid main region) to avoid horizontal layout shift while a
 * product bundle or organization context loads.
 */
export function AppShellSkeleton({
  label,
  sidebar = true,
  className,
}: AppShellSkeletonProps) {
  return (
    <div
      className={joinClassNames(
        sidebar
          ? "dui-app-body dui-shell-skeleton"
          : "dui-app-main dui-app-main-standalone dui-shell-skeleton",
        className,
      )}
      role="status"
      aria-busy="true"
      aria-label={label}
    >
      {sidebar ? (
        <div className="dui-shell-skeleton-sidebar" aria-hidden="true">
          <Skeleton height="44px" width="100%" />
          <Skeleton height="34px" width="100%" />
          <Skeleton height="34px" width="88%" />
          <Skeleton height="34px" width="92%" />
          <Skeleton height="34px" width="76%" />
        </div>
      ) : null}
      <div className="dui-app-main dui-shell-skeleton-main" aria-hidden="true">
        <Skeleton height="28px" width="220px" style={{ maxWidth: "100%" }} />
        <Skeleton height="16px" width="320px" style={{ maxWidth: "100%" }} />
        <div className="dui-shell-skeleton-grid">
          <Skeleton height="96px" />
          <Skeleton height="96px" />
          <Skeleton height="96px" />
        </div>
        <Skeleton height="180px" />
      </div>
    </div>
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
    <div className={joinClassNames("dui-sidebar-group", className)}>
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
  /**
   * Opts this shell into slide-in mobile drawer navigation at `<= 900px`.
   * Requires a `topBar` (or an enclosing `AppShellNavProvider`) so the drawer
   * always has an opener.
   */
  mobileNavDrawer?: boolean;
  children: ReactNode;
  className?: string;
}

/**
 * Unified Delino Suite application frame: sticky top bar, optional grouped
 * sidebar, and fluid main content region.
 */
export function AppShell({
  topBar,
  sidebar,
  belowTopBar,
  narrow = false,
  mobileNavDrawer = false,
  children,
  className,
}: AppShellProps) {
  const existingNav = useAppShellNav();
  const shouldWrapWithNav = !existingNav && mobileNavDrawer && Boolean(topBar);
  const drawerEnabled = Boolean(existingNav) || shouldWrapWithNav;
  const content = (
    <div
      className={joinClassNames("dui-app-shell", className)}
      data-mobile-nav={drawerEnabled ? "drawer" : undefined}
    >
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
  return shouldWrapWithNav ? (
    <AppShellNavProvider>{content}</AppShellNavProvider>
  ) : (
    content
  );
}
