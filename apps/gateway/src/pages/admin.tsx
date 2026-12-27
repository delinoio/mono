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
  teamLabel,
  type Values,
} from "../operations";
import { plural, rich, t } from "../i18n";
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
  // Hides sessions revoked here, also from a list that was requested earlier.
  const [revokedSessions, setRevokedSessions] = useState<ReadonlySet<unknown>>(
    () => new Set(),
  );
  const activeSessions = sessions?.filter((s) => !revokedSessions.has(s.ID));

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
  for (const team of teams) scopeNames.set(team.ID, team.Name || team.ID);
  for (const w of workspaces) scopeNames.set(w.ID, w.Name || w.ID);

  const { tabs, active: tab } = pageTabs(requestedTab, [
    ...(supports("role.bind")
      ? [{ id: "members" as const, label: t("access.membersAndRoles") }]
      : []),
    { id: "scopes", label: t("access.orgAndWorkspaces") },
    ...(supports("service.create")
      ? [{ id: "services" as const, label: t("access.serviceAccounts") }]
      : []),
    ...(supports("session.list")
      ? [{ id: "sessions" as const, label: t("access.mySessions") }]
      : []),
    ...(isOwner && supports("hybrid.status") && supports("hybrid.replay")
      ? [
          {
            id: "hybrid" as const,
            label: t("access.hybrid"),
            badge: t("common.owner"),
          },
        ]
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

  function revokeSession(initial?: Record<string, string>) {
    open({
      action: "session.revoke",
      initial,
      onSuccess: ({ ID }) =>
        setRevokedSessions((revoked) => new Set(revoked).add(ID)),
    });
  }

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
    ...orgs.map((o) => ({
      id: o.ID,
      label: t("access.org", { name: o.Name || o.ID }),
    })),
    ...teams.map((team) => ({
      id: team.ID,
      label: t("access.team", { name: team.Name || team.ID }),
    })),
  ];

  // `Held` is only the count of held deliveries. `HeldIDs` names them.
  const heldHybrid = asArray<string>(hybrid?.HeldIDs);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("access.access")}
          </h1>
          <p id="description">
            {supports("role.bind")
              ? t("access.manageOrganizationsTeamsMemberRoles")
              : t("access.manageYourTeamsAndWorkspaces")}
          </p>
        </div>
        <div className="page-primary-action">
          {canAccess("session.revoke", directory) && (
            <button type="button" onClick={() => revokeSession()}>
              {t("access.revokeSession")}
            </button>
          )}
          {canAccess("invite", directory) && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "invite" })}
            >
              {t("access.inviteUser")}
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label={t("access.accessViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
        hideSingle
      >
        {tab === "members" && (
          <>
            <div className="kpi-grid">
              <KpiCard
                label={t("access.members")}
                value={formatNumber(users.length)}
                caption={
                  isOwner
                    ? t("access.youAreInstallationOwner")
                    : t("access.visibleDirectoryUsers")
                }
              />
              <KpiCard
                label={t("access.scopes")}
                value={[
                  plural("access.orgsCount", orgs.length),
                  plural("access.teamsCount", teams.length),
                ].join(" · ")}
                caption={plural(
                  "access.workspacesAccessibleCount",
                  workspaces.length,
                )}
              />
              <KpiCard
                label={t("access.serviceAccounts")}
                value={formatNumber(services.length)}
                caption={t("access.scopedAutomationTokens")}
              />
            </div>

            <article className="table-card">
              <div className="table-toolbar">
                <div className="row grow">
                  <SearchInput
                    id="filter-members"
                    label={t("access.filterMembers")}
                    placeholder={t("access.filterMembersPlaceholder")}
                    value={memberFilter}
                    onChange={setMemberFilter}
                  />
                  <select
                    aria-label={t("access.filterByScope")}
                    className="toolbar-select"
                    value={scopeFilter}
                    onChange={(e) => setScopeFilter(e.target.value)}
                  >
                    <option value="all">{t("access.allScopes")}</option>
                    {allScopeOptions.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.label}
                      </option>
                    ))}
                  </select>
                </div>
                <Badge>
                  {plural("access.membersCount", filteredUsers.length)}
                </Badge>
              </div>
              {filteredUsers.length === 0 ? (
                <EmptyState
                  title={t("access.noMembersFound")}
                  description={t("access.inviteAUserOrClear")}
                />
              ) : (
                <div
                  className="scroll"
                  tabIndex={0}
                  role="region"
                  aria-label={t("access.membersTable")}
                >
                  <table>
                    <thead>
                      <tr>
                        <th>{t("access.member")}</th>
                        <th>{t("access.roleBindings")}</th>
                        <th className="cell-actions">{t("common.actions")}</th>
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
                                        {t("access.installationOwner")}
                                      </Badge>
                                    )}
                                    {isSelf && !isOwner && (
                                      <Badge>{t("access.you")}</Badge>
                                    )}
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
                                    {t("access.noScopeBindings")}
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
                                    {t("access.assignRole")}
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
                                      {t("access.transfer")}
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
                                    {t("access.recover")}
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
                                      {t("access.removeRole")}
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
                                  {t("common.inspect")}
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
                  {t("access.createOrganization")}
                </button>
              )}
              {canAccess("team.create", directory) && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "team.create" })}
                >
                  {t("access.createTeam")}
                </button>
              )}
              {canAccess("workspace.create", directory) && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "workspace.create" })}
                >
                  {t("access.createWorkspace")}
                </button>
              )}
            </div>

            <article className="surface-card">
              <h2>{t("access.organizations", { count: orgs.length })}</h2>
              {orgs.length === 0 ? (
                <p className="caption mt-sm">
                  {t("access.noOrganizationsVisible")}
                </p>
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
                              {t("access.teamNew")}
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
              <h2>{t("access.teams", { count: teams.length })}</h2>
              {teams.length === 0 ? (
                <p className="caption mt-sm">{t("access.noTeamsVisible")}</p>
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
                              {t("access.workspace")}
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
              <h2>{t("access.workspaces", { count: workspaces.length })}</h2>
              {workspaces.length === 0 ? (
                <p className="caption mt-sm">
                  {t("access.noWorkspacesAssignedYetCreate")}
                </p>
              ) : (
                <div className="inset-list mt-md">
                  {workspaces.map((ws) => {
                    const grants = directory.Permissions?.[ws.ID] ?? [];
                    return (
                      <div className="inset-row" key={ws.ID}>
                        <div className="cell-stack">
                          <span className="cell-strong">{ws.Name}</span>
                          <span className="caption">
                            {t("access.team", {
                              name: teamLabel(directory, ws.Team),
                            })}
                          </span>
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
              <h2>
                {t("access.serviceAccountsWithCount", {
                  count: services.length,
                })}
              </h2>
              {canAccess("service.create", directory) && (
                <button
                  type="button"
                  className="primary small"
                  onClick={() => open({ action: "service.create" })}
                >
                  {t("access.createServiceAccount")}
                </button>
              )}
            </div>
            {services.length === 0 ? (
              <EmptyState
                title={t("access.noServiceAccountsYet")}
                description={t("access.createAScopedServiceAccount")}
              />
            ) : (
              <div className="scroll" tabIndex={0}>
                <table>
                  <thead>
                    <tr>
                      <th>{t("common.name")}</th>
                      <th>{t("access.id")}</th>
                      <th>{t("common.owner")}</th>
                      <th>{t("access.permissions")}</th>
                      <th className="cell-actions">{t("common.actions")}</th>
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
                              {t("common.revoke")}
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
                  <h2>{t("access.personalAccount")}</h2>
                  <p className="caption">
                    {rich("access.signedInAs", {
                      actor: (
                        <span className="cell-mono">{directory.Actor}</span>
                      ),
                    })}
                  </p>
                </div>
                <div className="row">
                  {canAccess("oidc.link", directory) && (
                    <button
                      type="button"
                      className="small"
                      onClick={() => open({ action: "oidc.link" })}
                    >
                      {t("access.linkOidc")}
                    </button>
                  )}
                  {canAccess("session.revoke", directory) && (
                    <button
                      type="button"
                      className="danger-subtle small"
                      onClick={() => revokeSession({ ID: session.ID })}
                    >
                      {t("access.revokeCurrentSession")}
                    </button>
                  )}
                </div>
              </div>
            </article>

            <article className="surface-card">
              <div className="card-header">
                <h2>{t("access.activeSessions")}</h2>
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
                  {sessionsBusy
                    ? t("access.refreshing")
                    : t("access.refreshSessions")}
                </button>
              </div>
              {sessionsError && (
                <p className="notice" role="alert">
                  {sessionsError}
                </p>
              )}
              {activeSessions && activeSessions.length > 0 ? (
                <div className="inset-list">
                  {activeSessions.map((s) => {
                    const id = String(s.ID ?? "");
                    const isCurrent = id === session.ID;
                    return (
                      <div className="inset-row" key={id}>
                        <div className="cell-stack">
                          <div className="row">
                            <span className="cell-mono cell-strong">{id}</span>
                            {isCurrent && (
                              <Badge tone={BadgeTone.Accent}>
                                {t("access.currentTab")}
                              </Badge>
                            )}
                          </div>
                          <span className="caption">
                            {s.ExpiresAt
                              ? t("access.expires", {
                                  expiresAt: formatDateTime(s.ExpiresAt),
                                })
                              : t("access.active12HourSession")}
                          </span>
                        </div>
                        <button
                          type="button"
                          className="danger-subtle small"
                          onClick={() => revokeSession({ ID: id })}
                        >
                          {t("common.revoke")}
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
                  <p className="caption">
                    {t("access.noActiveSessionsReturned")}
                  </p>
                )
              )}
            </article>
          </div>
        )}

        {tab === "hybrid" && isOwner && (
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>{t("access.hybridInstallationSync")}</h2>
                <p className="card-subtitle">
                  {t("access.inspectOptionalHybridControlPlane")}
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
                  {hybridBusy
                    ? t("access.refreshing")
                    : t("common.refreshStatus")}
                </button>
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "hybrid.replay" })}
                >
                  {t("access.retryDeliveryById")}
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
                          {t("access.retryDelivery")}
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
                  {t("access.hybridStatusUnavailableOrNot")}
                </p>
              )
            )}
          </article>
        )}
      </SubTabs>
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
    { id: "runtime", label: t("config.runtimeAndYaml") },
    { id: "history", label: t("config.revisionsAndRollback") },
    { id: "backups", label: t("config.importAndBackups") },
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
            {t("config.configuration")}
          </h1>
          <p id="description">
            {t("config.inspectRuntimeSettingsPreviewDeclarative")}
          </p>
        </div>
        <div className="page-primary-action">
          {canBackup && (
            <button
              type="button"
              onClick={() => open({ action: "backup.create" })}
            >
              {t("config.createBackup")}
            </button>
          )}
          {canPreview && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "config.preview" })}
            >
              {t("config.previewYaml")}
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label={t("config.configurationViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "runtime" && (
          <>
            <div className="kpi-grid">
              <article className="surface-card">
                <h2>{t("config.routingAndCache")}</h2>
                <dl className="kv-compact mt-sm">
                  <div className="kv-row">
                    <dt>{t("config.defaultAlias")}</dt>
                    <dd>
                      <Badge mono>
                        {String(cfg.DefaultAlias || t("config.none"))}
                      </Badge>
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.shadowTraffic")}</dt>
                    <dd className="tabular">
                      {Number(cfg.ShadowPercent) > 0 && cfg.ShadowAlias
                        ? `${cfg.ShadowPercent}% → ${String(cfg.ShadowAlias)}`
                        : t("common.disabled")}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.resultCache")}</dt>
                    <dd>
                      <Badge
                        tone={
                          cfg.StoreResults
                            ? BadgeTone.Success
                            : BadgeTone.Neutral
                        }
                      >
                        {cfg.StoreResults
                          ? t("config.sEnabled", {
                              cacheSeconds: String(cfg.CacheSeconds ?? 0),
                            })
                          : t("common.disabled")}
                      </Badge>
                    </dd>
                  </div>
                </dl>
              </article>

              <article className="surface-card">
                <h2>{t("config.timeoutsAndProbes")}</h2>
                <dl className="kv-compact mt-sm">
                  <div className="kv-row">
                    <dt>{t("config.requestFirstIdle")}</dt>
                    <dd className="tabular">
                      {t("config.sSS", {
                        timeoutSeconds: String(cfg.TimeoutSeconds ?? 0),
                        firstSeconds: String(cfg.FirstSeconds ?? 0),
                        idleSeconds: String(cfg.IdleSeconds ?? 0),
                      })}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.healthThreshold")}</dt>
                    <dd className="tabular">
                      {t("config.failRecover", {
                        failures: String(health.Failures ?? 0),
                        recoveries: String(health.Recoveries ?? 0),
                      })}
                    </dd>
                  </div>
                  <div className="kv-row">
                    <dt>{t("config.keyCooldown")}</dt>
                    {/* config.get returns this duration in nanoseconds. */}
                    <dd className="tabular">
                      {t("config.s", {
                        value: Number(health.KeyCooldown ?? 0) / 1e9,
                      })}
                    </dd>
                  </div>
                </dl>
              </article>

              <article className="surface-card">
                <div className="card-header-compact">
                  <h2>{t("config.workspaceInventory")}</h2>
                  <button
                    type="button"
                    className="text-link"
                    onClick={() => setTab("history")}
                  >
                    {t("config.viewHistory")}
                  </button>
                </div>
                <div className="pill-list mt-md">
                  <Badge>{plural("config.providers", providersCount)}</Badge>
                  <Badge>{plural("config.aliases", aliasesCount)}</Badge>
                  <Badge>
                    {plural("config.keyPolicies", keyPoliciesCount)}
                  </Badge>
                  <Badge>
                    {plural("config.customerPolicies", customerPoliciesCount)}
                  </Badge>
                </div>
              </article>
            </div>

            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>{t("config.declarativeWorkspaceYaml")}</h2>
                  <p className="card-subtitle">
                    {t("config.useSecretReferencesForCredentials")}
                  </p>
                </div>
                <div className="row">
                  <button
                    type="button"
                    className="small"
                    onClick={() => copy(yamlPreview)}
                  >
                    {copyState === CopyState.Copied
                      ? t("common.copied")
                      : t("config.copyYaml")}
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
                      {t("config.previewChanges")}
                    </button>
                  )}
                </div>
              </div>
              {copyState === CopyState.Failed && (
                <p className="notice" role="alert">
                  {t("config.couldNotCopyAutomaticallySelect")}
                </p>
              )}
              <pre className="code-block">{yamlPreview}</pre>
              <p className="caption mt-md">
                {rich("config.applyPermissions", {
                  manage: <code>manage</code>,
                  manageKeys: <code>manage_keys</code>,
                })}
              </p>
              <RawJsonDetails
                value={cfg}
                summary={t("config.fullWorkspaceJson")}
              />
            </article>
          </>
        )}

        {tab === "history" && (
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>{t("config.revisionHistory")}</h2>
                <p className="card-subtitle">
                  {t("config.previewAnyPreviousRevisionBefore")}
                </p>
              </div>
              {canRollback && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "config.rollback" })}
                >
                  {t("config.previewRollbackByVersion")}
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
                {t("config.loadingRevisionHistory")}
              </p>
            ) : history && history.length > 0 ? (
              <div className="scroll" tabIndex={0}>
                <table>
                  <thead>
                    <tr>
                      <th>{t("config.version")}</th>
                      <th>{t("config.appliedAt")}</th>
                      <th>{t("common.actor")}</th>
                      <th className="cell-actions">{t("common.actions")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {history.map((rev, idx) => {
                      const ver = String(rev.Version ?? idx);
                      return (
                        <tr key={ver}>
                          <td className="cell-mono cell-strong">
                            {t("config.v", { ver })}
                          </td>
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
                                {t("config.previewRollback")}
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
                  title={t("config.noRevisionsRecordedYet")}
                  description={t("config.previewAndApplyAYaml")}
                />
              )
            )}
          </article>
        )}

        {tab === "backups" && (
          <div className="split-2">
            <article className="surface-card">
              <h2>{t("config.importFromLitellm")}</h2>
              <p className="card-subtitle">
                {t("config.removeEmbeddedSecretsFirstReview")}
              </p>
              <div className="mt-md">
                {canImport ? (
                  <button
                    type="button"
                    className="primary"
                    onClick={() => open({ action: "config.import" })}
                  >
                    {t("config.inspectLitellmImport")}
                  </button>
                ) : (
                  <p className="caption">
                    {rich("config.importPermission", {
                      manage: <code>manage</code>,
                    })}
                  </p>
                )}
              </div>
            </article>

            <article className="surface-card">
              <h2>{t("config.encryptedBackupAndRestore")}</h2>
              <p className="card-subtitle">
                {rich("config.backupDescription", {
                  manage: <code>manage</code>,
                  manageKeys: <code>manage_keys</code>,
                })}
              </p>
              <div className="row mt-md">
                {canBackup && (
                  <button
                    type="button"
                    onClick={() => open({ action: "backup.create" })}
                  >
                    {t("config.createBackup")}
                  </button>
                )}
                {canRestore && (
                  <button
                    type="button"
                    className="primary"
                    onClick={() => open({ action: "backup.restore" })}
                  >
                    {t("config.previewRestore")}
                  </button>
                )}
              </div>
            </article>
          </div>
        )}
      </SubTabs>
    </>
  );
}
