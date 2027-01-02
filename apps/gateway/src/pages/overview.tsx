// SPDX-License-Identifier: Apache-2.0
import { useEffect, useEffectEvent, useState } from "react";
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
import { pageDefinition, pageLabel, type Page } from "../navigation";
import { limitsConfigured, policyConfigured } from "../policy-layers";
import {
  type Action,
  canOperate,
  execute,
  friendly,
  getHost,
  type Directory,
  type Values,
} from "../operations";
import { type MessageKey, plural, t } from "../i18n";
import { Badge, KpiCard } from "../ui";
import {
  useVirtualKeyClock,
  virtualKeysById,
  virtualKeyStatus,
  VirtualKeyStatus,
} from "../virtual-key-lifecycle";
import { usableKeyCount, useCredentialClock } from "./provider-keys";
import type { PageContext } from "./types";

interface ReadinessSummary {
  providers?: Values[];
  credentials?: Values[];
  aliases?: Values[];
  policyConfigured?: boolean;
  keys?: Values[];
  statuses?: Values[];
}

// How the latest settled request of a readiness check ended.
enum ReadOutcome {
  Succeeded = "succeeded",
  Failed = "failed",
}

interface Readiness {
  workspace?: string;
  directory?: Directory;
  // The last successful result of each check in this workspace.
  summary: ReadinessSummary;
  // A check without an entry has no settled request in this refresh.
  outcomes: Partial<Record<keyof ReadinessSummary, ReadOutcome>>;
  // The failure detail of each setup check whose last request failed.
  failures: Partial<Record<keyof ReadinessSummary, string>>;
}

const noReadiness: Readiness = {
  summary: {},
  outcomes: {},
  failures: {},
};

// The `status.get` health values that the summary counts by name.
enum ServiceHealth {
  Healthy = "healthy",
  Degraded = "degraded",
  Stale = "stale",
  Unknown = "unknown",
}

function workspacePolicyConfigured(data: unknown): boolean {
  // The first inherited layer is the stored workspace policy. The reply
  // includes it even when every field has its default value. Policies also
  // shows the direct layer and the top-level Limits layers, so a configured
  // limit in any of them must count as configured here.
  const reply = asRecord(data);
  const inherited = asArray(reply.Inherited);
  const limits = reply.Limits;
  return (
    policyConfigured(inherited[0]) ||
    policyConfigured(reply.Direct) ||
    (Array.isArray(limits)
      ? limits.some(limitsConfigured)
      : limitsConfigured(limits))
  );
}

const setupSteps: {
  page: Page;
  fallbackHint: MessageKey;
  viewerHint?: MessageKey;
  action?: Action;
  check?: keyof ReadinessSummary;
}[] = [
  {
    page: "Providers",
    fallbackHint: "overview.hintProviders",
    viewerHint: "overview.hintProvidersViewer",
    action: "provider.set",
    check: "providers",
  },
  {
    page: "Provider keys",
    fallbackHint: "overview.hintProviderKeys",
    viewerHint: "overview.hintProviderKeysViewer",
    action: "credential.set",
    check: "credentials",
  },
  {
    page: "Aliases",
    fallbackHint: "overview.hintAliases",
    viewerHint: "overview.hintAliasesViewer",
    action: "alias.set",
    check: "aliases",
  },
  {
    page: "Policies",
    fallbackHint: "overview.hintPolicies",
    viewerHint: "overview.hintPoliciesViewer",
    action: "policy.set",
    check: "policyConfigured",
  },
  {
    page: "Virtual keys",
    fallbackHint: "overview.hintVirtualKeys",
    viewerHint: "overview.hintVirtualKeysViewer",
    action: "key.issue",
    check: "keys",
  },
  { page: "Requests", fallbackHint: "overview.hintRequests" },
];

