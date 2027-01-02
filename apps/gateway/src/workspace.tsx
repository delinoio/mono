// SPDX-License-Identifier: Apache-2.0
import {
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { OperationDialog, type DialogView } from "./dialog";
import { asArray, asRecord } from "./format";
import { language, type MessageKey, t, useLanguage } from "./i18n";
import { LanguageSelect } from "./language";
import { pageDefinition, pageLabel, type Page } from "./navigation";
import {
  canAccess,
  execute,
  friendly,
  getHost,
  ManagementError,
  rememberLostWorkspace,
  rememberWorkspace,
  restoreWorkspace,
  type Directory,
  type Session,
  type Values,
  workspaceLabels,
} from "./operations";
import { PageContent } from "./page-content";
import { PriceReviewDecisionProvider } from "./pages/price-review";
import type { PageNavigateOptions } from "./pages/types";
import { EmptyState } from "./ui";
import {
  loadUsageReport,
  type UsageQuery,
  type UsageReport,
} from "./usage-report";
import { Brand, GatewayMark } from "./welcome";

interface Snapshot {
  directory: Directory;
  session: Session;
  data?: unknown;
  // The page data request failed; an earlier result of the same workspace
  // remains in `data`.
  dataFailed?: boolean;
  dataError?: string;
  usageReport?: UsageReport;
  updated?: Date;
}

interface Props {
  session: Session;
  onSignOut: () => void;
  onReset: (notice?: string) => void;
}

const navGroups: { label?: MessageKey; items: Page[] }[] = [
  { items: ["Overview"] },
  {
    label: "nav.routing",
    items: ["Providers", "Provider keys", "Accounts", "Models", "Aliases"],
  },
  {
    label: "nav.accessPolicy",
    items: ["Virtual keys", "Policies"],
  },
  {
    label: "nav.observability",
    items: ["Usage", "Requests", "Agent runs", "Health"],
  },
  {
    label: "nav.administration",
    items: ["Access", "Configuration", "Installations"],
  },
];

function offeredNavGroups() {
  return navGroups
    .map((group) => ({ ...group, items: group.items.filter(pageDefinition) }))
    .filter((group) => group.items.length > 0);
}

const MOBILE_NAV_MEDIA_QUERY = "(max-width: 900px)";

function useIsMobileNav() {
  const [mobile, setMobile] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia(MOBILE_NAV_MEDIA_QUERY).matches
      : false,
  );

  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    )
      return;
    const media = window.matchMedia(MOBILE_NAV_MEDIA_QUERY);
    setMobile(media.matches);
    const onChange = (event: MediaQueryListEvent) => setMobile(event.matches);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);

  return mobile;
}

function NavGroups({
  page,
  onSelect,
}: {
  page: Page;
  onSelect: (name: Page) => void;
}) {
  return (
    <nav className="sidebar-nav" aria-label={t("workspace.workspace")}>
      {offeredNavGroups().map((group, groupIndex) => (
        <div className="nav-group" key={group.label ?? groupIndex}>
          {group.label && (
            <span className="nav-group-label">{t(group.label)}</span>
          )}
          {group.items.map((name) => (
            <button
              key={name}
              type="button"
              aria-current={name === page ? "page" : false}
              onClick={() => onSelect(name)}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d={pageDefinition(name)![2]} />
              </svg>
              <span>{pageLabel(name)}</span>
            </button>
          ))}
        </div>
      ))}
    </nav>
  );
}

function pageSlug(page: Page) {
  return page.toLowerCase().replaceAll(" ", "-");
}

const pagesBySlug = new Map(
  navGroups
    .flatMap((group) => group.items)
    .map((page) => [pageSlug(page), page]),
);

interface Route extends PageNavigateOptions {
  page: Page;
}

function offeredRoute(route: Route): Route {
  return pageDefinition(route.page) ? route : { page: "Overview" };
}

