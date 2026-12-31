// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import {
  asArray,
  BadgeTone,
  formatDateTime,
  formatDuration,
  formatNumber,
  isZeroTime,
  statusTone,
} from "../format";
import { t } from "../i18n";
import { pageDefinition } from "../navigation";
import { canOperate, execute, type Values } from "../operations";
import {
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
} from "../ui";
import type { PageContext } from "./types";
import { useSelectedDetail } from "./use-selected-detail";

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
