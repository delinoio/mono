// SPDX-License-Identifier: Apache-2.0
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { OperationDialog, type DialogView } from "./dialog";
import { language, type MessageKey, t, useLanguage } from "./i18n";
import { LanguageSelect } from "./language";
import {
  execute,
  friendly,
  getHost,
  ManagementError,
  pageDefinition,
  pageLabel,
  type Directory,
  type Page,
  type Session,
} from "./operations";
import { PageContent } from "./page-content";
import type { PageNavigateOptions } from "./pages/types";
import { EmptyState } from "./ui";
import { Brand } from "./welcome";

interface Snapshot {
  directory: Directory;
  session: Session;
  data?: unknown;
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
  if (window.location.hash !== hash) window.history.pushState(null, "", hash);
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

export function Workspace({ session, onSignOut, onReset }: Props) {
  const [route, setRoute] = useState(readRoute);
  const { page, tab } = route;
  const lang = useLanguage()?.lang;
  const [revision, setRevision] = useState(0);
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [loading, setLoading] = useState(true);
  const [problem, setProblem] = useState("");
  const [stale, setStale] = useState(false);
  const [dialog, setDialog] = useState<DialogView>();
  const selection = useRef(session.Workspace);
  const reset = useEffectEvent(onReset);
  // `offeredRoute` admits only offered pages, and every host offers Overview.
  const [method, description] = pageDefinition(page)!;
  const host = getHost();

  function refresh() {
    setRevision((n) => n + 1);
  }

  function loadPage(next: Route) {
    setRoute(next);
    setSnapshot(undefined);
    setDialog(undefined);
    refresh();
  }

  function navigate(next: Page, options?: PageNavigateOptions) {
    const target = offeredRoute({ page: next, ...options });
    pushRoute(target.page, target.tab);
    loadPage(target);
  }

  function setTab(next: string) {
    pushRoute(page, next);
    setRoute({ ...route, tab: next });
  }

  const restoreRoute = useEffectEvent(() => {
    const next = readRoute();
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

  useEffect(() => {
    document.getElementById("title")?.focus();
  }, [page, snapshot?.updated]);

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
      try {
        const { data: directory } = await execute<Directory>(
          { ...session, Workspace: selection.current },
          "identity.list",
          {},
          signal,
        );
        if (signal.aborted) return;
        const options = directory.Workspaces ?? [];
        const workspace =
          options.find((w) => w.ID === selection.current) ?? options[0];
        selection.current = workspace?.ID ?? "";
        const current = { ...session, Workspace: selection.current };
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
        const data =
          method === "identity.list"
            ? directory
            : (await execute(current, method, {}, signal)).data;
        if (!signal.aborted)
          setSnapshot({
            directory,
            session: current,
            data,
            updated: new Date(),
          });
      } catch (error) {
        if (signal.aborted) return;
        if (error instanceof ManagementError) {
          if (error.code === "unauthenticated") return reset(friendly(error));
          if (error.code === "permission_denied") setSnapshot(undefined);
        }
        setStale(true);
        setProblem(friendly(error));
      } finally {
        if (!signal.aborted) setLoading(false);
      }
    }
    void load();
    return () => controller.abort();
  }, [session, method, revision]);

  useEffect(() => {
    if (!snapshot?.updated) return;
    const timer = window.setTimeout(() => setStale(true), 60000);
    return () => window.clearTimeout(timer);
  }, [snapshot?.updated]);

  const directory = snapshot?.directory;
  const workspace = snapshot?.session.Workspace ?? "";
  const permissions = directory?.Permissions?.[workspace] ?? [];
  const noWorkspace =
    !loading &&
    !problem &&
    Boolean(directory) &&
    !workspace &&
    method !== "identity.list";
  const activity = loading
    ? t("workspace.loadingPage", { page: pageLabel(page) })
    : stale && snapshot?.updated
      ? t("workspace.staleDataRefreshToCheck")
      : problem
        ? ""
        : noWorkspace
          ? t("workspace.noWorkspaceSelectedOpenAccess")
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

  return (
    <div id="shell" className="gw-app-shell">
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
      <header className="topbar">
        <div className="topbar-left">
          <Brand />
          <div className="workspace-picker">
            <label className="workspace-picker-label" htmlFor="workspace">
              {t("workspace.workspace")}
            </label>
            <select
              id="workspace"
              aria-label={t("workspace.workspace")}
              value={workspace}
              onChange={(event) => {
                selection.current = event.target.value;
                loadPage({ page, tab });
              }}
            >
              {directory?.Workspaces?.map((w) => (
                <option key={w.ID} value={w.ID}>
                  {w.Name}
                </option>
              ))}
            </select>
          </div>
        </div>
        <div className="topbar-controls">
          {activity && (
            <div id="activity" className={statusTone} role="status">
              <span className="status-dot" aria-hidden="true" />
              <span>{activity}</span>
            </div>
          )}
          {!host?.organizationId && <LanguageSelect />}
          <button
            id="refresh"
            type="button"
            className="secondary small"
            onClick={refresh}
          >
            <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
              <path d="M21 12a9 9 0 1 1-2.64-6.36M21 3v6h-6" />
            </svg>
            {t("workspace.refresh")}
          </button>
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
      <div className="app-body">
        <aside className="app-sidebar">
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
                    onClick={() => navigate(name)}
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
        </aside>
        <main id="main" className="app-main">
          {problem && (
            <p className="notice" id="problem" role="alert">
              {problem}
            </p>
          )}
          <div id="view">
            {loading && !snapshot?.updated ? (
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
                <EmptyState
                  title={t("workspace.selectOrCreateAWorkspace")}
                  description={t("workspace.openAccessToViewYour")}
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
              </>
            ) : snapshot?.updated && directory ? (
              <PageContent
                key={`${page}-${workspace}`}
                page={page}
                session={snapshot.session}
                directory={directory}
                permissions={permissions}
                data={snapshot.data}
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
      {dialog && snapshot && (
        <OperationDialog
          view={dialog}
          session={snapshot.session}
          permissions={permissions}
          onOpen={setDialog}
          onClose={() => setDialog(undefined)}
          onRefresh={refresh}
          onReset={onReset}
        />
      )}
    </div>
  );
}
