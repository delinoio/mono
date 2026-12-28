// SPDX-License-Identifier: Apache-2.0
import { useEffect, useEffectEvent, useState } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatDateTime,
  formatDecimal,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  healthLabel,
  isZeroTime,
  statusTone,
} from "../format";
import { plural, t } from "../i18n";
import { canOperate, execute, friendly, type Values } from "../operations";
import {
  Badge,
  EmptyState,
  KpiCard,
  SearchInput,
  pageTabs,
  SubTabs,
} from "../ui";
import type { PageContext } from "./types";

function useHealthList(
  action: "budget.alerts" | "audit.list",
  { session, data }: Pick<PageContext, "session" | "data">,
  active: boolean,
  allowed = true,
) {
  const [attempt, setAttempt] = useState(0);
  const [list, setList] = useState<{
    rows: Values[] | null;
    loading: boolean;
    error: string;
  }>({ rows: null, loading: true, error: "" });

  // Open lazily and retry an unsuccessful first load on return. Once opened,
  // the list follows page refreshes even while another tab is selected.
  const openList = useEffectEvent(() => {
    if (attempt === 0 || (list.rows === null && list.error)) {
      setAttempt(attempt + 1);
    }
  });
  useEffect(() => {
    if (active && allowed) openList();
  }, [active, allowed]);

  useEffect(() => {
    if (!allowed || attempt === 0) return;
    const controller = new AbortController();
    const { signal } = controller;
    setList((previous) => ({ ...previous, loading: true, error: "" }));
    execute(session, action, {}, signal)
      .then(({ data }) => {
        if (signal.aborted) return;
        setList({ rows: asArray<Values>(data), loading: false, error: "" });
      })
      .catch((error) => {
        if (signal.aborted) return;
        setList((previous) => ({
          ...previous,
          loading: false,
          error: friendly(error),
        }));
      });
    return () => controller.abort();
  }, [session, data, action, allowed, attempt]);

  return list;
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

export function HealthPage(context: PageContext) {
  const { requestedTab, setTab, session, permissions, data, open } = context;
  const [monitorData, setMonitorData] = useState<Values | null>(null);
  // The reason of the last failed monitor.get. A later failure keeps the data
  // of an earlier reply.
  const [monitorError, setMonitorError] = useState("");
  const [auditFilter, setAuditFilter] = useState("");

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

  const {
    rows: budgetAlerts,
    loading: budgetLoading,
    error: budgetError,
  } = useHealthList("budget.alerts", context, tab === "budgets");
  const {
    rows: auditLogs,
    loading: auditLoading,
    error: auditError,
  } = useHealthList("audit.list", context, tab === "audit", canAudit);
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
  const auditLoaded = auditLogs !== null && !auditLoading && !auditError;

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
            {budgetLoading && (
              <p className="caption mt-sm" role="status">
                {t("monitoring.loadingBudgetAlerts")}
              </p>
            )}
            {budgetAlerts && budgetAlerts.length > 0 && (
              <div className="inset-list mt-md">
                {budgetAlerts.map((alert, idx) => (
                  <BudgetAlertRow alert={alert} key={idx} />
                ))}
              </div>
            )}
            {budgetAlerts?.length === 0 && !budgetLoading && !budgetError && (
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
              {(filteredAudit.length > 0 || auditLoaded) && (
                <Badge>
                  {plural("monitoring.events", filteredAudit.length)}
                </Badge>
              )}
            </div>
            {auditLoading && (
              <div className="surface-pad">
                <p className="caption" role="status">
                  {t("monitoring.loadingAuditLog")}
                </p>
              </div>
            )}
            {auditLoaded && filteredAudit.length === 0 && (
              <EmptyState
                title={t("monitoring.noAuditEntries")}
                description={t("monitoring.managementActionsInThisWorkspace")}
              />
            )}
            {filteredAudit.length > 0 && (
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
