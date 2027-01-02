// SPDX-License-Identifier: Apache-2.0
import { useEffect, useId, useRef, useState, type SubmitEvent } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDuration,
  formatMicroUSD,
  formatNumber,
  formatPercent,
  redactValue,
  statusTone,
} from "../format";
import { language, t } from "../i18n";
import { canOperate, execute, friendly, type Values } from "../operations";
import { ResultContent } from "../result";
import {
  Badge,
  EmptyState,
  FilterPills,
  RawJsonDetails,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import type { PageContext } from "./types";
import { useSelectedDetail } from "./use-selected-detail";

/* ==========================================================================
   Requests Page (Completely Redesigned + Playground + Shadow)
   ========================================================================== */

/** The Gateway limit on model aliases in one Playground comparison. */
const PLAYGROUND_MAX_ALIASES = 16;

/** The model aliases of a comma-separated Playground list, in listed order. */
function playgroundAliases(value: string): string[] {
  return value
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

/** The aliases that a Playground list repeats, in their listed order. */
function repeatedAliases(aliases: string[]): string[] {
  return [
    ...new Set(
      aliases.filter((alias, index) => aliases.indexOf(alias) !== index),
    ),
  ];
}

/** A comparable form of the set of aliases in a Playground list. */
function aliasSet(value: string): string {
  return [...new Set(playgroundAliases(value))].sort().join(",");
}

/** Whether one Shadow comparison group has recorded observations. */
function shadowHasObservations(stats: Values): boolean {
  return (
    typeof stats.Requests === "number" &&
    Number.isFinite(stats.Requests) &&
    stats.Requests > 0
  );
}

/** The error rate of one Shadow comparison group. */
function shadowErrorRate(stats: Values): number | undefined {
  if (!shadowHasObservations(stats)) return undefined;
  if (
    typeof stats.SuccessRate === "number" &&
    Number.isFinite(stats.SuccessRate)
  )
    return 1 - stats.SuccessRate;
  if (typeof stats.Successes === "number" && Number.isFinite(stats.Successes))
    return (Number(stats.Requests) - stats.Successes) / Number(stats.Requests);
  return undefined;
}

// A datetime-local value has no time zone offset. Date resolves a local time
// that a forward clock change skips to a nearby existing time, so serializing
// the value alone would send a different bound than the field shows. Compare
// the local parts with the entered text to reject a time that does not exist
// and to name the clock gap that skipped it.
const LOCAL_DATE_TIME =
  /^(\d{4,})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?$/;

interface LocalClockGap {
  start: Date;
  end: Date;
}

interface ParsedLocalDateTime {
  time: number;
  wall: Date;
  exists: boolean;
  gap?: LocalClockGap;
}

/** The local wall-clock interval that a forward clock change skips. */
function localClockGap(normalized: Date): LocalClockGap | undefined {
  const afterOffset = normalized.getTimezoneOffset();
  const endTime = normalized.getTime();
  let high = endTime;
  let low: number | undefined;
  for (let back = 1; back <= 48; back++) {
    const candidate = endTime - back * 3_600_000;
    if (new Date(candidate).getTimezoneOffset() !== afterOffset) {
      low = candidate;
      break;
    }
    high = candidate;
  }
  if (low === undefined) return undefined;
  while (high - low > 1) {
    const mid = Math.floor((low + high) / 2);
    if (new Date(mid).getTimezoneOffset() === afterOffset) high = mid;
    else low = mid;
  }
  const offsetBefore = new Date(high - 1).getTimezoneOffset();
  const offsetAfter = new Date(high).getTimezoneOffset();
  if (offsetAfter >= offsetBefore) return undefined;
  return {
    start: new Date(high - offsetBefore * 60_000),
    end: new Date(high - offsetAfter * 60_000),
  };
}

function parseLocalDateTime(value: string): ParsedLocalDateTime | undefined {
  const time = new Date(value).getTime();
  if (Number.isNaN(time)) return undefined;
  const match = LOCAL_DATE_TIME.exec(value);
  if (!match) return { time, wall: new Date(time), exists: true };
  const [, year, month, day, hour, minute, second = "0", fraction = "0"] =
    match;
  const milliseconds = Number(fraction.padEnd(3, "0").slice(0, 3));
  const wall = new Date(0);
  wall.setUTCFullYear(Number(year), Number(month) - 1, Number(day));
  wall.setUTCHours(Number(hour), Number(minute), Number(second), milliseconds);
  const date = new Date(time);
  const exists =
    date.getFullYear() === Number(year) &&
    date.getMonth() + 1 === Number(month) &&
    date.getDate() === Number(day) &&
    date.getHours() === Number(hour) &&
    date.getMinutes() === Number(minute) &&
    date.getSeconds() === Number(second) &&
    date.getMilliseconds() === milliseconds;
  if (exists) return { time, wall, exists };
  const gap = localClockGap(date);
  if (
    !gap ||
    wall.getTime() < gap.start.getTime() ||
    wall.getTime() >= gap.end.getTime()
  )
    return { time, wall, exists: false };
  return { time, wall, exists: false, gap };
}

type ShadowRangeError =
  | {
      key: "requests.nonexistentFrom" | "requests.nonexistentUntil";
      field: "from" | "until";
      time: Date;
      gapStart: Date;
      gapEnd: Date;
    }
  | {
      key: "requests.untilAfterFrom";
      field: "until";
    }
  | {
      key: "form.checkYourInputAndTry";
      field: "from" | "until";
    };

function shadowRangeErrorMessage(error: ShadowRangeError): string {
  if ("gapStart" in error) {
    const time = new Intl.DateTimeFormat(language(), {
      timeStyle: "short",
      timeZone: "UTC",
    });
    const boundary = new Intl.DateTimeFormat(language(), {
      dateStyle: "medium",
      timeStyle: "short",
      timeZone: "UTC",
    });
    return t(error.key, {
      time: time.format(error.time),
      gapStart: boundary.format(error.gapStart),
      gapEnd: boundary.format(error.gapEnd),
    });
  }
  return t(error.key);
}

function ShadowReport({ result }: { result: unknown }) {
  const report = asRecord(result);
  const primary = asRecord(report.Primary);
  const shadow = asRecord(report.Shadow);
  const rows: {
    label: string;
    value: (stats: Values) => string;
  }[] = [
    {
      label: t("common.requests"),
      value: (stats) => formatNumber(stats.Requests),
    },
    {
      label: t("requests.errorRate"),
      value: (stats) =>
        shadowHasObservations(stats)
          ? formatPercent(shadowErrorRate(stats))
          : t("requests.unavailable"),
    },
    {
      label: t("requests.latency"),
      value: (stats) =>
        shadowHasObservations(stats)
          ? formatDuration(stats.MeanDurationMS)
          : t("requests.unavailable"),
    },
    {
      label: t("common.tokens"),
      value: (stats) => formatNumber(stats.Tokens),
    },
    {
      label: t("requests.cost"),
      value: (stats) => {
        const cost = formatMicroUSD(stats.MicroUSD);
        return typeof stats.Unsettled === "number" && stats.Unsettled > 0
          ? t("requests.partialCost", { cost })
          : cost;
      },
    },
    {
      label: t("requests.unsettled"),
      value: (stats) => formatNumber(stats.Unsettled),
    },
  ];
  const empty =
    !shadowHasObservations(primary) && !shadowHasObservations(shadow);
  return (
    <div className="mt-md">
      {empty ? (
        <div role="status">
          <EmptyState
            title={t("requests.noComparableTraffic")}
            description={t("requests.noComparableTrafficHint")}
          />
        </div>
      ) : (
        <div
          className="scroll"
          tabIndex={0}
          role="region"
          aria-label={t("requests.shadowComparison")}
        >
          <table>
            <thead>
              <tr>
                <th scope="col" />
                <th scope="col" className="cell-numeric">
                  {t("requests.primary")}
                </th>
                <th scope="col" className="cell-numeric">
                  {t("requests.shadow")}
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.label}>
                  <th scope="row">{row.label}</th>
                  <td className="cell-numeric">{row.value(primary)}</td>
                  <td className="cell-numeric">{row.value(shadow)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <RawJsonDetails value={redactValue(result)} />
    </div>
  );
}

export function RequestsPage({
  requestedTab,
  setTab,
  session,
  permissions,
  data,
  dataFailed = false,
  dataError = "",
  initialOptions,
  open,
  refresh,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<
    "all" | "failed" | "unsettled" | "cached"
  >("all");
  const [reconciled, setReconciled] = useState<{
    data: unknown;
    byId: Map<string, Values>;
  }>(() => ({ data, byId: new Map() }));
  const requestedId = initialOptions?.requestId;
  const {
    selectedId,
    detail: traceDetail,
    busy: traceBusy,
    error: traceError,
    load: loadTrace,
    selectWithoutFetch,
  } = useSelectedDetail<{ row: Values; data: unknown }>(
    data,
    requestedId ?? "",
    async (id) => ({
      row: asRecord((await execute(session, "request.get", { ID: id })).data),
      data,
    }),
  );
  const trace = traceDetail?.row ?? null;
  const inspectorRef = useRef<HTMLElement>(null);
  const inspectorId = useId();

  // Playground state
  const pgTokenRef = useRef<HTMLInputElement>(null);
  const pgAliasesRef = useRef<HTMLInputElement>(null);
  const pgTextRef = useRef<HTMLTextAreaElement>(null);
  const pgConfirmRef = useRef<HTMLInputElement>(null);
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
  const [shadowRange, setShadowRange] = useState({ from: "", to: "" });
  const [shadowInput, setShadowInput] = useState<Values | null>(null);
  const [shadowRangeError, setShadowRangeError] =
    useState<ShadowRangeError | null>(null);
  const shadowFromRef = useRef<HTMLInputElement>(null);
  const shadowToRef = useRef<HTMLInputElement>(null);
  const shadowErrorId = useId();
  const [shadowReply, setShadowReply] = useState<{
    session: PageContext["session"];
    data: unknown;
    result: unknown;
    error: string;
  } | null>(null);
  // A new log snapshot invalidates the report before the refresh effect runs.
  const currentReply =
    shadowReply?.session === session && shadowReply.data === data
      ? shadowReply
      : null;
  const shadowBusy = shadowInput !== null && !currentReply;

  useEffect(() => {
    if (!shadowInput) return;
    const controller = new AbortController();
    const { signal } = controller;
    execute(session, "shadow.compare", shadowInput, signal)
      .then(({ data: result }) => {
        if (!signal.aborted)
          setShadowReply({ session, data, result, error: "" });
      })
      .catch((err) => {
        if (!signal.aborted)
          setShadowReply({ session, data, result: null, error: friendly(err) });
      });
    return () => controller.abort();
  }, [session, data, shadowInput]);

  const rows = asArray<Values>(data);
  // A trace fetched after the current list snapshot can report a newer outcome
  // for the same request. Keep those outcomes for the list snapshot so a
  // selection change does not discard them, and drop them on a list refresh;
  // an older trace never overrides a refreshed list.
  const traceId = trace ? String(trace.ID ?? "") : "";
  const newerTrace =
    trace && traceId && traceDetail?.data === data ? trace : null;
  if (newerTrace && traceId) {
    if (reconciled.data !== data) {
      setReconciled({ data, byId: new Map([[traceId, newerTrace]]) });
    } else if (reconciled.byId.get(traceId) !== newerTrace) {
      const byId = new Map(reconciled.byId);
      byId.set(traceId, newerTrace);
      setReconciled({ data, byId });
    }
  }

  const reconciledById = reconciled.data === data ? reconciled.byId : null;
  const displayRows =
    reconciledById && reconciledById.size > 0
      ? rows.map((row) => {
          const newer = reconciledById.get(String(row.ID ?? ""));
          return newer ? { ...row, ...newer } : row;
        })
      : rows;
  const canUse = canOperate("playground", permissions);

  const { tabs, active: tab } = pageTabs(requestedTab, [
    { id: "log", label: t("requests.requestLog") },
    ...(canUse
      ? [{ id: "playground" as const, label: t("requests.playground") }]
      : []),
    { id: "shadow", label: t("requests.shadowComparison") },
  ]);

  useEffect(() => {
    if (requestedId) loadTrace(requestedId);
  }, [requestedId]);

  function selectRequest(id: string) {
    loadTrace(id);
    if (window.innerWidth <= 1023) {
      inspectorRef.current?.scrollIntoView({
        behavior: "smooth",
        block: "start",
      });
    }
  }

  const query = filter.trim().toLowerCase();
  const matches = displayRows.filter((row) => {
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

  const selectedMatch = matches.find(
    (row) => String(row.ID ?? "") === selectedId,
  );
  // Agent run links can open a trace before it appears in the request log.
  const directLookup =
    Boolean(requestedId) &&
    selectedId === requestedId &&
    !query &&
    statusFilter === "all";

  useEffect(() => {
    if (directLookup || matches.length === 0 || selectedMatch) return;
    selectWithoutFetch(String(matches[0].ID ?? ""), selectedId);
  }, [directLookup, matches, selectedMatch, selectedId, selectWithoutFetch]);

  const showSelectedDetail = Boolean(selectedMatch) || directLookup;
  const selectedTrace =
    showSelectedDetail && trace && String(trace.ID ?? "") === selectedId
      ? trace
      : null;
  const activeRow =
    selectedTrace ?? selectedMatch ?? (directLookup ? null : matches[0]);
  const showInspector = Boolean(activeRow) || showSelectedDetail;
  const inspectedId = String(activeRow?.ID ?? selectedId);
  const inspectorLabel = inspectedId
    ? t("requests.requestTrace", { id: inspectedId })
    : t("common.requests");
  const attempts = asArray<Values>(activeRow?.Attempts);
  // A refresh can revoke eligibility before it replaces the visible trace.
  const settlementId =
    activeRow?.ReconciliationEligible === true &&
    (!selectedMatch || selectedMatch.ReconciliationEligible === true) &&
    typeof activeRow.ID === "string"
      ? activeRow.ID
      : "";

  function resetFilters() {
    setFilter("");
    setStatusFilter("all");
    document.getElementById("filter-requests")?.focus();
  }

  function updatePlaygroundModels(value: string) {
    // The authorization covers the calls to the aliases that were listed when
    // the operator gave it. A different set of aliases needs a new one. Editing
    // the spacing, an empty entry or the order keeps the same set.
    if (aliasSet(value) !== aliasSet(pgModels)) setPgConfirm(false);
    setPgModels(value);
  }

  function updatePlaygroundToken(value: string) {
    // The authorization covers the key that is charged, so editing it needs a
    // new authorization.
    if (value !== pgToken) setPgConfirm(false);
    setPgToken(value);
  }

  function updatePlaygroundText(value: string) {
    // The authorization covers the exact prompt that is sent, so editing it
    // needs a new authorization.
    if (value !== pgText) setPgConfirm(false);
    setPgText(value);
  }

  // Local validation can push the focused submit button out of view, so keep
  // focus on the invalid field and remove any earlier comparison result.
  function rejectPlayground(message: string, field: HTMLElement | null) {
    setPgError(message);
    setPgResult(null);
    field?.focus();
  }

  async function runPlayground(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const list = playgroundAliases(pgModels);
    if (!pgToken) {
      rejectPlayground(t("requests.provideAVirtualApiKey"), pgTokenRef.current);
      return;
    }
    if (list.length === 0) {
      rejectPlayground(
        t("requests.provideAVirtualApiKey"),
        pgAliasesRef.current,
      );
      return;
    }
    if (!pgText.trim()) {
      rejectPlayground(t("requests.provideAVirtualApiKey"), pgTextRef.current);
      return;
    }
    if (list.length > PLAYGROUND_MAX_ALIASES) {
      rejectPlayground(t("requests.modelAliasLimit"), pgAliasesRef.current);
      return;
    }
    const repeated = repeatedAliases(list);
    if (repeated.length > 0) {
      rejectPlayground(
        t("requests.duplicateModelAliases", { aliases: repeated.join(", ") }),
        pgAliasesRef.current,
      );
      return;
    }
    if (!pgConfirm) {
      rejectPlayground(
        t("requests.authorizeTheseCallsAndCharges"),
        pgConfirmRef.current,
      );
      return;
    }
    setPgBusy(true);
    setPgError("");
    // A comparison of the earlier aliases must not stay under a new one.
    setPgResult(null);
    try {
      const res = await execute(session, "playground", {
        Token: pgToken,
        Models: list,
        Text: pgText,
        Confirm: true,
      });
      setPgResult({ data: res.data, id: res.id });
      refresh();
    } catch (err) {
      setPgError(friendly(err));
    } finally {
      setPgBusy(false);
    }
  }

  function updateShadowRange(range: typeof shadowRange) {
    if (range.from === shadowRange.from && range.to === shadowRange.to) return;
    setShadowRange(range);
    setShadowInput(null);
    setShadowReply(null);
    setShadowRangeError(null);
  }

  function runShadowCompare(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setShadowReply(null);
    setShadowInput(null);
    setShadowRangeError(null);
    const from = shadowRange.from
      ? parseLocalDateTime(shadowRange.from)
      : undefined;
    if (shadowRange.from && !from) {
      setShadowRangeError({
        key: "form.checkYourInputAndTry",
        field: "from",
      });
      shadowFromRef.current?.focus();
      return;
    }
    if (from && !from.exists) {
      if (!from.gap) {
        setShadowRangeError({
          key: "form.checkYourInputAndTry",
          field: "from",
        });
        shadowFromRef.current?.focus();
        return;
      }
      setShadowRangeError({
        key: "requests.nonexistentFrom",
        field: "from",
        time: from.wall,
        gapStart: from.gap.start,
        gapEnd: from.gap.end,
      });
      shadowFromRef.current?.focus();
      return;
    }
    const to = shadowRange.to ? parseLocalDateTime(shadowRange.to) : undefined;
    if (shadowRange.to && !to) {
      setShadowRangeError({
        key: "form.checkYourInputAndTry",
        field: "until",
      });
      shadowToRef.current?.focus();
      return;
    }
    if (to && !to.exists) {
      if (!to.gap) {
        setShadowRangeError({
          key: "form.checkYourInputAndTry",
          field: "until",
        });
        shadowToRef.current?.focus();
        return;
      }
      setShadowRangeError({
        key: "requests.nonexistentUntil",
        field: "until",
        time: to.wall,
        gapStart: to.gap.start,
        gapEnd: to.gap.end,
      });
      shadowToRef.current?.focus();
      return;
    }
    if (from && to && from.time >= to.time) {
      setShadowRangeError({
        key: "requests.untilAfterFrom",
        field: "until",
      });
      shadowToRef.current?.focus();
      return;
    }
    const input: Values = {};
    if (from) input.From = new Date(from.time).toISOString();
    if (to) input.To = new Date(to.time).toISOString();
    setShadowInput(input);
  }

  const shadowErrorMessage = shadowRangeError
    ? shadowRangeErrorMessage(shadowRangeError)
    : currentReply?.error;
  const invalidShadowBound = shadowRangeError?.field;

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
        {tab === "log" && (
          <div className={showInspector ? "master-detail" : undefined}>
            {dataFailed && (
              <p className="notice" role="alert">
                {dataError || t("form.couldNotVerifyTheResult")}
              </p>
            )}
            {rows.length === 0 ? (
              dataFailed ? null : (
                <EmptyState
                  title={t("common.noRecordsYet")}
                  description={
                    canUse
                      ? t("requests.sendAnInferenceRequestTo")
                      : t("requests.sendAnInferenceRequestToV1")
                  }
                />
              )
            ) : (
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
                {matches.length > 0 ? (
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
                          const route =
                            row.Provider && row.Model
                              ? `${String(row.Provider)} / ${String(row.Model)}`
                              : String(row.Provider || row.Model || "—");
                          return (
                            <tr
                              key={id}
                              aria-selected={isSelected}
                              className={
                                isSelected
                                  ? "row-clickable row-selected"
                                  : "row-clickable"
                              }
                              onClick={() => selectRequest(id)}
                            >
                              <td className="cell-mono">
                                <button
                                  type="button"
                                  className="row-select-btn mono"
                                  aria-label={t("requests.inspect", { id })}
                                  aria-pressed={isSelected}
                                  aria-controls={
                                    showInspector ? inspectorId : undefined
                                  }
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    selectRequest(id);
                                  }}
                                >
                                  {id}
                                </button>
                              </td>
                              <td className="cell-mono">
                                {row.Alias
                                  ? `${String(row.Alias)} → ${route}`
                                  : route}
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
                ) : (
                  <div role="status">
                    <EmptyState
                      title={t("requests.noMatchingRequests")}
                      description={t("requests.clearSearchAndStatusFilter")}
                      action={
                        <button type="button" onClick={resetFilters}>
                          {t("requests.resetFilters")}
                        </button>
                      }
                    />
                  </div>
                )}
              </article>
            )}

            {showInspector && (
              <article
                ref={inspectorRef}
                id={inspectorId}
                className="surface-card inspector-panel"
                role="region"
                aria-live="polite"
                aria-label={inspectorLabel}
              >
                {showSelectedDetail && traceBusy ? (
                  <p className="caption" role="status">
                    {t("requests.loadingRequestTrace")}
                  </p>
                ) : showSelectedDetail && traceError ? (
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
                      {Boolean(activeRow.Unsettled) ? (
                        <Badge tone={BadgeTone.Warning}>
                          {t("requests.unsettled")}
                        </Badge>
                      ) : (
                        <strong className="tabular">
                          {formatMicroUSD(activeRow.MicroUSD)}
                        </strong>
                      )}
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
                          // A Realtime session upgrades with HTTP 101 and ends
                          // without an error code; the gateway records the
                          // upgrade as a successful attempt.
                          const ok =
                            (att.Code ?? "") === "" &&
                            ((code >= 200 && code < 300) || code === 101);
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
                                  {typeof att.Code === "string" &&
                                    att.Code !== "" && (
                                      <Badge mono>{att.Code}</Badge>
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
                        {settlementId &&
                          canOperate("usage.reconcile", permissions) && (
                            <button
                              type="button"
                              className="small"
                              onClick={() =>
                                open({
                                  action: "usage.reconcile",
                                  initial: { ID: settlementId },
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
            )}
          </div>
        )}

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
                  onClick={() =>
                    open({
                      action: "estimate",
                      initial: { "Model?": pgModels, Text: pgText },
                    })
                  }
                >
                  {t("common.estimateCost")}
                </button>
              </div>
              <form onSubmit={runPlayground}>
                <div className="form-grid-2">
                  <label>
                    <span>{t("requests.virtualApiKey")}</span>
                    <input
                      ref={pgTokenRef}
                      type="password"
                      required
                      autoComplete="off"
                      placeholder={t("requests.pasteAVirtualKeyToken")}
                      value={pgToken}
                      onChange={(e) => updatePlaygroundToken(e.target.value)}
                    />
                  </label>
                  <label>
                    <span>{t("requests.modelAliasesCommaSeparated")}</span>
                    <input
                      ref={pgAliasesRef}
                      required
                      spellCheck={false}
                      placeholder="coding-primary, fast-triage"
                      value={pgModels}
                      onChange={(e) => updatePlaygroundModels(e.target.value)}
                    />
                  </label>
                </div>
                <label>
                  <span>{t("common.input")}</span>
                  <textarea
                    ref={pgTextRef}
                    required
                    placeholder={t("requests.enterAPromptToCompare")}
                    value={pgText}
                    onChange={(e) => updatePlaygroundText(e.target.value)}
                  />
                </label>
                <label className="field-check">
                  <span>{t("requests.iAuthorizeTheseCallsAnd")}</span>
                  <input
                    ref={pgConfirmRef}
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
                  ref={shadowFromRef}
                  value={shadowRange.from}
                  aria-invalid={invalidShadowBound === "from" || undefined}
                  aria-describedby={
                    shadowRangeError && invalidShadowBound === "from"
                      ? shadowErrorId
                      : undefined
                  }
                  onChange={(e) =>
                    updateShadowRange({ ...shadowRange, from: e.target.value })
                  }
                />
              </label>
              <label className="compact-field">
                <span>{t("requests.untilOptional")}</span>
                <input
                  type="datetime-local"
                  ref={shadowToRef}
                  value={shadowRange.to}
                  aria-invalid={invalidShadowBound === "until" || undefined}
                  aria-describedby={
                    shadowRangeError && invalidShadowBound === "until"
                      ? shadowErrorId
                      : undefined
                  }
                  onChange={(e) =>
                    updateShadowRange({ ...shadowRange, to: e.target.value })
                  }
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
            {shadowErrorMessage && (
              <p
                className="notice mt-md"
                role="alert"
                id={shadowRangeError ? shadowErrorId : undefined}
              >
                {shadowErrorMessage}
              </p>
            )}
            {currentReply && currentReply.result !== null && (
              <ShadowReport result={currentReply.result} />
            )}
          </article>
        )}
      </SubTabs>
    </>
  );
}
