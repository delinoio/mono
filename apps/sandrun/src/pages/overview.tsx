// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { useQuery, useTransport } from "@connectrpc/connect-query";
import { BadgeVariant } from "delino-ui/badge";
import { StatCard, StatGrid } from "delino-ui/stat-card";
import {
  DeviceState,
  OwnSandLinkState,
  Priority,
  RunnerState,
} from "@delino/sandrun-protos/v1/common_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import {
  type DeviceCapacity,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useReducer, useState } from "react";
import { watchQueue } from "sandrun-sdk";
import { invalidateServices } from "../api.ts";
import { SetupGuide } from "../components/setup.tsx";
import {
  RunnerProfileNotice,
  useWorkRunnerProfiles,
} from "../components/work-runner-profiles.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  Loading,
  PageHeader,
  QueryBoundary,
  ShortId,
  StateBadge,
  usableQueryData,
} from "../components/ui.tsx";
import { ownsandDevicesUrl } from "../config.ts";
import { enumLabel, formatSpan, labels, queueWaitMs } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  applyQueueEvent,
  initialQueueView,
  LiveState,
  QueueViewActionKind,
  waitingInQueueOrder,
} from "../queue.ts";
import { Link, orgPath, RouteId, useRouter } from "../router.tsx";
import { useQueueWaitClock } from "../use-queue-wait-clock.ts";

const RUNNER_ORDER = [
  RunnerState.CREATING,
  RunnerState.PREPARING,
  RunnerState.WARM,
  RunnerState.WAITING_FOR_WORK,
  RunnerState.BUSY,
  RunnerState.DELETING,
];

const LIVE_TEXT = {
  [LiveState.Connecting]: "overview.live.connecting",
  [LiveState.Live]: "overview.live.live",
  [LiveState.Reconnecting]: "overview.live.reconnecting",
  [LiveState.Disconnected]: "overview.live.disconnected",
} as const satisfies Record<LiveState, MessageKey>;

function liveBadgeTone(live: LiveState): BadgeVariant {
  if (live === LiveState.Live) return BadgeVariant.Success;
  if (live === LiveState.Connecting || live === LiveState.Reconnecting) {
    return BadgeVariant.Warning;
  }
  return BadgeVariant.Neutral;
}

function priorityTone(priority: Priority): BadgeVariant {
  if (priority === Priority.HIGH) return BadgeVariant.AccentSubtle;
  return BadgeVariant.Neutral;
}

function usagePercent(used: bigint, limit: bigint): number {
  if (limit <= 0n) return 0;
  if (used <= 0n) return 0;
  if (used >= limit) return 100;
  return Number((used * 100n) / limit);
}

/**
 * Route `overview`: the live queue from `WatchQueue` (reconnects with the
 * SDK helper), runners by state and the device pool from `GetCapacity`.
 */