function readRoute(): Route {
  const [prefix, slug, tab, extra] = window.location.hash.split("/");
  const page = prefix === "#!" && pagesBySlug.get(slug);
  if (!page) return { page: "Overview" };
  return offeredRoute({ page, tab: extra === undefined ? tab : undefined });
}

function pushRoute(page: Page, tab?: string) {
  const hash = "#!/" + pageSlug(page) + (tab ? "/" + tab : "");
  // The new entry keeps the workspace selection of the current one.
  if (window.location.hash !== hash)
    window.history.pushState(window.history.state, "", hash);
}

// Guide a person without a workspace to the actions that Access offers them.
function noWorkspaceGuidance(directory: Directory) {
  const sessions = canAccess("session.list", directory);
  if (canAccess("workspace.create", directory)) {
    return {
      title: t("workspace.selectOrCreateAWorkspace"),
      description: sessions
        ? t("workspace.openAccessToViewYour")
        : t("workspace.openAccessCreateWorkspace"),
    };
  }
  if (canAccess("team.create", directory)) {
    return {
      title: t("workspace.createFirstTeam"),
      description: sessions
        ? t("workspace.openAccessCreateFirstTeamWithSessions")
        : t("workspace.openAccessCreateFirstTeam"),
    };
  }
  return {
    title: t("workspace.askManagerForAccess"),
    description: sessions
      ? t("workspace.openAccessAskManagerWithSessions")
      : t("workspace.openAccessAskManager"),
  };
}

function LoadingSkeleton({ overview }: { overview: boolean }) {
  if (overview) {
    return (
      <div className="skeleton-stack" aria-busy="true">
        <div className="kpi-grid">
          {[0, 1, 2].map((index) => (
            <div className="skeleton-card" key={index}>
              <div className="skeleton-bar skeleton-bar-sm" />
              <div className="skeleton-bar skeleton-bar-lg" />
            </div>
          ))}
        </div>
        <div className="skeleton-card">
          <div className="skeleton-bar skeleton-bar-sm" />
          <div className="skeleton-bar skeleton-bar-md" />
          <div className="skeleton-bar" />
        </div>
      </div>
    );
  }
  return (
    <div className="skeleton-card" aria-busy="true">
      <div className="skeleton-bar skeleton-bar-sm" />
      <div className="skeleton-bar" />
      <div className="skeleton-bar skeleton-bar-md" />
      <div className="skeleton-bar" />
    </div>
  );
}

export function Workspace(props: Props) {
  return (
    <PriceReviewDecisionProvider>
      <WorkspaceContent {...props} />
    </PriceReviewDecisionProvider>
  );
}

