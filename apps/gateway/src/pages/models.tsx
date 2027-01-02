// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import type { DialogView } from "../dialog";
import {
  asArray,
  asRecord,
  BadgeTone,
  dateTimeInputValue,
  formatDateShortWithYear,
  formatDateTime,
  formatNumber,
  formatPerMillionUSD,
  isZeroTime,
} from "../format";
import { canOperate, execute, friendly, type Values } from "../operations";
import { plural, t } from "../i18n";
import { useRefreshAt } from "../refresh-at";
import {
  Badge,
  EmptyState,
  FilterPills,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import { PriceReviewCard } from "./price-review";
import type { PageContext } from "./types";
import { ALL_PROVIDERS } from "./provider-filter";

enum SyncStatusKind {
  Pending = "models.pending",
  LookupFailed = "models.statusCheckFailed",
  NeverSynced = "models.neverSynced",
  Synced = "models.synced",
  SyncFailed = "models.lastSyncFailed",
}

const MODEL_COMPARISON_LIMIT = 32;

type SyncStatus =
  | { kind: SyncStatusKind.Pending }
  | { kind: SyncStatusKind.LookupFailed; error: unknown }
  | {
      kind:
        | SyncStatusKind.NeverSynced
        | SyncStatusKind.Synced
        | SyncStatusKind.SyncFailed;
      lastSuccess: unknown;
      lastAttempt: unknown;
    };

function retirementTime(value: unknown) {
  return isZeroTime(value) ? Number.NaN : new Date(String(value)).getTime();
}

function recordedSyncStatus(data: unknown): SyncStatus {
  const { Failed, LastSuccess, LastAttempt } = asRecord(data);
  const hasSuccess =
    typeof LastSuccess === "string" &&
    !isZeroTime(LastSuccess) &&
    Number.isFinite(Date.parse(LastSuccess));
  return {
    kind:
      Failed === true
        ? SyncStatusKind.SyncFailed
        : hasSuccess
          ? SyncStatusKind.Synced
          : SyncStatusKind.NeverSynced,
    lastSuccess: LastSuccess,
    lastAttempt: LastAttempt,
  };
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
  // Aborts a pending `model.compare` when the operator leaves Models or opens
  // another dialog, so that its reply cannot replace the newer dialog or its
  // input.
  const compareAbort = useRef<AbortController | null>(null);
  useEffect(
    () => () => {
      const controller = compareAbort.current;
      compareAbort.current = null;
      controller?.abort();
    },
    [],
  );

  // Retirements state
  const [days, setDays] = useState("30");
  const [retirements, setRetirements] = useState<Values[] | null>(null);
  const [retireBusy, setRetireBusy] = useState(false);
  const [retireError, setRetireError] = useState("");
  // Numbers each `model.retirements` request. Only the latest one may change the
  // state above, so that a reply for an earlier window cannot replace it.
  const retireRequest = useRef(0);

  const [syncStatuses, setSyncStatuses] = useState<
    ReadonlyMap<string, SyncStatus>
  >(() => new Map());
  const currentSyncStatuses = useRef(syncStatuses);

  const rows = asArray<Values>(data);
  const providers = Array.from(
    new Set(rows.map((r) => String(r.Provider ?? "")).filter(Boolean)),
  ).sort();
  const currentProviders = useRef(providers);
  currentProviders.current = providers;
  const syncBusy = providers.some(
    (provider) => syncStatuses.get(provider)?.kind === SyncStatusKind.Pending,
  );

  // The catalog and `model.retirements` also return retirements that already
  // happened, so count and list only the later ones. Render again when the
  // earliest listed retirement passes, so the row, tab badge and catalog
  // warning expire while the view stays open.
  const now = useRefreshAt([
    ...rows.map((r) => retirementTime(r.RetiresAt)),
    ...(retirements ?? []).map((item) => retirementTime(item.RetiresAt)),
  ]);
  const soonThreshold = now + 30 * 86_400_000;
  const retiringSoon = rows.filter((r) => {
    const t = retirementTime(r.RetiresAt);
    return t > now && t <= soonThreshold;
  });
  // The tab badge belongs to the selected provider and retirement window, so
  // it agrees with the list that the retirements tab requests.
  const retirementWindowEnd = now + Number(days) * 86_400_000;
  const scopedRetirements = rows.filter((r) => {
    if (
      providerFilter !== ALL_PROVIDERS &&
      String(r.Provider ?? "") !== providerFilter
    )
      return false;
    const t = retirementTime(r.RetiresAt);
    return t > now && t <= retirementWindowEnd;
  });
  const upcomingRetirements = retirements?.filter(
    (item) => retirementTime(item.RetiresAt) > now,
  );

  function keyOf(row: Values) {
    return `${String(row.Provider ?? "")}\0${String(row.ID ?? "")}`;
  }

  // A catalog refresh can remove a model that is selected. Drop it from the
  // selection, also while a filter hides it, so a comparison never names a
  // model that the catalog no longer lists. The state is reset while rendering,
  // like the provider filter below, so that no render shows the removed model.
  const listed = new Set(rows.map(keyOf));
  const retained = selected.filter((key) => listed.has(key));
  if (retained.length !== selected.length) updateSelection(retained);

  // A comparison failure belongs to its selection, so dismissing the entire
  // selection removes its feedback.
  function updateSelection(next: string[]) {
    setSelected(next);
    if (next.length === 0) setCompareError("");
  }

  function toggleSelect(key: string) {
    updateSelection(
      selected.includes(key)
        ? selected.filter((item) => item !== key)
        : [...selected, key],
    );
  }

  function clearSelection(button: HTMLButtonElement) {
    // Clearing removes the focused Clear button and the toolbar around it.
    // Keep focus on the catalog's first filter control instead of the body.
    const restoreFocus = document.activeElement === button;
    updateSelection([]);
    if (restoreFocus) document.getElementById("filter-models")?.focus();
  }

  // A pending comparison must not replace a dialog that opened after it began.
  function show(view: DialogView) {
    const controller = compareAbort.current;
    if (controller) {
      compareAbort.current = null;
      controller.abort();
      setComparing(false);
    }
    open(view);
  }

  async function runCompare() {
    if (
      compareAbort.current ||
      selected.length < 2 ||
      selected.length > MODEL_COMPARISON_LIMIT
    )
      return;
    const controller = new AbortController();
    compareAbort.current = controller;
    setComparing(true);
    setCompareError("");
    try {
      const pairs = selected.map((k) => {
        const [Provider, ID] = k.split("\0");
        return { Provider, ID };
      });
      const result = await execute(
        session,
        "model.compare",
        { Models: pairs },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      compareAbort.current = null;
      setComparing(false);
      open({ method: "model.compare", result });
    } catch (error) {
      if (!controller.signal.aborted) setCompareError(friendly(error));
    } finally {
      if (compareAbort.current === controller) {
        compareAbort.current = null;
        setComparing(false);
      }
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

  function updateSyncStatuses(next: ReadonlyMap<string, SyncStatus>) {
    currentSyncStatuses.current = next;
    setSyncStatuses(next);
  }

  function loadSyncStatus(targets = providers) {
    const pending = { kind: SyncStatusKind.Pending } as const;
    const next = new Map(currentSyncStatuses.current);
    for (const provider of targets) next.set(provider, pending);
    updateSyncStatuses(next);
    async function loadProvider(Provider: string) {
      let status: SyncStatus;
      try {
        const result = await execute(session, "model.status", { Provider });
        status = recordedSyncStatus(result.data);
      } catch (error) {
        status = { kind: SyncStatusKind.LookupFailed, error };
      }
      const current = currentSyncStatuses.current;
      if (current.get(Provider) !== pending) return;
      updateSyncStatuses(new Map(current).set(Provider, status));
    }
    for (const provider of targets) void loadProvider(provider);
  }

  function refreshProviderStatus(params: Values) {
    const provider = String(params.Provider ?? "");
    if (!provider || !currentProviders.current.includes(provider)) return;
    loadSyncStatus([provider]);
  }

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "catalog", label: t("models.catalog", { count: rows.length }) },
    {
      id: "retirements",
      label: t("models.upcomingRetirements"),
      badge:
        scopedRetirements.length > 0 ? scopedRetirements.length : undefined,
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
    const visible = new Set(providers);
    const current = currentSyncStatuses.current;
    const next = new Map(
      [...current].filter(([provider]) => visible.has(provider)),
    );
    if (next.size !== current.size) updateSyncStatuses(next);
    if (tab !== "sync") return;
    const missing = providers.filter((provider) => !next.has(provider));
    if (missing.length > 0) loadSyncStatus(missing);
  }, [tab, providerSet]);

  if (providerFilter !== ALL_PROVIDERS && !providers.includes(providerFilter))
    setProviderFilter(ALL_PROVIDERS);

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
    const hidden = selected.filter((key) => !visible.includes(key));
    updateSelection(checked ? [...hidden, ...visible] : hidden);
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
              onClick={() =>
                show({
                  action: "model.sync",
                  onSuccess: refreshProviderStatus,
                })
              }
            >
              {t("models.syncModels")}
            </button>
          )}
          {canOperate("model.set", permissions) && (
            <button
              type="button"
              className="primary"
              onClick={() => show({ action: "model.set" })}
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
                        {/* Keep keyboard focus on the control that opened the
                            comparison while the request runs, so closing the
                            result can return focus to it. */}
                        <button
                          type="button"
                          className="primary small"
                          disabled={
                            selected.length < 2 ||
                            selected.length > MODEL_COMPARISON_LIMIT
                          }
                          aria-disabled={comparing}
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
                          onClick={(event) =>
                            clearSelection(event.currentTarget)
                          }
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
                {selected.length > MODEL_COMPARISON_LIMIT ? (
                  <p className="caption" role="status">
                    {t("models.compareLimit")}
                  </p>
                ) : null}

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
                        const orderedFeatures = query
                          ? [
                              ...features.filter((f) =>
                                f.toLowerCase().includes(query),
                              ),
                              ...features.filter(
                                (f) => !f.toLowerCase().includes(query),
                              ),
                            ]
                          : features;
                        const visibleFeatures = orderedFeatures.slice(0, 4);
                        const hiddenFeatureCount =
                          features.length - visibleFeatures.length;
                        const stale = Boolean(row.Stale);
                        const retires = !isZeroTime(row.RetiresAt);
                        const context = Number(row.Context);
                        const hasKnownContext =
                          Number.isFinite(context) && context > 0;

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
                                    {visibleFeatures.map((f) => (
                                      <Badge key={f}>{f}</Badge>
                                    ))}
                                    {hiddenFeatureCount > 0 && (
                                      <Badge>+{hiddenFeatureCount}</Badge>
                                    )}
                                    {retires && (
                                      <Badge tone={BadgeTone.Warning}>
                                        {t("models.retires", {
                                          retiresAt: formatDateShortWithYear(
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
                              {hasKnownContext
                                ? formatNumber(context)
                                : t("overview.unknown")}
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
                                      show({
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
                                          "Context?": hasKnownContext
                                            ? String(context)
                                            : "",
                                          "Features?": features.join(", "),
                                          "RetiresAt?": dateTimeInputValue(
                                            row.RetiresAt,
                                          ),
                                          "Replacement?": String(
                                            row.Replacement ?? "",
                                          ),
                                        },
                                        ...(retires
                                          ? {
                                              initialInstants: {
                                                "RetiresAt?": String(
                                                  row.RetiresAt,
                                                ),
                                              },
                                            }
                                          : {}),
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
                                  onClick={() => show({ row, page: "Models" })}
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
                  onClick={() =>
                    show({
                      action: "model.retirements",
                      initial: {
                        Days: days,
                        ...(providerFilter !== ALL_PROVIDERS
                          ? { "Provider?": providerFilter }
                          : {}),
                      },
                    })
                  }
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
                {upcomingRetirements.map((model, idx) => {
                  const aliases = asArray<string>(model.Aliases);
                  const recentKeys = asArray<string>(model.RecentKeys);
                  const potentialKeys = asArray<string>(model.PotentialKeys);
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
                              retiresAt: formatDateShortWithYear(
                                model.RetiresAt,
                              ),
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
                            recentKeys.length > 0 &&
                              t("routing.recentKeys", {
                                keys: recentKeys.join(", "),
                              }),
                            potentialKeys.length > 0 &&
                              t("routing.potentialKeys", {
                                keys: potentialKeys.join(", "),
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
                  onClick={() =>
                    show({
                      action: "model.status",
                      onSuccess: refreshProviderStatus,
                    })
                  }
                >
                  {t("models.checkProvider")}
                </button>
                {providers.length > 0 && (
                  <button
                    type="button"
                    className="small"
                    disabled={syncBusy}
                    onClick={() => loadSyncStatus()}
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
                description={
                  canOperate("model.sync", permissions)
                    ? t("models.useCheckProviderOrSync")
                    : t("models.useCheckProviderWhenCannotSync")
                }
              />
            ) : (
              <div className="inset-list">
                {providers.map((provider) => {
                  const entry = syncStatuses.get(provider);
                  const kind = entry?.kind ?? SyncStatusKind.Pending;
                  const tone =
                    kind === SyncStatusKind.Synced
                      ? BadgeTone.Success
                      : kind === SyncStatusKind.SyncFailed ||
                          kind === SyncStatusKind.LookupFailed
                        ? BadgeTone.Danger
                        : undefined;
                  return (
                    <div className="inset-row" key={provider}>
                      <div className="cell-stack">
                        <div className="row">
                          <span className="cell-strong">{provider}</span>
                          <Badge tone={tone} dot={tone !== undefined}>
                            {t(kind)}
                          </Badge>
                        </div>
                        <span
                          className="caption"
                          role={
                            entry?.kind === SyncStatusKind.LookupFailed
                              ? "alert"
                              : undefined
                          }
                        >
                          {entry?.kind === SyncStatusKind.LookupFailed
                            ? friendly(entry.error)
                            : entry?.kind === SyncStatusKind.Pending
                              ? t("models.loadingStatus")
                              : entry
                                ? t("models.lastSuccessLastAttempt", {
                                    lastSuccess: formatDateTime(
                                      entry.lastSuccess,
                                    ),
                                    lastAttempt: formatDateTime(
                                      entry.lastAttempt,
                                    ),
                                  })
                                : null}
                        </span>
                      </div>
                      {canOperate("model.sync", permissions) && (
                        <button
                          type="button"
                          className="small"
                          aria-label={t("models.syncNowFor", { provider })}
                          onClick={() =>
                            show({
                              action: "model.sync",
                              initial: { Provider: provider },
                              onSuccess: refreshProviderStatus,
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
