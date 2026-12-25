// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState, type SubmitEvent } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDateTime,
  formatDuration,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  isZeroTime,
  redactValue,
  statusTone,
} from "../format";
import {
  canOperate,
  execute,
  friendly,
  supports,
  type Values,
} from "../operations";
import {
  ResultContent,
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
  const [report, setReport] = useState<Values | null>(null);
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
    { id: "breakdown", label: "Breakdown" },
    { id: "records", label: `Usage records (${records.length})` },
    ...(supports("billing.get")
      ? [{ id: "billing" as const, label: "Billing reconciliation" }]
      : []),
  ]);

  useEffect(() => {
    setRecords(asArray<Values>(data));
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
      setReport(asRecord(repRes.data));
      setRecords(asArray<Values>(listRes.data));
    } catch (err) {
      setError(friendly(err));
    } finally {
      setBusy(false);
    }
  }

  // Derive local grouped breakdown from records when usage.get has not been queried yet.
  const localGroups = new Map<
    string,
    { key: string; requests: number; tokens: number; microUsd: number }
  >();
  let totalMicroUsd = 0;
  let totalTokens = 0;
  let unsettledCount = 0;
  for (const r of records) {
    const cost = typeof r.MicroUSD === "number" ? r.MicroUSD : 0;
    // A record nests its counts under Usage. Input and Output already include
    // the Cached and Reasoning subsets, so their sum matches usage.get.
    const usage = asRecord(r.Usage);
    const tok =
      (typeof usage.Input === "number" ? usage.Input : 0) +
      (typeof usage.Output === "number" ? usage.Output : 0);
    totalMicroUsd += cost;
    totalTokens += tok;
    if (r.Unsettled || String(r.Basis ?? "").toLowerCase() === "estimated") {
      unsettledCount++;
    }
    const dimKey = String(r[usageDimensions[groupBy]] || "unknown");
    const cur = localGroups.get(dimKey) ?? {
      key: dimKey,
      requests: 0,
      tokens: 0,
      microUsd: 0,
    };
    cur.requests += 1;
    cur.tokens += tok;
    cur.microUsd += cost;
    localGroups.set(dimKey, cur);
  }

  const serverGroups = report
    ? Object.entries(asRecord(report.Groups ?? report.Breakdown)).map(
        ([k, v]) => {
          const item = asRecord(v);
          return {
            key: k,
            requests: typeof item.Requests === "number" ? item.Requests : 0,
            tokens: typeof item.Tokens === "number" ? item.Tokens : 0,
            microUsd: typeof item.MicroUSD === "number" ? item.MicroUSD : 0,
          };
        },
      )
    : [];

  const breakdownRows = (
    serverGroups.length > 0 ? serverGroups : Array.from(localGroups.values())
  ).sort((a, b) => b.microUsd - a.microUsd || b.requests - a.requests);

  const summarySpend =
    report && typeof report.MicroUSD === "number"
      ? report.MicroUSD
      : totalMicroUsd;
  const summaryTokens =
    report && typeof report.Tokens === "number" ? report.Tokens : totalTokens;
  const summaryRequests =
    report && typeof report.Requests === "number"
      ? report.Requests
      : records.length;

  async function compareStatement(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!stmtAccount.trim() || !stmtFrom || !stmtTo) {
      setStmtError("Provide Account, From, and Until dates.");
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
            Usage
          </h1>
          <p id="description">
            {supports("billing.get")
              ? "Review charges across dimensions, inspect records, and reconcile provider statements."
              : "Review charges across dimensions and inspect records."}{" "}
            Times use your local time zone.
          </p>
        </div>
        {canReconcile && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "usage.reconcile" })}
            >
              Settle a request
            </button>
          </div>
        )}
      </div>

      <SubTabs label="Usage views" active={tab} onChange={setTab} tabs={tabs} />

      {tab !== "billing" && (
        <article className="filter-bar">
          <label className="compact-field">
            <span>From</span>
            <input
              type="datetime-local"
              value={from}
              onChange={(e) => setFrom(e.target.value)}
            />
          </label>
          <label className="compact-field">
            <span>Until</span>
            <input
              type="datetime-local"
              value={to}
              onChange={(e) => setTo(e.target.value)}
            />
          </label>
          <label className="compact-field">
            <span>Provider</span>
            <input
              placeholder="All providers"
              spellCheck={false}
              value={provider}
              onChange={(e) => setProvider(e.target.value)}
            />
          </label>
          {tab === "breakdown" && (
            <label className="compact-field">
              <span>Group by</span>
              <select
                value={groupBy}
                onChange={(e) => setGroupBy(e.target.value as UsageDimension)}
              >
                <option value="model">Model</option>
                <option value="provider">Provider</option>
                <option value="alias">Alias</option>
                <option value="key">Virtual key</option>
                <option value="account">Account</option>
                <option value="customer">Customer</option>
                <option value="run">Run</option>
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
              {busy ? "Loading…" : "Apply"}
            </button>
            <button
              type="button"
              className="ghost small"
              onClick={() => open({ action: "usage.get" })}
            >
              Advanced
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
              label="Total spend"
              value={formatMicroUSD(summarySpend)}
              caption="USD · Settled & estimated"
              icon="M12 3v18M16.5 7.5c0-1.7-2-3-4.5-3s-4.5 1.3-4.5 3 2 3 4.5 3 4.5 1.3 4.5 3-2 3-4.5 3-4.5-1.3-4.5-3"
            />
            <KpiCard
              label="Total tokens"
              value={formatNumber(summaryTokens)}
              caption={`Across ${breakdownRows.length} ${groupBy}${breakdownRows.length === 1 ? "" : "s"}`}
              icon="M12 3 3 7.5 12 12l9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5"
            />
            <KpiCard
              label="Requests"
              value={formatNumber(summaryRequests)}
              caption={
                unsettledCount > 0
                  ? `${unsettledCount} estimated / unsettled`
                  : "All settled"
              }
              icon="M2 12h4l3-7 4 14 3-7h6"
            />
          </div>

          {breakdownRows.length === 0 ? (
            <EmptyState
              title="No usage recorded yet"
              description="Usage breakdowns appear here once workspace requests are processed."
            />
          ) : (
            <article className="table-card">
              <div className="table-toolbar">
                <h2>Spend by {groupBy}</h2>
                <Badge>{breakdownRows.length} groups</Badge>
              </div>
              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label="Usage breakdown table"
              >
                <table>
                  <thead>
                    <tr>
                      <th>{groupBy}</th>
                      <th className="cell-numeric">Requests</th>
                      <th className="cell-numeric">Tokens</th>
                      <th>Share</th>
                      <th className="cell-numeric">Cost</th>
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
                                aria-label={`${row.key} share ${pct.toFixed(1)}%`}
                              />
                              <span className="caption tabular">
                                {pct.toFixed(1)}%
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
            title="No usage records"
            description="Adjust your filters or refresh after workspace requests complete."
          />
        ) : (
          <article className="table-card">
            <div className="table-toolbar">
              <h2>Usage ledger</h2>
              <div className="row">
                <Badge>{records.length} matching records</Badge>
                <button
                  type="button"
                  className="ghost small"
                  onClick={() => open({ action: "usage.list" })}
                >
                  Filter dialog
                </button>
              </div>
            </div>
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Usage records table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Time</th>
                    <th>Provider</th>
                    <th>Account</th>
                    <th>Model</th>
                    <th>Basis</th>
                    <th className="cell-numeric">Cost</th>
                    <th className="cell-actions">Actions</th>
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
                                Settle
                              </button>
                            )}
                            <button
                              type="button"
                              className="link"
                              onClick={() => open({ row, page: "Usage" })}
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
        ))}

      {tab === "billing" && (
        <div className="split-2">
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>Compare provider statement</h2>
                <p className="card-subtitle">
                  Reconcile Gateway-recorded totals against an upstream provider
                  statement.
                </p>
              </div>
              {canSetBilling && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "billing.set" })}
                >
                  Enter statement
                </button>
              )}
            </div>
            <form onSubmit={compareStatement}>
              <label>
                <span>Account as shown in usage records</span>
                <input
                  required
                  spellCheck={false}
                  placeholder="openai/org-prod"
                  value={stmtAccount}
                  onChange={(e) => setStmtAccount(e.target.value)}
                />
              </label>
              <label>
                <span>Provider name (optional)</span>
                <input
                  spellCheck={false}
                  placeholder="openai"
                  value={stmtProvider}
                  onChange={(e) => setStmtProvider(e.target.value)}
                />
              </label>
              <div className="form-grid-2">
                <label>
                  <span>From</span>
                  <input
                    type="datetime-local"
                    required
                    value={stmtFrom}
                    onChange={(e) => setStmtFrom(e.target.value)}
                  />
                </label>
                <label>
                  <span>Until (exclusive)</span>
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
                  {stmtBusy ? "Comparing…" : "Compare statement"}
                </button>
              </div>
            </form>
          </article>

          <article className="surface-card">
            <h2>Reconciliation summary</h2>
            {stmtResult ? (
              <div className="section-stack mt-md">
                <div className="stat-tile-grid">
                  <div className="stat-tile">
                    <span className="stat-tile-label">Gateway recorded</span>
                    <strong className="stat-tile-value">
                      {formatMicroUSD(stmtResult.MicroUSD)}
                    </strong>
                  </div>
                  <div className="stat-tile">
                    <span className="stat-tile-label">Provider statement</span>
                    <strong className="stat-tile-value">
                      {stmtResult.Statement
                        ? formatMicroUSD(
                            asRecord(stmtResult.Statement).MicroUSD,
                          )
                        : "Not entered"}
                    </strong>
                  </div>
                  <div className="stat-tile">
                    <span className="stat-tile-label">Delta</span>
                    <strong className="stat-tile-value">
                      {typeof stmtResult.DeltaMicroUSD === "number"
                        ? formatMicroUSD(stmtResult.DeltaMicroUSD)
                        : "—"}
                    </strong>
                  </div>
                  <div className="stat-tile">
                    <span className="stat-tile-label">Requests</span>
                    <strong className="stat-tile-value">
                      {formatNumber(stmtResult.Requests)}
                    </strong>
                  </div>
                </div>
                <RawJsonDetails value={stmtResult} />
              </div>
            ) : (
              <EmptyState
                title="No statement loaded"
                description="Select an account and time window on the left to compare Gateway totals against your provider statement."
              />
            )}
          </article>
        </div>
      )}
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
    { id: "log", label: "Request log" },
    ...(canUse ? [{ id: "playground" as const, label: "Playground" }] : []),
    { id: "shadow", label: "Shadow comparison" },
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
      setPgError(
        "Provide a Virtual API key, at least one Model alias, and Input.",
      );
      return;
    }
    if (!pgConfirm) {
      setPgError("Authorize these calls and charges before running.");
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
            Requests
          </h1>
          <p id="description">
            Inspect routing decisions, attempt waterfalls, side-by-side
            Playground runs, and shadow traffic.
          </p>
        </div>
        <div className="page-primary-action">
          <button type="button" onClick={() => open({ action: "request.get" })}>
            Find by ID
          </button>
          {canUse && (
            <button
              type="button"
              className="primary"
              onClick={() => setTab("playground")}
            >
              Open Playground
            </button>
          )}
        </div>
      </div>

      <SubTabs
        label="Requests views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {tab === "log" &&
        (rows.length === 0 ? (
          <EmptyState
            title="No records yet"
            description="Send an inference request to /v1 or select “Open Playground” above to compare models."
          />
        ) : (
          <div className="master-detail">
            <article className="table-card">
              <div className="table-toolbar">
                <SearchInput
                  id="filter-requests"
                  label="Filter requests"
                  placeholder="Filter requests…"
                  value={filter}
                  onChange={setFilter}
                />
                <FilterPills
                  label="Request filter"
                  value={statusFilter}
                  onChange={setStatusFilter}
                  options={[
                    { value: "all", label: "All" },
                    { value: "failed", label: "Failed" },
                    { value: "unsettled", label: "Unsettled" },
                    { value: "cached", label: "Cached" },
                  ]}
                />
              </div>
              <div
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label="Requests table"
              >
                <table>
                  <thead>
                    <tr>
                      <th>Request</th>
                      <th>Route</th>
                      <th>Status</th>
                      <th className="cell-numeric">Latency</th>
                      <th className="cell-numeric">Cost</th>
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
                              aria-label={`Inspect ${id}`}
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
                              <Badge tone={statusTone(status)}>{status}</Badge>
                              {hadFallback && (
                                <Badge tone={BadgeTone.Warning}>Fallback</Badge>
                              )}
                              {Boolean(row.Hit) && (
                                <Badge tone={BadgeTone.Accent}>Cache hit</Badge>
                              )}
                              {Boolean(row.Unsettled) && (
                                <Badge tone={BadgeTone.Warning}>
                                  Unsettled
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
                  Loading request trace…
                </p>
              ) : traceError ? (
                <p className="notice" role="alert">
                  {traceError}
                </p>
              ) : activeRow ? (
                <div className="section-stack">
                  <div className="card-header-compact">
                    <h2 className="mono">
                      Request trace · {String(activeRow.ID ?? "")}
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
                          TTFT {formatDuration(activeRow.FirstMS)}
                        </Badge>
                      )}
                    {typeof activeRow.DurationMS === "number" && (
                      <Badge mono>
                        Total {formatDuration(activeRow.DurationMS)}
                      </Badge>
                    )}
                    {Boolean(activeRow.Hit) && (
                      <Badge tone={BadgeTone.Accent}>Cache hit</Badge>
                    )}
                  </div>
                  <p className="caption">
                    {[
                      activeRow.Key ? `Key: ${String(activeRow.Key)}` : null,
                      activeRow.Tokens != null
                        ? `Tokens: ${formatNumber(activeRow.Tokens)}`
                        : null,
                      activeRow.Alias
                        ? `Alias: ${String(activeRow.Alias)}`
                        : null,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </p>

                  {attempts.length > 0 && (
                    <div className="section-stack">
                      <h3>Attempts ({attempts.length})</h3>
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
                                      ok ? BadgeTone.Success : BadgeTone.Danger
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
                                att.Key ? `key: ${String(att.Key)}` : null,
                              ]
                                .filter(Boolean)
                                .join(" · ") || "Completed"}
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
                          Settle charge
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
                          Cancel video
                        </button>
                      )}
                    </div>
                    <RawJsonDetails value={activeRow} />
                  </div>
                </div>
              ) : (
                <p className="caption">
                  Select a request to inspect its trace.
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
                <h2>Side-by-side Playground</h2>
                <p className="card-subtitle">
                  Each selected alias receives the same input. Real calls incur
                  upstream charges.
                </p>
              </div>
              <button
                type="button"
                className="small"
                onClick={() => open({ action: "estimate" })}
              >
                Estimate cost
              </button>
            </div>
            <form onSubmit={runPlayground}>
              <div className="form-grid-2">
                <label>
                  <span>Virtual API key</span>
                  <input
                    type="password"
                    required
                    autoComplete="off"
                    placeholder="Paste a virtual key token"
                    value={pgToken}
                    onChange={(e) => setPgToken(e.target.value)}
                  />
                </label>
                <label>
                  <span>Model aliases, comma-separated</span>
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
                <span>Input</span>
                <textarea
                  required
                  placeholder="Enter a prompt to compare across models…"
                  value={pgText}
                  onChange={(e) => setPgText(e.target.value)}
                />
              </label>
              <label className="field-check">
                <span>I authorize these calls and charges</span>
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
                  {pgBusy ? "Running models…" : "Compare models"}
                </button>
              </div>
            </form>
          </article>

          {pgResult && (
            <article className="surface-card">
              <div className="card-header">
                <h2>Comparison results</h2>
                {pgResult.id && <Badge mono>Request ID {pgResult.id}</Badge>}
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
          <h2>Compare shadow traffic</h2>
          <p className="card-subtitle">
            Compare primary alias latency, error rate, and cost against shadow
            evaluations for a time window.
          </p>
          <form className="filter-bar-plain mt-md" onSubmit={runShadowCompare}>
            <label className="compact-field">
              <span>From (optional)</span>
              <input
                type="datetime-local"
                value={shadowFrom}
                onChange={(e) => setShadowFrom(e.target.value)}
              />
            </label>
            <label className="compact-field">
              <span>Until (optional)</span>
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
              {shadowBusy ? "Comparing…" : "Compare shadow traffic"}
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
    </>
  );
}

/* ==========================================================================
   Agent Runs Page (Redesigned Master-Detail)
   ========================================================================== */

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
            Agent runs
          </h1>
          <p id="description">
            Trace nested agent work, inspect tool calls, and stop or confirm
            external termination.
          </p>
        </div>
        {canOperate("run.start", permissions) && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "run.start" })}
            >
              + Start run
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label="Running"
          value={formatNumber(runningCount)}
          caption="Active executions"
          tone={BadgeTone.Accent}
          icon="M5 5h14v14H5z"
        />
        <KpiCard
          label="Gateway blocked"
          value={formatNumber(blockedCount)}
          caption="Awaiting runtime confirmation"
          tone={BadgeTone.Danger}
          icon="M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20Zm-7 7 10 10"
        />
        <KpiCard
          label="Confirmed stopped"
          value={formatNumber(confirmedCount)}
          caption="Completed & verified"
          tone={BadgeTone.Success}
          icon="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title="No records yet"
          description="Select “Start run” above to trace nested inferences, tool calls, and termination status."
        />
      ) : (
        <div className="master-detail">
          <article className="table-card">
            <div className="table-toolbar">
              <SearchInput
                id="filter-runs"
                label="Filter runs"
                placeholder="Filter runs…"
                value={filter}
                onChange={setFilter}
              />
              <FilterPills
                label="Run status"
                value={statusFilter}
                onChange={setStatusFilter}
                options={[
                  { value: "all", label: "All" },
                  { value: "running", label: "Running" },
                  { value: "blocked", label: "Blocked" },
                  { value: "confirmed", label: "Confirmed" },
                ]}
              />
            </div>
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Agent runs table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Run ID</th>
                    <th>Key</th>
                    <th>Status</th>
                    <th>Started</th>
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
                            aria-label={`Inspect ${row.ID}`}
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
                    <h2 className="mono">Run trace · {activeRun.ID}</h2>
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
                        Report tool call
                      </button>
                    )}
                    {activeRunInfo.label === "Running" &&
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
                          Stop run
                        </button>
                      )}
                    {activeRunInfo.label === "Gateway blocked" &&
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
                          Confirm termination
                        </button>
                      )}
                  </div>
                </div>

                {traceBusy ? (
                  <p className="caption" role="status">
                    Loading run trace…
                  </p>
                ) : traceError ? (
                  <p className="notice" role="alert">
                    {traceError}
                  </p>
                ) : trace ? (
                  <>
                    <div className="section-stack">
                      <h3>Run tree</h3>
                      <RunTree runs={trace.Runs ?? [activeRun]} />
                    </div>
                    <div className="section-stack">
                      <h3>Timeline</h3>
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
                                  <button
                                    type="button"
                                    className="text-link mono"
                                    onClick={() =>
                                      navigate("Requests", {
                                        tab: "log",
                                        requestId: item.RequestID,
                                      })
                                    }
                                  >
                                    {item.RequestID} →
                                  </button>
                                </div>
                              )}
                            </div>
                          ))}
                        </div>
                      ) : (
                        <p className="caption">No timeline events recorded.</p>
                      )}
                    </div>
                    {trace.Tools && trace.Tools.length > 0 && (
                      <section
                        className="section-stack"
                        aria-labelledby="run-tool-calls"
                      >
                        <h3 id="run-tool-calls">Tool calls</h3>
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
                                      rule: {tool.Rule}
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
                                Run {tool.RunID}
                              </span>
                              <div>
                                <button
                                  type="button"
                                  className="text-link mono"
                                  onClick={() =>
                                    navigate("Requests", {
                                      tab: "log",
                                      requestId: tool.RequestID,
                                    })
                                  }
                                >
                                  {tool.RequestID} →
                                </button>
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
              <p className="caption">Select a run to inspect its trace.</p>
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
    ...(kind === "threshold" ? [`Threshold ${String(alert.Percent)}%`] : []),
    ...(period
      ? [
          `${period} budget`,
          `used ${formatMicroUSD(alert.Used)} of ${formatMicroUSD(alert.Amount)}`,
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
  const [budgetAlerts, setBudgetAlerts] = useState<Values[] | null>(null);
  const [auditLogs, setAuditLogs] = useState<Values[] | null>(null);
  const [auditFilter, setAuditFilter] = useState("");
  const [subBusy, setSubBusy] = useState(false);
  const [subError, setSubError] = useState("");

  const services = asArray<Values>(data);
  const canManage = canOperate("monitor.configure", permissions);
  const canAudit = canOperate("audit.list", permissions);

  const deliveries = asArray<Values>(monitorData?.Deliveries);
  const heldDeliveries = deliveries.filter((d) => Boolean(d.Held));
  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "services", label: "Service health" },
    {
      id: "monitoring",
      label: "Alert rules & Webhooks",
      badge: heldDeliveries.length > 0 ? heldDeliveries.length : undefined,
    },
    { id: "budgets", label: "Budget alerts" },
    ...(canAudit ? [{ id: "audit" as const, label: "Audit log" }] : []),
  ]);

  // Best-effort load monitoring summary for held webhook badge
  useEffect(() => {
    if (!session.Workspace || !permissions.includes("view")) return;
    const controller = new AbortController();
    execute(session, "monitor.get", {}, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) setMonitorData(asRecord(res.data));
      })
      .catch(() => {
        // Optional auxiliary fetch.
      });
    return () => controller.abort();
  }, [session, permissions]);

  useEffect(() => {
    if (tab === "budgets" && budgetAlerts === null) {
      setSubBusy(true);
      setSubError("");
      execute(session, "budget.alerts", {})
        .then((res) => setBudgetAlerts(asArray<Values>(res.data)))
        .catch((err) => setSubError(friendly(err)))
        .finally(() => setSubBusy(false));
    }
    if (tab === "audit" && auditLogs === null && canAudit) {
      setSubBusy(true);
      setSubError("");
      execute(session, "audit.list", {})
        .then((res) => setAuditLogs(asArray<Values>(res.data)))
        .catch((err) => setSubError(friendly(err)))
        .finally(() => setSubBusy(false));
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
            Health
          </h1>
          <p id="description">
            Check model availability, manage alert rules and held webhooks, and
            inspect audit logs.
          </p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "monitor.configure" })}
            >
              + Configure monitoring
            </button>
          </div>
        )}
      </div>

      <SubTabs
        label="Health views"
        active={tab}
        onChange={setTab}
        tabs={tabs}
      />

      {subError && (
        <p className="notice" role="alert">
          {subError}
        </p>
      )}

      {tab === "services" && (
        <>
          <div className="kpi-grid">
            <KpiCard
              label="Healthy services"
              value={`${healthyCount} / ${services.length}`}
              caption={
                degradedServices.length > 0
                  ? `${degradedServices.length} degraded`
                  : "No degraded services"
              }
            />
            <KpiCard
              label="Active incidents"
              value={formatNumber(activeIncidents)}
              caption={
                incidentService
                  ? `${String(incidentService.Provider)} / ${String(incidentService.Model)}`
                  : "All clear"
              }
            />
            <KpiCard
              label="Held webhooks"
              value={formatNumber(heldDeliveries.length)}
              caption={
                heldDeliveries.length > 0
                  ? "Ready for replay"
                  : "No failed deliveries"
              }
            />
          </div>

          {services.length === 0 ? (
            <EmptyState
              title="No health observations yet"
              description="Service availability and incident tracking appear automatically as real upstream traffic runs."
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
                const ongoing = incidents.find((i) => isZeroTime(i.Recovered));
                const failures =
                  typeof svc.Failures === "number" ? svc.Failures : 0;

                return (
                  <article className="entity-card" key={`${provider}/${model}`}>
                    <div className="entity-card-head">
                      <div className="row">
                        <h2 className="entity-name mono">
                          {provider} / {model}
                        </h2>
                        <Badge tone={statusTone(health)} dot>
                          {health.charAt(0).toUpperCase() + health.slice(1)}
                        </Badge>
                      </div>
                      <span className="caption tabular">
                        {[
                          avgAvail !== null
                            ? `${avgAvail.toFixed(2)}% availability`
                            : "No daily samples",
                          `Updated ${formatRelativeTime(svc.Updated)}`,
                        ].join(" · ")}
                      </span>
                    </div>

                    <div
                      className="uptime-strip"
                      aria-label={`14-day availability for ${provider}/${model}`}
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
                            ? `${day}: ${pct.toFixed(2)}%`
                            : `${day}: No data`;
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
                      <span className="caption">14 days ago</span>
                      <span className="caption">Today</span>
                    </div>

                    {ongoing && (
                      <div className="banner-warning" role="status">
                        <span>
                          Ongoing incident since{" "}
                          {formatDateTime(ongoing.Started)} ·{" "}
                          {String(ongoing.Impact || "Requests failed")}
                          {failures > 0
                            ? ` · ${failures} consecutive failure${failures === 1 ? "" : "s"}`
                            : ""}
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
          <article className="surface-card">
            <div className="card-header">
              <div>
                <h2>Alert rules ({rules.length})</h2>
                <p className="card-subtitle">
                  Anomaly, incident, budget, and retirement webhook rules.
                </p>
              </div>
              {canManage && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "monitor.configure" })}
                >
                  Replace rules
                </button>
              )}
            </div>
            {rules.length === 0 ? (
              <p className="caption">No monitoring alert rules configured.</p>
            ) : (
              <div className="scroll" tabIndex={0}>
                <table>
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Kind</th>
                      <th>Target</th>
                      <th className="cell-numeric">Threshold</th>
                      <th>Destination</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rules.map((r, idx) => (
                      <tr key={String(r.Name ?? idx)}>
                        <td className="cell-strong">{String(r.Name ?? "—")}</td>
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
                <h3>Public status publications ({publications.length})</h3>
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
                <h2>Webhook deliveries ({deliveries.length})</h2>
                <p className="card-subtitle">
                  Held deliveries preserve their original event ID for safe
                  replay.
                </p>
              </div>
              {canOperate("monitor.replay", permissions) && (
                <button
                  type="button"
                  className="small"
                  onClick={() => open({ action: "monitor.replay" })}
                >
                  Retry by event ID
                </button>
              )}
            </div>
            {deliveries.length === 0 ? (
              <p className="caption">No webhook deliveries recorded.</p>
            ) : (
              <div className="scroll" tabIndex={0}>
                <table>
                  <thead>
                    <tr>
                      <th>Event ID</th>
                      <th>Scope</th>
                      <th>Status</th>
                      <th className="cell-numeric">Attempts</th>
                      <th className="cell-actions">Actions</th>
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
                              {held ? "Held" : "Active / Sent"}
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
                                  Retry webhook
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
          <h2>Budget alerts</h2>
          {subBusy ? (
            <p className="caption mt-sm" role="status">
              Loading budget alerts…
            </p>
          ) : budgetAlerts && budgetAlerts.length > 0 ? (
            <div className="inset-list mt-md">
              {budgetAlerts.map((alert, idx) => (
                <BudgetAlertRow alert={alert} key={idx} />
              ))}
            </div>
          ) : (
            <EmptyState
              title="No budget alerts triggered"
              description="Budget threshold notifications appear here when workspace or key spend crosses a configured alert threshold."
            />
          )}
        </article>
      )}

      {tab === "audit" && (
        <article className="table-card">
          <div className="table-toolbar">
            <SearchInput
              id="filter-audit"
              label="Filter audit log"
              placeholder="Filter actor, action, target…"
              value={auditFilter}
              onChange={setAuditFilter}
            />
            <Badge>{filteredAudit.length} events</Badge>
          </div>
          {subBusy ? (
            <div className="surface-pad">
              <p className="caption" role="status">
                Loading audit log…
              </p>
            </div>
          ) : filteredAudit.length === 0 ? (
            <EmptyState
              title="No audit entries"
              description="Management actions in this workspace will appear in this audit trail."
            />
          ) : (
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Audit log table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Time</th>
                    <th>Actor</th>
                    <th>Action</th>
                    <th>Target</th>
                    <th>Outcome</th>
                    <th>Request ID</th>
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
    </>
  );
}
