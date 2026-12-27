// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState, type SubmitEvent } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDateTime,
  formatDecimal,
  formatDuration,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  healthLabel,
  isZeroTime,
  redactValue,
  statusTone,
} from "../format";
import { type MessageKey, plural, t } from "../i18n";
import {
  canOperate,
  execute,
  friendly,
  pageDefinition,
  supports,
  type Values,
} from "../operations";
import {
  ResultContent,
  RunPhase,
  runState,
  RunTree,
  type RunRecord,
  type RunTrace,
} from "../result";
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
import type { PageContext } from "./types";

// Ties one detail panel to the latest selection: only the newest fetch may
// change its detail, busy or error state. A page refresh replaces `data` and
// fetches the selected item again, keeping the shown detail until the reply.
function useSelectedDetail<T>(
  data: unknown,
  initialId: string,
  fetchItem: (id: string) => Promise<T>,
) {
  const [selectedId, setSelectedId] = useState(initialId);
  const [detail, setDetail] = useState<T | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestedId = useRef("");
  const sequence = useRef(0);
  const shownData = useRef(data);

  async function fetchDetail(id: string) {
    const current = ++sequence.current;
    try {
      const next = await fetchItem(id);
      if (current !== sequence.current) return;
      setDetail(next);
      setError("");
    } catch (err) {
      if (current !== sequence.current) return;
      setDetail(null);
      setError(friendly(err));
    }
    setBusy(false);
  }

  function load(id: string) {
    setSelectedId(id);
    requestedId.current = id;
    setDetail(null);
    setError("");
    setBusy(Boolean(id));
    if (id) void fetchDetail(id);
    else sequence.current++;
  }

  useEffect(() => {
    if (shownData.current === data) return;
    shownData.current = data;
    if (requestedId.current) void fetchDetail(requestedId.current);
  }, [data]);

  return { selectedId, setSelectedId, detail, busy, error, load };
}

/* ==========================================================================
   Usage Page (Completely Redesigned)
   ========================================================================== */

// Group by choices and the usage record field that each one groups on.
const usageDimensions = {
  model: "Model",
  provider: "Provider",
  alias: "Alias",
  key: "Key",
  account: "Account",
  customer: "Customer",
  run: "Run",
} as const;

type UsageDimension = keyof typeof usageDimensions;

const dimensionLabels = {
  model: "usage.dimensionModel",
  provider: "usage.dimensionProvider",
  alias: "usage.dimensionAlias",
  key: "usage.dimensionKey",
  account: "usage.dimensionAccount",
  customer: "usage.dimensionCustomer",
  run: "usage.dimensionRun",
} as const satisfies Record<UsageDimension, MessageKey>;

const dimensionTitles = {
  model: "usage.spendByModel",
  provider: "usage.spendByProvider",
  alias: "usage.spendByAlias",
  key: "usage.spendByKey",
  account: "usage.spendByAccount",
  customer: "usage.spendByCustomer",
  run: "usage.spendByRun",
} as const satisfies Record<UsageDimension, MessageKey>;

const dimensionCounts = {
  model: "usage.acrossModel",
  provider: "usage.acrossProvider",
  alias: "usage.acrossAlias",
  key: "usage.acrossKey",
  account: "usage.acrossAccount",
  customer: "usage.acrossCustomer",
  run: "usage.acrossRun",
} as const satisfies Record<UsageDimension, string>;

// The usage record bases (metering.Basis) that the Requests caption counts.
// The ledger holds a request with an unknown basis until it is reconciled.
enum UsageBasis {
  Unknown = "unknown",
  Estimated = "estimated",
}

function recordCost(r: Values) {
  return typeof r.MicroUSD === "number" ? r.MicroUSD : 0;
}

// A record nests its counts under Usage. Input and Output already include the
// Cached and Reasoning subsets, so their sum matches usage.get.
function recordTokens(r: Values) {
  const usage = asRecord(r.Usage);
  return (
    (typeof usage.Input === "number" ? usage.Input : 0) +
    (typeof usage.Output === "number" ? usage.Output : 0)
  );
}

