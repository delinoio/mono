// SPDX-License-Identifier: Apache-2.0
import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
import {
  asArray,
  asRecord,
  dateTimeInputValue,
  formatDateTime,
  formatDecimal,
  formatMicroUSD,
  formatNumber,
  statusTone,
} from "../format";
import { type MessageKey, plural, t } from "../i18n";
import {
  canOperate,
  execute,
  friendly,
  supports,
  type Values,
} from "../operations";
import { usageDimensions, type UsageDimension } from "../usage-report";
import {
  Badge,
  EmptyState,
  KpiCard,
  RawJsonDetails,
  pageTabs,
  SubTabs,
} from "../ui";
import type { PageContext } from "./types";

/* ==========================================================================
   Usage Page (Completely Redesigned)
   ========================================================================== */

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

// Ledger amounts are 64-bit integers. Keep them as BigInt while summing so that
// small additions survive after the total leaves the safe integer range.
function exactInteger(value: unknown): bigint {
  return typeof value === "number" && Number.isInteger(value)
    ? BigInt(value)
    : 0n;
}

function recordCost(r: Values) {
  return exactInteger(r.MicroUSD);
}

// A record nests its counts under Usage. Input and Output already include the
// Cached and Reasoning subsets, so their sum matches usage.get.
function recordTokens(r: Values) {
  const usage = asRecord(r.Usage);
  return exactInteger(usage.Input) + exactInteger(usage.Output);
}

// A datetime-local value has no time zone offset. Date resolves a local time
// that a forward clock change skips to a nearby existing time, so parsing the
// value alone would send a different bound than the field shows. Compare the
// local parts with the entered text to identify a time that does not exist.
function parseLocalDateTime(
  value: string,
): { time: number; exists: boolean } | undefined {
  const time = new Date(value).getTime();
  if (Number.isNaN(time)) return undefined;
  const match =
    /^(\d{4,})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?$/.exec(
      value,
    );
  if (!match) return { time, exists: true };
  const date = new Date(time);
  const [, year, month, day, hour, minute, second = "0", fraction = "0"] =
    match;
  const milliseconds = Number(fraction.padEnd(3, "0").slice(0, 3));
  const exists =
    date.getFullYear() === Number(year) &&
    date.getMonth() + 1 === Number(month) &&
    date.getDate() === Number(day) &&
    date.getHours() === Number(hour) &&
    date.getMinutes() === Number(minute) &&
    date.getSeconds() === Number(second) &&
    date.getMilliseconds() === milliseconds;
  return { time, exists };
}

// A draft is local text until Apply. Keep a submitted instant separately from
// its display text because the same local hour can occur twice.
type UsageBound = string | { instant: string };

function boundInput(bound: UsageBound) {
  return typeof bound === "string"
    ? bound
    : dateTimeInputValue(bound.instant, { seconds: true });
}

function parseBound(bound: UsageBound) {
  return typeof bound === "string"
    ? parseLocalDateTime(bound)
    : { time: Date.parse(bound.instant), exists: true };
}

function matchesAppliedBound(bound: UsageBound, applied: string | undefined) {
  if (!bound) return !applied;
  if (!applied) return false;
  const parsed = parseBound(bound);
  return parsed?.exists === true && parsed.time === Date.parse(applied);
}

