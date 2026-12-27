// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState, type SubmitEvent } from "react";
import { AccountStatus } from "../accounts";
import {
  asArray,
  asRecord,
  BadgeTone,
  dateTimeInputValue,
  formatCompactTokens,
  formatDateShort,
  formatDateTime,
  formatDecimal,
  formatDuration,
  formatNumber,
  formatPerMillionUSD,
  formatRelativeTime,
  healthLabel,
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
import { type MessageKey, plural, t } from "../i18n";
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
    {
      id: "configured",
      label: t("providers.configured", { count: rows.length }),
    },
    { id: "presets", label: t("providers.presetCatalog") },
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
            {t("providers.providers")}
          </h1>
          <p id="description">
            {t("providers.registerUpstreamEndpointsBrowsePresets")}
          </p>
        </div>
        {canManageKeys && (
          <div className="page-primary-action">
            <button type="button" onClick={() => open({ action: "mock" })}>
              {t("providers.addMockProvider")}
            </button>
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "provider.set" })}
            >
              {t("providers.addProvider")}
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label={t("providers.providersViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "configured" ? (
          <>
            <div className="kpi-grid">
              <KpiCard
                label={t("providers.configuredProviders")}
                value={formatNumber(rows.length)}
                caption={t("providers.realLocalMock", {
                  realCount,
                  localCount,
                  mockCount,
                })}
              />
              <KpiCard
                label={t("providers.observedModels")}
                value={formatNumber(observedModels)}
                caption={t("providers.healthyStaleDegraded", {
                  healthyModels,
                  staleOrBad,
                })}
              />
              <KpiCard
                label={t("providers.keyProtected")}
                value={formatNumber(keyProtected)}
                caption={t("providers.requireUpstreamCredentials")}
              />
            </div>

            {rows.length === 0 ? (
              <EmptyState
                title={t("common.noRecordsYet")}
                description={
                  canManageKeys
                    ? t("providers.selectAddMockProviderFor")
                    : t("providers.refreshAfterAWorkspaceAdministrator")
                }
              />
            ) : (
              <>
                <div className="toolbar-strip">
                  <SearchInput
                    id="filter-providers"
                    label={t("providers.filterProviders")}
                    placeholder={t("providers.filterProvidersPlaceholder")}
                    value={filter}
                    onChange={setFilter}
                  />
                  <FilterPills
                    label={t("providers.providerType")}
                    value={kind}
                    onChange={setKind}
                    options={[
                      { value: "all", label: t("common.all") },
                      { value: "real", label: t("providers.real") },
                      { value: "local", label: t("providers.local") },
                      { value: "mock", label: t("providers.mock") },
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
                                <Badge tone={BadgeTone.Accent}>
                                  {t("providers.mock")}
                                </Badge>
                              ) : isLocal ? (
                                <Badge tone={BadgeTone.Success} dot>
                                  {t("providers.local")}
                                </Badge>
                              ) : (
                                <Badge>{t("providers.real")}</Badge>
                              )}
                              {requiresKey && (
                                <Badge tone={BadgeTone.Accent}>
                                  {t("providers.keyRequired")}
                                </Badge>
                              )}
                            </div>
                            <p className="cell-mono entity-sub">
                              {isMock
                                ? plural(
                                    "providers.scriptedMockStepsCount",
                                    steps.length,
                                  )
                                : String(row.BaseURL || "—")}
                            </p>
                          </div>
                          <div className="row">
                            <button
                              type="button"
                              className="small"
                              aria-label={t("providers.inspect", { name })}
                              onClick={() => open({ row, page: "Providers" })}
                            >
                              {t("common.inspect")}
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
                                {t("providers.delete")}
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
                                  ? t("providers.success", {
                                      value: formatDecimal(
                                        h.SuccessRate * 100,
                                        1,
                                      ),
                                    })
                                  : t("providers.noSamples");
                              const latency =
                                typeof h.MeanLatencyMS === "number"
                                  ? formatDuration(h.MeanLatencyMS)
                                  : null;
                              const attempts =
                                typeof h.Attempts === "number" && h.Attempts > 0
                                  ? plural("providers.calls", h.Attempts)
                                  : null;
                              const observed = !isZeroTime(h.LastObserved)
                                ? t("providers.lastObserved", {
                                    lastObserved: formatRelativeTime(
                                      h.LastObserved,
                                    ),
                                  })
                                : null;

                              return (
                                <div className="inset-row" key={modelId}>
                                  <div className="row">
                                    <span className="cell-mono cell-strong">
                                      {modelId}
                                    </span>
                                    <Badge tone={statusTone(st)} dot>
                                      {healthLabel(st)}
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
                      title={t("providers.noMatchingProviders")}
                      description={t("providers.tryClearingYourSearchOr")}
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
                <h2>{t("providers.providerPresets")}</h2>
                <p className="card-subtitle">
                  {t("providers.reviewTheEndpointKeyRequirement")}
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
                label={t("providers.searchProviderPresets")}
                placeholder={t("providers.searchOpenaiAnthropicBedrock")}
                value={presetQuery}
                onChange={setPresetQuery}
              />
              <button type="submit" className="small" disabled={presetBusy}>
                {presetBusy
                  ? t("providers.searching")
                  : t("providers.findPresets")}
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
                          {ready
                            ? BaseURL
                            : t("providers.manualConfigurationRequired")}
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
                          {ready
                            ? t("providers.usePreset")
                            : t("providers.setUpManually")}
                        </button>
                      )}
                    </div>
                  );
                })}
              </div>
            ) : (
              // Only a successful search can report that no presets match.
              presets &&
              !presetBusy &&
              !presetError && (
                <p className="caption">
                  {t("providers.noMatchingProviderPresetsFound")}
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
   Provider Keys Page
   ========================================================================== */

enum KeyState {
  Active = "active",
  Cooldown = "cooldown",
  Error = "error",
  Reconnect = "reconnect",
}

const keyTones: Record<KeyState, BadgeTone> = {
  [KeyState.Active]: BadgeTone.Success,
  [KeyState.Cooldown]: BadgeTone.Warning,
  [KeyState.Error]: BadgeTone.Danger,
  [KeyState.Reconnect]: BadgeTone.Danger,
};

const keyLabels: Record<KeyState, MessageKey> = {
  [KeyState.Active]: "routing.stateActive",
  [KeyState.Cooldown]: "routing.stateCooldown",
  [KeyState.Error]: "routing.stateError",
  [KeyState.Reconnect]: "routing.stateReconnect",
};

/** Why the gateway does not use a key now, by `Block.Reason`. */
const blockReasons: Record<string, MessageKey | undefined> = {
  throttled: "routing.blockThrottled",
  unauthorized: "routing.blockUnauthorized",
  exhausted: "routing.blockExhausted",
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

// The value of the **All providers** option of a provider filter. No provider
// name is empty, but a provider can have any other name, also "all".
const ALL_PROVIDERS = "";

export function ProviderKeysPage({
  directory,
  permissions,
  data,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [providerFilter, setProviderFilter] = useState(ALL_PROVIDERS);
  const rows = asArray<Values>(data);
  const canManageKeys = canOperate("credential.set", permissions);

  const providers = Array.from(
    new Set(rows.map((r) => String(r.Provider ?? "")).filter(Boolean)),
  ).sort();
  // A revoke can remove the last key of the selected provider. Without its
  // option, the select would show "All providers" while the table stays
  // filtered, so the filter goes away with the option.
  if (providerFilter !== ALL_PROVIDERS && !providers.includes(providerFilter))
    setProviderFilter(ALL_PROVIDERS);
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
      providerFilter !== ALL_PROVIDERS &&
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
            {t("providerKeys.providerKeys")}
          </h1>
          <p id="description">
            {t("providerKeys.registerUpstreamCredentialsSeparatelyFrom")}
          </p>
        </div>
        {canManageKeys && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "credential.set" })}
            >
              {t("providerKeys.saveProviderKey")}
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label={t("providerKeys.registeredKeys")}
          value={formatNumber(rows.length)}
          caption={plural(
            "providerKeys.acrossProvidersCount",
            providers.length,
          )}
          icon="M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3"
        />
        <KpiCard
          label={t("providerKeys.activeCredentials")}
          value={formatNumber(activeCount)}
          caption={
            [
              coolingCount > 0 &&
                t("providerKeys.coolingDown", { coolingCount }),
              failedCount > 0 && t("providerKeys.failed", { failedCount }),
              reconnectCount > 0 &&
                plural("providerKeys.needToReconnectCount", reconnectCount),
            ]
              .filter(Boolean)
              .join(" · ") || t("providerKeys.noneInCooldown")
          }
          icon="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
        />
        <KpiCard
          label={t("providerKeys.quotaGroups")}
          value={formatNumber(quotaGroups.size)}
          caption={t("providerKeys.sharedUpstreamPools")}
          icon="M3 6l9-4 9 4-9 4zM3 12l9 4 9-4M3 18l9 4 9-4"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title={t("common.noRecordsYet")}
          description={
            canManageKeys
              ? t(
                  getHost()
                    ? "routing.registerSecret"
                    : "routing.registerSecretOrReference",
                )
              : t("providerKeys.refreshAfterAWorkspaceAdministrator")
          }
        />
      ) : (
        <>
          <article className="table-card">
            <div className="table-toolbar">
              <div className="row grow">
                <SearchInput
                  id="filter-provider-keys"
                  label={t("providerKeys.filterProviderKeys")}
                  placeholder={t("providerKeys.filterProviderKeysPlaceholder")}
                  value={filter}
                  onChange={setFilter}
                />
                <select
                  aria-label={t("providerKeys.filterByProvider")}
                  className="toolbar-select"
                  value={providerFilter}
                  onChange={(e) => setProviderFilter(e.target.value)}
                >
                  <option value={ALL_PROVIDERS}>
                    {t("common.allProviders")}
                  </option>
                  {providers.map((p) => (
                    <option key={p} value={p}>
                      {p}
                    </option>
                  ))}
                </select>
              </div>
              <Badge>
                {plural("providerKeys.credentials", matches.length)}
              </Badge>
            </div>
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label={t("providerKeys.providerKeysTable")}
            >
              <table>
                <thead>
                  <tr>
                    <th>{t("providerKeys.keyName")}</th>
                    <th>{t("common.provider")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("providerKeys.quotaAndCooldown")}</th>
                    <th>{t("common.scope")}</th>
                    <th className="cell-actions">{t("common.actions")}</th>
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
                      safe.Account
                        ? t("providerKeys.acct", {
                            account: String(safe.Account),
                          })
                        : null,
                      safe.QuotaGroup
                        ? t("providerKeys.group", {
                            quotaGroup: String(safe.QuotaGroup),
                          })
                        : null,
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
                                {t(keyLabels[state])}
                              </Badge>
                            </div>
                            {block && (
                              <span className="caption">{t(block)}</span>
                            )}
                          </div>
                        </td>
                        <td>
                          {inCooldown ? (
                            <span className="text-warning tabular">
                              {t("providerKeys.until", {
                                cooldownUntil: formatDateTime(
                                  safe.CooldownUntil,
                                ),
                              })}
                            </span>
                          ) : reqLeft != null || tokLeft != null ? (
                            <span className="tabular">
                              {t("routing.quotaLeft", {
                                quota: [
                                  reqLeft != null
                                    ? t("routing.quotaRequests", {
                                        requests: formatNumber(reqLeft),
                                      })
                                    : null,
                                  tokLeft != null
                                    ? t("routing.quotaTokens", {
                                        // The compact format shows 0 as
                                        // unknown, but a counter at 0 is
                                        // exhausted.
                                        tokens:
                                          tokLeft === 0
                                            ? formatNumber(tokLeft)
                                            : formatCompactTokens(tokLeft),
                                      })
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · "),
                              })}
                            </span>
                          ) : (
                            <span className="caption">
                              {t("providerKeys.unknownNoRecentProbe")}
                            </span>
                          )}
                        </td>
                        <td>
                          <div className="pill-list">
                            {models.length === 0 &&
                            keys.length === 0 &&
                            users.length === 0 ? (
                              <Badge>{t("providerKeys.allModels")}</Badge>
                            ) : (
                              <>
                                {models.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.modelsCount",
                                      models.length,
                                    )}
                                  </Badge>
                                )}
                                {keys.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.keysCount",
                                      keys.length,
                                    )}
                                  </Badge>
                                )}
                                {users.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.usersCount",
                                      users.length,
                                    )}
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
                                {t("common.rotate")}
                              </button>
                            )}
                            <button
                              type="button"
                              className="link"
                              aria-label={t("providerKeys.inspect", { name })}
                              onClick={() =>
                                open({ row, page: "Provider keys" })
                              }
                            >
                              {t("common.inspect")}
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
                                {t("common.revoke")}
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
            {t("providerKeys.secretsAreNeverDisplayedAfter")}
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
  const [providerFilter, setProviderFilter] = useState(ALL_PROVIDERS);
  const [selected, setSelected] = useState<string[]>([]);
  const [comparing, setComparing] = useState(false);
  const [compareError, setCompareError] = useState("");

  // Retirements state
  const [days, setDays] = useState("30");
  const [retirements, setRetirements] = useState<Values[] | null>(null);
  const [retireBusy, setRetireBusy] = useState(false);
  const [retireError, setRetireError] = useState("");
  // Numbers each `model.retirements` request. Only the latest one may change the
  // state above, so that a reply for an earlier window cannot replace it.
  const retireRequest = useRef(0);

  // Sync status state. A provider has an entry once its request settled and is
  // pending while a request is in flight.
  const [syncStatuses, setSyncStatuses] = useState<
    Record<string, Values | string>
  >({});
  const [syncPending, setSyncPending] = useState<ReadonlySet<string>>(
    new Set(),
  );
  const syncBusy = syncPending.size > 0;

  const rows = asArray<Values>(data);
  const providers = Array.from(
    new Set(rows.map((r) => String(r.Provider ?? "")).filter(Boolean)),
  ).sort();

  // The catalog and `model.retirements` also return retirements that already
  // happened, so count and list only the later ones.
  const now = Date.now();
  const soonThreshold = now + 30 * 86_400_000;
  const retirementTime = (value: unknown) =>
    isZeroTime(value) ? Number.NaN : new Date(String(value)).getTime();
  const retiringSoon = rows.filter((r) => {
    const t = retirementTime(r.RetiresAt);
    return t > now && t <= soonThreshold;
  });
  const upcomingRetirements = retirements?.filter(
    (item) => retirementTime(asRecord(item.Model ?? item).RetiresAt) > now,
  );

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
    const request = ++retireRequest.current;
    setRetireBusy(true);
    setRetireError("");
    // Rows of an earlier window or provider must not survive a failed request.
    setRetirements(null);
    try {
      const n = Number(lookahead);
      const input: Values = {
        Days: Number.isSafeInteger(n) && n >= 0 ? n : 30,
      };
      if (providerFilter !== ALL_PROVIDERS) input.Provider = providerFilter;
      const res = await execute(session, "model.retirements", input);
      if (request !== retireRequest.current) return;
      setRetirements(asArray<Values>(res.data));
    } catch (error) {
      if (request === retireRequest.current) setRetireError(friendly(error));
    } finally {
      if (request === retireRequest.current) setRetireBusy(false);
    }
  }

  async function loadSyncStatus(targets = providers) {
    setSyncPending((prev) => new Set([...prev, ...targets]));
    const next: Record<string, Values | string> = {};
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
    // Merge, because requests for other providers can settle separately.
    setSyncStatuses((prev) => ({ ...prev, ...next }));
    setSyncPending(
      (prev) => new Set([...prev].filter((p) => !targets.includes(p))),
    );
  }

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "catalog", label: t("models.catalog", { count: rows.length }) },
    {
      id: "retirements",
      label: t("models.upcomingRetirements"),
      badge: retiringSoon.length > 0 ? retiringSoon.length : undefined,
      badgeTone: BadgeTone.Warning,
    },
    { id: "sync", label: t("models.syncStatus") },
  ]);

  useEffect(() => {
    // Each visit reads the list again, because the provider filter that
    // scopes it changes on another tab. A workspace refresh reads it again
    // too, so that it agrees with the count from the new page data.
    if (tab === "retirements") void loadRetirements(days);
  }, [tab, data]);

  // A workspace refresh can add providers while this page stays open.
  const providerSet = providers.join("\0");
  useEffect(() => {
    if (tab !== "sync") return;
    const missing = providers.filter(
      (p) => !Object.hasOwn(syncStatuses, p) && !syncPending.has(p),
    );
    if (missing.length > 0) void loadSyncStatus(missing);
  }, [tab, providerSet]);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (
      providerFilter !== ALL_PROVIDERS &&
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

  // Rows that a filter hides stay selected, so only the visible rows change.
  function selectMatches(checked: boolean) {
    const visible = matches.map(keyOf);
    setSelected((prev) => {
      const hidden = prev.filter((key) => !visible.includes(key));
      return checked ? [...hidden, ...visible] : hidden;
    });
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("models.models")}
          </h1>
          <p id="description">{t("models.compareModelPricesContextWindows")}</p>
        </div>
        <div className="page-primary-action">
          {canOperate("model.sync", permissions) && (
            <button
              type="button"
              onClick={() => open({ action: "model.sync" })}
            >
              {t("models.syncModels")}
            </button>
          )}
          {canOperate("model.set", permissions) && (
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "model.set" })}
            >
              {t("models.updateModel")}
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label={t("models.modelsViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "catalog" && (
          <>
            {retiringSoon.length > 0 && (
              <div className="banner-warning" role="status">
                <span>
                  {plural(
                    "models.modelsAreScheduledToRetireCount",
                    retiringSoon.length,
                  )}
                </span>
                <button
                  type="button"
                  className="text-link text-link-warning"
                  onClick={() => setTab("retirements")}
                >
                  {t("models.reviewRetirements")}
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
                title={t("common.noRecordsYet")}
                description={
                  canOperate("model.sync", permissions)
                    ? t("models.selectSyncModelsToImport")
                    : t("models.refreshAfterAWorkspaceAdministrator")
                }
              />
            ) : (
              <article className="table-card">
                <div className="table-toolbar">
                  <div className="row grow">
                    <SearchInput
                      id="filter-models"
                      label={t("models.filterModels")}
                      placeholder={t("models.filterModelsPlaceholder")}
                      value={filter}
                      onChange={setFilter}
                    />
                    <select
                      aria-label={t("models.filterByProvider")}
                      className="toolbar-select"
                      value={providerFilter}
                      onChange={(e) => setProviderFilter(e.target.value)}
                    >
                      <option value={ALL_PROVIDERS}>
                        {t("common.allProviders")}
                      </option>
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
                          {t("models.selected", { count: selected.length })}
                        </Badge>
                        <button
                          type="button"
                          className="primary small"
                          disabled={selected.length < 2 || comparing}
                          onClick={() => void runCompare()}
                        >
                          {comparing
                            ? t("common.comparing")
                            : t("models.compareSelected", {
                                count: selected.length,
                              })}
                        </button>
                        <button
                          type="button"
                          className="ghost small"
                          onClick={() => setSelected([])}
                        >
                          {t("models.clear")}
                        </button>
                      </>
                    ) : (
                      <Badge>
                        {plural("models.modelsWithCount", matches.length)}
                      </Badge>
                    )}
                  </div>
                </div>

                <div
                  className="scroll"
                  tabIndex={0}
                  role="region"
                  aria-label={t("models.modelsTable")}
                >
                  <table>
                    <thead>
                      <tr>
                        <th className="cell-check">
                          <input
                            type="checkbox"
                            aria-label={t("models.selectAllVisibleModels")}
                            checked={allMatchesSelected}
                            onChange={(e) => selectMatches(e.target.checked)}
                          />
                        </th>
                        <th>{t("common.model")}</th>
                        <th>{t("common.provider")}</th>
                        <th className="cell-numeric">{t("common.context")}</th>
                        <th className="cell-numeric">{t("common.input1m")}</th>
                        <th className="cell-numeric">{t("common.output1m")}</th>
                        <th>{t("common.freshness")}</th>
                        <th className="cell-actions">{t("common.actions")}</th>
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
                                aria-label={t("models.selectForComparison", {
                                  id,
                                  provider,
                                })}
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
                                        {t("models.retires", {
                                          retiresAt: formatDateShort(
                                            row.RetiresAt,
                                          ),
                                        })}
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
                                {stale ? t("common.stale") : t("common.fresh")}
                              </Badge>
                            </td>
                            <td className="cell-actions">
                              <div className="row row-end">
                                {canOperate("model.set", permissions) && (
                                  <button
                                    type="button"
                                    className="link"
                                    aria-label={t("models.edit", {
                                      id,
                                      provider,
                                    })}
                                    onClick={() =>
                                      open({
                                        action: "model.set",
                                        initial: {
                                          Provider: provider,
                                          ID: id,
                                          "InputUSD?": String(
                                            row.InputUSD ?? "",
                                          ),
                                          "OutputUSD?": String(
                                            row.OutputUSD ?? "",
                                          ),
                                          "Context?":
                                            row.Context != null
                                              ? String(row.Context)
                                              : "",
                                          "Features?": features.join(", "),
                                          "RetiresAt?": dateTimeInputValue(
                                            row.RetiresAt,
                                          ),
                                          "Replacement?": String(
                                            row.Replacement ?? "",
                                          ),
                                        },
                                      })
                                    }
                                  >
                                    {t("common.edit")}
                                  </button>
                                )}
                                <button
                                  type="button"
                                  className="link"
                                  aria-label={t("models.inspect", {
                                    id,
                                    provider,
                                  })}
                                  onClick={() => open({ row, page: "Models" })}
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
              </article>
            )}
          </>
        )}

        {tab === "retirements" && (
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>{t("models.upcomingRetirements")}</h2>
                <p className="card-subtitle">
                  {t("models.checkScheduledModelRetirementsAnd")}
                </p>
                {providerFilter !== ALL_PROVIDERS && (
                  <p className="caption">
                    {t("models.showingOnlyProvider", {
                      provider: providerFilter,
                    })}
                  </p>
                )}
              </div>
              <div className="row">
                <FilterPills
                  label={t("models.retirementWindow")}
                  value={days}
                  onChange={(next) => {
                    setDays(next);
                    void loadRetirements(next);
                  }}
                  options={[
                    { value: "30", label: t("models.n30Days") },
                    { value: "90", label: t("models.n90Days") },
                    { value: "365", label: t("models.n365Days") },
                  ]}
                />
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "model.retirements" })}
                >
                  {t("models.customWindow")}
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
                {t("models.checkingRetirements")}
              </p>
            ) : upcomingRetirements && upcomingRetirements.length > 0 ? (
              <div className="inset-list">
                {upcomingRetirements.map((item, idx) => {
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
                            {t("models.retires", {
                              retiresAt: formatDateShort(model.RetiresAt),
                            })}
                          </Badge>
                        </div>
                        <span className="caption">
                          {[
                            model.Replacement
                              ? t("routing.replacement", {
                                  model: String(model.Replacement),
                                })
                              : t("routing.noReplacement"),
                            aliases.length > 0 &&
                              t("routing.affectedAliases", {
                                aliases: aliases.join(", "),
                              }),
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            ) : upcomingRetirements && !retireError ? (
              // Only a successful reply can report that nothing retires.
              <EmptyState
                title={t("models.noRetirementsInThisWindow")}
                description={
                  providerFilter === ALL_PROVIDERS
                    ? t("models.noConfiguredModelsAreScheduled", { days })
                    : t("models.noProviderModelsAreScheduled", {
                        provider: providerFilter,
                        days,
                      })
                }
              />
            ) : null}
          </article>
        )}

        {tab === "sync" && (
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>{t("models.catalogSyncStatus")}</h2>
                <p className="card-subtitle">
                  {t("models.inspectLastSyncAttemptAnd")}
                </p>
              </div>
              <div className="row">
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "model.status" })}
                >
                  {t("models.checkProvider")}
                </button>
                {providers.length > 0 && (
                  <button
                    type="button"
                    className="small"
                    disabled={syncBusy}
                    onClick={() => void loadSyncStatus()}
                  >
                    {syncBusy
                      ? t("models.checking")
                      : t("common.refreshStatus")}
                  </button>
                )}
              </div>
            </div>
            {providers.length === 0 ? (
              <EmptyState
                title={t("models.noSyncedProvidersYet")}
                description={t("models.useCheckProviderOrSync")}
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
                              tone={
                                failed ? BadgeTone.Danger : BadgeTone.Success
                              }
                              dot
                            >
                              {failed
                                ? t("models.lastSyncFailed")
                                : t("models.synced")}
                            </Badge>
                          ) : (
                            <Badge>{t("models.pending")}</Badge>
                          )}
                        </div>
                        <span className="caption">
                          {typeof entry === "string"
                            ? entry
                            : record
                              ? t("models.lastSuccessLastAttempt", {
                                  lastSuccess: formatDateTime(
                                    record.LastSuccess,
                                  ),
                                  lastAttempt: formatDateTime(
                                    record.LastAttempt,
                                  ),
                                })
                              : syncPending.has(provider)
                                ? t("models.loadingStatus")
                                : null}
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
                          {t("models.syncNow")}
                        </button>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </article>
        )}
      </SubTabs>
    </>
  );
}

