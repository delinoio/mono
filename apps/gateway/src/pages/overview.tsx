// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";
import { CopyState, useCopyState } from "../clipboard";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  statusTone,
} from "../format";
import {
  canOperate,
  execute,
  getHost,
  pageDefinition,
  pageLabel,
  type Page,
  type Values,
} from "../operations";
import { type MessageKey, plural, t } from "../i18n";
import { Badge, KpiCard } from "../ui";
import type { PageContext } from "./types";

interface ReadinessSummary {
  providers?: Values[];
  credentials?: Values[];
  aliases?: Values[];
  keys?: Values[];
  statuses?: Values[];
}

interface Readiness {
  workspace?: string;
  // The last successful result of each check in this workspace.
  summary: ReadinessSummary;
  // The checks whose latest request failed.
  failed: (keyof ReadinessSummary)[];
}

const noReadiness: Readiness = { summary: {}, failed: [] };

// The `status.get` health values that the summary counts by name.
enum ServiceHealth {
  Healthy = "healthy",
  Degraded = "degraded",
  Stale = "stale",
  Unknown = "unknown",
}

const setupSteps: {
  page: Page;
  fallbackHint: MessageKey;
  check?: keyof ReadinessSummary;
}[] = [
  {
    page: "Providers",
    fallbackHint: "overview.hintProviders",
    check: "providers",
  },
  {
    page: "Provider keys",
    fallbackHint: "overview.hintProviderKeys",
    check: "credentials",
  },
  { page: "Aliases", fallbackHint: "overview.hintAliases", check: "aliases" },
  { page: "Policies", fallbackHint: "overview.hintPolicies" },
  {
    page: "Virtual keys",
    fallbackHint: "overview.hintVirtualKeys",
    check: "keys",
  },
  { page: "Requests", fallbackHint: "overview.hintRequests" },
];

