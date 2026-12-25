// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState, type SubmitEvent } from "react";
import { AccountStatus } from "../accounts";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatCompactTokens,
  formatDateShort,
  formatDateTime,
  formatDuration,
  formatNumber,
  formatPerMillionUSD,
  formatRelativeTime,
  isZeroTime,
  redactValue,
  statusTone,
} from "../format";
import {
  canOperate,
  execute,
  friendly,
  getHost,
  type Values,
} from "../operations";
import { ResultContent } from "../result";
import {
  Badge,
  EmptyState,
  FilterPills,
  KpiCard,
  RawJsonDetails,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import { PriceReviewCard } from "./price-review";
import type { PageContext } from "./types";

/* ==========================================================================
   Providers Page
   ========================================================================== */

interface ProviderPreset {
  ID: string;
  Name: string;
  BaseURL?: string;
  RequiresKey?: boolean;
  Operations?: string[];
  Auth?: string;
  SessionHeader?: string;
  ForwardUserAgent?: boolean;
}

export function ProvidersPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [kind, setKind] = useState<"all" | "real" | "local" | "mock">("all");
  const [presetQuery, setPresetQuery] = useState("");
  const [presets, setPresets] = useState<ProviderPreset[] | null>(null);
  const [presetBusy, setPresetBusy] = useState(false);
  const [presetError, setPresetError] = useState("");

  const rows = asArray<Values>(data);
  const canManageKeys = canOperate("provider.set", permissions);

  async function searchPresets(query = presetQuery) {
    setPresetBusy(true);
    setPresetError("");
    try {
      const res = await execute(
        session,
        "catalog.search",
        query.trim() ? { Query: query.trim() } : {},
      );
      setPresets(asArray<ProviderPreset>(res.data));
    } catch (error) {
      setPresetError(friendly(error));
    } finally {
      setPresetBusy(false);
    }
  }

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "configured", label: `Configured (${rows.length})` },
    { id: "presets", label: "Preset catalog" },
  ]);

  useEffect(() => {
    if (tab === "presets" && presets === null && !presetBusy) {
      void searchPresets("");
    }
  }, [tab]);

  const realCount = rows.filter((p) => !p.Mock && !p.Local).length;
  const localCount = rows.filter((p) => Boolean(p.Local) && !p.Mock).length;
  const mockCount = rows.filter((p) => Boolean(p.Mock)).length;
  const keyProtected = rows.filter((p) => Boolean(p.RequiresKey)).length;

  let observedModels = 0;
  let healthyModels = 0;
  let staleOrBad = 0;
  for (const row of rows) {
    const models = asRecord(row.Models);
    for (const health of Object.values(models)) {
      observedModels++;
      const status = String(asRecord(health).Status ?? "").toLowerCase();
      if (status === "healthy") healthyModels++;
      else if (status === "stale" || status === "unhealthy") staleOrBad++;
    }
  }

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    const isMock = Boolean(row.Mock);
    const isLocal = Boolean(row.Local) && !isMock;
    const isReal = !isMock && !isLocal;
    if (kind === "mock" && !isMock) return false;
    if (kind === "local" && !isLocal) return false;
    if (kind === "real" && !isReal) return false;
    if (!query) return true;
    const modelKeys = Object.keys(asRecord(row.Models)).join(" ");
    return `${row.Name ?? ""} ${row.BaseURL ?? ""} ${modelKeys}`
      .toLowerCase()
      .includes(query);
  });

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Providers
          </h1>
          <p id="description">
            Register upstream endpoints, browse presets, and inspect live model
            health.
          </p>
        </div>
        {canManageKeys && (
          <div className="page-primary-action">
            <button type="button" onClick={() => open({ action: "mock" })}>
              Add mock provider
            </button>
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "provider.set" })}
            >
              + Add provider
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label="Providers views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {tab === "configured" ? (
        <>
          <div className="kpi-grid">
            <KpiCard
              label="Configured providers"
              value={formatNumber(rows.length)}
              caption={`${realCount} real · ${localCount} local · ${mockCount} mock`}
            />
            <KpiCard
              label="Observed models"
              value={formatNumber(observedModels)}
              caption={`${healthyModels} healthy · ${staleOrBad} stale/degraded`}
            />
            <KpiCard
              label="Key-protected"
              value={formatNumber(keyProtected)}
              caption="Require upstream credentials"
            />
          </div>

          {rows.length === 0 ? (
            <EmptyState
              title="No records yet"
              description={
                canManageKeys
                  ? "Select “Add mock provider” for a local test or “Add provider” above to connect a real upstream endpoint."
                  : "Refresh after a workspace administrator adds providers."
              }
            />
          ) : (
            <>
              <div className="toolbar-strip">
                <SearchInput
                  id="filter-providers"
                  label="Filter providers"
                  placeholder="Filter providers…"
                  value={filter}
                  onChange={setFilter}
                />
                <FilterPills
                  label="Provider type"
                  value={kind}
                  onChange={setKind}
                  options={[
                    { value: "all", label: "All" },
                    { value: "real", label: "Real" },
                    { value: "local", label: "Local" },
                    { value: "mock", label: "Mock" },
                  ]}
                />
              </div>

              <div className="section-stack">
                {matches.map((row) => {
                  const name = String(row.Name ?? "");
                  const isMock = Boolean(row.Mock);
                  const isLocal = Boolean(row.Local);
                  const requiresKey = Boolean(row.RequiresKey);
                  const steps = asArray(row.Steps);
                  const models = Object.entries(asRecord(row.Models));

                  return (
                    <article className="entity-card" key={name}>
                      <div className="entity-card-head">
                        <div className="entity-card-title-block">
                          <div className="row">
                            <h2 className="entity-name">{name}</h2>
                            {isMock ? (
                              <Badge tone={BadgeTone.Accent}>Mock</Badge>
                            ) : isLocal ? (
                              <Badge tone={BadgeTone.Success} dot>
                                Local
                              </Badge>
                            ) : (
                              <Badge>Real</Badge>
                            )}
                            {requiresKey && (
                              <Badge tone={BadgeTone.Accent}>
                                Key required
                              </Badge>
                            )}
                          </div>
                          <p className="cell-mono entity-sub">
                            {isMock
                              ? `Scripted mock · ${steps.length} step${steps.length === 1 ? "" : "s"}`
                              : String(row.BaseURL || "—")}
                          </p>
                        </div>
                        <div className="row">
                          <button
                            type="button"
                            className="small"
                            aria-label={`Inspect ${name}`}
                            onClick={() => open({ row, page: "Providers" })}
                          >
                            Inspect
                          </button>
                          {canOperate("provider.delete", permissions) && (
                            <button
                              type="button"
                              className="danger-subtle small"
                              onClick={() =>
                                open({
                                  action: "provider.delete",
                                  initial: { Name: name },
                                })
                              }
                            >
                              Delete
                            </button>
                          )}
                        </div>
                      </div>

                      {models.length > 0 && (
                        <div className="inset-list">
                          {models.map(([modelId, rawHealth]) => {
                            const h = asRecord(rawHealth);
                            const st = String(h.Status ?? "unknown");
                            const rate =
                              typeof h.SuccessRate === "number"
                                ? `${(h.SuccessRate * 100).toFixed(1)}% success`
                                : "No samples";
                            const latency =
                              typeof h.MeanLatencyMS === "number"
                                ? formatDuration(h.MeanLatencyMS)
                                : null;
                            const attempts =
                              typeof h.Attempts === "number" && h.Attempts > 0
                                ? `${formatNumber(h.Attempts)} calls`
                                : null;
                            const observed = !isZeroTime(h.LastObserved)
                              ? `Last observed ${formatRelativeTime(h.LastObserved)}`
                              : null;

                            return (
                              <div className="inset-row" key={modelId}>
                                <div className="row">
                                  <span className="cell-mono cell-strong">
                                    {modelId}
                                  </span>
                                  <Badge tone={statusTone(st)} dot>
                                    {st.charAt(0).toUpperCase() + st.slice(1)}
                                  </Badge>
                                </div>
                                <span className="caption tabular">
                                  {[rate, latency, attempts, observed]
                                    .filter(Boolean)
                                    .join(" · ")}
                                </span>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </article>
                  );
                })}
                {matches.length === 0 && (
                  <EmptyState
                    title="No matching providers"
                    description="Try clearing your search or switching the provider filter."
                  />
                )}
              </div>
            </>
          )}
        </>
      ) : (
        <article className="surface-card">
          <div className="card-header">
            <div>
              <h2>Provider presets</h2>
              <p className="card-subtitle">
                Review the endpoint, key requirement, and allowed paths before
                saving. Add provider keys separately.
              </p>
            </div>
          </div>
          <form
            className="inline-form"
            onSubmit={(event: SubmitEvent<HTMLFormElement>) => {
              event.preventDefault();
              void searchPresets(presetQuery);
            }}
          >
            <SearchInput
              id="preset-search"
              label="Search provider presets"
              placeholder="Search OpenAI, Anthropic, Bedrock…"
              value={presetQuery}
              onChange={setPresetQuery}
            />
            <button type="submit" className="small" disabled={presetBusy}>
              {presetBusy ? "Searching…" : "Find presets"}
            </button>
          </form>
          {presetError && (
            <p className="notice" role="alert">
              {presetError}
            </p>
          )}
          {presets && presets.length > 0 ? (
            <div className="inset-list">
              {presets.map((preset) => {
                const { ID, Name, BaseURL, RequiresKey, Operations } = preset;
                const { Auth, SessionHeader, ForwardUserAgent } = preset;
                const ready =
                  BaseURL &&
                  Operations?.length &&
                  typeof RequiresKey === "boolean";
                const initial: Record<string, string> = { Name: ID };
                if (ready) {
                  initial.BaseURL = BaseURL;
                  initial["Operations?"] = Operations.join(", ");
                  if (RequiresKey) initial["RequiresKey?"] = "on";
                  if (Auth || SessionHeader || ForwardUserAgent)
                    initial.Connection = JSON.stringify({
                      Auth,
                      SessionHeader,
                      ForwardUserAgent,
                    });
                }
                return (
                  <div className="inset-row" key={ID}>
                    <div className="entity-card-title-block">
                      <span className="cell-strong">{Name}</span>
                      <span className="cell-mono caption">
                        {ready ? BaseURL : "Manual configuration required"}
                      </span>
                    </div>
                    {canManageKeys && (
                      <button
                        type="button"
                        className="small"
                        onClick={() =>
                          open({ action: "provider.set", initial })
                        }
                      >
                        {ready ? "Use preset" : "Set up manually"}
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          ) : (
            !presetBusy && (
              <p className="caption">No matching provider presets found.</p>
            )
          )}
        </article>
      )}
    </>
  );
}

/* ==========================================================================
   Provider Keys Page
   ========================================================================== */

enum KeyState {
  Active = "Active",
  Cooldown = "Cooldown",
  Error = "Error",
  Reconnect = "Reconnect needed",
}

const keyTones: Record<KeyState, BadgeTone> = {
  [KeyState.Active]: BadgeTone.Success,
  [KeyState.Cooldown]: BadgeTone.Warning,
  [KeyState.Error]: BadgeTone.Danger,
  [KeyState.Reconnect]: BadgeTone.Danger,
};

/** Why the gateway does not use a key now, by `Block.Reason`. */
const blockReasons: Record<string, string | undefined> = {
  throttled: "Too many requests",
  unauthorized: "Rejected by the provider",
  exhausted: "Quota or balance used up",
};

function keyState(row: Values, now: number): KeyState {
  if (
    !isZeroTime(row.CooldownUntil) &&
    Date.parse(String(row.CooldownUntil)) > now
  )
    return KeyState.Cooldown;
  // The gateway records an attempt each time it resolves the secret. A key
  // without an attempt has not failed.
  const { Verified, LastAttempt } = asRecord(row.Status);
  if (!Verified && !isZeroTime(LastAttempt)) return KeyState.Error;
  // The same status as on Accounts, for example after the vendor's usage check
  // rejected the key.
  return row.AccountStatus === AccountStatus.Reconnect
    ? KeyState.Reconnect
    : KeyState.Active;
}

export function ProviderKeysPage({
  directory,
  permissions,
  data,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [providerFilter, setProviderFilter] = useState("all");
  const rows = asArray<Values>(data);
  const canManageKeys = canOperate("credential.set", permissions);

  const providers = Array.from(
    new Set(rows.map((r) => String(r.Provider ?? "")).filter(Boolean)),
  ).sort();
  const quotaGroups = new Set(
    rows.map((r) => String(r.QuotaGroup ?? "")).filter(Boolean),
  );
  const now = Date.now();
  const states = rows.map((row) => keyState(row, now));
  const coolingCount = states.filter((s) => s === KeyState.Cooldown).length;
  const failedCount = states.filter((s) => s === KeyState.Error).length;
  const reconnectCount = states.filter((s) => s === KeyState.Reconnect).length;
  const activeCount = rows.length - coolingCount - failedCount - reconnectCount;

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (
      providerFilter !== "all" &&
      String(row.Provider ?? "") !== providerFilter
    )
      return false;
    if (!query) return true;
    return `${row.Name ?? ""} ${row.Provider ?? ""} ${row.Account ?? ""} ${row.QuotaGroup ?? ""}`
      .toLowerCase()
      .includes(query);
  });

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Provider keys
          </h1>
          <p id="description">
            Register upstream credentials separately from client access and
            monitor quota capacity.
          </p>
        </div>
        {canManageKeys && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "credential.set" })}
            >
              + Save provider key
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label="Registered keys"
          value={formatNumber(rows.length)}
          caption={`Across ${providers.length} provider${providers.length === 1 ? "" : "s"}`}
          icon="M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3"
        />
        <KpiCard
          label="Active credentials"
          value={formatNumber(activeCount)}
          caption={
            [
              coolingCount > 0 && `${coolingCount} cooling down`,
              failedCount > 0 && `${failedCount} failed`,
              reconnectCount > 0 &&
                `${reconnectCount} ${reconnectCount === 1 ? "needs" : "need"} to reconnect`,
            ]
              .filter(Boolean)
              .join(" · ") || "None in cooldown"
          }
          icon="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
        />
        <KpiCard
          label="Quota groups"
          value={formatNumber(quotaGroups.size)}
          caption="Shared upstream pools"
          icon="M3 6l9-4 9 4-9 4zM3 12l9 4 9-4M3 18l9 4 9-4"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title="No records yet"
          description={
            canManageKeys
              ? `Select “Save provider key” above to register an upstream secret${getHost() ? "" : " or secret reference"}.`
              : "Refresh after a workspace administrator adds provider keys."
          }
        />
      ) : (
        <>
          <article className="table-card">
            <div className="table-toolbar">
              <div className="row grow">
                <SearchInput
                  id="filter-provider-keys"
                  label="Filter provider keys"
                  placeholder="Filter provider keys…"
                  value={filter}
                  onChange={setFilter}
                />
                <select
                  aria-label="Filter by provider"
                  className="toolbar-select"
                  value={providerFilter}
                  onChange={(e) => setProviderFilter(e.target.value)}
                >
                  <option value="all">All providers</option>
                  {providers.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </select>
              </div>
              <Badge>{matches.length} credentials</Badge>
            </div>
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Provider keys table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Key name</th>
                    <th>Provider</th>
                    <th>Status</th>
                    <th>Quota &amp; cooldown</th>
                    <th>Scope</th>
                    <th className="cell-actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {matches.map((row) => {
                    const safe = redactValue(row);
                    const name = String(safe.Name ?? "");
                    const provider = String(safe.Provider ?? "");
                    const statusObj = asRecord(safe.Status);
                    const quota = asRecord(safe.Quota);
                    const state = keyState(safe, now);
                    const inCooldown = state === KeyState.Cooldown;
                    const block = inCooldown
                      ? blockReasons[String(asRecord(safe.Block).Reason)]
                      : undefined;

                    const reqLeft = quota.RemainingRequests ?? quota.Requests;
                    const tokLeft = quota.RemainingTokens ?? quota.Tokens;
                    const models = asArray(safe.Models);
                    const keys = asArray(safe.Keys);
                    const users = asArray(safe.Users);

                    const metaBits = [
                      safe.Account ? `acct: ${safe.Account}` : null,
                      safe.QuotaGroup ? `group: ${safe.QuotaGroup}` : null,
                      typeof statusObj.Mask === "string"
                        ? statusObj.Mask
                        : "••••••••",
                    ].filter(Boolean);

                    return (
                      <tr key={`${provider}/${name}`}>
                        <td>
                          <div className="cell-stack">
                            <span className="cell-strong">{name}</span>
                            <span className="caption cell-mono">
                              {metaBits.join(" · ")}
                            </span>
                          </div>
                        </td>
                        <td>
                          <Badge>{provider}</Badge>
                        </td>
                        <td>
                          <div className="cell-stack">
                            <div>
                              <Badge tone={keyTones[state]} dot>
                                {state}
                              </Badge>
                            </div>
                            {block && <span className="caption">{block}</span>}
                          </div>
                        </td>
                        <td>
                          {inCooldown ? (
                            <span className="text-warning tabular">
                              Until {formatDateTime(safe.CooldownUntil)}
                            </span>
                          ) : reqLeft != null || tokLeft != null ? (
                            <span className="tabular">
                              {[
                                reqLeft != null
                                  ? `${formatNumber(reqLeft)} req`
                                  : null,
                                tokLeft != null
                                  ? `${formatCompactTokens(tokLeft)} tok`
                                  : null,
                              ]
                                .filter(Boolean)
                                .join(" · ")}{" "}
                              left
                            </span>
                          ) : (
                            <span className="caption">
                              Unknown (no recent probe)
                            </span>
                          )}
                        </td>
                        <td>
                          <div className="pill-list">
                            {models.length === 0 &&
                            keys.length === 0 &&
                            users.length === 0 ? (
                              <Badge>All models</Badge>
                            ) : (
                              <>
                                {models.length > 0 && (
                                  <Badge>
                                    {models.length} model
                                    {models.length === 1 ? "" : "s"}
                                  </Badge>
                                )}
                                {keys.length > 0 && (
                                  <Badge>
                                    {keys.length} key
                                    {keys.length === 1 ? "" : "s"}
                                  </Badge>
                                )}
                                {users.length > 0 && (
                                  <Badge>
                                    {users.length} user
                                    {users.length === 1 ? "" : "s"}
                                  </Badge>
                                )}
                              </>
                            )}
                          </div>
                        </td>
                        <td className="cell-actions">
                          <div className="row row-end">
                            {canManageKeys && (
                              <button
                                type="button"
                                className="link"
                                onClick={() =>
                                  open({
                                    action: "credential.set",
                                    initial: {
                                      Provider: provider,
                                      Name: name,
                                      // The owner confirms their own account
                                      // again with each new key.
                                      ...(safe.Owner === directory.Actor && {
                                        OwnAccount: "true",
                                      }),
                                    },
                                  })
                                }
                              >
                                Rotate
                              </button>
                            )}
                            <button
                              type="button"
                              className="link"
                              aria-label={`Inspect ${name}`}
                              onClick={() =>
                                open({ row, page: "Provider keys" })
                              }
                            >
                              Inspect
                            </button>
                            {canOperate("credential.revoke", permissions) && (
                              <button
                                type="button"
                                className="danger-subtle small"
                                onClick={() =>
                                  open({
                                    action: "credential.revoke",
                                    initial: { Name: name },
                                  })
                                }
                              >
                                Revoke
                              </button>
                            )}
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </article>
          <p className="caption">
            Secrets are never displayed after registration. Use Rotate with the
            same key name to replace a credential without changing restrictions.
          </p>
        </>
      )}
    </>
  );
}

/* ==========================================================================
   Models Page (Redesigned)
   ========================================================================== */

export function ModelsPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
  refresh,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [providerFilter, setProviderFilter] = useState("all");
  const [selected, setSelected] = useState<string[]>([]);
  const [comparing, setComparing] = useState(false);
  const [compareError, setCompareError] = useState("");

  // Retirements state
  const [days, setDays] = useState("30");
  const [retirements, setRetirements] = useState<Values[] | null>(null);
  const [retireBusy, setRetireBusy] = useState(false);
  const [retireError, setRetireError] = useState("");

  // Sync status state
  const [syncStatuses, setSyncStatuses] = useState<
    Record<string, Values | string>
  >({});
  const [syncBusy, setSyncBusy] = useState(false);

  const rows = asArray<Values>(data);
  const providers = Array.from(
    new Set(rows.map((r) => String(r.Provider ?? "")).filter(Boolean)),
  ).sort();

  const soonThreshold = Date.now() + 30 * 86_400_000;
  const retiringSoon = rows.filter((r) => {
    if (isZeroTime(r.RetiresAt)) return false;
    const t = new Date(String(r.RetiresAt)).getTime();
    return Number.isFinite(t) && t <= soonThreshold;
  });

  function keyOf(row: Values) {
    return `${String(row.Provider ?? "")}\0${String(row.ID ?? "")}`;
  }

  function toggleSelect(key: string) {
    setSelected((prev) =>
      prev.includes(key) ? prev.filter((item) => item !== key) : [...prev, key],
    );
  }

  async function runCompare() {
    if (selected.length < 2) return;
    setComparing(true);
    setCompareError("");
    try {
      const pairs = selected.map((k) => {
        const [Provider, ID] = k.split("\0");
        return { Provider, ID };
      });
      const result = await execute(session, "model.compare", { Models: pairs });
      open({ method: "model.compare", result });
    } catch (error) {
      setCompareError(friendly(error));
    } finally {
      setComparing(false);
    }
  }

  async function loadRetirements(lookahead = days) {
    setRetireBusy(true);
    setRetireError("");
    try {
      const n = Number(lookahead);
      const input: Values = {
        Days: Number.isSafeInteger(n) && n >= 0 ? n : 30,
      };
      if (providerFilter !== "all") input.Provider = providerFilter;
      const res = await execute(session, "model.retirements", input);
      setRetirements(asArray<Values>(res.data));
    } catch (error) {
      setRetireError(friendly(error));
    } finally {
      setRetireBusy(false);
    }
  }

  async function loadSyncStatus() {
    setSyncBusy(true);
    const next: Record<string, Values | string> = {};
    const targets = providers.length > 0 ? providers : [];
    const results = await Promise.allSettled(
      targets.map((Provider) => execute(session, "model.status", { Provider })),
    );
    results.forEach((res, idx) => {
      const p = targets[idx];
      if (res.status === "fulfilled") {
        next[p] = asRecord(res.value.data);
      } else {
        next[p] = friendly(res.reason);
      }
    });
    setSyncStatuses(next);
    setSyncBusy(false);
  }

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "catalog", label: `Catalog (${rows.length})` },
    {
      id: "retirements",
      label: "Upcoming retirements",
      badge: retiringSoon.length > 0 ? retiringSoon.length : undefined,
      badgeTone: BadgeTone.Warning,
    },
    { id: "sync", label: "Sync status" },
  ]);

  useEffect(() => {
    if (tab === "retirements" && retirements === null && !retireBusy) {
      void loadRetirements(days);
    }
    if (
      tab === "sync" &&
      Object.keys(syncStatuses).length === 0 &&
      !syncBusy &&
      providers.length > 0
    ) {
      void loadSyncStatus();
    }
  }, [tab]);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (
      providerFilter !== "all" &&
      String(row.Provider ?? "") !== providerFilter
    )
      return false;
    if (!query) return true;
    return `${row.Provider ?? ""} ${row.ID ?? ""} ${asArray(row.Features).join(" ")}`
      .toLowerCase()
      .includes(query);
  });

  const allMatchesSelected =
    matches.length > 0 && matches.every((r) => selected.includes(keyOf(r)));

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Models
          </h1>
          <p id="description">
            Compare model prices, context windows, capabilities, and upcoming
            retirements.
          </p>
        </div>
        <div className="page-primary-action">
          {canOperate("model.sync", permissions) && (
            <button
              type="button"
              onClick={() => open({ action: "model.sync" })}
            >
              Sync models
            </button>
          )}
          {canOperate("model.set", permissions) && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "model.set" })}
            >
              + Update model
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label="Models views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {tab === "catalog" && (
        <>
          {retiringSoon.length > 0 && (
            <div className="banner-warning" role="status">
              <span>
                {retiringSoon.length} model
                {retiringSoon.length === 1 ? " is" : "s are"} scheduled to
                retire within 30 days.
              </span>
              <button
                type="button"
                className="text-link text-link-warning"
                onClick={() => setTab("retirements")}
              >
                Review retirements →
              </button>
            </div>
          )}

          <PriceReviewCard
            session={session}
            permissions={permissions}
            data={data}
            refresh={refresh}
          />

          {compareError && (
            <p className="notice" role="alert">
              {compareError}
            </p>
          )}

          {rows.length === 0 ? (
            <EmptyState
              title="No records yet"
              description={
                canOperate("model.sync", permissions)
                  ? "Select “Sync models” to import a provider catalog or “Update model” to enter metadata manually."
                  : "Refresh after a workspace administrator syncs models."
              }
            />
          ) : (
            <article className="table-card">
              <div className="table-toolbar">
                <div className="row grow">
                  <SearchInput
                    id="filter-models"
                    label="Filter models"
                    placeholder="Filter models…"
                    value={filter}
                    onChange={setFilter}
                  />
                  <select
                    aria-label="Filter by provider"
                    className="toolbar-select"
                    value={providerFilter}
                    onChange={(e) => setProviderFilter(e.target.value)}
                  >
                    <option value="all">All providers</option>
                    {providers.map((p) => (
                      <option key={p} value={p}>
                        {p}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="row">
                  {selected.length > 0 ? (
                    <>
                      <Badge tone={BadgeTone.Accent}>
                        {selected.length} selected
                      </Badge>
                      <button
                        type="button"
                        className="primary small"
                        disabled={selected.length < 2 || comparing}
                        onClick={() => void runCompare()}
                      >
                        {comparing
                          ? "Comparing…"
                          : `Compare selected (${selected.length})`}
                      </button>
                      <button
                        type="button"
                        className="ghost small"
                        onClick={() => setSelected([])}
                      >
                        Clear
                      </button>
                    </>
                  ) : (
                    <Badge>{matches.length} models</Badge>
                  )}
                </div>
              </div>

              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label="Models table"
              >
                <table>
                  <thead>
                    <tr>
                      <th className="cell-check">
                        <input
                          type="checkbox"
                          aria-label="Select all visible models"
                          checked={allMatchesSelected}
                          onChange={(e) =>
                            setSelected(
                              e.target.checked ? matches.map(keyOf) : [],
                            )
                          }
                        />
                      </th>
                      <th>Model</th>
                      <th>Provider</th>
                      <th className="cell-numeric">Context</th>
                      <th className="cell-numeric">Input / 1M</th>
                      <th className="cell-numeric">Output / 1M</th>
                      <th>Freshness</th>
                      <th className="cell-actions">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {matches.map((row) => {
                      const k = keyOf(row);
                      const checked = selected.includes(k);
                      const id = String(row.ID ?? "");
                      const provider = String(row.Provider ?? "");
                      const features = asArray<string>(row.Features);
                      const stale = Boolean(row.Stale);
                      const retires = !isZeroTime(row.RetiresAt);

                      return (
                        <tr
                          key={k}
                          className={checked ? "row-selected" : undefined}
                        >
                          <td className="cell-check">
                            <input
                              type="checkbox"
                              aria-label={`Select ${id} for comparison`}
                              checked={checked}
                              onChange={() => toggleSelect(k)}
                            />
                          </td>
                          <td>
                            <div className="cell-stack">
                              <span className="cell-mono cell-strong">
                                {id}
                              </span>
                              {(features.length > 0 || retires) && (
                                <div className="pill-list">
                                  {features.slice(0, 4).map((f) => (
                                    <Badge key={f}>{f}</Badge>
                                  ))}
                                  {retires && (
                                    <Badge tone={BadgeTone.Warning}>
                                      Retires {formatDateShort(row.RetiresAt)}
                                    </Badge>
                                  )}
                                </div>
                              )}
                            </div>
                          </td>
                          <td>{provider}</td>
                          <td className="cell-numeric">
                            {formatNumber(row.Context)}
                          </td>
                          <td className="cell-numeric">
                            {formatPerMillionUSD(row.InputUSD)}
                          </td>
                          <td className="cell-numeric">
                            {formatPerMillionUSD(row.OutputUSD)}
                          </td>
                          <td>
                            <Badge
                              tone={
                                stale ? BadgeTone.Warning : BadgeTone.Success
                              }
                              dot
                            >
                              {stale ? "Stale" : "Fresh"}
                            </Badge>
                          </td>
                          <td className="cell-actions">
                            <div className="row row-end">
                              {canOperate("model.set", permissions) && (
                                <button
                                  type="button"
                                  className="link"
                                  onClick={() =>
                                    open({
                                      action: "model.set",
                                      initial: {
                                        Provider: provider,
                                        ID: id,
                                        "InputUSD?": String(row.InputUSD ?? ""),
                                        "OutputUSD?": String(
                                          row.OutputUSD ?? "",
                                        ),
                                        "Context?":
                                          row.Context != null
                                            ? String(row.Context)
                                            : "",
                                        "Features?": features.join(", "),
                                        "Replacement?": String(
                                          row.Replacement ?? "",
                                        ),
                                      },
                                    })
                                  }
                                >
                                  Edit
                                </button>
                              )}
                              <button
                                type="button"
                                className="link"
                                aria-label={`Inspect ${id}`}
                                onClick={() => open({ row, page: "Models" })}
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
            </article>
          )}
        </>
      )}

      {tab === "retirements" && (
        <article className="surface-card">
          <div className="card-header">
            <div>
              <h2>Upcoming retirements</h2>
              <p className="card-subtitle">
                Check scheduled model retirements and affected workspace
                aliases.
              </p>
            </div>
            <div className="row">
              <FilterPills
                label="Retirement window"
                value={days}
                onChange={(next) => {
                  setDays(next);
                  void loadRetirements(next);
                }}
                options={[
                  { value: "30", label: "30 days" },
                  { value: "90", label: "90 days" },
                  { value: "365", label: "365 days" },
                ]}
              />
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "model.retirements" })}
              >
                Custom window
              </button>
            </div>
          </div>
          {retireError && (
            <p className="notice" role="alert">
              {retireError}
            </p>
          )}
          {retireBusy ? (
            <p className="caption" role="status">
              Checking retirements…
            </p>
          ) : retirements && retirements.length > 0 ? (
            <div className="inset-list">
              {retirements.map((item, idx) => {
                const model = asRecord(item.Model ?? item);
                const aliases = asArray<string>(item.Aliases);
                return (
                  <div className="inset-row" key={idx}>
                    <div className="cell-stack">
                      <div className="row">
                        <span className="cell-mono cell-strong">
                          {String(model.Provider ?? "")} /{" "}
                          {String(model.ID ?? "")}
                        </span>
                        <Badge tone={BadgeTone.Warning}>
                          Retires {formatDateShort(model.RetiresAt)}
                        </Badge>
                      </div>
                      <span className="caption">
                        {model.Replacement
                          ? `Recommended replacement: ${String(model.Replacement)}`
                          : "No replacement specified"}
                        {aliases.length > 0
                          ? ` · Affected aliases: ${aliases.join(", ")}`
                          : ""}
                      </span>
                    </div>
                  </div>
                );
              })}
            </div>
          ) : (
            <EmptyState
              title="No retirements in this window"
              description={`No configured models are scheduled to retire within ${days} days.`}
            />
          )}
        </article>
      )}

      {tab === "sync" && (
        <article className="surface-card">
          <div className="card-header">
            <div>
              <h2>Catalog sync status</h2>
              <p className="card-subtitle">
                Inspect last sync attempt and freshness per provider.
              </p>
            </div>
            <div className="row">
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "model.status" })}
              >
                Check provider
              </button>
              {providers.length > 0 && (
                <button
                  type="button"
                  className="small"
                  disabled={syncBusy}
                  onClick={() => void loadSyncStatus()}
                >
                  {syncBusy ? "Checking…" : "Refresh status"}
                </button>
              )}
            </div>
          </div>
          {providers.length === 0 ? (
            <EmptyState
              title="No synced providers yet"
              description="Use Check provider or Sync models to populate model inventories."
            />
          ) : (
            <div className="inset-list">
              {providers.map((provider) => {
                const entry = syncStatuses[provider];
                const record = typeof entry === "object" ? entry : null;
                const failed = Boolean(record?.Failed);
                return (
                  <div className="inset-row" key={provider}>
                    <div className="cell-stack">
                      <div className="row">
                        <span className="cell-strong">{provider}</span>
                        {record ? (
                          <Badge
                            tone={failed ? BadgeTone.Danger : BadgeTone.Success}
                            dot
                          >
                            {failed ? "Last sync failed" : "Synced"}
                          </Badge>
                        ) : (
                          <Badge>Pending</Badge>
                        )}
                      </div>
                      <span className="caption">
                        {typeof entry === "string"
                          ? entry
                          : record
                            ? `Last success: ${formatDateTime(record.LastSuccess)} · Last attempt: ${formatDateTime(record.LastAttempt)}`
                            : "Loading status…"}
                      </span>
                    </div>
                    {canOperate("model.sync", permissions) && (
                      <button
                        type="button"
                        className="small"
                        onClick={() =>
                          open({
                            action: "model.sync",
                            initial: { Provider: provider },
                          })
                        }
                      >
                        Sync now
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </article>
      )}
    </>
  );
}

/* ==========================================================================
   Aliases Page (Redesigned)
   ========================================================================== */

export function AliasesPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  initialOptions,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");

  // Inline simulator & estimator state
  const [simKey, setSimKey] = useState(initialOptions?.keyId ?? "");
  const [simModel, setSimModel] = useState(initialOptions?.alias ?? "");
  const [simText, setSimText] = useState("Explain the routing decision.");
  const [simBusy, setSimBusy] = useState(false);
  const [simError, setSimError] = useState("");
  const [simResult, setSimResult] = useState<{
    method: "simulate" | "estimate";
    data: unknown;
    id?: string;
  } | null>(null);

  const rows = asArray<Values>(data);
  const canManage = canOperate("alias.set", permissions);
  const canUse = canOperate("simulate", permissions);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (!query) return true;
    const routeText = asArray<Values>(row.Routes)
      .map(
        (r) => `${r.Provider || r.Pool || ""} ${r.Model ?? ""} ${r.Key ?? ""}`,
      )
      .join(" ");
    return `${row.Name ?? ""} ${row.Strategy ?? ""} ${routeText}`
      .toLowerCase()
      .includes(query);
  });

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "aliases", label: `Aliases (${rows.length})` },
    ...(canUse
      ? [
          {
            id: "simulator" as const,
            label: "Simulator & Cost estimator",
          },
        ]
      : []),
  ]);

  async function runSimulator(method: "simulate" | "estimate") {
    if (!simKey.trim() || !simModel.trim() || !simText.trim()) {
      setSimError("Enter a Virtual key ID, Model alias, and Input text.");
      return;
    }
    setSimBusy(true);
    setSimError("");
    try {
      const res = await execute(session, method, {
        Key: simKey.trim(),
        Model: simModel.trim(),
        Text: simText,
      });
      setSimResult({ method, data: res.data, id: res.id });
    } catch (error) {
      setSimError(friendly(error));
    } finally {
      setSimBusy(false);
    }
  }

  function openEditAlias(row: Values) {
    open({
      action: "alias.set",
      initial: { Name: String(row.Name ?? ""), Alias: JSON.stringify(row) },
    });
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Aliases
          </h1>
          <p id="description">
            Map client model names to ordered provider routes and fallbacks
            without changing client code.
          </p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "alias.set" })}
            >
              Bind alias
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label="Aliases views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {tab === "aliases" ? (
        rows.length === 0 ? (
          <EmptyState
            title="No records yet"
            description={
              canManage
                ? "Select “Bind alias” above to map a model name to one or more provider routes."
                : "Refresh after a workspace administrator configures aliases."
            }
          />
        ) : (
          <>
            <div className="toolbar-strip">
              <SearchInput
                id="filter-aliases"
                label="Filter aliases"
                placeholder="Filter aliases…"
                value={filter}
                onChange={setFilter}
              />
              <Badge>
                {matches.length} alias{matches.length === 1 ? "" : "es"}
              </Badge>
            </div>

            <div className="section-stack">
              {matches.map((row) => {
                const name = String(row.Name ?? "");
                const routes = asArray<Values>(row.Routes);
                const strategy = String(row.Strategy || "Priority failover");
                const localOnly = Boolean(row.LocalOnly);

                return (
                  <article className="entity-card" key={name}>
                    <div className="entity-card-head">
                      <div className="row">
                        <h2 className="entity-name mono">{name}</h2>
                        {localOnly ? (
                          <Badge tone={BadgeTone.Success}>Local only</Badge>
                        ) : (
                          <Badge tone={BadgeTone.Accent}>{strategy}</Badge>
                        )}
                        <Badge>
                          {routes.length} route{routes.length === 1 ? "" : "s"}
                        </Badge>
                      </div>
                      <div className="row">
                        {canUse && (
                          <>
                            <button
                              type="button"
                              className="small"
                              onClick={() => {
                                setSimModel(name);
                                setTab("simulator");
                              }}
                            >
                              Simulate
                            </button>
                            <button
                              type="button"
                              className="small"
                              onClick={() =>
                                open({
                                  action: "estimate",
                                  initial: { Model: name },
                                })
                              }
                            >
                              Estimate
                            </button>
                          </>
                        )}
                        {canManage && (
                          <button
                            type="button"
                            className="small"
                            onClick={() => openEditAlias(row)}
                          >
                            Edit
                          </button>
                        )}
                        <button
                          type="button"
                          className="small"
                          aria-label={`Inspect ${name}`}
                          onClick={() => open({ row, page: "Aliases" })}
                        >
                          Inspect
                        </button>
                        {canOperate("alias.delete", permissions) && (
                          <button
                            type="button"
                            className="danger-subtle small"
                            onClick={() =>
                              open({
                                action: "alias.delete",
                                initial: { Name: name },
                              })
                            }
                          >
                            Delete
                          </button>
                        )}
                      </div>
                    </div>

                    <div
                      className="route-chain"
                      role="list"
                      aria-label={`Routes for ${name}`}
                    >
                      {routes.map((route, idx) => {
                        const weight =
                          typeof route.Weight === "number" && route.Weight > 0
                            ? `${route.Weight} weight`
                            : idx === 0
                              ? "1 · Primary"
                              : `${idx + 1} · Fallback`;
                        const meta = [
                          route.Pool
                            ? "account pool"
                            : route.Key
                              ? `key: ${String(route.Key)}`
                              : "no upstream key",
                          route.Context
                            ? `${formatCompactTokens(route.Context)} ctx`
                            : null,
                          route.Free
                            ? "Free"
                            : route.InputUSD || route.OutputUSD
                              ? `${formatPerMillionUSD(route.InputUSD)} / ${formatPerMillionUSD(route.OutputUSD)} per 1M`
                              : null,
                        ].filter(Boolean);

                        return (
                          <div
                            className="route-step-wrap"
                            key={idx}
                            role="listitem"
                          >
                            {idx > 0 && (
                              <span className="route-arrow" aria-hidden="true">
                                →
                              </span>
                            )}
                            <div className="route-step-box">
                              <Badge
                                tone={
                                  idx === 0
                                    ? BadgeTone.Accent
                                    : BadgeTone.Neutral
                                }
                              >
                                {weight}
                              </Badge>
                              <div className="cell-stack">
                                <span className="cell-strong cell-mono">
                                  {String(route.Provider || route.Pool || "")} /{" "}
                                  {String(route.Model ?? "")}
                                </span>
                                <span className="caption">
                                  {meta.join(" · ")}
                                </span>
                              </div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </article>
                );
              })}
            </div>
          </>
        )
      ) : (
        <div className="split-2">
          <article className="surface-card">
            <h2>Simulate routing &amp; estimate cost</h2>
            <p className="card-subtitle">
              Inspect route selection and estimated spend without sending an
              upstream inference call.
            </p>
            <div className="section-stack mt-md">
              <label>
                <span>Virtual key ID</span>
                <input
                  spellCheck={false}
                  placeholder="vk_019b…"
                  value={simKey}
                  onChange={(e) => setSimKey(e.target.value)}
                />
              </label>
              <label>
                <span>Model alias</span>
                <input
                  list="alias-options"
                  spellCheck={false}
                  placeholder="coding-primary"
                  value={simModel}
                  onChange={(e) => setSimModel(e.target.value)}
                />
                <datalist id="alias-options">
                  {rows.map((r) => (
                    <option key={String(r.Name)} value={String(r.Name)} />
                  ))}
                </datalist>
              </label>
              <label>
                <span>Input</span>
                <textarea
                  value={simText}
                  onChange={(e) => setSimText(e.target.value)}
                />
              </label>
              {simError && (
                <p className="notice" role="alert">
                  {simError}
                </p>
              )}
              <div className="row">
                <button
                  type="button"
                  className="primary"
                  disabled={simBusy}
                  onClick={() => void runSimulator("simulate")}
                >
                  {simBusy ? "Running…" : "Simulate routing"}
                </button>
                <button
                  type="button"
                  className="secondary"
                  disabled={simBusy}
                  onClick={() => void runSimulator("estimate")}
                >
                  Estimate cost
                </button>
              </div>
            </div>
          </article>

          <article className="surface-card">
            <div className="card-header">
              <h2>Decision preview</h2>
              {simResult?.id && <Badge mono>Request ID {simResult.id}</Badge>}
            </div>
            {simResult ? (
              <ResultContent
                method={simResult.method}
                data={simResult.data}
                oneTime={false}
              />
            ) : (
              <EmptyState
                title="Ready to simulate"
                description="Choose a virtual key and alias on the left to inspect routing candidates or estimate request cost."
              />
            )}
            {simResult && <RawJsonDetails value={simResult.data} />}
          </article>
        </div>
      )}
    </>
  );
}
