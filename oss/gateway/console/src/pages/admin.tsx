// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import { CopyState, useCopyState } from "../clipboard";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDateTime,
  formatNumber,
  redactSecretStrings,
  redactValue,
  toYamlPreview,
} from "../format";
import {
  canAccess,
  canOperate,
  execute,
  friendly,
  supports,
  type Values,
} from "../operations";
import {
  Badge,
  EmptyState,
  KpiCard,
  RawJsonDetails,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import type { PageContext } from "./types";

/* ==========================================================================
   Access Page (Completely Redesigned — works without a workspace!)
   ========================================================================== */

export function AccessPage({
  requestedTab,
  setTab,
  session,
  directory,
  open,
}: PageContext) {
  const [memberFilter, setMemberFilter] = useState("");
  const [scopeFilter, setScopeFilter] = useState("all");

  // My sessions state
  const [sessions, setSessions] = useState<Values[] | null>(null);
  const [sessionsBusy, setSessionsBusy] = useState(false);
  const [sessionsError, setSessionsError] = useState("");

  // Hybrid state (InstallationOwner only)
  const [hybrid, setHybrid] = useState<Values | null>(null);
  const [hybridBusy, setHybridBusy] = useState(false);
  const [hybridError, setHybridError] = useState("");

  const users = directory.Users ?? [];
  const orgs = directory.Organizations ?? [];
  const teams = directory.Teams ?? [];
  const workspaces = directory.Workspaces ?? [];
  const services = directory.Services ?? [];
  const bindings = directory.Bindings ?? [];
  const isOwner = directory.InstallationOwner === true;

  const scopeNames = new Map<string, string>();
  for (const o of orgs) scopeNames.set(o.ID, o.Name || o.ID);
  for (const t of teams) scopeNames.set(t.ID, t.Name || t.ID);
  for (const w of workspaces) scopeNames.set(w.ID, w.Name || w.ID);

  const { tabs, active: tab } = pageTabs(requestedTab, [
    ...(supports("role.bind")
      ? [{ id: "members" as const, label: "Members & Roles" }]
      : []),
    { id: "scopes", label: "Org & Workspaces" },
    ...(supports("service.create")
      ? [{ id: "services" as const, label: "Service accounts" }]
      : []),
    ...(supports("session.list")
      ? [{ id: "sessions" as const, label: "My sessions" }]
      : []),
    ...(isOwner && supports("hybrid.status") && supports("hybrid.replay")
      ? [{ id: "hybrid" as const, label: "Hybrid", badge: "Owner" }]
      : []),
  ]);

  useEffect(() => {
    if (
      tab === "sessions" &&
      sessions === null &&
      canAccess("session.list", directory)
    ) {
      setSessionsBusy(true);
      setSessionsError("");
      execute(session, "session.list", {})
        .then((res) => setSessions(asArray<Values>(res.data)))
        .catch((err) => setSessionsError(friendly(err)))
        .finally(() => setSessionsBusy(false));
    }
    if (tab === "hybrid" && hybrid === null && isOwner) {
      setHybridBusy(true);
      setHybridError("");
      execute(session, "hybrid.status", {})
        .then((res) => setHybrid(asRecord(res.data)))
        .catch((err) => setHybridError(friendly(err)))
        .finally(() => setHybridBusy(false));
    }
  }, [tab]);

  const query = memberFilter.trim().toLowerCase();
  const filteredUsers = users.filter((user) => {
    const userBindings = bindings.filter((b) => b.User === user.ID);
    if (
      scopeFilter !== "all" &&
      !userBindings.some((b) => b.Scope === scopeFilter)
    ) {
      return false;
    }
    if (!query) return true;
    const bindingText = userBindings
      .map((b) => `${scopeNames.get(b.Scope) ?? b.Scope} ${b.Role}`)
      .join(" ");
    return `${user.Email ?? ""} ${user.Name ?? ""} ${user.ID} ${bindingText}`
      .toLowerCase()
      .includes(query);
  });

  const allScopeOptions = [
    ...orgs.map((o) => ({ id: o.ID, label: `Org · ${o.Name || o.ID}` })),
    ...teams.map((t) => ({ id: t.ID, label: `Team · ${t.Name || t.ID}` })),
  ];

  // `Held` is only the count of held deliveries. `HeldIDs` names them.
  const heldHybrid = asArray<string>(hybrid?.HeldIDs);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Access
          </h1>
          <p id="description">
            {supports("role.bind")
              ? "Manage organizations, teams, member roles, service accounts, and personal sessions."
              : "Manage your teams and workspaces."}
          </p>
        </div>
        <div className="page-primary-action">
          {canAccess("session.revoke", directory) && (
            <button
              type="button"
              onClick={() => open({ action: "session.revoke" })}
            >
              Revoke session
            </button>
          )}
          {canAccess("invite", directory) && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "invite" })}
            >
              + Invite user
            </button>
          )}
        </div>
      </div>

      {tabs.length > 1 && (
        <SubTabs
          label="Access views"
          active={tab}
          onChange={setTab}
          tabs={tabs}
        />
      )}

      {tab === "members" && (
        <>
          <div className="kpi-grid">
            <KpiCard
              label="Members"
              value={formatNumber(users.length)}
              caption={
                isOwner
                  ? "You are installation owner"
                  : "Visible directory users"
              }
            />
            <KpiCard
              label="Scopes"
              value={`${orgs.length} orgs · ${teams.length} teams`}
              caption={`${workspaces.length} workspace${workspaces.length === 1 ? "" : "s"} accessible`}
            />
            <KpiCard
              label="Service accounts"
              value={formatNumber(services.length)}
              caption="Scoped automation tokens"
            />
          </div>

          <article className="table-card">
            <div className="table-toolbar">
              <div className="row grow">
                <SearchInput
                  id="filter-members"
                  label="Filter members"
                  placeholder="Filter members…"
                  value={memberFilter}
                  onChange={setMemberFilter}
                />
                <select
                  aria-label="Filter by scope"
                  className="toolbar-select"
                  value={scopeFilter}
                  onChange={(e) => setScopeFilter(e.target.value)}
                >
                  <option value="all">All scopes</option>
                  {allScopeOptions.map((s) => (
                    <option key={s.id} value={s.id}>
                      {s.label}
                    </option>
                  ))}
                </select>
              </div>
              <Badge>
                {filteredUsers.length} member
                {filteredUsers.length === 1 ? "" : "s"}
              </Badge>
            </div>
            {filteredUsers.length === 0 ? (
              <EmptyState
                title="No members found"
                description="Invite a user or clear your filters to view directory accounts."
              />
            ) : (
              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label="Members table"
              >
                <table>
                  <thead>
                    <tr>
                      <th>Member</th>
                      <th>Role bindings</th>
                      <th className="cell-actions">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredUsers.map((user) => {
                      const label = user.Email || user.Name || user.ID;
                      const isSelf = user.ID === directory.Actor;
                      const userBindings = bindings.filter(
                        (b) => b.User === user.ID,
                      );
                      return (
                        <tr key={user.ID}>
                          <td>
                            <div className="member-cell">
                              <span className="actor-dot" aria-hidden="true">
                                {label.slice(0, 1).toUpperCase()}
                              </span>
                              <div className="cell-stack">
                                <div className="row">
                                  <span className="cell-strong">{label}</span>
                                  {isSelf && isOwner && (
                                    <Badge tone={BadgeTone.Accent}>
                                      Installation owner
                                    </Badge>
                                  )}
                                  {isSelf && !isOwner && <Badge>You</Badge>}
                                </div>
                                <span className="caption cell-mono">
                                  {user.ID}
                                </span>
                              </div>
                            </div>
                          </td>
                          <td>
                            <div className="pill-list">
                              {userBindings.length > 0 ? (
                                userBindings.map((b, idx) => (
                                  <Badge key={idx}>
                                    {scopeNames.get(b.Scope) ?? b.Scope} ·{" "}
                                    {b.Role}
                                  </Badge>
                                ))
                              ) : (
                                <span className="caption">
                                  No scope bindings
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="cell-actions">
                            <div className="row row-end">
                              {canAccess("role.bind", directory) && (
                                <button
                                  type="button"
                                  className="link"
                                  onClick={() =>
                                    open({
                                      action: "role.bind",
                                      initial: { User: user.ID },
                                    })
                                  }
                                >
                                  Assign role
                                </button>
                              )}
                              {!isSelf &&
                                canAccess("team.transfer", directory) && (
                                  <button
                                    type="button"
                                    className="link"
                                    onClick={() =>
                                      open({
                                        action: "team.transfer",
                                        initial: { User: user.ID },
                                      })
                                    }
                                  >
                                    Transfer
                                  </button>
                                )}
                              {!isSelf && canAccess("recover", directory) && (
                                <button
                                  type="button"
                                  className="link"
                                  onClick={() =>
                                    open({
                                      action: "recover",
                                      initial: { User: user.ID },
                                    })
                                  }
                                >
                                  Recover
                                </button>
                              )}
                              {!isSelf &&
                                canAccess("role.remove", directory) && (
                                  <button
                                    type="button"
                                    className="danger-subtle small"
                                    onClick={() =>
                                      open({
                                        action: "role.remove",
                                        initial: {
                                          User: user.ID,
                                          Scope: userBindings[0]?.Scope ?? "",
                                        },
                                      })
                                    }
                                  >
                                    Remove role
                                  </button>
                                )}
                              <button
                                type="button"
                                className="link"
                                onClick={() =>
                                  open({
                                    row: {
                                      ...user,
                                      Bindings: userBindings,
                                    },
                                    page: "Access",
                                  })
                                }
                              >
                                Inspect
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </article>
        </>
      )}

      {tab === "scopes" && (
        <div className="section-stack">
          <div className="row">
            {canAccess("organization.create", directory) && (
              <button
                type="button"
                className="primary small"
                onClick={() => open({ action: "organization.create" })}
              >
                + Create organization
              </button>
            )}
            {canAccess("team.create", directory) && (
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "team.create" })}
              >
                + Create team
              </button>
            )}
            {canAccess("workspace.create", directory) && (
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "workspace.create" })}
              >
                + Create workspace
              </button>
            )}
          </div>

          <article className="surface-card">
            <h2>Organizations ({orgs.length})</h2>
            {orgs.length === 0 ? (
              <p className="caption mt-sm">No organizations visible.</p>
            ) : (
              <div className="inset-list mt-md">
                {orgs.map((org) => {
                  const grants = directory.Permissions?.[org.ID] ?? [];
                  return (
                    <div className="inset-row" key={org.ID}>
                      <div className="cell-stack">
                        <span className="cell-strong">
                          {org.Name || org.ID}
                        </span>
                        <span className="caption cell-mono">{org.ID}</span>
                      </div>
                      <div className="row">
                        <div className="pill-list">
                          {grants.map((g) => (
                            <Badge key={g} tone={BadgeTone.Accent}>
                              {g}
                            </Badge>
                          ))}
                        </div>
                        {canAccess("team.create", directory) && (
                          <button
                            type="button"
                            className="link"
                            onClick={() =>
                              open({
                                action: "team.create",
                                initial: { Organization: org.ID },
                              })
                            }
                          >
                            + Team
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </article>

          <article className="surface-card">
            <h2>Teams ({teams.length})</h2>
            {teams.length === 0 ? (
              <p className="caption mt-sm">No teams visible.</p>
            ) : (
              <div className="inset-list mt-md">
                {teams.map((team) => {
                  const grants = directory.Permissions?.[team.ID] ?? [];
                  return (
                    <div className="inset-row" key={team.ID}>
                      <div className="cell-stack">
                        <span className="cell-strong">
                          {team.Name || team.ID}
                        </span>
                        <span className="caption cell-mono">{team.ID}</span>
                      </div>
                      <div className="row">
                        <div className="pill-list">
                          {grants.map((g) => (
                            <Badge key={g} tone={BadgeTone.Accent}>
                              {g}
                            </Badge>
                          ))}
                        </div>
                        {canAccess("workspace.create", directory) && (
                          <button
                            type="button"
                            className="link"
                            onClick={() =>
                              open({
                                action: "workspace.create",
                                initial: { Team: team.ID },
                              })
                            }
                          >
                            + Workspace
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </article>

          <article className="surface-card">
            <h2>Workspaces ({workspaces.length})</h2>
            {workspaces.length === 0 ? (
              <p className="caption mt-sm">
                No workspaces assigned yet. Create a workspace under a managed
                team or request access from a team admin.
              </p>
            ) : (
              <div className="inset-list mt-md">
                {workspaces.map((ws) => {
                  const grants = directory.Permissions?.[ws.ID] ?? [];
                  return (
                    <div className="inset-row" key={ws.ID}>
                      <div className="cell-stack">
                        <span className="cell-strong">{ws.Name}</span>
                        <span className="caption cell-mono">{ws.ID}</span>
                      </div>
                      <div className="pill-list">
                        {grants.map((g) => (
                          <Badge key={g} tone={BadgeTone.Success}>
                            {g}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </article>
        </div>
      )}

      {tab === "services" && (
        <article className="table-card">
          <div className="table-toolbar">
            <h2>Service accounts ({services.length})</h2>
            {canAccess("service.create", directory) && (
              <button
                type="button"
                className="primary small"
                onClick={() => open({ action: "service.create" })}
              >
                + Create service account
              </button>
            )}
          </div>
          {services.length === 0 ? (
            <EmptyState
              title="No service accounts yet"
              description="Create a scoped service account for CI/CD or automation instead of sharing personal credentials."
            />
          ) : (
            <div className="scroll" tabIndex={0}>
              <table>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>ID</th>
                    <th>Owner</th>
                    <th>Permissions</th>
                    <th className="cell-actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {services.map((svc) => (
                    <tr key={svc.ID}>
                      <td className="cell-strong">{svc.Name || svc.ID}</td>
                      <td className="cell-mono">{svc.ID}</td>
                      <td className="cell-mono">{svc.Owner || "—"}</td>
                      <td>
                        <div className="pill-list">
                          {(svc.Permissions ?? []).map((p) => (
                            <Badge key={p}>{p}</Badge>
                          ))}
                        </div>
                      </td>
                      <td className="cell-actions">
                        {canAccess("service.revoke", directory) && (
                          <button
                            type="button"
                            className="danger-subtle small"
                            onClick={() =>
                              open({
                                action: "service.revoke",
                                initial: { ID: svc.ID },
                              })
                            }
                          >
                            Revoke
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </article>
      )}

      {tab === "sessions" && (
        <div className="section-stack">
          <article className="surface-card">
            <div className="entity-card-head">
              <div className="cell-stack">
                <h2>Personal account</h2>
                <p className="caption">
                  Signed in as{" "}
                  <span className="cell-mono">{directory.Actor}</span>
                </p>
              </div>
              <div className="row">
                {canAccess("oidc.link", directory) && (
                  <button
                    type="button"
                    className="small"
                    onClick={() => open({ action: "oidc.link" })}
                  >
                    Link OIDC
                  </button>
                )}
                {canAccess("session.revoke", directory) && (
                  <button
                    type="button"
                    className="danger-subtle small"
                    onClick={() =>
                      open({
                        action: "session.revoke",
                        initial: { ID: session.ID },
                      })
                    }
                  >
                    Revoke current session
                  </button>
                )}
              </div>
            </div>
          </article>

          <article className="surface-card">
            <div className="card-header">
              <h2>Active sessions</h2>
              <button
                type="button"
                className="small"
                disabled={sessionsBusy}
                onClick={() => {
                  setSessionsBusy(true);
                  setSessionsError("");
                  execute(session, "session.list", {})
                    .then((res) => setSessions(asArray<Values>(res.data)))
                    .catch((err) => setSessionsError(friendly(err)))
                    .finally(() => setSessionsBusy(false));
                }}
              >
                {sessionsBusy ? "Refreshing…" : "Refresh sessions"}
              </button>
            </div>
            {sessionsError && (
              <p className="notice" role="alert">
                {sessionsError}
              </p>
            )}
            {sessions && sessions.length > 0 ? (
              <div className="inset-list">
                {sessions.map((s) => {
                  const id = String(s.ID ?? "");
                  const isCurrent = id === session.ID;
                  return (
                    <div className="inset-row" key={id}>
                      <div className="cell-stack">
                        <div className="row">
                          <span className="cell-mono cell-strong">{id}</span>
                          {isCurrent && (
                            <Badge tone={BadgeTone.Accent}>Current tab</Badge>
                          )}
                        </div>
                        <span className="caption">
                          {s.ExpiresAt
                            ? `Expires ${formatDateTime(s.ExpiresAt)}`
                            : "Active 12-hour session"}
                        </span>
                      </div>
                      <button
                        type="button"
                        className="danger-subtle small"
                        onClick={() =>
                          open({
                            action: "session.revoke",
                            initial: { ID: id },
                          })
                        }
                      >
                        Revoke
                      </button>
                    </div>
                  );
                })}
              </div>
            ) : (
              // Only a successful load can report that no sessions exist.
              !sessionsBusy &&
              sessions &&
              !sessionsError && (
                <p className="caption">No active sessions returned.</p>
              )
            )}
          </article>
        </div>
      )}

      {tab === "hybrid" && isOwner && (
        <article className="surface-card">
          <div className="card-header">
            <div>
              <h2>Hybrid installation sync</h2>
              <p className="card-subtitle">
                Inspect optional Hybrid control-plane connectivity and replay
                held deliveries.
              </p>
            </div>
            <div className="row">
              <button
                type="button"
                className="small"
                disabled={hybridBusy}
                onClick={() => {
                  setHybridBusy(true);
                  setHybridError("");
                  execute(session, "hybrid.status", {})
                    .then((res) => setHybrid(asRecord(res.data)))
                    .catch((err) => setHybridError(friendly(err)))
                    .finally(() => setHybridBusy(false));
                }}
              >
                {hybridBusy ? "Refreshing…" : "Refresh status"}
              </button>
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "hybrid.replay" })}
              >
                Retry delivery by ID
              </button>
            </div>
          </div>
          {hybridError && (
            <p className="notice" role="alert">
              {hybridError}
            </p>
          )}
          {hybrid ? (
            <div className="section-stack">
              <dl className="kv-grid">
                {Object.entries(redactValue(hybrid))
                  .filter(([, v]) => v === null || typeof v !== "object")
                  .map(([k, v]) => (
                    <div className="kv-item" key={k}>
                      <dt>{k}</dt>
                      <dd>{String(v ?? "—")}</dd>
                    </div>
                  ))}
              </dl>
              {heldHybrid.length > 0 && (
                <div className="inset-list">
                  {heldHybrid.map((id) => (
                    <div className="inset-row" key={id}>
                      <span className="cell-mono">{id}</span>
                      <button
                        type="button"
                        className="link"
                        onClick={() =>
                          open({
                            action: "hybrid.replay",
                            initial: { ID: id },
                          })
                        }
                      >
                        Retry delivery
                      </button>
                    </div>
                  ))}
                </div>
              )}
              <RawJsonDetails value={hybrid} />
            </div>
          ) : (
            !hybridBusy && (
              <p className="caption">
                Hybrid status unavailable or not configured on this
                installation.
              </p>
            )
          )}
        </article>
      )}
    </>
  );
}

/* ==========================================================================
   Configuration Page (Completely Redesigned)
   ========================================================================== */

export function ConfigurationPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [history, setHistory] = useState<Values[] | null>(null);
  const [historyBusy, setHistoryBusy] = useState(false);
  const [historyError, setHistoryError] = useState("");
  // The page data that the revision list was last requested for.
  const historyData = useRef<unknown>(null);
  const historyRequest = useRef(0);
  const { state: copyState, copy } = useCopyState();

  const cfg = redactValue(asRecord(data));
  const health = asRecord(cfg.Health);
  const providersCount = Object.keys(asRecord(cfg.Providers)).length;
  const aliasesCount = Object.keys(asRecord(cfg.Aliases)).length;
  const keyPoliciesCount = Object.keys(asRecord(cfg.Keys)).length;
  const customerPoliciesCount = Object.keys(asRecord(cfg.Customers)).length;

  // The Gateway treats submitted YAML as the whole configuration, so render
  // every key that config.get returned.
  const yamlPreview = toYamlPreview(redactSecretStrings(asRecord(data)));

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "runtime", label: "Runtime & YAML" },
    { id: "history", label: "Revisions & Rollback" },
    { id: "backups", label: "Import & Backups" },
  ]);

  // A confirmed apply or rollback refreshes the page data, so load the
  // revisions again for new data. Only the latest reply may set the list.
  useEffect(() => {
    if (tab !== "history" || historyData.current === data) return;
    historyData.current = data;
    const request = ++historyRequest.current;
    setHistoryBusy(true);
    setHistoryError("");
    execute(session, "config.history", {})
      .then((res) => {
        if (request !== historyRequest.current) return;
        setHistory(asArray<Values>(res.data));
      })
      .catch((err) => {
        if (request !== historyRequest.current) return;
        // Opening the tab again retries a failed load.
        historyData.current = null;
        setHistoryError(friendly(err));
      })
      .finally(() => {
        if (request === historyRequest.current) setHistoryBusy(false);
      });
  }, [tab, data]);

  const canPreview = canOperate("config.preview", permissions);
  const canRollback = canOperate("config.rollback", permissions);
  const canImport = canOperate("config.import", permissions);
  const canBackup = canOperate("backup.create", permissions);
  const canRestore = canOperate("backup.restore", permissions);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Configuration
          </h1>
          <p id="description">
            Inspect runtime settings, preview declarative YAML diffs, roll back
            revisions, and manage encrypted backups.
          </p>
        </div>
        <div className="page-primary-action">
          {canBackup && (
            <button
              type="button"
              onClick={() => open({ action: "backup.create" })}
            >
              Create backup
            </button>
          )}
          {canPreview && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "config.preview" })}
            >
              Preview YAML
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label="Configuration views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {tab === "runtime" && (
        <>
          <div className="kpi-grid">
            <article className="surface-card">
              <h2>Routing &amp; Cache</h2>
              <dl className="kv-compact mt-sm">
                <div className="kv-row">
                  <dt>Default alias</dt>
                  <dd>
                    <Badge mono>{String(cfg.DefaultAlias || "None")}</Badge>
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>Shadow traffic</dt>
                  <dd className="tabular">
                    {Number(cfg.ShadowPercent) > 0 && cfg.ShadowAlias
                      ? `${cfg.ShadowPercent}% → ${String(cfg.ShadowAlias)}`
                      : "Disabled"}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>Result cache</dt>
                  <dd>
                    <Badge
                      tone={
                        cfg.StoreResults ? BadgeTone.Success : BadgeTone.Neutral
                      }
                    >
                      {cfg.StoreResults
                        ? `${cfg.CacheSeconds ?? 0} s · Enabled`
                        : "Disabled"}
                    </Badge>
                  </dd>
                </div>
              </dl>
            </article>

            <article className="surface-card">
              <h2>Timeouts &amp; Probes</h2>
              <dl className="kv-compact mt-sm">
                <div className="kv-row">
                  <dt>Request / First / Idle</dt>
                  <dd className="tabular">
                    {`${cfg.TimeoutSeconds ?? 0}s / ${cfg.FirstSeconds ?? 0}s / ${cfg.IdleSeconds ?? 0}s`}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>Health threshold</dt>
                  <dd className="tabular">
                    {`${health.Failures ?? 0} fail / ${health.Recoveries ?? 0} recover`}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>Key cooldown</dt>
                  {/* config.get returns this duration in nanoseconds. */}
                  <dd className="tabular">{`${Number(health.KeyCooldown ?? 0) / 1e9} s`}</dd>
                </div>
              </dl>
            </article>

            <article className="surface-card">
              <div className="card-header-compact">
                <h2>Workspace inventory</h2>
                <button
                  type="button"
                  className="text-link"
                  onClick={() => setTab("history")}
                >
                  View history →
                </button>
              </div>
              <div className="pill-list mt-md">
                <Badge>{providersCount} providers</Badge>
                <Badge>{aliasesCount} aliases</Badge>
                <Badge>{keyPoliciesCount} key policies</Badge>
                <Badge>{customerPoliciesCount} customer policies</Badge>
              </div>
            </article>
          </div>

          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>Declarative workspace YAML</h2>
                <p className="card-subtitle">
                  Use secret references for credentials. Preview validates and
                  shows a diff before applying.
                </p>
              </div>
              <div className="row">
                <button
                  type="button"
                  className="small"
                  onClick={() => copy(yamlPreview)}
                >
                  {copyState === CopyState.Copied ? "Copied" : "Copy YAML"}
                </button>
                {canPreview && (
                  <button
                    type="button"
                    className="primary small"
                    onClick={() =>
                      open({
                        action: "config.preview",
                        initial: { YAML: yamlPreview },
                      })
                    }
                  >
                    Preview changes
                  </button>
                )}
              </div>
            </div>
            {copyState === CopyState.Failed && (
              <p className="notice" role="alert">
                Could not copy automatically. Select and copy the YAML manually.
              </p>
            )}
            <pre className="code-block">{yamlPreview}</pre>
            <p className="caption mt-md">
              Applying revisions, rollbacks, and restores require both workspace{" "}
              <code>manage</code> and credential <code>manage_keys</code>{" "}
              permissions.
            </p>
            <RawJsonDetails value={cfg} summary="Full workspace JSON" />
          </article>
        </>
      )}

      {tab === "history" && (
        <article className="surface-card">
          <div className="card-header">
            <div>
              <h2>Revision history</h2>
              <p className="card-subtitle">
                Preview any previous revision before confirming a rollback.
              </p>
            </div>
            {canRollback && (
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "config.rollback" })}
              >
                Preview rollback by version
              </button>
            )}
          </div>
          {historyError && (
            <p className="notice" role="alert">
              {historyError}
            </p>
          )}
          {historyBusy && !history ? (
            <p className="caption" role="status">
              Loading revision history…
            </p>
          ) : history && history.length > 0 ? (
            <div className="scroll" tabIndex={0}>
              <table>
                <thead>
                  <tr>
                    <th>Version</th>
                    <th>Applied at</th>
                    <th>Actor</th>
                    <th className="cell-actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {history.map((rev, idx) => {
                    const ver = String(rev.Version ?? idx);
                    return (
                      <tr key={ver}>
                        <td className="cell-mono cell-strong">v{ver}</td>
                        <td className="tabular">
                          {formatDateTime(rev.At ?? rev.AppliedAt)}
                        </td>
                        <td className="cell-mono">
                          {String(rev.Actor ?? "—")}
                        </td>
                        <td className="cell-actions">
                          {canRollback && (
                            <button
                              type="button"
                              className="link"
                              onClick={() =>
                                open({
                                  action: "config.rollback",
                                  initial: { Version: ver },
                                })
                              }
                            >
                              Preview rollback
                            </button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            // Only a successful load can report that no revisions exist.
            history &&
            !historyError && (
              <EmptyState
                title="No revisions recorded yet"
                description="Preview and apply a YAML configuration to create your first revision."
              />
            )
          )}
        </article>
      )}

      {tab === "backups" && (
        <div className="split-2">
          <article className="surface-card">
            <h2>Import from LiteLLM</h2>
            <p className="card-subtitle">
              Remove embedded secrets first. Review proposed routes, conflicts,
              and unsupported fields before applying.
            </p>
            <div className="mt-md">
              {canImport ? (
                <button
                  type="button"
                  className="primary"
                  onClick={() => open({ action: "config.import" })}
                >
                  Inspect LiteLLM import
                </button>
              ) : (
                <p className="caption">
                  Requires workspace <code>manage</code> permission.
                </p>
              )}
            </div>
          </article>

          <article className="surface-card">
            <h2>Encrypted backup &amp; restore</h2>
            <p className="card-subtitle">
              Export an encrypted workspace archive or preview a restore before
              confirming. Restores require both <code>manage</code> and{" "}
              <code>manage_keys</code>.
            </p>
            <div className="row mt-md">
              {canBackup && (
                <button
                  type="button"
                  onClick={() => open({ action: "backup.create" })}
                >
                  Create backup
                </button>
              )}
              {canRestore && (
                <button
                  type="button"
                  className="primary"
                  onClick={() => open({ action: "backup.restore" })}
                >
                  Preview restore
                </button>
              )}
            </div>
          </article>
        </div>
      )}
    </>
  );
}