function WorkspaceContent({ session, onSignOut, onReset }: Props) {
  const [route, setRoute] = useState(readRoute);
  const { page, tab } = route;
  const lang = useLanguage()?.lang;
  // Keep the confirmed creation with its reload, even if the dialog closes first.
  const [reload, setReload] = useState<{ created?: MessageKey }>({});
  const [usageQuery, setUsageQuery] = useState<UsageQuery>();
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [loading, setLoading] = useState(true);
  const [problem, setProblem] = useState("");
  const [stale, setStale] = useState(false);
  const [dialog, setDialog] = useState<DialogView>();
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [hostNavReady, setHostNavReady] = useState(false);
  const isMobileNav = useIsMobileNav();
  const navTriggerRef = useRef<HTMLButtonElement>(null);
  const drawerRef = useRef<HTMLDialogElement>(null);
  const drawerCloseRef = useRef<HTMLButtonElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const restoreFocusOnCloseRef = useRef(false);
  const focusDesktopNavOnCloseRef = useRef(false);
  // The workspace that the person last saw. Only the person moves the page to
  // another workspace after that, also when the workspace is no longer listed.
  // `null` means the listed selection disappeared and the next workspace must
  // be an explicit choice, also after a reload or history navigation.
  const [restored] = useState(() => restoreWorkspace(window));
  const selection = useRef<string | null>(restored.lost ? null : restored.ID);
  const reset = useEffectEvent(onReset);
  const hasOpenOperationDialog = useEffectEvent(() => Boolean(dialog));
  // `offeredRoute` admits only offered pages, and every host offers Overview.
  const [method, description] = pageDefinition(page)!;
  const host = getHost();
  const embedded = Boolean(host?.organizationId);

  const announceHostNav = useEffectEvent(() => {
    const registerEvent = new CustomEvent("delino:mobile-nav-register", {
      detail: { active: true },
      cancelable: true,
    });
    window.dispatchEvent(registerEvent);
    if (registerEvent.defaultPrevented) setHostNavReady(true);
    window.dispatchEvent(
      new CustomEvent("delino:mobile-nav-state", {
        detail: { open: mobileNavOpen },
      }),
    );
  });

  function closeMobileNav(restoreFocus = false) {
    restoreFocusOnCloseRef.current = restoreFocus;
    setMobileNavOpen(false);
  }

  function refresh(created?: MessageKey) {
    setLoading(true);
    setReload({ created });
  }

  function loadPage(next: Route, { keepSnapshot = false } = {}) {
    setRoute(next);
    setUsageQuery(undefined);
    if (!keepSnapshot) setSnapshot(undefined);
    setDialog(undefined);
    refresh();
  }

  function navigate(next: Page, options?: PageNavigateOptions) {
    const target = offeredRoute({ page: next, ...options });
    pushRoute(target.page, target.tab);
    loadPage(target, {
      keepSnapshot: page === "Requests" && target.page === page && !options,
    });
  }

  function setTab(next: string) {
    pushRoute(page, next);
    setRoute({ ...route, tab: next });
  }

  const restoreRoute = useEffectEvent(() => {
    // An entry of history can hold an earlier selection, or none.
    if (selection.current) rememberWorkspace(window, selection.current);
    else if (selection.current === null) rememberLostWorkspace(window);
    const next = readRoute();
    if (next.page !== page || next.tab !== tab) closeMobileNav();
    if (next.page !== page) {
      loadPage(next);
    } else if (next.tab !== tab) {
      setDialog(undefined);
      setRoute({ ...route, tab: next.tab });
    }
  });

  useEffect(() => {
    window.addEventListener("popstate", restoreRoute);
    window.addEventListener("hashchange", restoreRoute);
    return () => {
      window.removeEventListener("popstate", restoreRoute);
      window.removeEventListener("hashchange", restoreRoute);
    };
  }, []);

  // A directory refresh should not refocus the Installations title.
  // A Usage reply can arrive while the operator is editing the next filter.
  const hasSnapshot = Boolean(snapshot?.updated || snapshot?.dataFailed);
  const focusOnLoad =
    page === "Usage" || page === "Installations"
      ? Boolean(snapshot?.updated)
      : hasSnapshot;
  useEffect(() => {
    const title = document.getElementById("title");
    if (!title) return;
    const active = document.activeElement;
    // An embedded host owns controls outside this shell, such as the Console
    // product switcher menu. Keep keyboard focus there while the page mounts
    // or finishes loading instead of moving it behind the open menu.
    if (
      embedded &&
      active !== null &&
      active !== document.body &&
      !title.closest("#shell")?.contains(active)
    ) {
      return;
    }
    title.focus();
  }, [embedded, page, focusOnLoad]);

  useEffect(() => {
    document.title = pageLabel(page) + " · Delino Gateway";
  }, [page, lang]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setStale(false);
    setProblem("");
    async function load() {
      let loadingUsageReport = false;
      let loaded: { directory: Directory; session: Session } | undefined;
      try {
        const requestedWorkspace =
          selection.current === null
            ? ""
            : selection.current || session.Workspace;
        const { data: directory } = await execute<Directory>(
          { ...session, Workspace: requestedWorkspace },
          "identity.list",
          {},
          signal,
        );
        if (signal.aborted) return;
        const options = directory.Workspaces ?? [];
        const workspace =
          selection.current === null
            ? undefined
            : selection.current
              ? options.find((w) => w.ID === selection.current)
              : (options.find((w) => w.ID === session.Workspace) ?? options[0]);
        if (workspace) {
          selection.current = workspace.ID;
          rememberWorkspace(window, workspace.ID);
        } else if (selection.current) {
          // The selected workspace left the directory. Persist the lost state
          // so a reload or history navigation also waits for an explicit
          // choice, even if a later directory lists the old selection again.
          selection.current = null;
          rememberLostWorkspace(window);
        }
        const current = { ...session, Workspace: workspace?.ID ?? "" };
        if (!workspace && method !== "identity.list") {
          setSnapshot({ directory, session: current });
          return;
        }
        // Never retain rows from a workspace that is no longer accessible.
        setSnapshot((previous) =>
          previous?.session.Workspace === current.Workspace
            ? { ...previous, directory }
            : { directory, session: current },
        );
        loaded = { directory, session: current };
        const query = page === "Usage" ? usageQuery : undefined;
        loadingUsageReport = query !== undefined;
        const usageReport =
          query && (await loadUsageReport(current, query, signal));
        const data = usageReport
          ? undefined
          : method === "identity.list"
            ? directory
            : (await execute(current, method, {}, signal)).data;
        if (!signal.aborted) {
          setStale(false);
          setSnapshot({
            directory,
            session: current,
            data,
            usageReport,
            updated: new Date(),
          });
        }
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof ManagementError) {
          if (error.code === "unauthenticated") return reset(friendly(error));
          // A denied report can still be edited when the directory loaded.
          if (
            error.code === "permission_denied" &&
            !loadingUsageReport &&
            page !== "Overview" &&
            page !== "Requests"
          )
            setSnapshot(undefined);
        }
        setStale(true);
        const kept =
          page === "Overview" || page === "Requests" ? loaded : undefined;
        if (kept) {
          // Overview keeps its independent setup checks and Requests keeps its
          // independent tabs and lookup actions when the page data read fails.
          // Show the failure inside the page until a refresh succeeds.
          const failure = friendly(error);
          setSnapshot((previous) => {
            const same = previous?.session.Workspace === kept.session.Workspace;
            return {
              ...(same ? previous : {}),
              directory: kept.directory,
              session: kept.session,
              data: same ? previous?.data : undefined,
              dataFailed: true,
              dataError: page === "Requests" ? failure : undefined,
            };
          });
        } else if (
          reload.created &&
          !(
            error instanceof ManagementError &&
            error.code === "permission_denied"
          )
        ) {
          const reason = t("access.directoryRefreshFailed");
          setProblem(
            error instanceof ManagementError && error.requestId
              ? t("form.reasonWithRequestId", { reason, id: error.requestId })
              : reason,
          );
        } else {
          setProblem(friendly(error));
        }
      } finally {
        if (!signal.aborted) setLoading(false);
      }
    }
    void load();
    return () => controller.abort();
  }, [session, page, method, reload, usageQuery]);

  useEffect(() => {
    if (!isMobileNav && mobileNavOpen) {
      restoreFocusOnCloseRef.current = true;
      focusDesktopNavOnCloseRef.current = true;
      setMobileNavOpen(false);
    }
  }, [isMobileNav, mobileNavOpen]);

  useEffect(() => {
    if (!embedded) {
      setHostNavReady(false);
      return;
    }
    const onHostReady = () => {
      setHostNavReady(true);
      announceHostNav();
    };
    const onToggle = () => setMobileNavOpen((open) => !open);
    announceHostNav();
    window.addEventListener("delino:mobile-nav-host-ready", onHostReady);
    window.addEventListener("delino:mobile-nav-toggle", onToggle);
    return () => {
      window.removeEventListener("delino:mobile-nav-host-ready", onHostReady);
      window.removeEventListener("delino:mobile-nav-toggle", onToggle);
      setHostNavReady(false);
      window.dispatchEvent(
        new CustomEvent("delino:mobile-nav-state", { detail: { open: false } }),
      );
      window.dispatchEvent(
        new CustomEvent("delino:mobile-nav-register", {
          detail: { active: false },
        }),
      );
    };
  }, [embedded]);

  useEffect(() => {
    if (!embedded) return;
    window.dispatchEvent(
      new CustomEvent("delino:mobile-nav-state", {
        detail: { open: mobileNavOpen },
      }),
    );
  }, [embedded, mobileNavOpen]);

  useLayoutEffect(() => {
    if (!mobileNavOpen) return;
    const node = drawerRef.current;
    if (!node) return;
    previousFocusRef.current =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    if (!node.open) node.showModal();
    drawerCloseRef.current?.focus();
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKeyDown = (event: KeyboardEvent) => {
      if (hasOpenOperationDialog()) return;
      if (event.key === "Escape") {
        event.preventDefault();
        closeMobileNav(true);
        return;
      }
      if (event.key !== "Tab") return;
      const focusable = Array.from(
        node.querySelectorAll<HTMLElement>(
          'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
        ),
      );
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active =
        document.activeElement instanceof HTMLElement
          ? document.activeElement
          : null;
      if (event.shiftKey) {
        if (!active || active === first || !node.contains(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (!active || active === last || !node.contains(active)) {
        event.preventDefault();
        first.focus();
      }
    };
    const onFocusIn = (event: FocusEvent) => {
      if (hasOpenOperationDialog()) return;
      const target = event.target;
      if (target instanceof Node && !node.contains(target)) {
        drawerCloseRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    document.addEventListener("focusin", onFocusIn);
    return () => {
      document.body.style.overflow = previousOverflow;
      window.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("focusin", onFocusIn);
      if (node.open) node.close();
      if (restoreFocusOnCloseRef.current) {
        restoreFocusOnCloseRef.current = false;
        const target = focusDesktopNavOnCloseRef.current
          ? (document.querySelector<HTMLElement>(
              '.app-sidebar [aria-current="page"]',
            ) ?? document.getElementById("title"))
          : (navTriggerRef.current ?? previousFocusRef.current);
        focusDesktopNavOnCloseRef.current = false;
        if (target?.isConnected) target.focus();
      }
    };
  }, [mobileNavOpen]);

  useEffect(() => {
    if (!snapshot?.updated) return;
    const timer = window.setTimeout(() => setStale(true), 60000);
    return () => window.clearTimeout(timer);
  }, [snapshot?.updated]);

  const directory = snapshot?.directory;
  const workspace = snapshot?.session.Workspace ?? "";
  // Reserve the prompt label even while the prompt is hidden, so a workspace
  // with that name never looks like the unselected state when it is closed.
  const workspacePrompt = t("workspace.selectAWorkspace");
  const listedAccounts =
    page === "Accounts" && snapshot
      ? asRecord(snapshot.data).Accounts
      : undefined;
  // Access and host installations stay available without a workspace. Any
  // other page needs the selected workspace, so its dialogs must not submit
  // while the directory has no workspace for them.
  const workspaceUnavailable = method !== "identity.list" && !workspace;
  const permissions = directory?.Permissions?.[workspace] ?? [];
  const labels = directory && workspaceLabels(directory, [workspacePrompt]);
  const noWorkspace =
    !loading &&
    !problem &&
    Boolean(directory) &&
    !workspace &&
    method !== "identity.list";
  // The directory lists workspaces, but not the selected one. Keep the empty
  // option during a refresh so the picker never displays the first workspace.
  const selectionLost = Boolean(directory?.Workspaces?.length) && !workspace;
  const emptyWorkspaceGuidance =
    directory && noWorkspace && !selectionLost
      ? noWorkspaceGuidance(directory)
      : undefined;
  const activity = loading
    ? t("workspace.loadingPage", { page: pageLabel(page) })
    : stale && snapshot?.updated
      ? t("workspace.staleDataRefreshToCheck")
      : problem
        ? ""
        : noWorkspace
          ? selectionLost
            ? workspacePrompt
            : t("workspace.noWorkspaceSelectedOpenAccess")
          : snapshot?.updated
            ? t("workspace.updatedAt", {
                time: snapshot.updated.toLocaleTimeString(language()),
              })
            : "";

  const statusTone = loading
    ? "status-pill status-pill-loading"
    : stale || noWorkspace
      ? "status-pill status-pill-stale"
      : "status-pill";
  const actor = directory?.Actor ?? "";
  const actorRecord = directory?.Users?.find((u) => u.ID === actor);
  const actorDisplay = actorRecord?.Email || actorRecord?.Name || actor;
  // A disambiguated label appends a team and ID suffix to the workspace name.
  // Split the selected label so the picker can shorten only the workspace name
  // and always keep the distinguishing suffix visible, in reading order.
  const selectedWorkspace = workspace
    ? directory?.Workspaces?.find((item) => item.ID === workspace)
    : undefined;
  const selectedLabel = selectedWorkspace && labels?.get(selectedWorkspace.ID);
  const selectedParts =
    selectedWorkspace && selectedLabel?.startsWith(selectedWorkspace.Name)
      ? {
          name: selectedWorkspace.Name,
          suffix: selectedLabel.slice(selectedWorkspace.Name.length),
        }
      : undefined;

  const workspacePicker = (
    <div className="workspace-picker">
      <label className="workspace-picker-label" htmlFor="workspace">
        {t("workspace.workspace")}
      </label>
      <select
        id="workspace"
        className={
          selectedParts?.suffix ? "workspace-picker-truncated" : undefined
        }
        aria-label={t("workspace.workspace")}
        value={workspace}
        onChange={(event) => {
          selection.current = event.target.value;
          rememberWorkspace(window, event.target.value);
          loadPage({ page, tab });
        }}
      >
        {selectionLost && (
          <option value="" disabled>
            {workspacePrompt}
          </option>
        )}
        {directory?.Workspaces?.map((w) => (
          <option key={w.ID} value={w.ID}>
            {labels?.get(w.ID)}
          </option>
        ))}
      </select>
      {selectedParts?.suffix && (
        <span className="workspace-picker-value" aria-hidden="true">
          <span className="workspace-picker-workspace">
            {selectedParts.name}
          </span>
          <span className="workspace-picker-suffix">
            {selectedParts.suffix}
          </span>
        </span>
      )}
    </div>
  );

  const installationsOwnRefresh =
    page === "Installations" && Boolean(snapshot?.updated);
  const activityPill =
    !installationsOwnRefresh && activity ? (
      <div id="activity" className={statusTone} role="status">
        <span className="status-dot" aria-hidden="true" />
        <span>{activity}</span>
      </div>
    ) : null;

  const refreshButton = !installationsOwnRefresh && (
    <button
      id="refresh"
      type="button"
      className="secondary small"
      onClick={() => refresh()}
    >
      <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
        <path d="M21 12a9 9 0 1 1-2.64-6.36M21 3v6h-6" />
      </svg>
      {t("workspace.refresh")}
    </button>
  );

  const embeddedContextSubtitle = host?.organizationName
    ? host.organizationPath
      ? `${host.organizationName} · ${host.organizationPath}`
      : host.organizationName
    : host?.organizationPath;

  const embeddedSidebarHeader = embedded ? (
    <div className="gw-sidebar-context-header">
      <div className="gw-sidebar-context-top">
        <span className="gw-sidebar-context-identity">
          <GatewayMark size={18} />
          <span className="gw-sidebar-context-title">Gateway Cloud</span>
        </span>
      </div>
      {embeddedContextSubtitle ? (
        <div className="gw-sidebar-context-subtitle">
          {embeddedContextSubtitle}
        </div>
      ) : null}
    </div>
  ) : null;

  return (
    <div
      id="shell"
      className={embedded ? "gw-app-shell gw-embedded" : "gw-app-shell"}
    >
      <a
        className="skip"
        href="#title"
        onClick={(event) => {
          event.preventDefault();
          document.getElementById("title")?.focus();
        }}
      >
        {t("workspace.skipToContent")}
      </a>
      {!embedded && (
        <header className="topbar">
          <div className="topbar-left">
            <button
              ref={navTriggerRef}
              type="button"
              className="ghost small gw-mobile-nav-trigger"
              aria-label={t("signIn.delinoGatewayConsole")}
              aria-expanded={mobileNavOpen}
              aria-controls="gw-mobile-nav-drawer"
              onClick={() => setMobileNavOpen((open) => !open)}
            >
              <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M4 7h16M4 12h16M4 17h16" />
              </svg>
            </button>
            <Brand />
            {workspacePicker}
          </div>
          <div className="topbar-controls">
            {activityPill}
            <LanguageSelect />
            {refreshButton}
            {host && (
              <a className="topbar-link" href={host.accountUrl}>
                {t("common.account")}
              </a>
            )}
            {!host && actorDisplay && (
              <div className="actor-chip" title={actorDisplay}>
                <span className="actor-dot" aria-hidden="true">
                  {actorDisplay.slice(0, 1).toUpperCase()}
                </span>
                <span className="actor-id">{actorDisplay}</span>
                {directory?.InstallationOwner && (
                  <span className="actor-role-badge">{t("common.owner")}</span>
                )}
              </div>
            )}
            <button
              id="signout"
              type="button"
              className="secondary small"
              onClick={onSignOut}
            >
              {t("workspace.signOut")}
            </button>
          </div>
        </header>
      )}
      <div className="app-body">
        {!isMobileNav && (
          <aside className="app-sidebar">
            {embeddedSidebarHeader}
            <NavGroups page={page} onSelect={navigate} />
          </aside>
        )}
        <main id="main" className="app-main">
          {embedded && (
            <div className="gw-embedded-bar">
              <div className="gw-embedded-bar-left">
                {isMobileNav && !hostNavReady && (
                  <button
                    ref={navTriggerRef}
                    type="button"
                    className="ghost small gw-mobile-nav-trigger"
                    aria-label={t("signIn.delinoGatewayConsole")}
                    aria-expanded={mobileNavOpen}
                    aria-controls="gw-mobile-nav-drawer"
                    onClick={() => setMobileNavOpen((open) => !open)}
                  >
                    <svg
                      className="icon"
                      viewBox="0 0 24 24"
                      aria-hidden="true"
                    >
                      <path d="M4 7h16M4 12h16M4 17h16" />
                    </svg>
                  </button>
                )}
                {workspacePicker}
              </div>
              <div className="gw-embedded-bar-right">
                {activityPill}
                {refreshButton}
              </div>
            </div>
          )}
          {problem && (
            <p className="notice" id="problem" role="alert">
              {reload.created && <strong>{t(reload.created)} · </strong>}
              {problem}
            </p>
          )}
          <div id="view">
            {loading && !hasSnapshot ? (
              <>
                <div className="page-header">
                  <div className="page-title-group">
                    <h1 id="title" tabIndex={-1}>
                      {pageLabel(page)}
                    </h1>
                    <p id="description">{t(description)}</p>
                  </div>
                </div>
                <LoadingSkeleton overview={page === "Overview"} />
              </>
            ) : noWorkspace ? (
              <>
                <div className="page-header">
                  <div className="page-title-group">
                    <h1 id="title" tabIndex={-1}>
                      {pageLabel(page)}
                    </h1>
                    <p id="description">{t(description)}</p>
                  </div>
                </div>
                {selectionLost ? (
                  <EmptyState
                    title={workspacePrompt}
                    description={t("workspace.selectedWorkspaceUnavailable")}
                  />
                ) : (
                  <EmptyState
                    title={
                      emptyWorkspaceGuidance?.title ??
                      t("workspace.selectOrCreateAWorkspace")
                    }
                    description={
                      emptyWorkspaceGuidance?.description ??
                      t("workspace.openAccessToViewYour")
                    }
                    action={
                      <button
                        type="button"
                        className="primary"
                        onClick={() => navigate("Access")}
                      >
                        {t("workspace.openAccess")}
                      </button>
                    }
                  />
                )}
              </>
            ) : hasSnapshot && directory ? (
              <PageContent
                // Access covers every workspace, so a selected workspace change
                // keeps the controls on the page mounted.
                key={page === "Access" ? page : `${page}-${workspace}`}
                page={page}
                session={snapshot.session}
                directory={directory}
                permissions={permissions}
                data={snapshot.data}
                dataPending={loading}
                dataFailed={snapshot.dataFailed}
                dataError={snapshot.dataError}
                usage={
                  page === "Usage"
                    ? {
                        report: snapshot.usageReport,
                        loading,
                        submit: setUsageQuery,
                      }
                    : undefined
                }
                initialOptions={route}
                requestedTab={tab}
                setTab={setTab}
                navigate={navigate}
                open={setDialog}
                refresh={refresh}
                onReset={onReset}
              />
            ) : (
              <div className="page-header">
                <div className="page-title-group">
                  <h1 id="title" tabIndex={-1}>
                    {pageLabel(page)}
                  </h1>
                  <p id="description">{t(description)}</p>
                </div>
              </div>
            )}
          </div>
        </main>
      </div>
      {mobileNavOpen && (
        <dialog
          ref={drawerRef}
          id="gw-mobile-nav-drawer"
          className="gw-nav-drawer"
          aria-modal="true"
          aria-label={t("workspace.workspace")}
          onCancel={(event) => {
            event.preventDefault();
            if (!dialog) closeMobileNav(true);
          }}
          onClick={(event) => {
            if (event.target === event.currentTarget) closeMobileNav(true);
          }}
        >
          <div className="gw-nav-drawer-panel">
            <div className="gw-nav-drawer-header">
              {embeddedSidebarHeader ?? <Brand compact />}
              <button
                ref={drawerCloseRef}
                type="button"
                className="ghost small gw-nav-drawer-close"
                aria-label={t("dialog.close")}
                onClick={() => closeMobileNav(true)}
              >
                <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M18 6 6 18M6 6l12 12" />
                </svg>
              </button>
            </div>
            <div className="gw-nav-drawer-body">
              <NavGroups
                page={page}
                onSelect={(name) => {
                  if (name === page) {
                    closeMobileNav(true);
                    return;
                  }
                  closeMobileNav(false);
                  navigate(name);
                }}
              />
            </div>
          </div>
        </dialog>
      )}
      {dialog && snapshot && (
        <OperationDialog
          view={dialog}
          session={snapshot.session}
          directory={snapshot.directory}
          directoryFresh={
            Boolean(snapshot.updated) && !loading && !stale && !problem
          }
          workspaceUnavailable={workspaceUnavailable}
          virtualKeys={
            page === "Virtual keys" ? asArray(snapshot.data) : undefined
          }
          aliases={
            page === "Aliases" ? asArray<Values>(snapshot.data) : undefined
          }
          providerKeys={
            page === "Provider keys"
              ? asArray<Values>(snapshot.data)
              : undefined
          }
          models={
            page === "Models" ? asArray<Values>(snapshot.data) : undefined
          }
          providers={
            page === "Providers" ? asArray<Values>(snapshot.data) : undefined
          }
          accounts={
            Array.isArray(listedAccounts)
              ? asArray<Values>(listedAccounts)
              : undefined
          }
          permissions={permissions}
          onOpen={setDialog}
          onClose={() => setDialog(undefined)}
          onRefresh={refresh}
          refreshProblem={reload.created ? problem : undefined}
          onReset={onReset}
        />
      )}
    </div>
  );
}
