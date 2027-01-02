// SPDX-License-Identifier: Apache-2.0
import {
  useEffect,
  useEffectEvent,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDecimal,
  formatDuration,
  formatNumber,
  formatRelativeTime,
  healthLabel,
  isZeroTime,
  statusTone,
} from "../format";
import {
  canOperate,
  execute,
  friendly,
  getHost,
  type Values,
} from "../operations";
import { plural, t } from "../i18n";
import {
  Badge,
  EmptyState,
  FilterPills,
  KpiCard,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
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

type PresetSearchResult = { presets: ProviderPreset[] } | { error: unknown };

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
  const [presetResult, setPresetResult] = useState<PresetSearchResult | null>(
    null,
  );
  const [presetBusy, setPresetBusy] = useState(false);

  const rows = asArray<Values>(data);
  // A heading and accessible name collapse each whitespace run and use Unicode
  // NFC, so names that match there look identical. A colliding provider shows
  // its exact spacing as ␣ characters to keep the cards distinguishable.
  const nameCounts = new Map<string, number>();
  for (const row of rows) {
    const key = String(row.Name ?? "")
      .normalize("NFC")
      .replace(/\s+/g, " ")
      .trim();
    nameCounts.set(key, (nameCounts.get(key) ?? 0) + 1);
  }
  const canManageKeys = canOperate("provider.set", permissions);
  const hosted = Boolean(getHost()?.organizationId);
  const presets =
    presetResult && "presets" in presetResult ? presetResult.presets : null;
  const presetStatus = presetBusy
    ? t("providers.searching")
    : presets?.length === 0
      ? t("providers.noMatchingProviderPresetsFound")
      : "";

  async function searchPresets(query: string) {
    // A new search must not expose the earlier query's matches or setup actions.
    setPresetResult(null);
    setPresetBusy(true);
    try {
      const res = await execute(
        session,
        "catalog.search",
        query.trim() ? { Query: query.trim() } : {},
      );
      setPresetResult({ presets: asArray<ProviderPreset>(res.data) });
    } catch (error) {
      setPresetResult({ error });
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

  // Open the catalog lazily, reload it on each visit and when Refresh reloads
  // the page data while it is visible, and keep the query visible in the
  // search field. A reload requested during a search runs after it settles.
  const lastView = useRef<{ tab: string; data: unknown } | null>(null);
  const reloadPending = useRef(false);
  const searchVisiblePresets = useEffectEvent(() => {
    if (tab !== "presets") return;
    if (presetBusy) {
      reloadPending.current = true;
      return;
    }
    reloadPending.current = false;
    void searchPresets(presetQuery);
  });

  useEffect(() => {
    const previous = lastView.current;
    lastView.current = { tab, data };
    if (previous?.tab === tab && previous.data === data) return;
    searchVisiblePresets();
  }, [tab, data]);

  useEffect(() => {
    if (presetBusy || !reloadPending.current) return;
    searchVisiblePresets();
  }, [presetBusy]);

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
      const entry = asRecord(health);
      const hasObservations =
        (typeof entry.Attempts === "number" && entry.Attempts > 0) ||
        !isZeroTime(entry.LastObserved) ||
        typeof entry.SuccessRate === "number";
      if (!hasObservations) continue;
      observedModels++;
      const status = String(entry.Status ?? "").toLowerCase();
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
                    const collides =
                      (nameCounts.get(
                        name.normalize("NFC").replace(/\s+/g, " ").trim(),
                      ) ?? 0) > 1;
                    const exactName = collides
                      ? `${name} (${name.replace(/\s/gu, "␣")})`
                      : name;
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
                              <h2
                                className="entity-name exact-spaces"
                                aria-label={collides ? exactName : undefined}
                              >
                                {name}
                              </h2>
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
                              aria-label={t("providers.inspect", {
                                name: exactName,
                              })}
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
                                    provider: row,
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
                if (presetBusy) return;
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
              <button
                type="submit"
                className="small"
                aria-disabled={presetBusy}
              >
                {t("providers.findPresets")}
              </button>
            </form>
            <p className="caption" role="status">
              {presetStatus}
            </p>
            {!presetBusy && presetResult && "error" in presetResult && (
              <p className="notice" role="alert">
                {friendly(presetResult.error)}
              </p>
            )}
            {presets && presets.length > 0 ? (
              <div className="inset-list">
                {presets.map((preset) => {
                  const { ID, Name, BaseURL, RequiresKey, Operations } = preset;
                  const { Auth, SessionHeader, ForwardUserAgent } = preset;
                  const localHostedEndpoint =
                    hosted && isLoopbackEndpoint(BaseURL);
                  const configured =
                    BaseURL &&
                    Operations?.length &&
                    typeof RequiresKey === "boolean";
                  const ready = configured && !localHostedEndpoint;
                  const initial: Record<string, string> = { Name: ID };
                  if (configured) {
                    if (!localHostedEndpoint) initial.BaseURL = BaseURL;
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
                          {localHostedEndpoint
                            ? t("providers.hostedLoopbackUnavailable")
                            : ready
                              ? BaseURL
                              : t("providers.manualConfigurationRequired")}
                        </span>
                      </div>
                      {canManageKeys && (
                        <button
                          type="button"
                          className="small"
                          aria-label={
                            ready
                              ? t("providers.usePresetFor", { name: Name })
                              : t("providers.setUpManuallyFor", {
                                  name: Name,
                                })
                          }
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
            ) : null}
          </article>
        )}
      </SubTabs>
    </>
  );
}

function isLoopbackEndpoint(value: string | undefined) {
  if (!value) return false;
  try {
    const hostname = new URL(value).hostname.toLowerCase();
    return (
      hostname === "localhost" ||
      hostname.endsWith(".localhost") ||
      hostname === "[::1]" ||
      /^127(?:\.\d{1,3}){3}$/.test(hostname)
    );
  } catch {
    return false;
  }
}