export function OverviewPage() {
  const i18n = useI18n();
  const { lang, t, plural } = i18n;
  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const { organizationId } = useOrg();
  const { navigate } = useRouter();
  const transport = useTransport();
  const [view, dispatch] = useReducer(
    applyQueueEvent,
    undefined,
    initialQueueView,
  );
  const [streamError, setStreamError] = useState<unknown>();
  const [attempt, setAttempt] = useState(0);
  const now = useQueueWaitClock();
  useEffect(() => {
    const abort = new AbortController();
    const work = createClient(WorkService, transport);
    // A new iterator sends no initial gap, so start a new snapshot here.
    // Otherwise a retry merges its snapshot into the old state and keeps
    // requests and runners that ended while no stream was open.
    dispatch({ kind: QueueViewActionKind.Restart });
    void (async () => {
      try {
        for await (const event of watchQueue(work, {
          organizationId,
          signal: abort.signal,
        })) {
          dispatch(event);
        }
      } catch (error) {
        if (!abort.signal.aborted) {
          dispatch({ kind: QueueViewActionKind.StreamFailed });
          setStreamError(error);
        }
      }
    })();
    return () => abort.abort();
  }, [transport, organizationId, attempt]);

  const { query: profiles, profileNames } =
    useWorkRunnerProfiles(organizationId);
  const link = useQuery(OwnSandLinkService.method.getOwnSandLink, {
    organizationId,
  });
  const ownSandLink = usableQueryData(link)?.link;

  const waiting = waitingInQueueOrder(view.requests.values());
  const running = [...view.requests.values()].filter(
    (r) => !waiting.includes(r),
  );
  const runnersByState = RUNNER_ORDER.map((state) => ({
    state,
    runners: [...view.runners.values()].filter((r) => r.state === state),
  }));
  const busyRunners =
    runnersByState.find((entry) => entry.state === RunnerState.BUSY)?.runners
      .length ?? 0;
  const warmRunners =
    runnersByState.find((entry) => entry.state === RunnerState.WARM)?.runners
      .length ?? 0;

  return (
    <>
      <PageHeader
        title={t("overview.title")}
        description={t("overview.description")}
        action={
          <span
            className="live"
            role="status"
            aria-label={t("overview.live.label")}
          >
            <StateBadge
              text={t(LIVE_TEXT[view.live])}
              tone={liveBadgeTone(view.live)}
            />
          </span>
        }
      />
      <SetupGuide organizationId={organizationId} />
      {streamError !== undefined ? (
        <ErrorNotice
          error={streamError}
          onRetry={() => {
            setStreamError(undefined);
            setAttempt((n) => n + 1);
          }}
        />
      ) : null}
      {view.hasSnapshot ? (
        <StatGrid className="kpi-grid">
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Requests, organizationId))}
          >
            <StatCard
              label={t("overview.kpi.waiting")}
              value={formatNumber(waiting.length)}
            />
          </button>
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Requests, organizationId))}
          >
            <StatCard
              label={t("overview.kpi.activeRequests")}
              value={formatNumber(running.length)}
            />
          </button>
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Runners, organizationId))}
          >
            <StatCard
              label={t("overview.kpi.busyRunners")}
              value={formatNumber(busyRunners)}
            />
          </button>
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Runners, organizationId))}
          >
            <StatCard
              label={t("overview.kpi.warmRunners")}
              value={formatNumber(warmRunners)}
            />
          </button>
        </StatGrid>
      ) : null}
      <section className="section" aria-labelledby="queue-title">
        <div className="section-header">
          <h2 id="queue-title">{t("overview.queue.title")}</h2>
          <Link
            className="section-link"
            to={orgPath(RouteId.Requests, organizationId)}
          >
            {t("overview.queue.viewAll")}
          </Link>
        </div>
        <RunnerProfileNotice query={profiles} />
        {view.live === LiveState.Connecting ? (
          <Loading label={t("overview.queue.loading")} />
        ) : !view.hasSnapshot ? null : waiting.length === 0 ? (
          <Empty title={t("overview.queue.empty.title")}>
            {t("overview.queue.empty.description")}
          </Empty>
        ) : (
          <div
            className="table-wrap table-wrap-inset"
            role="region"
            aria-label={t("overview.queue.tableRegion")}
            tabIndex={0}
          >
            <table className="table" aria-label={t("overview.queue.title")}>
              <thead>
                <tr>
                  <th scope="col">{t("overview.queue.column.position")}</th>
                  <th scope="col">{t("common.column.request")}</th>
                  <th scope="col">{t("common.column.kind")}</th>
                  <th scope="col">{t("common.column.profile")}</th>
                  <th scope="col">{t("common.column.priority")}</th>
                  <th scope="col">{t("overview.queue.column.waiting")}</th>
                </tr>
              </thead>
              <tbody>
                {waiting.map((r, index) => (
                  <tr key={r.requestId}>
                    <td>{formatNumber(index + 1)}</td>
                    <td>
                      <ShortId id={r.requestId} />
                    </td>
                    <td>{t(enumLabel(labels.workloadKind, r.kind))}</td>
                    <td>
                      {profileNames?.get(r.runnerProfileId) ?? (
                        <ShortId id={r.runnerProfileId} />
                      )}
                    </td>
                    <td>
                      <StateBadge
                        text={t(enumLabel(labels.priority, r.priority))}
                        tone={priorityTone(r.priority)}
                      />
                    </td>
                    <td>{formatSpan(queueWaitMs(r, now) ?? 0, i18n)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {view.hasSnapshot && running.length > 0 ? (
          <p className="muted section-footnote">
            {plural("overview.queue.running", running.length)}
          </p>
        ) : null}
      </section>
      <section className="section" aria-labelledby="runners-title">
        <div className="section-header">
          <h2 id="runners-title">{t("overview.runners.title")}</h2>
          <Link
            className="section-link"
            to={orgPath(RouteId.Runners, organizationId)}
          >
            {t("overview.runners.viewAll")}
          </Link>
        </div>
        {view.live === LiveState.Connecting ? (
          <Loading label={t("overview.runners.loading")} />
        ) : view.hasSnapshot ? (
          <dl className="runner-state-grid">
            {runnersByState.map(({ state, runners }) => (
              <div
                className="runner-state-card"
                key={state}
                data-active={runners.length > 0}
              >
                <dt>{t(labels.runnerState[state])}</dt>
                <dd>{formatNumber(runners.length)}</dd>
              </div>
            ))}
          </dl>
        ) : null}
      </section>
      <section className="section" aria-labelledby="devices-title">
        <div className="section-header">
          <div>
            <h2 id="devices-title">{t("overview.devices.title")}</h2>
            <p className="muted section-description">
              {t("overview.devices.description")}
            </p>
          </div>
          {ownSandLink !== undefined ? (
            <a
              className="section-link"
              href={ownsandDevicesUrl(ownSandLink.ownsandOrganizationId)}
              target="_blank"
              rel="noreferrer"
            >
              {t("overview.devices.manage")}
            </a>
          ) : null}
        </div>
        <QueryBoundary
          query={link}
          loading={t("overview.devices.loading")}
          errorTitle={t("overview.devices.linkLoadFailed")}
        >
          {({ link: ownSandLink }) =>
            ownSandLink?.state === OwnSandLinkState.ACTIVE ? (
              <DeviceCapacityTable
                organizationId={organizationId}
                formatNumber={formatNumber}
              />
            ) : (
              <Empty title={t("overview.devices.linkRequired.title")}>
                {ownSandLink === undefined
                  ? t("overview.devices.linkRequired.missing")
                  : t("overview.devices.linkRequired.invalid")}{" "}
                <Link to={orgPath(RouteId.Integrations, organizationId)}>
                  {t("common.goToIntegrations")}
                </Link>
              </Empty>
            )
          }
        </QueryBoundary>
      </section>
    </>
  );
}

function DeviceCapacityTable({
  organizationId,
  formatNumber,
}: {
  organizationId: string;
  formatNumber: Intl.NumberFormat["format"];
}) {
  const { t } = useI18n();
  const capacity = useQuery(WorkService.method.getCapacity, { organizationId });
  const queryClient = useQueryClient();
  const rejected =
    capacity.error instanceof ConnectError &&
    capacity.error.code === Code.FailedPrecondition;
  // `GetCapacity` fails with `failed_precondition` when OwnSand rejects the
  // API key, and the service then persists the link as invalid. Re-read the
  // link so the Overview swaps this table for the key replacement guidance
  // instead of offering a retry that cannot succeed. Other failures leave the
  // link untouched, so they keep their retry.
  useEffect(() => {
    if (!rejected) return;
    void invalidateServices(queryClient, OwnSandLinkService);
  }, [rejected, capacity.errorUpdatedAt, queryClient]);
  return (
    <QueryBoundary query={capacity} loading={t("overview.devices.loading")}>
      {(data) =>
        data.devices.length === 0 ? (
          <Empty title={t("overview.devices.empty.title")}>
            {t("overview.devices.empty.description")}
          </Empty>
        ) : (
          <div
            className="table-wrap table-wrap-inset"
            role="region"
            aria-label={t("overview.devices.tableRegion")}
            tabIndex={0}
          >
            <table className="table" aria-label={t("overview.devices.table")}>
              <thead>
                <tr>
                  <th scope="col">{t("common.column.device")}</th>
                  <th scope="col">{t("common.column.state")}</th>
                  <th scope="col">{t("overview.devices.column.platform")}</th>
                  <th scope="col">{t("overview.devices.column.vcpus")}</th>
                  <th scope="col">{t("overview.devices.column.memory")}</th>
                  <th scope="col">{t("overview.devices.column.disk")}</th>
                  <th scope="col">{t("overview.devices.column.runners")}</th>
                </tr>
              </thead>
              <tbody>
                {data.devices.map((d) => (
                  <DeviceRow
                    key={d.ownsandDeviceId}
                    device={d}
                    formatNumber={formatNumber}
                  />
                ))}
              </tbody>
            </table>
          </div>
        )
      }
    </QueryBoundary>
  );
}

function ResourceMeter({ percent }: { percent: number }) {
  return (
    <span className="meter-track" aria-hidden="true">
      <span
        className="meter-fill"
        data-high={percent >= 85}
        style={{ width: `${percent}%` }}
      />
    </span>
  );
}

function DeviceRow({
  device: d,
  formatNumber,
}: {
  device: DeviceCapacity;
  formatNumber: Intl.NumberFormat["format"];
}) {
  const { lang, t } = useI18n();
  const runners = d.runners.reduce((sum, r) => sum + r.count, 0);
  const vcpuUsed = d.allocation?.vcpuCount ?? 0n;
  const vcpuLimit = d.effectiveVcpuLimit;
  const memUsed = d.allocation?.memoryMib ?? 0n;
  const memLimit = d.limits?.memoryMib ?? 0n;
  const diskUsed = d.allocation?.diskGib ?? 0n;
  const diskLimit = d.limits?.diskGib ?? 0n;
  return (
    <tr>
      <td>{d.name || <ShortId id={d.ownsandDeviceId} />}</td>
      <td>
        <StateBadge
          text={t(enumLabel(labels.deviceState, d.state))}
          tone={
            d.state === DeviceState.ONLINE
              ? BadgeVariant.Success
              : BadgeVariant.Neutral
          }
        />
      </td>
      <td>
        {d.hostOs} · {d.arch}
      </td>
      <td>
        <div className="meter-cell">
          <span>
            {t("overview.devices.vcpuUsage", {
              used: formatNumber(vcpuUsed),
              limit: formatNumber(vcpuLimit),
            })}
            {d.limits !== undefined &&
            d.limits.vcpuOvercommitPercent !== 100 ? (
              <span className="muted">
                {" "}
                {t("overview.devices.overcommit", {
                  vcpus: formatNumber(d.limits.vcpuCount),
                  percent: formatNumber(d.limits.vcpuOvercommitPercent),
                })}
              </span>
            ) : null}
          </span>
          <ResourceMeter percent={usagePercent(vcpuUsed, vcpuLimit)} />
        </div>
      </td>
      <td>
        <div className="meter-cell">
          <span>
            {t("overview.devices.memoryUsage", {
              used: formatNumber(memUsed),
              limit: formatNumber(memLimit),
            })}
          </span>
          <ResourceMeter percent={usagePercent(memUsed, memLimit)} />
        </div>
      </td>
      <td>
        <div className="meter-cell">
          <span>
            {t("overview.devices.diskUsage", {
              used: formatNumber(diskUsed),
              limit: formatNumber(diskLimit),
            })}
          </span>
          <ResourceMeter percent={usagePercent(diskUsed, diskLimit)} />
        </div>
      </td>
      <td>
        {formatNumber(runners)}
        {d.runners.length > 0 ? (
          <span className="muted">
            {" "}
            {t("overview.devices.runnerBreakdown", {
              runners: new Intl.ListFormat(lang, {
                type: "unit",
                style: "short",
              }).format(
                d.runners
                  .filter((r) => r.count > 0)
                  .map((r) =>
                    t("overview.devices.runnerCount", {
                      state: t(enumLabel(labels.runnerState, r.state)),
                      count: formatNumber(r.count),
                    }),
                  ),
              ),
            })}
          </span>
        ) : null}
      </td>
    </tr>
  );
}