export function OverviewPage({
  session,
  permissions,
  data,
  navigate,
}: PageContext) {
  const { state: copyState, copy } = useCopyState();
  const [readiness, setReadiness] = useState(noReadiness);
  // Never show the results of one workspace in another one.
  const { summary, failed } =
    readiness.workspace === session.Workspace ? readiness : noReadiness;
  const usage = asRecord(data);
  const endpoint = (getHost()?.origin ?? location.origin) + "/v1";
  const showHealth = pageDefinition("Health") !== undefined;

  useEffect(() => {
    if (!session.Workspace || !permissions.includes("view")) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function loadReadiness() {
      const queries = (
        [
          ["providers", "provider.list", "Providers"],
          ["credentials", "credential.list", "Provider keys"],
          ["aliases", "alias.list", "Aliases"],
          ["keys", "key.list", "Virtual keys"],
          ["statuses", "status.get", "Health"],
        ] as const
      ).filter(([, , page]) => pageDefinition(page));
      const results = await Promise.allSettled(
        queries.map(([, action]) => execute(session, action, {}, signal)),
      );
      if (signal.aborted) return;
      setReadiness((previous) => {
        // A failed request says nothing about the setup, so it keeps the
        // earlier result of the same workspace.
        const next: ReadinessSummary =
          previous.workspace === session.Workspace
            ? { ...previous.summary }
            : {};
        const failed: (keyof ReadinessSummary)[] = [];
        results.forEach((res, idx) => {
          const check = queries[idx][0];
          if (res.status === "rejected") failed.push(check);
          else
            next[check] = Array.isArray(res.value.data)
              ? asArray(res.value.data)
              : undefined;
        });
        return { workspace: session.Workspace, summary: next, failed };
      });
    }
    void loadReadiness();
    return () => controller.abort();
  }, [session, permissions]);

  function stepStatus(step: (typeof setupSteps)[number]): {
    done: boolean;
    unknown?: boolean;
    hint: string;
  } {
    const { check } = step;
    const info = lastKnownStatus(step);
    if (!check || !failed.includes(check)) return info;
    if (!summary[check])
      return { done: false, unknown: true, hint: t("overview.statusUnknown") };
    return {
      ...info,
      hint: t("overview.notRefreshed", { status: info.hint }),
    };
  }

  function lastKnownStatus({
    page,
    fallbackHint,
  }: (typeof setupSteps)[number]): {
    done: boolean;
    hint: string;
  } {
    if (page === "Providers" && summary.providers) {
      const total = summary.providers.length;
      const mocks = summary.providers.filter((p) => Boolean(p.Mock)).length;
      if (total > 0) {
        return {
          done: true,
          hint:
            mocks > 0
              ? t("overview.configuredMock", { total, mocks })
              : t("overview.configured", { total }),
        };
      }
    }
    if (page === "Provider keys" && summary.credentials) {
      const total = summary.credentials.length;
      if (total > 0)
        return {
          done: true,
          hint: plural("overview.activeCredentialsCount", total),
        };
    }
    if (page === "Aliases" && summary.aliases) {
      const total = summary.aliases.length;
      if (total > 0)
        return {
          done: true,
          hint: plural("overview.modelRoutesCount", total),
        };
    }
    if (page === "Virtual keys" && summary.keys) {
      const active = summary.keys.filter(
        (k) => !k.RevokedAt || String(k.RevokedAt).startsWith("0001-"),
      ).length;
      if (active > 0)
        return {
          done: true,
          hint: plural("overview.activeKeysCount", active),
        };
    }
    if (
      page === "Requests" &&
      typeof usage.Requests === "number" &&
      usage.Requests > 0
    ) {
      return {
        done: true,
        hint: t("overview.recorded", {
          requests: formatNumber(usage.Requests),
        }),
      };
    }
    return {
      done: false,
      hint: t(fallbackHint),
    };
  }

  const statuses = summary.statuses ?? [];
  const countHealth = (health: ServiceHealth) =>
    statuses.filter((s) => String(s.Health ?? "").toLowerCase() === health)
      .length;
  const healthyCount = countHealth(ServiceHealth.Healthy);
  const degradedCount = countHealth(ServiceHealth.Degraded);
  const staleCount = countHealth(ServiceHealth.Stale);
  // Every other row has no confirmed health, so it is never counted as healthy.
  const unknownCount =
    statuses.length - healthyCount - degradedCount - staleCount;
  const unconfirmedSummary = [
    staleCount > 0 && t("overview.staleCount", { count: staleCount }),
    unknownCount > 0 && t("overview.unknownCount", { count: unknownCount }),
    t("overview.healthyCount", { count: healthyCount }),
  ]
    .filter(Boolean)
    .join(" · ");
  const latestUpdate = statuses
    .map((s) => s.Updated)
    .filter(Boolean)
    .sort()
    .at(-1);

  const stepStatuses = setupSteps
    .filter((step) => pageDefinition(step.page))
    .map((step) => ({ step, info: stepStatus(step) }));
  const readyCount = stepStatuses.filter((item) => item.info.done).length;
  const unknownSteps = stepStatuses.filter((item) => item.info.unknown).length;
  const setupFailed = stepStatuses.some(
    ({ step }) => step.check && failed.includes(step.check),
  );
  const healthFailed = failed.includes("statuses");

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("overview.overview")}
          </h1>
          <p id="description">
            {t("overview.workspaceTotalsSetupReadinessAnd")}
          </p>
        </div>
        {pageDefinition("Requests") &&
          canOperate("playground", permissions) && (
            <div className="page-primary-action">
              <button
                type="button"
                className="primary"
                onClick={() => navigate("Requests", { tab: "playground" })}
              >
                {t("common.openPlayground")}
              </button>
            </div>
          )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label={t("common.requests")}
          value={
            typeof usage.Requests === "number"
              ? formatNumber(usage.Requests)
              : t("overview.unknown")
          }
          caption={t("overview.workspaceTotal")}
          icon="M2 12h4l3-7 4 14 3-7h6"
        />
        <KpiCard
          label={t("common.tokens")}
          value={
            typeof usage.Tokens === "number"
              ? formatNumber(usage.Tokens)
              : t("overview.unknown")
          }
          caption={t("overview.inputAndOutputTokens")}
          icon="M12 3 3 7.5 12 12l9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5"
        />
        <KpiCard
          label={t("overview.spendInUsd")}
          value={
            typeof usage.MicroUSD === "number"
              ? formatMicroUSD(usage.MicroUSD)
              : t("overview.unknown")
          }
          caption={t("overview.trackedUsage")}
          icon="M12 3v18M16.5 7.5c0-1.7-2-3-4.5-3s-4.5 1.3-4.5 3 2 3 4.5 3 4.5 1.3 4.5 3-2 3-4.5 3-4.5-1.3-4.5-3"
        />
      </div>

      <div className="overview-grid">
        <article className="surface-card">
          <div className="card-header-compact">
            <div>
              <h2>{t("overview.connectAnApplication")}</h2>
              <p className="card-subtitle">
                {t("overview.configureProvidersCredentialsAndAliases")}
              </p>
            </div>
            <Badge
              tone={
                setupFailed
                  ? BadgeTone.Warning
                  : readyCount > 0
                    ? BadgeTone.Success
                    : BadgeTone.Neutral
              }
            >
              {[
                t("overview.ready", {
                  readyCount,
                  count: stepStatuses.length,
                }),
                unknownSteps > 0 &&
                  t("overview.unknownCount", { count: unknownSteps }),
              ]
                .filter(Boolean)
                .join(" · ")}
            </Badge>
          </div>
          {setupFailed && (
            <p className="notice" role="alert">
              {t("overview.setupChecksFailed")}
            </p>
          )}
          <ol className="setup-grid">
            {stepStatuses.map(({ step, info }, index) => (
              <li key={step.page}>
                <button
                  type="button"
                  className="setup-tile"
                  onClick={() => navigate(step.page)}
                >
                  <span className="setup-tile-main">
                    <span
                      className={
                        info.done
                          ? "setup-step-num setup-step-done"
                          : "setup-step-num"
                      }
                      aria-hidden="true"
                    >
                      {info.done ? "✓" : info.unknown ? "?" : index + 1}
                    </span>
                    <span className="setup-tile-copy">
                      <span className="setup-tile-title">
                        {pageLabel(step.page)}
                      </span>
                      <span className="setup-tile-hint">{info.hint}</span>
                    </span>
                  </span>
                  <svg
                    className="icon setup-chevron"
                    viewBox="0 0 24 24"
                    aria-hidden="true"
                  >
                    <path d="m9 6 6 6-6 6" />
                  </svg>
                </button>
              </li>
            ))}
          </ol>
        </article>

        <div className="section-stack">
          <article className="surface-card">
            <h2>{t("overview.openaiCompatibleEndpoint")}</h2>
            <p className="card-subtitle">{t("overview.pointAnyOpenaiSdkTo")}</p>
            <div className="endpoint-row">
              <pre className="endpoint-box">{endpoint}</pre>
              <button
                type="button"
                className="small"
                onClick={() => copy(endpoint)}
              >
                {copyState === CopyState.Copied
                  ? t("common.copied")
                  : t("common.copy")}
              </button>
            </div>
            {copyState === CopyState.Failed && (
              <p className="notice" role="alert">
                {t("overview.couldNotCopyAutomaticallySelect")}
              </p>
            )}
            <pre className="code-block">
              {`OPENAI_BASE_URL=${endpoint}\nOPENAI_API_KEY=<your-virtual-key>\n# Use any configured alias as the model`}
            </pre>
          </article>

          {showHealth && (
            <article className="surface-card">
              <div className="card-header-compact">
                <h2>{t("overview.workspaceHealth")}</h2>
                <button
                  type="button"
                  className="text-link"
                  onClick={() => navigate("Health")}
                >
                  {t("overview.viewHealth")}
                </button>
              </div>
              {healthFailed && (
                <p className="notice" role="alert">
                  {t(
                    summary.statuses
                      ? "overview.healthNotRefreshed"
                      : "overview.healthLoadFailed",
                  )}
                </p>
              )}
              <div className="health-summary-row">
                {healthFailed && !summary.statuses ? (
                  <Badge tone={BadgeTone.Neutral}>
                    {t("overview.healthUnknown")}
                  </Badge>
                ) : statuses.length === 0 ? (
                  <Badge tone={BadgeTone.Neutral}>
                    {t("overview.noProbeDataYet")}
                  </Badge>
                ) : degradedCount > 0 ? (
                  <Badge tone={BadgeTone.Warning} dot>
                    {t("overview.degradedHealthy", {
                      degradedCount,
                      healthyCount,
                    })}
                  </Badge>
                ) : healthyCount < statuses.length ? (
                  <Badge
                    tone={statusTone(
                      staleCount > 0
                        ? ServiceHealth.Stale
                        : ServiceHealth.Unknown,
                    )}
                    dot
                  >
                    {unconfirmedSummary}
                  </Badge>
                ) : (
                  // An earlier result does not confirm the current health.
                  <Badge
                    tone={healthFailed ? BadgeTone.Neutral : BadgeTone.Success}
                    dot
                  >
                    {plural("overview.allModelsHealthy", statuses.length)}
                  </Badge>
                )}
                {latestUpdate ? (
                  <span className="caption">
                    {t("overview.lastProbe", {
                      latestUpdate: formatRelativeTime(latestUpdate),
                    })}
                  </span>
                ) : (
                  !healthFailed && (
                    <span className="caption">
                      {t("overview.sendTrafficOrConfigureMonitoring")}
                    </span>
                  )
                )}
              </div>
            </article>
          )}
        </div>
      </div>
    </>
  );
}