export function OverviewPage({
  session,
  directory,
  permissions,
  data,
  dataPending = false,
  dataFailed = false,
  navigate,
}: PageContext) {
  const { state: copyState, copy } = useCopyState();
  const [readiness, setReadiness] = useState(noReadiness);
  const workspace = session.Workspace;
  const readable = Boolean(workspace) && permissions.includes("view");
  // Keep results only within the workspace and use them only after a failure
  // or a successful reply in the current refresh.
  const current = readiness.workspace === workspace ? readiness : noReadiness;
  const { summary } = current;
  const keyTime = useVirtualKeyClock(summary.keys);
  const credentialTime = useCredentialClock(summary.credentials);
  const outcomes =
    current.directory === directory ? current.outcomes : noReadiness.outcomes;
  const failures =
    current.directory === directory ? current.failures : noReadiness.failures;
  const isPending = (check: keyof ReadinessSummary) =>
    readable && !outcomes[check];
  const isFailed = (check: keyof ReadinessSummary) =>
    outcomes[check] === ReadOutcome.Failed;
  // A pending refresh hides the failure of the earlier request until its own
  // reply settles.
  const usageFailed = dataFailed && !dataPending;
  const usage = asRecord(data);
  const unpriced =
    typeof usage.Unpriced === "number" && usage.Unpriced > 0
      ? usage.Unpriced
      : 0;
  const endpoint = (getHost()?.origin ?? location.origin) + "/v1";
  const showHealth = pageDefinition("Health") !== undefined;
  const read = useEffectEvent((action: string, signal: AbortSignal) =>
    execute(session, action, {}, signal),
  );

  // Workspace loads the directory once per refresh and reuses that same
  // directory when it publishes the usage totals.
  useEffect(() => {
    if (!readable) return;
    const controller = new AbortController();
    const { signal } = controller;
    function settle<Check extends keyof ReadinessSummary>(
      check: Check,
      outcome: ReadOutcome,
      value?: ReadinessSummary[Check],
      failure?: string,
    ) {
      if (signal.aborted) return;
      setReadiness((previous) => {
        const current =
          previous.workspace === workspace ? previous : noReadiness;
        const failures = {
          ...(current.directory === directory && current.failures),
        };
        if (outcome === ReadOutcome.Failed && failure)
          failures[check] = failure;
        else delete failures[check];
        return {
          workspace,
          directory,
          // A failed request says nothing about the setup, so it keeps the
          // earlier result of the same workspace.
          summary:
            outcome === ReadOutcome.Failed
              ? current.summary
              : { ...current.summary, [check]: value },
          outcomes: {
            ...(current.directory === directory && current.outcomes),
            [check]: outcome,
          },
          failures,
        };
      });
    }
    const queries = (
      [
        ["providers", "provider.list", "Providers"],
        ["credentials", "credential.list", "Provider keys"],
        ["aliases", "alias.list", "Aliases"],
        ["policyConfigured", "policy.get", "Policies"],
        ["keys", "key.list", "Virtual keys"],
        ["statuses", "status.get", "Health"],
      ] as const
    ).filter(([, , page]) => pageDefinition(page));
    // Each request settles on its own, so a slow one hides no other result.
    for (const [check, action] of queries) {
      void read(action, signal).then(
        ({ data }) =>
          settle(
            check,
            ReadOutcome.Succeeded,
            check === "policyConfigured"
              ? workspacePolicyConfigured(data)
              : Array.isArray(data)
                ? asArray(data)
                : undefined,
          ),
        (error) =>
          settle(
            check,
            ReadOutcome.Failed,
            undefined,
            // The Workspace health card shows its own failure text.
            check === "statuses" ? undefined : friendly(error),
          ),
      );
    }
    return () => controller.abort();
  }, [directory, readable, workspace]);

  function stepStatus(step: (typeof setupSteps)[number]): {
    done: boolean;
    unknown?: boolean;
    pending?: boolean;
    hint: string;
  } {
    const { check } = step;
    if (check && isPending(check))
      return { done: false, pending: true, hint: t("models.loadingStatus") };
    const info = lastKnownStatus(step);
    if (step.page === "Requests") {
      if (dataPending)
        return { done: false, pending: true, hint: t("models.loadingStatus") };
      if (!usageFailed) return info;
      if (data === undefined)
        return {
          done: false,
          unknown: true,
          hint: t("overview.statusUnknown"),
        };
      return {
        ...info,
        hint: t("overview.notRefreshed", { status: info.hint }),
      };
    }
    if (!check || !isFailed(check)) return info;
    if (summary[check] === undefined)
      return { done: false, unknown: true, hint: t("overview.statusUnknown") };
    return {
      ...info,
      hint: t("overview.notRefreshed", { status: info.hint }),
    };
  }

  function lastKnownStatus({
    page,
    fallbackHint,
    viewerHint,
    action,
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
              ? t("overview.configuredMock", {
                  total: formatNumber(total),
                  mocks: formatNumber(mocks),
                })
              : t("overview.configured", { total: formatNumber(total) }),
        };
      }
    }
    if (page === "Provider keys" && summary.credentials) {
      // A key that failed its last attempt, cools down or needs to reconnect
      // is not active, as on Provider keys.
      const active = usableKeyCount(summary.credentials, credentialTime);
      if (active > 0)
        return {
          done: true,
          hint: plural("overview.activeCredentialsCount", active),
        };
    }
    if (page === "Aliases" && summary.aliases) {
      const total = summary.aliases.reduce(
        (count, alias) => count + asArray(alias.Routes).length,
        0,
      );
      if (total > 0)
        return {
          done: true,
          hint: plural("overview.modelRoutesCount", total),
        };
    }
    if (page === "Policies" && readable && summary.policyConfigured) {
      return { done: true, hint: t("policies.effectivePolicyActive") };
    }
    if (page === "Virtual keys" && summary.keys) {
      const byId = virtualKeysById(summary.keys);
      const active = summary.keys.filter(
        (key) =>
          virtualKeyStatus(key, byId, keyTime) === VirtualKeyStatus.Active,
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
      hint: t(
        action && viewerHint && !canOperate(action, permissions)
          ? viewerHint
          : fallbackHint,
      ),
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
  const setupFailed =
    usageFailed ||
    stepStatuses.some(({ step }) => step.check && isFailed(step.check));
  const setupFailures = stepStatuses.flatMap(({ step }) => {
    if (!step.check || !isFailed(step.check)) return [];
    const failure = failures[step.check];
    return failure ? [{ page: step.page, failure }] : [];
  });
  const setupPending = stepStatuses.some((item) => item.info.pending);
  const healthPending = isPending("statuses");
  const healthFailed = isFailed("statuses");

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
          label={t("overview.meteredRequests")}
          value={
            typeof usage.Requests === "number"
              ? formatNumber(usage.Requests)
              : t("overview.unknown")
          }
          caption={t("overview.requestCountBasis")}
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
              ? unpriced > 0
                ? t("usage.partialCost", {
                    cost: formatMicroUSD(usage.MicroUSD),
                  })
                : formatMicroUSD(usage.MicroUSD)
              : t("overview.unknown")
          }
          caption={[
            t("overview.trackedUsage"),
            unpriced > 0 && plural("usage.unpricedRequests", unpriced),
          ]
            .filter(Boolean)
            .join(" · ")}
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
            {/* The mounted status badge announces changes such as an
                expiring key without moving keyboard focus. */}
            <Badge
              status
              tone={
                setupFailed
                  ? BadgeTone.Warning
                  : !setupPending && readyCount > 0
                    ? BadgeTone.Success
                    : BadgeTone.Neutral
              }
            >
              {/* A count would report a pending step as not ready. */}
              {setupPending
                ? t("models.loadingStatus")
                : [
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
              {setupFailures.map(({ page, failure }) => (
                <span key={page}>
                  {" "}
                  {pageLabel(page)}: {failure}
                </span>
              ))}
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
                      {info.done
                        ? "✓"
                        : info.unknown
                          ? "?"
                          : info.pending
                            ? "…"
                            : index + 1}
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
              {`OPENAI_BASE_URL=${endpoint}\nOPENAI_API_KEY=<your-virtual-key>\n# ${t("overview.useAnyConfiguredAliasAsModel")}`}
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
                {healthPending ? (
                  <Badge tone={BadgeTone.Neutral}>
                    {t("models.loadingStatus")}
                  </Badge>
                ) : healthFailed && !summary.statuses ? (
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
                  !healthPending &&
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
