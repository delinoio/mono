// SPDX-License-Identifier: Apache-2.0
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { OperationDialog, type DialogView } from "./dialog";
import {
  canAccess,
  canOperate,
  execute,
  friendly,
  ManagementError,
  operations,
  pages,
  type Action,
  type Directory,
  type Page,
  type Session,
} from "./operations";
import { PageContent } from "./page-content";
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

const navGroups: { label?: string; items: Page[] }[] = [
  { items: ["Overview"] },
  {
    label: "Routing",
    items: ["Providers", "Provider keys", "Models", "Aliases"],
  },
  {
    label: "Access & Policy",
    items: ["Virtual keys", "Policies"],
  },
  {
    label: "Observability",
    items: ["Usage", "Requests", "Agent runs", "Health"],
  },
  {
    label: "Administration",
    items: ["Access", "Configuration"],
  },
];

const destructiveActions = new Set<Action>([
  "provider.delete",
  "credential.revoke",
  "alias.delete",
  "cache.invalidate",
  "key.cancel",
  "key.revoke",
  "run.stop",
  "role.remove",
  "service.revoke",
  "session.revoke",
  "video.cancel",
]);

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
  const [page, setPage] = useState<Page>("Overview");
  const [revision, setRevision] = useState(0);
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [loading, setLoading] = useState(true);
  const [problem, setProblem] = useState("");
  const [stale, setStale] = useState(false);
  const [dialog, setDialog] = useState<DialogView>();
  const title = useRef<HTMLHeadingElement>(null);
  const selection = useRef(session.Workspace);
  const reset = useEffectEvent(onReset);
  const [method, description, , actions = [], columns] = pages[page];

  function refresh() {
    setRevision((n) => n + 1);
  }

  function navigate(next: Page) {
    setPage(next);
    setSnapshot(undefined);
    setDialog(undefined);
    refresh();
  }

  useEffect(() => {
    document.title = page + " · Delino Gateway";
    title.current?.focus();
  }, [page]);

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
  const available =
    loading || problem || !directory
      ? []
      : actions.filter((action) =>
          method === "identity.list"
            ? canAccess(action, directory)
            : canOperate(action, permissions),
        );
  const primaryAction = available[0];
  const secondaryActions = available.slice(1);
  const activity = loading
    ? "Loading " + page.toLowerCase() + "…"
    : stale && snapshot?.updated
      ? "Stale data. Refresh to check for changes."
      : problem
        ? ""
        : !workspace && method !== "identity.list"
          ? "No workspace selected. Open Access to view your teams and available actions."
          : snapshot?.updated
            ? "Updated " + snapshot.updated.toLocaleTimeString()
            : "";

  const statusTone = loading
    ? "status-pill status-pill-loading"
    : stale || (!workspace && method !== "identity.list")
      ? "status-pill status-pill-stale"
      : "status-pill";
  const actor = directory?.Actor ?? "";

  return (
    <div id="shell">
      <a className="skip" href="#title">
        Skip to content
      </a>
      <aside>
        <div className="sidebar-brand">
          <Brand />
        </div>
        <nav className="sidebar-nav" aria-label="Workspace">
          {navGroups.map((group, groupIndex) => (
            <div className="nav-group" key={group.label ?? groupIndex}>
              {group.label && (
                <span className="nav-group-label">{group.label}</span>
              )}
              {group.items.map((name) => (
                <button
                  key={name}
                  type="button"
                  aria-current={name === page ? "page" : false}
                  onClick={() => navigate(name)}
                >
                  <svg viewBox="0 0 24 24" aria-hidden="true">
                    <path d={pages[name][2]} />
                  </svg>
                  <span>{name}</span>
                </button>
              ))}
            </div>
          ))}
        </nav>
        {actor && (
          <div className="sidebar-footer">
            <div className="actor-chip" title={actor}>
              <span className="actor-dot" aria-hidden="true">
                {actor.slice(0, 1).toUpperCase()}
              </span>
              <span className="actor-id">{actor}</span>
            </div>
          </div>
        )}
      </aside>
      <section className="content">
        <header className="topbar">
          <div className="workspace-picker">
            <label className="workspace-picker-label" htmlFor="workspace">
              <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M3 7h7v7H3zM14 3h7v7h-7zM14 14h7v7h-7z" />
              </svg>
              Workspace
            </label>
            <select
              id="workspace"
              value={workspace}
              onChange={(event) => {
                selection.current = event.target.value;
                navigate(page);
              }}
            >
              {directory?.Workspaces?.map((w) => (
                <option key={w.ID} value={w.ID}>
                  {w.Name}
                </option>
              ))}
            </select>
          </div>
          <div className="topbar-controls">
            {activity && (
              <div id="activity" className={statusTone} role="status">
                <span className="status-dot" aria-hidden="true" />
                <span>{activity}</span>
              </div>
            )}
            <button
              id="refresh"
              type="button"
              className="small"
              onClick={refresh}
            >
              <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M21 12a9 9 0 1 1-2.64-6.36M21 3v6h-6" />
              </svg>
              Refresh
            </button>
            <button
              id="signout"
              type="button"
              className="secondary small"
              onClick={onSignOut}
            >
              Sign out
            </button>
          </div>
        </header>
        <main id="main">
          <div className="page-header">
            <div className="page-title-group">
              <h1 id="title" ref={title} tabIndex={-1}>
                {page}
              </h1>
              <p id="description">{description}</p>
            </div>
            {primaryAction && (
              <div className="page-primary-action">
                <button
                  type="button"
                  className="primary"
                  onClick={() => setDialog({ action: primaryAction })}
                >
                  {operations[primaryAction].title}
                </button>
              </div>
            )}
          </div>
          {problem && (
            <p className="notice" id="problem" role="alert">
              {problem}
            </p>
          )}
          {secondaryActions.length > 0 && (
            <div id="actions" className="row" aria-label="Additional actions">
              {secondaryActions.map((action) => (
                <button
                  key={action}
                  type="button"
                  className={
                    destructiveActions.has(action)
                      ? "danger-subtle small"
                      : "small"
                  }
                  onClick={() => setDialog({ action })}
                >
                  {operations[action].title}
                </button>
              ))}
            </div>
          )}
          <div id="view">
            {loading && !snapshot?.updated ? (
              <LoadingSkeleton overview={page === "Overview"} />
            ) : (
              snapshot?.updated && (
                <PageContent
                  key={page}
                  page={page}
                  data={snapshot.data}
                  columns={columns}
                  next={primaryAction}
                  navigate={navigate}
                  open={setDialog}
                />
              )
            )}
          </div>
        </main>
      </section>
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