export function UsagePage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [provider, setProvider] = useState("");
  const [groupBy, setGroupBy] = useState<UsageDimension>("model");
  // The result of the last Apply. Its groups are keyed by the dimension of that
  // request, so they describe no other Group by selection.
  const [report, setReport] = useState<{
    groupBy: UsageDimension;
    totals: Values;
    records: Values[];
  } | null>(null);
  const [records, setRecords] = useState<Values[]>(() => asArray<Values>(data));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // Billing reconciliation state
  const [stmtAccount, setStmtAccount] = useState("");
  const [stmtProvider, setStmtProvider] = useState("");
  const [stmtFrom, setStmtFrom] = useState("");
  const [stmtTo, setStmtTo] = useState("");
  const [stmtResult, setStmtResult] = useState<Values | null>(null);
  const [stmtBusy, setStmtBusy] = useState(false);
  const [stmtError, setStmtError] = useState("");

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "breakdown", label: t("usage.breakdown") },
    {
      id: "records",
      label: t("usage.usageRecords", { count: records.length }),
    },
    ...(supports("billing.get")
      ? [{ id: "billing" as const, label: t("usage.billingReconciliation") }]
      : []),
  ]);

  // A page refresh loads all records. After Apply, keep the records that it
  // returned, so that the filters stay in effect, and take only the reloaded
  // version of each of them, for example after Settle.
  useEffect(() => {
    const loaded = asArray<Values>(data);
    if (!report) {
      setRecords(loaded);
      return;
    }
    const latest = new Map(loaded.map((r) => [r.ID, r]));
    setRecords((shown) => shown.map((r) => latest.get(r.ID) ?? r));
  }, [data]);

  async function applyFilters(nextGroupBy = groupBy) {
    setBusy(true);
    setError("");
    try {
      const base: Values = {};
      if (from) base.From = new Date(from).toISOString();
      if (to) base.To = new Date(to).toISOString();
      if (provider.trim()) base.Provider = provider.trim();
      const [repRes, listRes] = await Promise.all([
        execute(
          session,
          "usage.get",
          nextGroupBy ? { ...base, GroupBy: nextGroupBy } : base,
        ),
        execute(session, "usage.list", base),
      ]);
      const applied = asArray<Values>(listRes.data);
      setReport({
        groupBy: nextGroupBy,
        totals: asRecord(repRes.data),
        records: applied,
      });
      setRecords(applied);
    } catch (err) {
      setError(friendly(err));
    } finally {
      setBusy(false);
    }
  }

  let totalMicroUsd = 0;
  let totalTokens = 0;
  let unsettledCount = 0;
  for (const r of records) {
    totalMicroUsd += recordCost(r);
    totalTokens += recordTokens(r);
    if (r.Basis === UsageBasis.Unknown || r.Basis === UsageBasis.Estimated) {
      unsettledCount++;
    }
  }

  // Group locally when no report is keyed by the selected dimension. After
  // Apply, use the records that it returned, so that the rows stay in line with
  // the totals of that report.
  const localGroups = new Map<
    string,
    { key: string; requests: number; tokens: number; microUsd: number }
  >();
  for (const r of report?.records ?? records) {
    const dimKey = String(r[usageDimensions[groupBy]] || "unknown");
    const cur = localGroups.get(dimKey) ?? {
      key: dimKey,
      requests: 0,
      tokens: 0,
      microUsd: 0,
    };
    cur.requests += 1;
    cur.tokens += recordTokens(r);
    cur.microUsd += recordCost(r);
    localGroups.set(dimKey, cur);
  }

  const serverGroups =
    report?.groupBy === groupBy
      ? Object.entries(
          asRecord(report.totals.Groups ?? report.totals.Breakdown),
        ).map(([k, v]) => {
          const item = asRecord(v);
          return {
            key: k,
            requests: typeof item.Requests === "number" ? item.Requests : 0,
            tokens: typeof item.Tokens === "number" ? item.Tokens : 0,
            microUsd: typeof item.MicroUSD === "number" ? item.MicroUSD : 0,
          };
        })
      : [];

  const breakdownRows = (
    serverGroups.length > 0 ? serverGroups : Array.from(localGroups.values())
  ).sort((a, b) => b.microUsd - a.microUsd || b.requests - a.requests);

  const totals = report?.totals;
  const summarySpend =
    typeof totals?.MicroUSD === "number" ? totals.MicroUSD : totalMicroUsd;
  const summaryTokens =
    typeof totals?.Tokens === "number" ? totals.Tokens : totalTokens;
  const summaryRequests =
    typeof totals?.Requests === "number" ? totals.Requests : records.length;

  async function compareStatement(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!stmtAccount.trim() || !stmtFrom || !stmtTo) {
      setStmtError(t("usage.provideAccountFromAndUntil"));
      return;
    }
    setStmtBusy(true);
    setStmtError("");
    try {
      const input: Values = {
        Account: stmtAccount.trim(),
        From: new Date(stmtFrom).toISOString(),
        To: new Date(stmtTo).toISOString(),
        Currency: "USD",
      };
      if (stmtProvider.trim()) input.Provider = stmtProvider.trim();
      const res = await execute(session, "billing.get", input);
      setStmtResult(asRecord(res.data));
    } catch (err) {
      setStmtError(friendly(err));
    } finally {
      setStmtBusy(false);
    }
  }

  const canReconcile = canOperate("usage.reconcile", permissions);
  const canSetBilling = canOperate("billing.set", permissions);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("usage.usage")}
          </h1>
          <p id="description">
            {t(
              supports("billing.get")
                ? "usage.description"
                : "usage.descriptionWithoutBilling",
            )}
          </p>
        </div>
        {canReconcile && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "usage.reconcile" })}
            >
              {t("usage.settleARequest")}
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label={t("usage.usageViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab !== "billing" && (
          <article className="filter-bar">
            <label className="compact-field">
              <span>{t("usage.from")}</span>
              <input
                type="datetime-local"
                value={from}
                onChange={(e) => setFrom(e.target.value)}
              />
            </label>
            <label className="compact-field">
              <span>{t("usage.until")}</span>
              <input
                type="datetime-local"
                value={to}
                onChange={(e) => setTo(e.target.value)}
              />
            </label>
            <label className="compact-field">
              <span>{t("common.provider")}</span>
              <input
                placeholder={t("common.allProviders")}
                spellCheck={false}
                value={provider}
                onChange={(e) => setProvider(e.target.value)}
              />
            </label>
            {tab === "breakdown" && (
              <label className="compact-field">
                <span>{t("usage.groupBy")}</span>
                <select
                  value={groupBy}
                  onChange={(e) => setGroupBy(e.target.value as UsageDimension)}
                >
                  {Object.entries(dimensionLabels).map(([value, label]) => (
                    <option key={value} value={value}>
                      {t(label)}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <div className="filter-bar-actions">
              <button
                type="button"
                className="small"
                disabled={busy}
                onClick={() => void applyFilters()}
              >
                {busy ? t("usage.loading") : t("usage.apply")}
              </button>
              <button
                type="button"
                className="ghost small"
                onClick={() => open({ action: "usage.get" })}
              >
                {t("usage.advanced")}
              </button>
            </div>
          </article>
        )}

        {error && (
          <p className="notice" role="alert">
            {error}
          </p>
        )}

        {tab === "breakdown" && (
          <>
            <div className="kpi-grid">
              <KpiCard
                label={t("usage.totalSpend")}
                value={formatMicroUSD(summarySpend)}
                caption={t("usage.usdSettledAndEstimated")}
                icon="M12 3v18M16.5 7.5c0-1.7-2-3-4.5-3s-4.5 1.3-4.5 3 2 3 4.5 3 4.5 1.3 4.5 3-2 3-4.5 3-4.5-1.3-4.5-3"
              />
              <KpiCard
                label={t("usage.totalTokens")}
                value={formatNumber(summaryTokens)}
                caption={plural(dimensionCounts[groupBy], breakdownRows.length)}
                icon="M12 3 3 7.5 12 12l9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5"
              />
              <KpiCard
                label={t("common.requests")}
                value={formatNumber(summaryRequests)}
                caption={
                  unsettledCount > 0
                    ? t("usage.estimatedUnsettled", { unsettledCount })
                    : t("usage.allSettled")
                }
                icon="M2 12h4l3-7 4 14 3-7h6"
              />
            </div>

            {breakdownRows.length === 0 ? (
              <EmptyState
                title={t("usage.noUsageRecordedYet")}
                description={t("usage.usageBreakdownsAppearHereOnce")}
              />
            ) : (
              <article className="table-card">
                <div className="table-toolbar">
                  <h2>{t(dimensionTitles[groupBy])}</h2>
                  <Badge>{plural("usage.groups", breakdownRows.length)}</Badge>
                </div>
                <div
                  className="scroll"
                  tabIndex={0}
                  role="region"
                  aria-label={t("usage.usageBreakdownTable")}
                >
                  <table>
                    <thead>
                      <tr>
                        <th>{t(dimensionLabels[groupBy])}</th>
                        <th className="cell-numeric">{t("common.requests")}</th>
                        <th className="cell-numeric">{t("common.tokens")}</th>
                        <th>{t("usage.share")}</th>
                        <th className="cell-numeric">{t("usage.cost")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {breakdownRows.map((row) => {
                        const pct =
                          summarySpend > 0
                            ? Math.min(100, (row.microUsd / summarySpend) * 100)
                            : 0;
                        return (
                          <tr key={row.key}>
                            <td className="cell-mono cell-strong">{row.key}</td>
                            <td className="cell-numeric">
                              {formatNumber(row.requests)}
                            </td>
                            <td className="cell-numeric">
                              {formatNumber(row.tokens)}
                            </td>
                            <td>
                              <div className="share-cell">
                                <meter
                                  className="share-meter"
                                  min={0}
                                  max={100}
                                  value={pct}
                                  aria-label={t("usage.shareValue", {
                                    key: row.key,
                                    value: formatDecimal(pct, 1),
                                  })}
                                />
                                <span className="caption tabular">
                                  {formatDecimal(pct, 1)}%
                                </span>
                              </div>
                            </td>
                            <td className="cell-numeric cell-strong">
                              {formatMicroUSD(row.microUsd)}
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

        {tab === "records" &&
          (records.length === 0 ? (
            <EmptyState
              title={t("usage.noUsageRecords")}
              description={t("usage.adjustYourFiltersOrRefresh")}
            />
          ) : (
            <article className="table-card">
              <div className="table-toolbar">
                <h2>{t("usage.usageLedger")}</h2>
                <div className="row">
                  <Badge>
                    {plural("usage.matchingRecords", records.length)}
                  </Badge>
                  <button
                    type="button"
                    className="ghost small"
                    onClick={() => open({ action: "usage.list" })}
                  >
                    {t("usage.filterDialog")}
                  </button>
                </div>
              </div>
              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label={t("usage.usageRecordsTable")}
              >
                <table>
                  <thead>
                    <tr>
                      <th>{t("usage.time")}</th>
                      <th>{t("common.provider")}</th>
                      <th>{t("common.account")}</th>
                      <th>{t("common.model")}</th>
                      <th>{t("usage.basis")}</th>
                      <th className="cell-numeric">{t("usage.cost")}</th>
                      <th className="cell-actions">{t("common.actions")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {records.map((row, index) => {
                      const basis = String(row.Basis ?? "—");
                      const reqId = String(row.ID ?? row.RequestID ?? "");
                      return (
                        <tr key={reqId || index}>
                          <td className="tabular">{formatDateTime(row.At)}</td>
                          <td className="cell-strong">
                            {String(row.Provider ?? "—")}
                          </td>
                          <td className="cell-mono">
                            {String(row.Account ?? "—")}
                          </td>
                          <td className="cell-mono">
                            {String(row.Model ?? "—")}
                          </td>
                          <td>
                            <Badge tone={statusTone(basis)}>{basis}</Badge>
                          </td>
                          <td className="cell-numeric cell-strong">
                            {formatMicroUSD(row.MicroUSD)}
                          </td>
                          <td className="cell-actions">
                            <div className="row row-end">
                              {canReconcile && reqId && (
                                <button
                                  type="button"
                                  className="link"
                                  onClick={() =>
                                    open({
                                      action: "usage.reconcile",
                                      initial: { ID: reqId },
                                    })
                                  }
                                >
                                  {t("usage.settle")}
                                </button>
                              )}
                              <button
                                type="button"
                                className="link"
                                onClick={() => open({ row, page: "Usage" })}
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
          ))}

        {tab === "billing" && (
          <div className="split-2">
            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>{t("usage.compareProviderStatement")}</h2>
                  <p className="card-subtitle">
                    {t("usage.reconcileGatewayRecordedTotalsAgainst")}
                  </p>
                </div>
                {canSetBilling && (
                  <button
                    type="button"
                    className="small"
                    onClick={() => open({ action: "billing.set" })}
                  >
                    {t("usage.enterStatement")}
                  </button>
                )}
              </div>
              <form onSubmit={compareStatement}>
                <label>
                  <span>{t("usage.accountAsShownInUsage")}</span>
                  <input
                    required
                    spellCheck={false}
                    placeholder="openai/org-prod"
                    value={stmtAccount}
                    onChange={(e) => setStmtAccount(e.target.value)}
                  />
                </label>
                <label>
                  <span>{t("usage.providerNameOptional")}</span>
                  <input
                    spellCheck={false}
                    placeholder="openai"
                    value={stmtProvider}
                    onChange={(e) => setStmtProvider(e.target.value)}
                  />
                </label>
                <div className="form-grid-2">
                  <label>
                    <span>{t("usage.from")}</span>
                    <input
                      type="datetime-local"
                      required
                      value={stmtFrom}
                      onChange={(e) => setStmtFrom(e.target.value)}
                    />
                  </label>
                  <label>
                    <span>{t("usage.untilExclusive")}</span>
                    <input
                      type="datetime-local"
                      required
                      value={stmtTo}
                      onChange={(e) => setStmtTo(e.target.value)}
                    />
                  </label>
                </div>
                {stmtError && (
                  <p className="notice" role="alert">
                    {stmtError}
                  </p>
                )}
                <div className="row">
                  <button type="submit" className="primary" disabled={stmtBusy}>
                    {stmtBusy
                      ? t("common.comparing")
                      : t("usage.compareStatement")}
                  </button>
                </div>
              </form>
            </article>

            <article className="surface-card">
              <h2>{t("usage.reconciliationSummary")}</h2>
              {stmtResult ? (
                <div className="section-stack mt-md">
                  <div className="stat-tile-grid">
                    <div className="stat-tile">
                      <span className="stat-tile-label">
                        {t("usage.gatewayRecorded")}
                      </span>
                      <strong className="stat-tile-value">
                        {formatMicroUSD(stmtResult.MicroUSD)}
                      </strong>
                    </div>
                    <div className="stat-tile">
                      <span className="stat-tile-label">
                        {t("usage.providerStatement")}
                      </span>
                      <strong className="stat-tile-value">
                        {stmtResult.Statement
                          ? formatMicroUSD(
                              asRecord(stmtResult.Statement).MicroUSD,
                            )
                          : t("usage.notEntered")}
                      </strong>
                    </div>
                    <div className="stat-tile">
                      <span className="stat-tile-label">
                        {t("usage.delta")}
                      </span>
                      <strong className="stat-tile-value">
                        {typeof stmtResult.DeltaMicroUSD === "number"
                          ? formatMicroUSD(stmtResult.DeltaMicroUSD)
                          : "—"}
                      </strong>
                    </div>
                    <div className="stat-tile">
                      <span className="stat-tile-label">
                        {t("common.requests")}
                      </span>
                      <strong className="stat-tile-value">
                        {formatNumber(stmtResult.Requests)}
                      </strong>
                    </div>
                  </div>
                  <RawJsonDetails value={stmtResult} />
                </div>
              ) : (
                <EmptyState
                  title={t("usage.noStatementLoaded")}
                  description={t("usage.selectAnAccountAndTime")}
                />
              )}
            </article>
          </div>
        )}
      </SubTabs>
    </>
  );
}

/* ==========================================================================
   Requests Page (Completely Redesigned + Playground + Shadow)
   ========================================================================== */

export function RequestsPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  initialOptions,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<
    "all" | "failed" | "unsettled" | "cached"
  >("all");
  const {
    selectedId,
    setSelectedId,
    detail: trace,
    busy: traceBusy,
    error: traceError,
    load: loadTrace,
  } = useSelectedDetail<Values>(
    data,
    initialOptions?.requestId ?? "",
    async (id) =>
      asRecord((await execute(session, "request.get", { ID: id })).data),
  );

  // Playground state
  const [pgToken, setPgToken] = useState("");
  const [pgModels, setPgModels] = useState("");
  const [pgText, setPgText] = useState("");
  const [pgConfirm, setPgConfirm] = useState(false);
  const [pgBusy, setPgBusy] = useState(false);
  const [pgError, setPgError] = useState("");
  const [pgResult, setPgResult] = useState<{
    data: unknown;
    id?: string;
  } | null>(null);

  // Shadow comparison state
  const [shadowFrom, setShadowFrom] = useState("");
  const [shadowTo, setShadowTo] = useState("");
  const [shadowBusy, setShadowBusy] = useState(false);
  const [shadowError, setShadowError] = useState("");
  const [shadowResult, setShadowResult] = useState<unknown>(null);

  const rows = asArray<Values>(data);
  const canUse = canOperate("playground", permissions);

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "log", label: t("requests.requestLog") },
    ...(canUse
      ? [{ id: "playground" as const, label: t("requests.playground") }]
      : []),
    { id: "shadow", label: t("requests.shadowComparison") },
  ]);

  useEffect(() => {
    if (initialOptions?.requestId) {
      loadTrace(initialOptions.requestId);
    } else if (!selectedId && rows.length > 0 && tab === "log") {
      const firstId = String(rows[0].ID ?? "");
      if (firstId) setSelectedId(firstId);
    }
  }, [initialOptions?.requestId]);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    const statusStr = String(row.Status ?? "").toLowerCase();
    const isFailed =
      statusStr.startsWith("4") ||
      statusStr.startsWith("5") ||
      statusStr.includes("fail") ||
      statusStr.includes("error");
    if (statusFilter === "failed" && !isFailed) return false;
    if (statusFilter === "unsettled" && !row.Unsettled) return false;
    if (statusFilter === "cached" && !row.Hit) return false;
    if (!query) return true;
    return `${row.ID ?? ""} ${row.Alias ?? ""} ${row.Model ?? ""} ${row.Provider ?? ""} ${row.Status ?? ""}`
      .toLowerCase()
      .includes(query);
  });

  const activeRow =
    trace ??
    rows.find((r) => String(r.ID ?? "") === selectedId) ??
    matches[0] ??
    null;
  const attempts = asArray<Values>(activeRow?.Attempts);

  async function runPlayground(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const list = pgModels
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (!pgToken || list.length === 0 || !pgText.trim()) {
      setPgError(t("requests.provideAVirtualApiKey"));
      return;
    }
    if (!pgConfirm) {
      setPgError(t("requests.authorizeTheseCallsAndCharges"));
      return;
    }
    setPgBusy(true);
    setPgError("");
    try {
      const res = await execute(session, "playground", {
        Token: pgToken,
        Models: list,
        Text: pgText,
        Confirm: true,
      });
      setPgResult({ data: res.data, id: res.id });
    } catch (err) {
      setPgError(friendly(err));
    } finally {
      setPgBusy(false);
    }
  }

  async function runShadowCompare(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setShadowBusy(true);
    setShadowError("");
    // A report of an earlier date range must not stay under a failed one.
    setShadowResult(null);
    try {
      const input: Values = {};
      if (shadowFrom) input.From = new Date(shadowFrom).toISOString();
      if (shadowTo) input.To = new Date(shadowTo).toISOString();
      const res = await execute(session, "shadow.compare", input);
      setShadowResult(res.data);
    } catch (err) {
      setShadowError(friendly(err));
    } finally {
      setShadowBusy(false);
    }
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("common.requests")}
          </h1>
          <p id="description">
            {t("requests.inspectRoutingDecisionsAttemptWaterfalls")}
          </p>
        </div>
        <div className="page-primary-action">
          <button type="button" onClick={() => open({ action: "request.get" })}>
            {t("requests.findById")}
          </button>
          {canUse && (
            <button
              type="button"
              className="primary"
              onClick={() => setTab("playground")}
            >
              {t("common.openPlayground")}
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label={t("requests.requestsViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {tab === "log" &&
          (rows.length === 0 ? (
            <EmptyState
              title={t("common.noRecordsYet")}
              description={t("requests.sendAnInferenceRequestTo")}
            />
          ) : (
            <div className="master-detail">
              <article className="table-card">
                <div className="table-toolbar">
                  <SearchInput
                    id="filter-requests"
                    label={t("requests.filterRequests")}
                    placeholder={t("requests.filterRequestsPlaceholder")}
                    value={filter}
                    onChange={setFilter}
                  />
                  <FilterPills
                    label={t("requests.requestFilter")}
                    value={statusFilter}
                    onChange={setStatusFilter}
                    options={[
                      { value: "all", label: t("common.all") },
                      { value: "failed", label: t("common.failed") },
                      { value: "unsettled", label: t("requests.unsettled") },
                      { value: "cached", label: t("requests.cached") },
                    ]}
                  />
                </div>
                <div
                  className="scroll"
                  tabIndex={0}
                  role="region"
                  aria-label={t("requests.requestsTable")}
                >
                  <table>
                    <thead>
                      <tr>
                        <th>{t("requests.request")}</th>
                        <th>{t("requests.route")}</th>
                        <th>{t("common.status")}</th>
                        <th className="cell-numeric">
                          {t("requests.latency")}
                        </th>
                        <th className="cell-numeric">{t("requests.cost")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {matches.map((row) => {
                        const id = String(row.ID ?? "");
                        const isSelected = id === String(activeRow?.ID ?? "");
                        const status = String(row.Status ?? "—");
                        const rowAttempts = asArray(row.Attempts);
                        const hadFallback = rowAttempts.length > 1;
                        return (
                          <tr
                            key={id}
                            className={
                              isSelected
                                ? "row-clickable row-selected"
                                : "row-clickable"
                            }
                            onClick={() => loadTrace(id)}
                          >
                            <td className="cell-mono">
                              <button
                                type="button"
                                className="row-select-btn mono"
                                aria-label={t("requests.inspect", { id })}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  loadTrace(id);
                                }}
                              >
                                {id}
                              </button>
                            </td>
                            <td className="cell-mono">
                              {row.Alias
                                ? `${String(row.Alias)} → ${String(row.Model || row.Provider || "—")}`
                                : String(row.Model || row.Provider || "—")}
                            </td>
                            <td>
                              <div className="pill-list">
                                <Badge tone={statusTone(status)}>
                                  {status}
                                </Badge>
                                {hadFallback && (
                                  <Badge tone={BadgeTone.Warning}>
                                    {t("requests.fallback")}
                                  </Badge>
                                )}
                                {Boolean(row.Hit) && (
                                  <Badge tone={BadgeTone.Accent}>
                                    {t("requests.cacheHit")}
                                  </Badge>
                                )}
                                {Boolean(row.Unsettled) && (
                                  <Badge tone={BadgeTone.Warning}>
                                    {t("requests.unsettled")}
                                  </Badge>
                                )}
                              </div>
                            </td>
                            <td className="cell-numeric">
                              {formatDuration(row.DurationMS)}
                            </td>
                            <td className="cell-numeric">
                              {formatMicroUSD(row.MicroUSD)}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </article>

              <article className="surface-card inspector-panel">
                {traceBusy ? (
                  <p className="caption" role="status">
                    {t("requests.loadingRequestTrace")}
                  </p>
                ) : traceError ? (
                  <p className="notice" role="alert">
                    {traceError}
                  </p>
                ) : activeRow ? (
                  <div className="section-stack">
                    <div className="card-header-compact">
                      <h2 className="mono">
                        {t("requests.requestTrace", {
                          id: String(activeRow.ID ?? ""),
                        })}
                      </h2>
                      <strong className="tabular">
                        {formatMicroUSD(activeRow.MicroUSD)}
                      </strong>
                    </div>
                    <div className="row">
                      <Badge tone={statusTone(String(activeRow.Status ?? ""))}>
                        {String(activeRow.Status ?? "—")}
                      </Badge>
                      {typeof activeRow.FirstMS === "number" &&
                        activeRow.FirstMS > 0 && (
                          <Badge mono>
                            {t("requests.ttft", {
                              firstMS: formatDuration(activeRow.FirstMS),
                            })}
                          </Badge>
                        )}
                      {typeof activeRow.DurationMS === "number" && (
                        <Badge mono>
                          {t("requests.total", {
                            durationMS: formatDuration(activeRow.DurationMS),
                          })}
                        </Badge>
                      )}
                      {Boolean(activeRow.Hit) && (
                        <Badge tone={BadgeTone.Accent}>
                          {t("requests.cacheHit")}
                        </Badge>
                      )}
                    </div>
                    <p className="caption">
                      {[
                        activeRow.Key
                          ? t("requests.key", { key: String(activeRow.Key) })
                          : null,
                        activeRow.Tokens != null
                          ? t("requests.tokens", {
                              tokens: formatNumber(activeRow.Tokens),
                            })
                          : null,
                        activeRow.Alias
                          ? t("requests.alias", {
                              alias: String(activeRow.Alias),
                            })
                          : null,
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    </p>

                    {attempts.length > 0 && (
                      <div className="section-stack">
                        <h3>
                          {t("requests.attempts", { count: attempts.length })}
                        </h3>
                        {attempts.map((att, idx) => {
                          const code = Number(att.Status ?? 0);
                          const ok = code >= 200 && code < 300;
                          return (
                            <div
                              key={idx}
                              className={
                                ok
                                  ? "attempt-box attempt-ok"
                                  : "attempt-box attempt-warn"
                              }
                            >
                              <div className="timeline-head">
                                <span className="cell-strong cell-mono">
                                  {idx + 1}. {String(att.Provider ?? "")} /{" "}
                                  {String(att.Model ?? "")}
                                </span>
                                <div className="row">
                                  {code > 0 && (
                                    <Badge
                                      tone={
                                        ok
                                          ? BadgeTone.Success
                                          : BadgeTone.Danger
                                      }
                                    >
                                      {code}
                                    </Badge>
                                  )}
                                  <span className="caption tabular">
                                    {formatDuration(att.DurationMS)}
                                  </span>
                                </div>
                              </div>
                              <span className="caption">
                                {[
                                  att.Reason ? String(att.Reason) : null,
                                  att.Key
                                    ? t("requests.keyValue", {
                                        key: String(att.Key),
                                      })
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · ") || t("requests.completed")}
                              </span>
                            </div>
                          );
                        })}
                      </div>
                    )}

                    <div className="card-footer-row">
                      <div className="row">
                        {canOperate("usage.reconcile", permissions) && (
                          <button
                            type="button"
                            className="small"
                            onClick={() =>
                              open({
                                action: "usage.reconcile",
                                initial: { ID: String(activeRow.ID ?? "") },
                              })
                            }
                          >
                            {t("requests.settleCharge")}
                          </button>
                        )}
                        {canOperate("video.cancel", permissions) && (
                          <button
                            type="button"
                            className="ghost small"
                            onClick={() =>
                              open({
                                action: "video.cancel",
                                initial: {
                                  Key: String(activeRow.Key ?? ""),
                                },
                              })
                            }
                          >
                            {t("requests.cancelVideo")}
                          </button>
                        )}
                      </div>
                      <RawJsonDetails value={activeRow} />
                    </div>
                  </div>
                ) : (
                  <p className="caption">
                    {t("requests.selectARequestToInspect")}
                  </p>
                )}
              </article>
            </div>
          ))}

        {tab === "playground" && (
          <div className="section-stack">
            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>{t("requests.sideBySidePlayground")}</h2>
                  <p className="card-subtitle">
                    {t("requests.eachSelectedAliasReceivesThe")}
                  </p>
                </div>
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "estimate" })}
                >
                  {t("common.estimateCost")}
                </button>
              </div>
              <form onSubmit={runPlayground}>
                <div className="form-grid-2">
                  <label>
                    <span>{t("requests.virtualApiKey")}</span>
                    <input
                      type="password"
                      required
                      autoComplete="off"
                      placeholder={t("requests.pasteAVirtualKeyToken")}
                      value={pgToken}
                      onChange={(e) => setPgToken(e.target.value)}
                    />
                  </label>
                  <label>
                    <span>{t("requests.modelAliasesCommaSeparated")}</span>
                    <input
                      required
                      spellCheck={false}
                      placeholder="coding-primary, fast-triage"
                      value={pgModels}
                      onChange={(e) => setPgModels(e.target.value)}
                    />
                  </label>
                </div>
                <label>
                  <span>{t("common.input")}</span>
                  <textarea
                    required
                    placeholder={t("requests.enterAPromptToCompare")}
                    value={pgText}
                    onChange={(e) => setPgText(e.target.value)}
                  />
                </label>
                <label className="field-check">
                  <span>{t("requests.iAuthorizeTheseCallsAnd")}</span>
                  <input
                    type="checkbox"
                    checked={pgConfirm}
                    onChange={(e) => setPgConfirm(e.target.checked)}
                  />
                </label>
                {pgError && (
                  <p className="notice" role="alert">
                    {pgError}
                  </p>
                )}
                <div className="row">
                  <button type="submit" className="primary" disabled={pgBusy}>
                    {pgBusy
                      ? t("requests.runningModels")
                      : t("requests.compareModels")}
                  </button>
                </div>
              </form>
            </article>

            {pgResult && (
              <article className="surface-card">
                <div className="card-header">
                  <h2>{t("requests.comparisonResults")}</h2>
                  {pgResult.id && (
                    <Badge mono>
                      {t("requests.requestId", { id: pgResult.id })}
                    </Badge>
                  )}
                </div>
                <ResultContent
                  method="playground"
                  data={pgResult.data}
                  oneTime={false}
                />
              </article>
            )}
          </div>
        )}

        {tab === "shadow" && (
          <article className="surface-card">
            <h2>{t("requests.compareShadowTraffic")}</h2>
            <p className="card-subtitle">
              {t("requests.comparePrimaryAliasLatencyError")}
            </p>
            <form
              className="filter-bar-plain mt-md"
              onSubmit={runShadowCompare}
            >
              <label className="compact-field">
                <span>{t("requests.fromOptional")}</span>
                <input
                  type="datetime-local"
                  value={shadowFrom}
                  onChange={(e) => setShadowFrom(e.target.value)}
                />
              </label>
              <label className="compact-field">
                <span>{t("requests.untilOptional")}</span>
                <input
                  type="datetime-local"
                  value={shadowTo}
                  onChange={(e) => setShadowTo(e.target.value)}
                />
              </label>
              <button
                type="submit"
                className="primary small"
                disabled={shadowBusy}
              >
                {shadowBusy
                  ? t("common.comparing")
                  : t("requests.compareShadowTraffic")}
              </button>
            </form>
            {shadowError && (
              <p className="notice mt-md" role="alert">
                {shadowError}
              </p>
            )}
            {shadowResult !== null && (
              <div className="mt-md">
                <pre className="code-block">
                  {JSON.stringify(redactValue(shadowResult), null, 2)}
                </pre>
              </div>
            )}
          </article>
        )}
      </SubTabs>
    </>
  );
}

/* ==========================================================================
   Agent Runs Page (Redesigned Master-Detail)
   ========================================================================== */

function RequestLink({
  id,
  navigate,
}: { id: string } & Pick<PageContext, "navigate">) {
  if (!pageDefinition("Requests")) return <span className="mono">{id}</span>;
  return (
    <button
      type="button"
      className="text-link mono"
      onClick={() => navigate("Requests", { tab: "log", requestId: id })}
    >
      {id} →
    </button>
  );
}

export function AgentRunsPage({
  session,
  permissions,
  data,
  navigate,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<
    "all" | "running" | "blocked" | "confirmed"
  >("all");
  const {
    selectedId,
    detail: trace,
    busy: traceBusy,
    error: traceError,
    load: loadRun,
  } = useSelectedDetail<RunTrace>(
    data,
    "",
    async (id) =>
      (await execute<RunTrace>(session, "run.get", { RunID: id })).data,
  );

  const rows = asArray<RunRecord & Values>(data);
  const runningCount = rows.filter(
    (r) => isZeroTime(r.StoppedAt) && isZeroTime(r.ConfirmedAt),
  ).length;
  const blockedCount = rows.filter(
    (r) => !isZeroTime(r.StoppedAt) && isZeroTime(r.ConfirmedAt),
  ).length;
  const confirmedCount = rows.filter((r) => !isZeroTime(r.ConfirmedAt)).length;

  useEffect(() => {
    if (!selectedId && rows.length > 0) {
      loadRun(rows[0].ID);
    }
  }, [rows.length]);

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    const confirmed = !isZeroTime(row.ConfirmedAt);
    const blocked = !isZeroTime(row.StoppedAt) && !confirmed;
    const running = isZeroTime(row.StoppedAt) && !confirmed;
    if (statusFilter === "running" && !running) return false;
    if (statusFilter === "blocked" && !blocked) return false;
    if (statusFilter === "confirmed" && !confirmed) return false;
    if (!query) return true;
    return `${row.ID ?? ""} ${row.ParentID ?? ""} ${row.KeyID ?? ""}`
      .toLowerCase()
      .includes(query);
  });

  const activeRun = rows.find((r) => r.ID === selectedId) ?? matches[0] ?? null;
  const activeRunInfo = activeRun ? runState(activeRun) : null;

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("runs.agentRuns")}
          </h1>
          <p id="description">{t("runs.traceNestedAgentWorkInspect")}</p>
        </div>
        {canOperate("run.start", permissions) && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "run.start" })}
            >
              {t("runs.startRun")}
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label={t("runs.running")}
          value={formatNumber(runningCount)}
          caption={t("runs.activeExecutions")}
          tone={BadgeTone.Accent}
          icon="M5 5h14v14H5z"
        />
        <KpiCard
          label={t("runs.gatewayBlocked")}
          value={formatNumber(blockedCount)}
          caption={t("runs.awaitingRuntimeConfirmation")}
          tone={BadgeTone.Danger}
          icon="M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Zm-7 7 10 10"
        />
        <KpiCard
          label={t("runs.confirmedStopped")}
          value={formatNumber(confirmedCount)}
          caption={t("runs.completedAndVerified")}
          tone={BadgeTone.Success}
          icon="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title={t("common.noRecordsYet")}
          description={t("runs.selectStartRunAboveTo")}
        />
      ) : (
        <div className="master-detail">
          <article className="table-card">
            <div className="table-toolbar">
              <SearchInput
                id="filter-runs"
                label={t("runs.filterRuns")}
                placeholder={t("runs.filterRunsPlaceholder")}
                value={filter}
                onChange={setFilter}
              />
              <FilterPills
                label={t("runs.runStatus")}
                value={statusFilter}
                onChange={setStatusFilter}
                options={[
                  { value: "all", label: t("common.all") },
                  { value: "running", label: t("runs.running") },
                  { value: "blocked", label: t("runs.blocked") },
                  { value: "confirmed", label: t("runs.confirmed") },
                ]}
              />
            </div>
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label={t("runs.agentRunsTable")}
            >
              <table>
                <thead>
                  <tr>
                    <th>{t("runs.runId")}</th>
                    <th>{t("common.key")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("runs.started")}</th>
                  </tr>
                </thead>
                <tbody>
                  {matches.map((row) => {
                    const state = runState(row);
                    const isSelected = row.ID === activeRun?.ID;
                    return (
                      <tr
                        key={row.ID}
                        className={
                          isSelected
                            ? "row-clickable row-selected"
                            : "row-clickable"
                        }
                        onClick={() => loadRun(row.ID)}
                      >
                        <td className="cell-mono">
                          <button
                            type="button"
                            className="row-select-btn mono"
                            aria-label={t("runs.inspect", { id: row.ID })}
                            onClick={(e) => {
                              e.stopPropagation();
                              loadRun(row.ID);
                            }}
                          >
                            {row.ID}
                          </button>
                        </td>
                        <td className="cell-mono">{row.KeyID || "—"}</td>
                        <td>
                          <Badge tone={state.tone} dot>
                            {state.label}
                          </Badge>
                        </td>
                        <td className="tabular">
                          {formatDateTime(row.StartedAt)}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </article>

          <article className="surface-card inspector-panel">
            {activeRun && activeRunInfo ? (
              <div className="section-stack">
                <div className="entity-card-head">
                  <div className="cell-stack">
                    <h2 className="mono">
                      {t("runs.runTrace", { id: activeRun.ID })}
                    </h2>
                    <div className="row">
                      <Badge tone={activeRunInfo.tone} dot>
                        {activeRunInfo.label}
                      </Badge>
                    </div>
                  </div>
                  <div className="row">
                    {canOperate("tool.record", permissions) && (
                      <button
                        type="button"
                        className="small"
                        onClick={() =>
                          open({
                            action: "tool.record",
                            initial: { RunID: activeRun.ID },
                          })
                        }
                      >
                        {t("runs.reportToolCall")}
                      </button>
                    )}
                    {activeRunInfo.phase === RunPhase.Running &&
                      canOperate("run.stop", permissions) && (
                        <button
                          type="button"
                          className="danger small"
                          onClick={() =>
                            open({
                              action: "run.stop",
                              initial: { RunID: activeRun.ID },
                            })
                          }
                        >
                          {t("runs.stopRun")}
                        </button>
                      )}
                    {activeRunInfo.phase === RunPhase.Blocked &&
                      canOperate("run.confirm", permissions) && (
                        <button
                          type="button"
                          className="primary small"
                          onClick={() =>
                            open({
                              action: "run.confirm",
                              initial: { RunID: activeRun.ID },
                            })
                          }
                        >
                          {t("runs.confirmTermination")}
                        </button>
                      )}
                  </div>
                </div>

                {traceBusy ? (
                  <p className="caption" role="status">
                    {t("runs.loadingRunTrace")}
                  </p>
                ) : traceError ? (
                  <p className="notice" role="alert">
                    {traceError}
                  </p>
                ) : trace ? (
                  <>
                    <div className="section-stack">
                      <h3>{t("common.runTree")}</h3>
                      <RunTree runs={trace.Runs ?? [activeRun]} />
                    </div>
                    <div className="section-stack">
                      <h3>{t("common.timeline")}</h3>
                      {trace.Timeline && trace.Timeline.length > 0 ? (
                        <div className="timeline-list">
                          {trace.Timeline.map((item, idx) => (
                            <div key={idx} className="timeline-item">
                              <div className="timeline-head">
                                <div className="row">
                                  <span className="cell-strong">
                                    {item.Kind}
                                  </span>
                                  <Badge mono>
                                    {formatDuration(item.DurationMS)}
                                  </Badge>
                                </div>
                                <span className="caption tabular">
                                  {formatDateTime(item.At)}
                                </span>
                              </div>
                              {item.RequestID && (
                                <div>
                                  <RequestLink
                                    id={item.RequestID}
                                    navigate={navigate}
                                  />
                                </div>
                              )}
                            </div>
                          ))}
                        </div>
                      ) : (
                        <p className="caption">
                          {t("runs.noTimelineEventsRecorded")}
                        </p>
                      )}
                    </div>
                    {trace.Tools && trace.Tools.length > 0 && (
                      <section
                        className="section-stack"
                        aria-labelledby="run-tool-calls"
                      >
                        <h3 id="run-tool-calls">{t("runs.toolCalls")}</h3>
                        <div className="timeline-list">
                          {trace.Tools.map((tool) => (
                            <div
                              key={`${tool.RunID}/${tool.RequestID}/${tool.CallID}`}
                              className={
                                tool.Outcome === "blocked"
                                  ? "timeline-item timeline-item-danger"
                                  : "timeline-item"
                              }
                            >
                              <div className="timeline-head">
                                <div className="row">
                                  <span className="cell-strong">
                                    {tool.Name}
                                  </span>
                                  <Badge tone={statusTone(tool.Outcome)}>
                                    {tool.Outcome}
                                  </Badge>
                                  {tool.Rule && (
                                    <Badge tone={BadgeTone.Danger} mono>
                                      {t("runs.rule", { rule: tool.Rule })}
                                    </Badge>
                                  )}
                                  <Badge mono>
                                    {formatDuration(tool.DurationMS)}
                                  </Badge>
                                </div>
                                <span className="caption tabular">
                                  {formatDateTime(tool.At)}
                                </span>
                              </div>
                              <span className="caption mono">
                                {t("runs.run", { runID: tool.RunID })}
                              </span>
                              <div>
                                <RequestLink
                                  id={tool.RequestID}
                                  navigate={navigate}
                                />
                              </div>
                            </div>
                          ))}
                        </div>
                      </section>
                    )}
                    <RawJsonDetails value={trace} />
                  </>
                ) : null}
              </div>
            ) : (
              <p className="caption">{t("runs.selectARunToInspect")}</p>
            )}
          </article>
        </div>
      )}
    </>
  );
}

function BudgetAlertRow({ alert }: { alert: Values }) {
  const kind = String(alert.Kind ?? "");
  const scope = String(alert.ScopeID ?? "");
  const period = String(alert.Period ?? "");
  // Unpriced and unverified alerts carry no scope or budget, and only
  // threshold alerts carry a crossed percentage.
  const details = [
    ...(kind === "threshold"
      ? [t("monitoring.threshold", { percent: String(alert.Percent) })]
      : []),
    ...(period
      ? [
          t("monitoring.budgetPeriod", { period }),
          t("monitoring.budgetUsed", {
            used: formatMicroUSD(alert.Used),
            amount: formatMicroUSD(alert.Amount),
          }),
        ]
      : []),
  ].join(" · ");
  return (
    <div className="inset-row">
      <div className="cell-stack">
        <span className="cell-strong">
          <Badge
            tone={kind === "overage" ? BadgeTone.Danger : BadgeTone.Warning}
          >
            {kind}
          </Badge>
          {scope && ` ${scope}`}
        </span>
        {details && <span className="caption tabular">{details}</span>}
      </div>
      <span className="caption tabular">{formatDateTime(alert.At)}</span>
    </div>
  );
}

/* ==========================================================================
   Health Page (Completely Redesigned — fixes broken "0/1/2" cards!)
   ========================================================================== */

export function HealthPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [monitorData, setMonitorData] = useState<Values | null>(null);
  // The reason of the last failed monitor.get. A later failure keeps the data
  // of an earlier reply.
  const [monitorError, setMonitorError] = useState("");
  const [budgetAlerts, setBudgetAlerts] = useState<Values[] | null>(null);
  const [auditLogs, setAuditLogs] = useState<Values[] | null>(null);
  const [auditFilter, setAuditFilter] = useState("");
  // Each sub-tab keeps the error of its own load, because a load can fail
  // after the operator has left the sub-tab that started it.
  const [budgetError, setBudgetError] = useState("");
  const [auditError, setAuditError] = useState("");

  const services = asArray<Values>(data);
  const canManage = canOperate("monitor.configure", permissions);
  const canAudit = canOperate("audit.list", permissions);

  const deliveries = asArray<Values>(monitorData?.Deliveries);
  const heldDeliveries = deliveries.filter((d) => Boolean(d.Held));
  // Only a current reply can show that there are no rules or deliveries.
  const monitorLoaded = monitorData !== null && !monitorError;
  const heldUnknown = !monitorLoaded && heldDeliveries.length === 0;
  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "services", label: t("monitoring.serviceHealth") },
    {
      id: "monitoring",
      label: t("monitoring.alertRulesAndWebhooks"),
      // After a failure, a missing badge would read as no held deliveries.
      badge:
        heldDeliveries.length > 0
          ? heldDeliveries.length
          : monitorError
            ? "—"
            : undefined,
      badgeTone: monitorError ? BadgeTone.Warning : undefined,
    },
    { id: "budgets", label: t("monitoring.budgetAlerts") },
    ...(canAudit
      ? [{ id: "audit" as const, label: t("monitoring.auditLog") }]
      : []),
  ]);

  const subError =
    tab === "budgets" ? budgetError : tab === "audit" ? auditError : "";

  // An auxiliary load: a failure does not block the other sub-tabs.
  useEffect(() => {
    if (!session.Workspace || !permissions.includes("view")) return;
    const controller = new AbortController();
    execute(session, "monitor.get", {}, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        setMonitorData(asRecord(res.data));
        setMonitorError("");
      })
      .catch((err) => {
        if (!controller.signal.aborted) setMonitorError(friendly(err));
      });
    return () => controller.abort();
  }, [session, permissions]);

  useEffect(() => {
    // A return to a sub-tab can start a second load, so a success also clears
    // the error that an earlier load reported in the meantime.
    if (tab === "budgets" && budgetAlerts === null) {
      setBudgetError("");
      execute(session, "budget.alerts", {})
        .then((res) => {
          setBudgetAlerts(asArray<Values>(res.data));
          setBudgetError("");
        })
        .catch((err) => setBudgetError(friendly(err)));
    }
    if (tab === "audit" && auditLogs === null && canAudit) {
      setAuditError("");
      execute(session, "audit.list", {})
        .then((res) => {
          setAuditLogs(asArray<Values>(res.data));
          setAuditError("");
        })
        .catch((err) => setAuditError(friendly(err)));
    }
  }, [tab]);

  const rules = asArray<Values>(asRecord(monitorData?.Config).Rules);
  const publications = asArray<Values>(asRecord(monitorData?.Config).Publish);

  const healthyCount = services.filter(
    (s) => String(s.Health ?? "").toLowerCase() === "healthy",
  ).length;
  const degradedServices = services.filter(
    (s) => String(s.Health ?? "").toLowerCase() === "degraded",
  );
  const openIncidents = (s: Values) =>
    asArray<Values>(s.Incidents).filter((i) => isZeroTime(i.Recovered));
  const activeIncidents = services.reduce(
    (acc, s) => acc + openIncidents(s).length,
    0,
  );
  // A stale service keeps its open incident, so the caption cannot come from
  // the degraded services alone.
  const incidentService =
    degradedServices.find((s) => openIncidents(s).length > 0) ??
    services.find((s) => openIncidents(s).length > 0);

  // Build 14-day UTC date labels
  const last14Days = Array.from({ length: 14 }, (_, idx) => {
    const d = new Date(Date.now() - (13 - idx) * 86_400_000);
    return d.toISOString().slice(0, 10);
  });

  const auditQuery = auditFilter.trim().toLowerCase();
  const filteredAudit = (auditLogs ?? []).filter((entry) => {
    if (!auditQuery) return true;
    return `${entry.Actor ?? ""} ${entry.Action ?? ""} ${entry.Target ?? ""} ${entry.Outcome ?? ""} ${entry.ID ?? ""}`
      .toLowerCase()
      .includes(auditQuery);
  });

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("monitoring.health")}
          </h1>
          <p id="description">
            {t("monitoring.checkModelAvailabilityManageAlert")}
          </p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "monitor.configure" })}
            >
              {t("monitoring.configureMonitoring")}
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label={t("monitoring.healthViews")}
        active={tab}
        onChange={setTab}
        tabs={tabs}
      >
        {subError && (
          <p className="notice" role="alert">
            {subError}
          </p>
        )}

        {tab === "services" && (
          <>
            <div className="kpi-grid">
              <KpiCard
                label={t("monitoring.healthyServices")}
                value={`${healthyCount} / ${services.length}`}
                caption={
                  degradedServices.length > 0
                    ? t("monitoring.degraded", {
                        count: degradedServices.length,
                      })
                    : t("monitoring.noDegradedServices")
                }
              />
              <KpiCard
                label={t("monitoring.activeIncidents")}
                value={formatNumber(activeIncidents)}
                caption={
                  incidentService
                    ? `${String(incidentService.Provider)} / ${String(incidentService.Model)}`
                    : t("monitoring.allClear")
                }
              />
              <KpiCard
                label={t("monitoring.heldWebhooks")}
                value={heldUnknown ? "—" : formatNumber(heldDeliveries.length)}
                caption={
                  monitorError
                    ? t("monitoring.detailsNotLoaded")
                    : !monitorLoaded
                      ? t("monitoring.loadingDetails")
                      : heldDeliveries.length > 0
                        ? t("monitoring.readyForReplay")
                        : t("monitoring.noFailedDeliveries")
                }
              />
            </div>

            {services.length === 0 ? (
              <EmptyState
                title={t("monitoring.noHealthObservationsYet")}
                description={t(
                  "monitoring.serviceAvailabilityAndIncidentTracking",
                )}
              />
            ) : (
              <div className="section-stack">
                {services.map((svc) => {
                  const provider = String(svc.Provider ?? "");
                  const model = String(svc.Model ?? "");
                  const health = String(svc.Health ?? "unknown");
                  const availability = asRecord(svc.Availability);
                  const availValues = Object.values(availability).filter(
                    (v): v is number => typeof v === "number",
                  );
                  const avgAvail =
                    availValues.length > 0
                      ? availValues.reduce((a, b) => a + b, 0) /
                        availValues.length
                      : null;
                  const incidents = asArray<Values>(svc.Incidents);
                  const ongoing = incidents.find((i) =>
                    isZeroTime(i.Recovered),
                  );
                  const failures =
                    typeof svc.Failures === "number" ? svc.Failures : 0;

                  return (
                    <article
                      className="entity-card"
                      key={`${provider}/${model}`}
                    >
                      <div className="entity-card-head">
                        <div className="row">
                          <h2 className="entity-name mono">
                            {provider} / {model}
                          </h2>
                          <Badge tone={statusTone(health)} dot>
                            {healthLabel(health)}
                          </Badge>
                        </div>
                        <span className="caption tabular">
                          {[
                            avgAvail !== null
                              ? t("monitoring.availability", {
                                  value: formatDecimal(avgAvail, 2),
                                })
                              : t("monitoring.noDailySamples"),
                            t("monitoring.updated", {
                              updated: formatRelativeTime(svc.Updated),
                            }),
                          ].join(" · ")}
                        </span>
                      </div>

                      <div
                        className="uptime-strip"
                        aria-label={t("monitoring.n14DayAvailabilityFor", {
                          provider,
                          model,
                        })}
                      >
                        {last14Days.map((day) => {
                          const pct = availability[day];
                          const cls =
                            typeof pct !== "number"
                              ? "uptime-bar uptime-bar-empty"
                              : pct >= 99
                                ? "uptime-bar uptime-bar-ok"
                                : pct >= 90
                                  ? "uptime-bar uptime-bar-warn"
                                  : "uptime-bar uptime-bar-bad";
                          const label =
                            typeof pct === "number"
                              ? `${day}: ${formatDecimal(pct, 2)}%`
                              : t("monitoring.noData", { day });
                          return (
                            <span
                              key={day}
                              className={cls}
                              title={label}
                              aria-label={label}
                            />
                          );
                        })}
                      </div>
                      <div className="uptime-axis">
                        <span className="caption">
                          {t("monitoring.n14DaysAgo")}
                        </span>
                        <span className="caption">{t("monitoring.today")}</span>
                      </div>

                      {ongoing && (
                        <div className="banner-warning" role="status">
                          <span>
                            {[
                              t("health.incident", {
                                time: formatDateTime(ongoing.Started),
                                impact: String(
                                  ongoing.Impact || t("health.requestsFailed"),
                                ),
                              }),
                              failures > 0 &&
                                plural("health.consecutiveFailures", failures),
                            ]
                              .filter(Boolean)
                              .join(" · ")}
                          </span>
                        </div>
                      )}
                    </article>
                  );
                })}
              </div>
            )}
          </>
        )}

        {tab === "monitoring" && (
          <div className="section-stack">
            {monitorError ? (
              <p className="notice" role="alert">
                {t("monitoring.couldNotLoadDetails", { reason: monitorError })}
              </p>
            ) : (
              !monitorLoaded && (
                <p className="caption" role="status">
                  {t("monitoring.loadingDetails")}
                </p>
              )
            )}
            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>
                    {monitorLoaded || rules.length > 0
                      ? t("monitoring.alertRules", { count: rules.length })
                      : t("monitoring.alertRulesHeading")}
                  </h2>
                  <p className="card-subtitle">
                    {t("monitoring.anomalyIncidentBudgetAndRetirement")}
                  </p>
                </div>
                {canManage && (
                  <button
                    type="button"
                    className="small"
                    onClick={() => open({ action: "monitor.configure" })}
                  >
                    {t("monitoring.replaceRules")}
                  </button>
                )}
              </div>
              {rules.length === 0 ? (
                monitorLoaded && (
                  <p className="caption">
                    {t("monitoring.noMonitoringAlertRulesConfigured")}
                  </p>
                )
              ) : (
                <div className="scroll" tabIndex={0}>
                  <table>
                    <thead>
                      <tr>
                        <th>{t("common.name")}</th>
                        <th>{t("monitoring.kind")}</th>
                        <th>{t("monitoring.target")}</th>
                        <th className="cell-numeric">
                          {t("monitoring.thresholdValue")}
                        </th>
                        <th>{t("monitoring.destination")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {rules.map((r, idx) => (
                        <tr key={String(r.Name ?? idx)}>
                          <td className="cell-strong">
                            {String(r.Name ?? "—")}
                          </td>
                          <td>
                            <Badge>{String(r.Kind ?? "—")}</Badge>
                          </td>
                          <td className="cell-mono">
                            {[r.Dimension, r.Metric]
                              .filter(Boolean)
                              .join(" · ") || "—"}
                          </td>
                          <td className="cell-numeric">
                            {String(r.Threshold ?? "—")}
                          </td>
                          <td className="cell-mono">
                            {String(r.Destination ?? "—")}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {publications.length > 0 && (
                <div className="mt-md">
                  <h3>
                    {t("monitoring.publicStatusPublications", {
                      count: publications.length,
                    })}
                  </h3>
                  <div className="pill-list mt-sm">
                    {publications.map((pub, idx) => (
                      <Badge key={idx} tone={BadgeTone.Accent}>
                        {String(pub.Label ?? "")}: {String(pub.Provider ?? "")}/
                        {String(pub.Model ?? "")}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}
            </article>

            <article className="surface-card">
              <div className="card-header">
                <div>
                  <h2>
                    {monitorLoaded || deliveries.length > 0
                      ? t("monitoring.webhookDeliveries", {
                          count: deliveries.length,
                        })
                      : t("monitoring.webhookDeliveriesHeading")}
                  </h2>
                  <p className="card-subtitle">
                    {t("monitoring.heldDeliveriesPreserveTheirOriginal")}
                  </p>
                </div>
                {canOperate("monitor.replay", permissions) && (
                  <button
                    type="button"
                    className="small"
                    onClick={() => open({ action: "monitor.replay" })}
                  >
                    {t("monitoring.retryByEventId")}
                  </button>
                )}
              </div>
              {deliveries.length === 0 ? (
                monitorLoaded && (
                  <p className="caption">
                    {t("monitoring.noWebhookDeliveriesRecorded")}
                  </p>
                )
              ) : (
                <div className="scroll" tabIndex={0}>
                  <table>
                    <thead>
                      <tr>
                        <th>{t("monitoring.eventId")}</th>
                        <th>{t("common.scope")}</th>
                        <th>{t("common.status")}</th>
                        <th className="cell-numeric">
                          {t("monitoring.attempts")}
                        </th>
                        <th className="cell-actions">{t("common.actions")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {deliveries.map((del, idx) => {
                        const ev = asRecord(del.Event);
                        const evId = String(ev.ID ?? idx);
                        const held = Boolean(del.Held);
                        return (
                          <tr key={evId}>
                            <td className="cell-mono">{evId}</td>
                            <td className="cell-mono">
                              {String(ev.Scope ?? "—")}
                            </td>
                            <td>
                              <Badge
                                tone={
                                  held ? BadgeTone.Warning : BadgeTone.Success
                                }
                              >
                                {held
                                  ? t("monitoring.held")
                                  : t("monitoring.activeSent")}
                              </Badge>
                            </td>
                            <td className="cell-numeric">
                              {formatNumber(del.Attempts ?? 0)}
                            </td>
                            <td className="cell-actions">
                              {held &&
                                canOperate("monitor.replay", permissions) && (
                                  <button
                                    type="button"
                                    className="link"
                                    onClick={() =>
                                      open({
                                        action: "monitor.replay",
                                        initial: { ID: evId },
                                      })
                                    }
                                  >
                                    {t("monitoring.retryWebhook")}
                                  </button>
                                )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </article>
          </div>
        )}

        {tab === "budgets" && (
          <article className="surface-card">
            <h2>{t("monitoring.budgetAlerts")}</h2>
            {budgetAlerts === null ? (
              // Only a successful load can report that no alerts exist.
              !budgetError && (
                <p className="caption mt-sm" role="status">
                  {t("monitoring.loadingBudgetAlerts")}
                </p>
              )
            ) : budgetAlerts.length > 0 ? (
              <div className="inset-list mt-md">
                {budgetAlerts.map((alert, idx) => (
                  <BudgetAlertRow alert={alert} key={idx} />
                ))}
              </div>
            ) : (
              <EmptyState
                title={t("monitoring.noBudgetAlertsTriggered")}
                description={t(
                  "monitoring.budgetThresholdNotificationsAppearHere",
                )}
              />
            )}
          </article>
        )}

        {tab === "audit" && (
          <article className="table-card">
            <div className="table-toolbar">
              <SearchInput
                id="filter-audit"
                label={t("monitoring.filterAuditLog")}
                placeholder={t("monitoring.filterActorActionTarget")}
                value={auditFilter}
                onChange={setAuditFilter}
              />
              {auditLogs !== null && (
                <Badge>
                  {plural("monitoring.events", filteredAudit.length)}
                </Badge>
              )}
            </div>
            {auditLogs === null ? (
              // Only a successful load can report that no entries exist.
              !auditError && (
                <div className="surface-pad">
                  <p className="caption" role="status">
                    {t("monitoring.loadingAuditLog")}
                  </p>
                </div>
              )
            ) : filteredAudit.length === 0 ? (
              <EmptyState
                title={t("monitoring.noAuditEntries")}
                description={t("monitoring.managementActionsInThisWorkspace")}
              />
            ) : (
              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label={t("monitoring.auditLogTable")}
              >
                <table>
                  <thead>
                    <tr>
                      <th>{t("monitoring.time")}</th>
                      <th>{t("common.actor")}</th>
                      <th>{t("monitoring.action")}</th>
                      <th>{t("monitoring.target")}</th>
                      <th>{t("monitoring.outcome")}</th>
                      <th>{t("monitoring.requestId")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredAudit.map((entry, idx) => (
                      <tr key={String(entry.ID ?? idx)}>
                        <td className="tabular">{formatDateTime(entry.At)}</td>
                        <td className="cell-mono">
                          {String(entry.Actor ?? "—")}
                        </td>
                        <td className="cell-mono cell-strong">
                          {String(entry.Action ?? "—")}
                        </td>
                        <td className="cell-mono">
                          {String(entry.Target ?? "—")}
                        </td>
                        <td>
                          <Badge tone={statusTone(String(entry.Outcome ?? ""))}>
                            {String(entry.Outcome ?? "—")}
                          </Badge>
                        </td>
                        <td className="cell-mono">{String(entry.ID ?? "—")}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </article>
        )}
      </SubTabs>
    </>
  );
}