/* ==========================================================================
   Aliases Page (Redesigned)
   ========================================================================== */

/**
 * The routes of an alias in the order the gateway tries them: by `Priority`,
 * then `KeyPriority`, then listed order. A weight makes the order random for
 * each request, so an alias with a weight keeps its listed order.
 */
function attemptOrder(routes: Values[]): Values[] {
  if (routes.some((route) => Number(route.Weight) > 0)) return routes;
  return [...routes].sort(
    (a, b) =>
      Number(a.Priority ?? 0) - Number(b.Priority ?? 0) ||
      Number(a.KeyPriority ?? 0) - Number(b.KeyPriority ?? 0),
  );
}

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
  const [simText, setSimText] = useState(() => t("aliases.sampleInput"));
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
    { id: "aliases", label: t("aliases.aliases", { count: rows.length }) },
    ...(canUse
      ? [
          {
            id: "simulator" as const,
            label: t("aliases.simulatorAndCostEstimator"),
          },
        ]
      : []),
  ]);

  async function runSimulator(method: "simulate" | "estimate") {
    if (!simKey.trim() || !simModel.trim() || !simText.trim()) {
      setSimError(t("aliases.enterAVirtualKeyId"));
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
            {t("aliases.aliasesValue")}
          </h1>
          <p id="description">{t("aliases.mapClientModelNamesTo")}</p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "alias.set" })}
            >
              {t("common.bindAlias")}
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label={t("aliases.aliasesViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "aliases" ? (
          rows.length === 0 ? (
            <EmptyState
              title={t("common.noRecordsYet")}
              description={
                canManage
                  ? t("aliases.selectBindAliasAboveTo")
                  : t("aliases.refreshAfterAWorkspaceAdministrator")
              }
            />
          ) : (
            <>
              <div className="toolbar-strip">
                <SearchInput
                  id="filter-aliases"
                  label={t("aliases.filterAliases")}
                  placeholder={t("aliases.filterAliasesPlaceholder")}
                  value={filter}
                  onChange={setFilter}
                />
                <Badge>{plural("aliases.aliasesCount", matches.length)}</Badge>
              </div>

              <div className="section-stack">
                {matches.map((row) => {
                  const name = String(row.Name ?? "");
                  const routes = asArray<Values>(row.Routes);
                  const strategy = row.Strategy
                    ? String(row.Strategy)
                    : t("aliases.priorityFailover");
                  const localOnly = Boolean(row.LocalOnly);

                  return (
                    <article className="entity-card" key={name}>
                      <div className="entity-card-head">
                        <div className="row">
                          <h2 className="entity-name mono">{name}</h2>
                          {localOnly ? (
                            <Badge tone={BadgeTone.Success}>
                              {t("aliases.localOnly")}
                            </Badge>
                          ) : (
                            <Badge tone={BadgeTone.Accent}>{strategy}</Badge>
                          )}
                          <Badge>
                            {plural("aliases.routesCount", routes.length)}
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
                                {t("aliases.simulate")}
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
                                {t("aliases.estimate")}
                              </button>
                            </>
                          )}
                          {canManage && (
                            <button
                              type="button"
                              className="small"
                              onClick={() => openEditAlias(row)}
                            >
                              {t("common.edit")}
                            </button>
                          )}
                          <button
                            type="button"
                            className="small"
                            aria-label={t("aliases.inspect", { name })}
                            onClick={() => open({ row, page: "Aliases" })}
                          >
                            {t("common.inspect")}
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
                              {t("aliases.delete")}
                            </button>
                          )}
                        </div>
                      </div>

                      <div
                        className="route-chain"
                        role="list"
                        aria-label={t("aliases.routesFor", { name })}
                      >
                        {attemptOrder(routes).map((route, idx) => {
                          const weight =
                            typeof route.Weight === "number" && route.Weight > 0
                              ? t("aliases.weight", { weight: route.Weight })
                              : idx === 0
                                ? t("common.n1Primary")
                                : t("aliases.fallback", { number: idx + 1 });
                          const meta = [
                            route.Pool
                              ? t("aliases.accountPool")
                              : route.Key
                                ? t("aliases.key", { key: String(route.Key) })
                                : t("aliases.noUpstreamKey"),
                            route.Context
                              ? t("aliases.ctx", {
                                  context: formatCompactTokens(route.Context),
                                })
                              : null,
                            route.Free
                              ? t("aliases.free")
                              : route.InputUSD || route.OutputUSD
                                ? t("aliases.per1m", {
                                    inputUSD: formatPerMillionUSD(
                                      route.InputUSD,
                                    ),
                                    outputUSD: formatPerMillionUSD(
                                      route.OutputUSD,
                                    ),
                                  })
                                : null,
                          ].filter(Boolean);

                          return (
                            <div
                              className="route-step-wrap"
                              key={idx}
                              role="listitem"
                            >
                              {idx > 0 && (
                                <span
                                  className="route-arrow"
                                  aria-hidden="true"
                                >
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
                                    {String(route.Provider || route.Pool || "")}{" "}
                                    / {String(route.Model ?? "")}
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
              <h2>{t("aliases.simulateRoutingAndEstimateCost")}</h2>
              <p className="card-subtitle">
                {t("aliases.inspectRouteSelectionAndEstimated")}
              </p>
              <div className="section-stack mt-md">
                <label>
                  <span>{t("aliases.virtualKeyId")}</span>
                  <input
                    spellCheck={false}
                    placeholder="vk_019b…"
                    value={simKey}
                    onChange={(e) => setSimKey(e.target.value)}
                  />
                </label>
                <label>
                  <span>{t("aliases.modelAlias")}</span>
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
                  <span>{t("common.input")}</span>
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
                    {simBusy
                      ? t("aliases.running")
                      : t("aliases.simulateRouting")}
                  </button>
                  <button
                    type="button"
                    className="secondary"
                    disabled={simBusy}
                    onClick={() => void runSimulator("estimate")}
                  >
                    {t("common.estimateCost")}
                  </button>
                </div>
              </div>
            </article>

            <article className="surface-card">
              <div className="card-header">
                <h2>{t("aliases.decisionPreview")}</h2>
                {simResult?.id && (
                  <Badge mono>
                    {t("aliases.requestId", { id: simResult.id })}
                  </Badge>
                )}
              </div>
              {simResult ? (
                <ResultContent
                  method={simResult.method}
                  data={simResult.data}
                  oneTime={false}
                />
              ) : (
                <EmptyState
                  title={t("aliases.readyToSimulate")}
                  description={t("aliases.chooseAVirtualKeyAnd")}
                />
              )}
              {simResult && <RawJsonDetails value={simResult.data} />}
            </article>
          </div>
        )}
      </SubTabs>
    </>
  );
}
