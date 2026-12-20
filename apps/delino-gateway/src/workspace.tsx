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
  const activity = loading
    ? "Loading " + page.toLowerCase() + "…"
    : stale && snapshot?.updated
      ? "Stale data. Refresh to check for changes."
      : problem
        ? ""
        : !workspace && method !== "identity.list"
          ? "No workspace selected. Open Access to view your teams and available actions."
          : snapshot?.updated &&
            "Updated " + snapshot.updated.toLocaleTimeString();

  return (
    <div id="shell">
      <a className="skip" href="#title">
        Skip to content
      </a>
      <aside>
        <Brand />
        <nav aria-label="Workspace">
          {(Object.keys(pages) as Page[]).map((name) => (
            <button
              key={name}
              aria-current={name === page ? "page" : false}
              onClick={() => navigate(name)}
            >
              <svg viewBox="0 0 24 24" aria-hidden="true">
                <path d={pages[name][2]} />
              </svg>
              {name}
            </button>
          ))}
        </nav>
      </aside>
      <section className="content">
        <header>
          <label>
            Workspace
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
          </label>
          <button id="signout" onClick={onSignOut}>
            Sign out
          </button>
        </header>
        <main id="main">
          <div className="heading">
            <div>
              <h1 id="title" ref={title} tabIndex={-1}>
                {page}
              </h1>
              <p id="description">{description}</p>
            </div>
            <button id="refresh" onClick={refresh}>
              Refresh
            </button>
          </div>
          <div id="activity" role="status">
            {activity}
          </div>
          <p className="notice" id="problem" role="alert">
            {problem}
          </p>
          <div id="actions" className="row">
            {available.map((action, index) => (
              <button
                key={action}
                className={index === 0 ? "primary" : undefined}
                onClick={() => setDialog({ action })}
              >
                {operations[action].title}
              </button>
            ))}
          </div>
          <div id="view">
            {snapshot?.updated && (
              <PageContent
                key={page}
                page={page}
                data={snapshot.data}
                columns={columns}
                next={available[0]}
                navigate={navigate}
                open={setDialog}
              />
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