export function UsagePage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  usage,
  open,
}: PageContext) {
  const [from, setFrom] = useState<UsageBound>("");
  const [to, setTo] = useState<UsageBound>("");
  const fromInput = useRef<HTMLInputElement>(null);
  const untilInput = useRef<HTMLInputElement>(null);
  const ledger = useRef<HTMLDivElement>(null);
  const inspectButtons = useRef(new Map<string, HTMLButtonElement>());
  const focusedLedgerAction = useRef<{
    control: HTMLElement;
    requestId: string;
  } | null>(null);
  const dateErrorID = useId();
  const [dateError, setDateError] = useState<
    | "usage.completeFrom"
    | "usage.completeUntil"
    | "usage.nonexistentFrom"
    | "usage.nonexistentUntil"
    | "usage.untilAfterFrom"
  >();
  const [provider, setProvider] = useState("");
  const [groupBy, setGroupBy] = useState<UsageDimension>("model");
  const report = usage?.report;
  const appliedQuery = report?.query;
  const hasAppliedFilters = Boolean(
    appliedQuery?.from || appliedQuery?.to || appliedQuery?.provider,
  );
  // Dialogs refine the displayed report independently of unsubmitted edits.
  const initialDates = {
    "From?": appliedQuery?.from ?? "",
    "To?": appliedQuery?.to ?? "",
  };
  const appliedProvider = appliedQuery?.provider ?? "";
  const records = report?.records ?? asArray<Values>(data);
  const unapplied =
    !matchesAppliedBound(from, appliedQuery?.from) ||
    !matchesAppliedBound(to, appliedQuery?.to) ||
    provider.trim() !== appliedProvider;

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
      label: t("usage.usageRecords", { count: formatNumber(records.length) }),
    },
    ...(supports("billing.get")
      ? [{ id: "billing" as const, label: t("usage.billingReconciliation") }]
      : []),
  ]);

  let totalMicroUsd = 0n;
  let totalTokens = 0n;
  let unsettledCount = 0;
  let unpricedCount = 0;
  for (const r of records) {
    totalMicroUsd += recordCost(r);
    totalTokens += recordTokens(r);
    if (r.Basis === UsageBasis.Unknown) {
      unpricedCount++;
    }
    if (r.Basis === UsageBasis.Unknown || r.Basis === UsageBasis.Estimated) {
      unsettledCount++;
    }
  }

  // Group the applied report records locally for dimensions other than the
  // one that produced the server totals.
  const localGroups = new Map<
    string,
    {
      key: string;
      requests: number;
      tokens: bigint;
      microUsd: bigint;
      unpriced: number;
    }
  >();
  for (const r of records) {
    const value = r[usageDimensions[groupBy]];
    const dimKey = typeof value === "string" ? value : "";
    const cur = localGroups.get(dimKey) ?? {
      key: dimKey,
      requests: 0,
      tokens: 0n,
      microUsd: 0n,
      unpriced: 0,
    };
    cur.requests += 1;
    cur.tokens += recordTokens(r);
    cur.microUsd += recordCost(r);
    if (r.Basis === UsageBasis.Unknown) {
      cur.unpriced += 1;
    }
    localGroups.set(dimKey, cur);
  }

  const serverGroups =
    report?.query.groupBy === groupBy
      ? Object.entries(asRecord(report.totals.Groups)).map(([k, v]) => {
          const item = asRecord(v);
          return {
            key: k,
            requests: typeof item.Requests === "number" ? item.Requests : 0,
            tokens: exactInteger(item.Tokens),
            microUsd: exactInteger(item.MicroUSD),
            unpriced: typeof item.Unpriced === "number" ? item.Unpriced : 0,
          };
        })
      : [];

  const breakdownRows = (
    serverGroups.length > 0 ? serverGroups : Array.from(localGroups.values())
  ).sort((a, b) => {
    if (a.microUsd !== b.microUsd) return a.microUsd > b.microUsd ? -1 : 1;
    return b.requests - a.requests;
  });

  const totals = report?.totals;
  const summarySpend =
    typeof totals?.MicroUSD === "number"
      ? exactInteger(totals.MicroUSD)
      : totalMicroUsd;
  const summaryTokens =
    typeof totals?.Tokens === "number"
      ? exactInteger(totals.Tokens)
      : totalTokens;
  const summaryRequests =
    typeof totals?.Requests === "number" ? totals.Requests : records.length;
  const summaryUnpriced =
    typeof totals?.Unpriced === "number" ? totals.Unpriced : unpricedCount;

  function applyFilters(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const fromField = fromInput.current;
    const untilField = untilInput.current;
    if (!fromField || !untilField || usage?.loading) return;

    // An incomplete native date can have the same empty value as a cleared field.
    // Check the live inputs here so the form can show a localized error.
    const fromDate = parseBound(from);
    const untilDate = parseBound(to);
    if (fromField.validity.badInput || (from && !fromDate)) {
      setDateError("usage.completeFrom");
      fromField.focus();
      return;
    }
    if (untilField.validity.badInput || (to && !untilDate)) {
      setDateError("usage.completeUntil");
      untilField.focus();
      return;
    }
    if (fromDate && !fromDate.exists) {
      setDateError("usage.nonexistentFrom");
      fromField.focus();
      return;
    }
    if (untilDate && !untilDate.exists) {
      setDateError("usage.nonexistentUntil");
      untilField.focus();
      return;
    }
    if (fromDate && untilDate && fromDate.time >= untilDate.time) {
      setDateError("usage.untilAfterFrom");
      untilField.focus();
      return;
    }

    setDateError(undefined);
    const submittedFrom = fromDate ? new Date(fromDate.time).toISOString() : "";
    const submittedTo = untilDate ? new Date(untilDate.time).toISOString() : "";
    // Commit the fields now so a delayed reply cannot overwrite later edits.
    setFrom(submittedFrom ? { instant: submittedFrom } : "");
    setTo(submittedTo ? { instant: submittedTo } : "");
    usage?.submit({
      from: submittedFrom,
      to: submittedTo,
      provider: provider.trim(),
      groupBy,
    });
  }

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

  function ledgerFocusTarget(requestId: string): HTMLElement | null {
    const inspect = inspectButtons.current.get(requestId);
    if (inspect?.isConnected) return inspect;
    if (ledger.current?.isConnected) return ledger.current;
    return document.getElementById("title");
  }

  // A refresh can remove the row action that currently has keyboard focus,
  // such as Settle after the request becomes ineligible. Keep focus in the
  // ledger instead of letting the browser move it to the document body.
  useLayoutEffect(() => {
    const previous = focusedLedgerAction.current;
    if (!previous || previous.control.isConnected) return;
    focusedLedgerAction.current = null;
    if (document.activeElement !== document.body) return;
    ledgerFocusTarget(previous.requestId)?.focus({ preventScroll: true });
  }, [records]);

  const canReconcile = canOperate("usage.reconcile", permissions);
  const canSetBilling = canOperate("billing.set", permissions);
  const invalidFrom =
    dateError === "usage.completeFrom" || dateError === "usage.nonexistentFrom";
  const invalidUntil =
    dateError === "usage.completeUntil" ||
    dateError === "usage.nonexistentUntil" ||
    dateError === "usage.untilAfterFrom";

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
          <form className="filter-bar" noValidate onSubmit={applyFilters}>
            <label className="compact-field">
              <span>{t("usage.from")}</span>
              <input
                type="datetime-local"
                ref={fromInput}
                value={boundInput(from)}
                onChange={(e) => setFrom(e.target.value)}
                aria-invalid={invalidFrom || undefined}
                aria-describedby={invalidFrom ? dateErrorID : undefined}
              />
            </label>
            <label className="compact-field">
              <span>{t("usage.until")}</span>
              <input
                type="datetime-local"
                ref={untilInput}
                value={boundInput(to)}
                onChange={(e) => setTo(e.target.value)}
                aria-invalid={invalidUntil || undefined}
                aria-describedby={invalidUntil ? dateErrorID : undefined}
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
              <button type="submit" className="small" disabled={usage?.loading}>
                {usage?.loading ? t("usage.loading") : t("usage.apply")}
              </button>
              <button
                type="button"
                className="ghost small"
                onClick={() =>
                  open({
                    action: "usage.get",
                    initialDates,
                    initial: {
                      "Provider?": appliedProvider,
                      "GroupBy?": groupBy,
                    },
                  })
                }
              >
                {t("usage.advanced")}
              </button>
            </div>
          </form>
        )}

        {dateError && tab !== "billing" && (
          <p className="notice" id={dateErrorID} role="alert">
            {t(dateError)}
          </p>
        )}

        {unapplied && tab !== "billing" && (
          <p className="notice" role="status">
            {t("usage.filtersUnapplied")}
          </p>
        )}

        {tab === "breakdown" && (
          <>
            <div className="kpi-grid">
              <KpiCard
                label={t("usage.totalSpend")}
                value={
                  summaryUnpriced > 0
                    ? t("usage.partialCost", {
                        cost: formatMicroUSD(summarySpend),
                      })
                    : formatMicroUSD(summarySpend)
                }
                caption={[
                  t("usage.usdSettledAndEstimated"),
                  summaryUnpriced > 0 &&
                    plural("usage.unpricedRequests", summaryUnpriced),
                ]
                  .filter(Boolean)
                  .join(" · ")}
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
                    ? t("usage.estimatedUnsettled", {
                        unsettledCount: formatNumber(unsettledCount),
                      })
                    : t("usage.allSettled")
                }
                icon="M2 12h4l3-7 4 14 3-7h6"
              />
            </div>

            {breakdownRows.length === 0 ? (
              <EmptyState
                title={t(
                  hasAppliedFilters
                    ? "usage.noMatchingUsageRecords"
                    : "usage.noUsageRecordedYet",
                )}
                description={t(
                  hasAppliedFilters
                    ? "usage.changeOrClearFilters"
                    : "usage.usageBreakdownsAppearHereOnce",
                )}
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
                        const label =
                          row.key === ""
                            ? t("usage.groupNotRecorded")
                            : row.key;
                        const pct =
                          summarySpend > 0n
                            ? Math.min(
                                100,
                                (Number(row.microUsd) / Number(summarySpend)) *
                                  100,
                              )
                            : 0;
                        // An unpriced group has no verified charge, so reserve
                        // the unqualified zero amount for a known zero.
                        const cost =
                          row.unpriced > 0
                            ? row.unpriced === row.requests
                              ? t("usage.unpriced")
                              : t("usage.partialCost", {
                                  cost: formatMicroUSD(row.microUsd),
                                })
                            : formatMicroUSD(row.microUsd);
                        return (
                          <tr key={row.key}>
                            <td className="cell-mono cell-strong">{label}</td>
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
                                    key: label,
                                    value: formatDecimal(pct, 1),
                                  })}
                                />
                                <span className="caption tabular">
                                  {formatDecimal(pct, 1)}%
                                </span>
                              </div>
                            </td>
                            <td className="cell-numeric cell-strong">{cost}</td>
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
                    onClick={() =>
                      open({
                        action: "usage.list",
                        initialDates,
                        initial: { "Provider?": appliedProvider },
                      })
                    }
                  >
                    {t("usage.filterDialog")}
                  </button>
                </div>
              </div>
              <div
                ref={ledger}
                className="scroll"
                tabIndex={0}
                role="region"
                aria-label={t("usage.usageRecordsTable")}
              >
                <table>
                  <thead>
                    <tr>
                      <th>{t("usage.time")}</th>
                      <th>{t("usage.requestId")}</th>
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
                      const reqId = String(row.ID ?? "");
                      return (
                        <tr key={reqId || index}>
                          <td className="tabular">
                            {formatDateTime(row.At, {
                              year: "numeric",
                              second: "2-digit",
                            })}
                          </td>
                          <td className="cell-mono">{reqId || "—"}</td>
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
                              {canReconcile &&
                                reqId &&
                                row.ReconciliationEligible === true && (
                                  <button
                                    type="button"
                                    className="link"
                                    aria-label={t("usage.settleRequest", {
                                      id: reqId,
                                    })}
                                    onFocus={(event) => {
                                      focusedLedgerAction.current = {
                                        control: event.currentTarget,
                                        requestId: reqId,
                                      };
                                    }}
                                    onClick={() =>
                                      open({
                                        action: "usage.reconcile",
                                        initial: { ID: reqId },
                                        focusFallback: () =>
                                          ledgerFocusTarget(reqId),
                                      })
                                    }
                                  >
                                    {t("usage.settle")}
                                  </button>
                                )}
                              <button
                                type="button"
                                className="link"
                                ref={(node) => {
                                  if (!reqId) return;
                                  if (node)
                                    inspectButtons.current.set(reqId, node);
                                  else inspectButtons.current.delete(reqId);
                                }}
                                aria-label={
                                  reqId
                                    ? t("usage.inspect", { id: reqId })
                                    : undefined
                                }
                                onFocus={(event) => {
                                  focusedLedgerAction.current = {
                                    control: event.currentTarget,
                                    requestId: reqId,
                                  };
                                }}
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
