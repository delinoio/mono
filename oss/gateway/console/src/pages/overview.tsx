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
  type Page,
  type Values,
} from "../operations";
import { Badge, KpiCard } from "../ui";
import type { PageContext } from "./types";

interface ReadinessSummary {
  providers?: Values[];
  credentials?: Values[];
  aliases?: Values[];
  keys?: Values[];
  statuses?: Values[];
}

// The `status.get` health values that the summary counts by name.
enum ServiceHealth {
  Healthy = "healthy",
  Degraded = "degraded",
  Stale = "stale",
  Unknown = "unknown",
}

const setupSteps: { page: Page; fallbackHint: string }[] = [
  { page: "Providers", fallbackHint: "Register model endpoints" },
  { page: "Provider keys", fallbackHint: "Add upstream credentials" },
  { page: "Aliases", fallbackHint: "Map model names" },
  { page: "Policies", fallbackHint: "Set routing limits" },
  { page: "Virtual keys", fallbackHint: "Issue client tokens" },
  { page: "Requests", fallbackHint: "Inspect live traffic" },
];

export function OverviewPage({
  session,
  permissions,
  data,
  navigate,
}: PageContext) {
  const { state: copyState, copy } = useCopyState();
  const [summary, setSummary] = useState<ReadinessSummary>({});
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
      const next: ReadinessSummary = {};
      results.forEach((res, idx) => {
        if (res.status === "fulfilled" && Array.isArray(res.value.data)) {
          next[queries[idx][0]] = asArray(res.value.data);
        }
      });
      setSummary(next);
    }
    void loadReadiness();
    return () => controller.abort();
  }, [session, permissions]);

  function stepStatus(page: Page): { done: boolean; hint: string } {
    if (page === "Providers" && summary.providers) {
      const total = summary.providers.length;
      const mocks = summary.providers.filter((p) => Boolean(p.Mock)).length;
      if (total > 0) {
        return {
          done: true,
          hint:
            mocks > 0
              ? `${total} configured · ${mocks} mock`
              : `${total} configured`,
        };
      }
    }
    if (page === "Provider keys" && summary.credentials) {
      const total = summary.credentials.length;
      if (total > 0)
        return {
          done: true,
          hint: `${total} active credential${total === 1 ? "" : "s"}`,
        };
    }
    if (page === "Aliases" && summary.aliases) {
      const total = summary.aliases.length;
      if (total > 0)
        return {
          done: true,
          hint: `${total} model route${total === 1 ? "" : "s"}`,
        };
    }
    if (page === "Virtual keys" && summary.keys) {
      const active = summary.keys.filter(
        (k) => !k.RevokedAt || String(k.RevokedAt).startsWith("0001-"),
      ).length;
      if (active > 0)
        return {
          done: true,
          hint: `${active} active key${active === 1 ? "" : "s"}`,
        };
    }
    if (
      page === "Requests" &&
      typeof usage.Requests === "number" &&
      usage.Requests > 0
    ) {
      return {
        done: true,
        hint: `${formatNumber(usage.Requests)} recorded`,
      };
    }
    return {
      done: false,
      hint: setupSteps.find((s) => s.page === page)?.fallbackHint ?? "",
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
    staleCount > 0 && `${staleCount} ${ServiceHealth.Stale}`,
    unknownCount > 0 && `${unknownCount} ${ServiceHealth.Unknown}`,
    `${healthyCount} ${ServiceHealth.Healthy}`,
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
    .map((step) => ({ step, info: stepStatus(step.page) }));
  const readyCount = stepStatuses.filter((item) => item.info.done).length;

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Overview
          </h1>
          <p id="description">
            Workspace totals, setup readiness, and SDK connection details.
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
                Open Playground
              </button>
            </div>
          )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label="Requests"
          value={
            typeof usage.Requests === "number"
              ? formatNumber(usage.Requests)
              : "Unknown"
          }
          caption="Workspace total"
          icon="M2 12h4l3-7 4 14 3-7h6"
        />
        <KpiCard
          label="Tokens"
          value={
            typeof usage.Tokens === "number"
              ? formatNumber(usage.Tokens)
              : "Unknown"
          }
          caption="Input & output tokens"
          icon="M12 3 3 7.5 12 12l9-4.5zM3 12l9 4.5 9-4.5M3 16.5 12 21l9-4.5"
        />
        <KpiCard
          label="Spend in USD"
          value={
            typeof usage.MicroUSD === "number"
              ? formatMicroUSD(usage.MicroUSD)
              : "Unknown"
          }
          caption="Tracked usage"
          icon="M12 3v18M16.5 7.5c0-1.7-2-3-4.5-3s-4.5 1.3-4.5 3 2 3 4.5 3 4.5 1.3 4.5 3-2 3-4.5 3-4.5-1.3-4.5-3"
        />
      </div>

      <div className="overview-grid">
        <article className="surface-card">
          <div className="card-header-compact">
            <div>
              <h2>Connect an application</h2>
              <p className="card-subtitle">
                Configure providers, credentials, and aliases to route traffic
                safely.
              </p>
            </div>
            <Badge
              tone={readyCount > 0 ? BadgeTone.Success : BadgeTone.Neutral}
            >
              {readyCount} / {stepStatuses.length} ready
            </Badge>
          </div>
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
                      {info.done ? "✓" : index + 1}
                    </span>
                    <span className="setup-tile-copy">
                      <span className="setup-tile-title">{step.page}</span>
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
            <h2>OpenAI-compatible endpoint</h2>
            <p className="card-subtitle">
              Point any OpenAI SDK to this URL with a virtual key and model
              alias.
            </p>
            <div className="endpoint-row">
              <pre className="endpoint-box">{endpoint}</pre>
              <button
                type="button"
                className="small"
                onClick={() => copy(endpoint)}
              >
                {copyState === CopyState.Copied ? "Copied" : "Copy"}
              </button>
            </div>
            {copyState === CopyState.Failed && (
              <p className="notice" role="alert">
                Could not copy automatically. Select and copy the endpoint
                manually.
              </p>
            )}
            <pre className="code-block">
              {`OPENAI_BASE_URL=${endpoint}\nOPENAI_API_KEY=<your-virtual-key>\n# Use any configured alias as the model`}
            </pre>
          </article>

          {showHealth && (
            <article className="surface-card">
              <div className="card-header-compact">
                <h2>Workspace health</h2>
                <button
                  type="button"
                  className="text-link"
                  onClick={() => navigate("Health")}
                >
                  View Health →
                </button>
              </div>
              <div className="health-summary-row">
                {statuses.length === 0 ? (
                  <Badge tone={BadgeTone.Neutral}>No probe data yet</Badge>
                ) : degradedCount > 0 ? (
                  <Badge tone={BadgeTone.Warning} dot>
                    {degradedCount} degraded · {healthyCount} healthy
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
                  <Badge tone={BadgeTone.Success} dot>
                    All {statuses.length} models healthy
                  </Badge>
                )}
                {latestUpdate ? (
                  <span className="caption">
                    Last probe {formatRelativeTime(latestUpdate)}
                  </span>
                ) : (
                  <span className="caption">
                    Send traffic or configure monitoring probes
                  </span>
                )}
              </div>
            </article>
          )}
        </div>
      </div>
    </>
  );
}
