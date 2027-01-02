// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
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
import { useEffect, useMemo, useReducer, useRef, useState } from "react";
import { watchQueue } from "sandrun-sdk";
import { invalidateOrganizationCapacity, resetWorkLists } from "../api.ts";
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
import {
  enumLabel,
  formatQueueWait,
  labels,
  queueWaitMs,
  RUNNING_REQUEST_STATES,
  WARM_RUNNER_STATES,
} from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  applyQueueEvent,
  initialQueueView,
  LiveState,
  QueueViewActionKind,
  waitingInQueueOrder,
} from "../queue.ts";
import { Link, orgPath, RouteId, useRouter } from "../router.tsx";
import { useMobileTableLayout } from "../use-media-query.ts";
import { useQueueWaitClock } from "../use-queue-wait-clock.ts";
import { useRefreshRejectedLink } from "../use-refresh-rejected-link.ts";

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
  // Keep fractional percent so a nonzero allocation below one percent still
  // draws a proportional fill. Scale by 1e6 percent units to preserve ratios.
  return Number((used * 100_000_000n) / limit) / 1_000_000;
}

interface DeviceRunnerCount {
  state: RunnerState;
  count: number;
}

function orderedRunnerStates(
  states: Iterable<RunnerState>,
  preferredStates: readonly RunnerState[] = [],
): RunnerState[] {
  const preferred = [...new Set(preferredStates)];
  return [
    ...preferred,
    ...RUNNER_ORDER.filter((state) => !preferred.includes(state)),
    ...[...states]
      .filter(
        (state) => !preferred.includes(state) && !RUNNER_ORDER.includes(state),
      )
      .sort((a, b) => a - b),
  ];
}

function runnerCountList(
  counts: ReadonlyMap<RunnerState, number>,
  preferredStates: readonly RunnerState[] = [],
): DeviceRunnerCount[] {
  return orderedRunnerStates(counts.keys(), preferredStates).flatMap(
    (state) => {
      const count = counts.get(state) ?? 0;
      return count > 0 ? [{ state, count }] : [];
    },
  );
}

function liveDeviceRunnerCounts(
  runners: Iterable<{ ownsandDeviceId: string; state: RunnerState }>,
): Map<string, DeviceRunnerCount[]> {
  const countsByDevice = new Map<string, Map<RunnerState, number>>();
  for (const runner of runners) {
    if (runner.ownsandDeviceId === "") continue;
    const counts = countsByDevice.get(runner.ownsandDeviceId) ?? new Map();
    counts.set(runner.state, (counts.get(runner.state) ?? 0) + 1);
    countsByDevice.set(runner.ownsandDeviceId, counts);
  }
  return new Map(
    [...countsByDevice].map(([deviceId, counts]) => [
      deviceId,
      runnerCountList(counts),
    ]),
  );
}

/**
 * Identifies the direct runners assigned to devices. The capacity snapshot
 * carries their allocation, so a change to this set requires a new read.
 */
function liveDeviceRunnerSignature(
  runners: Iterable<{
    runnerId: string;
    ownsandDeviceId: string;
    state: RunnerState;
  }>,
): string {
  const entries: string[] = [];
  for (const runner of runners) {
    if (runner.ownsandDeviceId === "") continue;
    entries.push(
      `${runner.runnerId}\u0000${runner.state}\u0000${runner.ownsandDeviceId}`,
    );
  }
  entries.sort();
  return entries.join("\n");
}

function combinedDeviceRunnerCounts(
  devices: readonly DeviceCapacity[],
  liveCounts: ReadonlyMap<string, readonly DeviceRunnerCount[]>,
): Map<string, DeviceRunnerCount[]> {
  const combined = new Map<string, DeviceRunnerCount[]>();
  for (const device of devices) {
    const counts = new Map<RunnerState, number>();
    for (const { state, count } of device.delegatedRunners) {
      counts.set(state, (counts.get(state) ?? 0) + count);
    }
    for (const { state, count } of liveCounts.get(device.ownsandDeviceId) ??
      []) {
      counts.set(state, (counts.get(state) ?? 0) + count);
    }
    combined.set(
      device.ownsandDeviceId,
      runnerCountList(counts, [
        ...new Set(device.runners.map((runner) => runner.state)),
      ]),
    );
  }
  return combined;
}

/**
 * `GetCapacity` reports delegated and unknown-binding runners separately, as
 * direct views such as `WatchQueue` omit them. Add the live direct runner
 * counts to those capacity counts and keep the capacity snapshot state order.
 */
function useDeviceRunnerCounts(
  devices: readonly DeviceCapacity[] | undefined,
  liveCounts: ReadonlyMap<string, readonly DeviceRunnerCount[]> | undefined,
): ReadonlyMap<string, DeviceRunnerCount[]> | undefined {
  return useMemo(
    () =>
      devices === undefined || liveCounts === undefined
        ? undefined
        : combinedDeviceRunnerCounts(devices, liveCounts),
    [devices, liveCounts],
  );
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
  const { navigate, mount } = useRouter();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const [view, dispatch] = useReducer(
    applyQueueEvent,
    undefined,
    initialQueueView,
  );
  const [streamError, setStreamError] = useState<unknown>();
  const [attempt, setAttempt] = useState(0);
  const now = useQueueWaitClock(view.hasSnapshot);
  const mobileCards = useMobileTableLayout();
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

  // The live view and the cached Requests, Runners and Dev Sessions lists are
  // independent sources. A cached list can hold work that the live view already
  // shows as ended, and opening it within the stale time would offer Cancel or
  // Delete for that work. Reset the lists whenever the live view changes, so
  // that the next visit reads current data and never shows the old rows while
  // that read is pending. No work list is mounted on this page, so the reset
  // starts no read here. A view without a completed snapshot holds no live data.
  useEffect(() => {
    if (!view.hasSnapshot) return;
    void resetWorkLists(queryClient, transport, organizationId);
  }, [
    view.hasSnapshot,
    view.requests,
    view.runners,
    queryClient,
    transport,
    organizationId,
  ]);

  const { query: profiles, profileNames } =
    useWorkRunnerProfiles(organizationId);
  const link = useQuery(
    OwnSandLinkService.method.getOwnSandLink,
    {
      organizationId,
    },
    { enabled: !mount },
  );
  const ownSandLink = usableQueryData(link)?.link;
  const devicesUrl = mount
    ? `${mount.organizationPath}/ownsand/devices`
    : ownSandLink && ownsandDevicesUrl(ownSandLink.ownsandOrganizationId);

  const waiting = waitingInQueueOrder(view.requests.values());
  const activeCount = view.requests.size - waiting.length;
  const runningCount = [...view.requests.values()].filter((r) =>
    RUNNING_REQUEST_STATES.has(r.state),
  ).length;
  const runnerCounts = new Map<RunnerState, number>();
  for (const runner of view.runners.values()) {
    runnerCounts.set(runner.state, (runnerCounts.get(runner.state) ?? 0) + 1);
  }
  const runnersByState = orderedRunnerStates(runnerCounts.keys()).map(
    (state) => ({
      state,
      count: runnerCounts.get(state) ?? 0,
    }),
  );
  const busyRunners = runnerCounts.get(RunnerState.BUSY) ?? 0;
  const warmRunners = [...WARM_RUNNER_STATES].reduce(
    (sum, state) => sum + (runnerCounts.get(state) ?? 0),
    0,
  );
  const awaitingFirstSnapshot =
    !view.hasSnapshot && view.live !== LiveState.Disconnected;
  // Device runner counts combine the delegated runners from GetCapacity with
  // the live direct runners from WatchQueue once its snapshot is available.
  const liveRunnerCounts = view.hasSnapshot
    ? liveDeviceRunnerCounts(view.runners.values())
    : undefined;
  const liveRunnerSignature = useMemo(
    () =>
      view.hasSnapshot
        ? liveDeviceRunnerSignature(view.runners.values())
        : undefined,
    [view.hasSnapshot, view.runners],
  );
  const lastRunnerSignature = useRef<string | undefined>(undefined);
  // `GetCapacity` reads device allocation and delegated runner counts from a
  // snapshot. Read it again after the live direct runner set changes so the
  // device usage and counts converge with the queue summary. The first
  // completed snapshot only records the baseline because the initial capacity
  // read already covers it.
  useEffect(() => {
    if (liveRunnerSignature === undefined) return;
    const previous = lastRunnerSignature.current;
    lastRunnerSignature.current = liveRunnerSignature;
    if (previous === undefined || previous === liveRunnerSignature) return;
    void invalidateOrganizationCapacity(queryClient, transport, organizationId);
  }, [liveRunnerSignature, queryClient, transport, organizationId]);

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
      {view.failures > 0 ? (
        <p className="notice" role="status">
          {plural("overview.live.retrying", view.failures)}
        </p>
      ) : null}
      {streamError !== undefined ? (
        <ErrorNotice
          title={t("overview.queue.loadFailed")}
          retryAriaLabel={t("overview.queue.retry", {
            action: t("common.tryAgain"),
          })}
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
              value={formatNumber(activeCount)}
            />
          </button>
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Runners, organizationId))}
          >
            <StatCard
              label={t("runners.kpi.busy")}
              value={formatNumber(busyRunners)}
            />
          </button>
          <button
            type="button"
            className="kpi-link-button"
            onClick={() => navigate(orgPath(RouteId.Runners, organizationId))}
          >
            <StatCard
              label={t("runners.kpi.warm")}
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
        {awaitingFirstSnapshot ? (
          <Loading label={t("overview.queue.loading")} />
        ) : !view.hasSnapshot ? null : waiting.length === 0 ? (
          <Empty title={t("overview.queue.empty.title")}>
            {t("overview.queue.empty.description")}
          </Empty>
        ) : mobileCards ? (
          <ul className="data-card-list" aria-label={t("overview.queue.title")}>
            {waiting.map((r, index) => (
              <li key={r.requestId} className="data-card">
                <div className="data-card-head">
                  <span className="data-card-title">
                    <ShortId id={r.requestId} />
                  </span>
                  <span className="data-card-status">
                    <StateBadge
                      text={t(enumLabel(labels.priority, r.priority))}
                      tone={priorityTone(r.priority)}
                    />
                  </span>
                </div>
                <dl className="data-card-fields">
                  <div className="data-card-field">
                    <dt>{t("overview.queue.column.position")}</dt>
                    <dd>{formatNumber(index + 1)}</dd>
                  </div>
                  <div className="data-card-field">
                    <dt>{t("common.column.kind")}</dt>
                    <dd>{t(enumLabel(labels.workloadKind, r.kind))}</dd>
                  </div>
                  <div className="data-card-field">
                    <dt>{t("common.column.profile")}</dt>
                    <dd>
                      {profileNames?.get(r.runnerProfileId) ?? (
                        <ShortId id={r.runnerProfileId} />
                      )}
                    </dd>
                  </div>
                  <div className="data-card-field">
                    <dt>{t("overview.queue.column.waiting")}</dt>
                    <dd>{formatQueueWait(queueWaitMs(r, now), i18n)}</dd>
                  </div>
                </dl>
              </li>
            ))}
          </ul>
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
                    <td>{formatQueueWait(queueWaitMs(r, now), i18n)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {view.hasSnapshot && runningCount > 0 ? (
          <p className="muted section-footnote">
            {plural("overview.queue.running", runningCount)}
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
        {awaitingFirstSnapshot ? (
          <Loading label={t("overview.runners.loading")} />
        ) : view.hasSnapshot ? (
          <dl className="runner-state-grid">
            {runnersByState.map(({ state, count }) => (
              <div
                className="runner-state-card"
                key={state}
                data-active={count > 0}
              >
                <dt>{t(enumLabel(labels.runnerState, state))}</dt>
                <dd>{formatNumber(count)}</dd>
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
          {devicesUrl ? (
            <a
              className="section-link"
              href={devicesUrl}
              target="_blank"
              rel="noreferrer"
            >
              {t("overview.devices.manage")}
            </a>
          ) : null}
        </div>
        {mount ? (
          <DeviceCapacityTable
            organizationId={organizationId}
            formatNumber={formatNumber}
            liveRunnerCounts={liveRunnerCounts}
          />
        ) : (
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
                  liveRunnerCounts={liveRunnerCounts}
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
        )}
      </section>
    </>
  );
}

function renderedDeviceName(name: string): string {
  return name.normalize("NFC").replace(/\s+/g, " ").trim();
}

/**
 * Device names another device in the pool shares after the browser's rendered
 * whitespace collapse and Unicode NFC normalization. Devices with a shared
 * rendered name show their short ID too, so the capacity report can be matched
 * to the right OwnSand device.
 */
function duplicateDeviceNames(
  devices: readonly DeviceCapacity[],
): ReadonlySet<string> {
  const counts = new Map<string, number>();
  for (const device of devices) {
    const name = renderedDeviceName(device.name);
    if (name === "") continue;
    counts.set(name, (counts.get(name) ?? 0) + 1);
  }
  return new Set(
    [...counts].filter(([, count]) => count > 1).map(([name]) => name),
  );
}

function DeviceIdentity({
  device: d,
  showId,
}: {
  device: DeviceCapacity;
  showId: boolean;
}) {
  if (renderedDeviceName(d.name) === "") {
    return <ShortId id={d.ownsandDeviceId} />;
  }
  return (
    <span className="device-identity">
      <span>{d.name}</span>
      {showId ? (
        <>
          {" "}
          <ShortId id={d.ownsandDeviceId} />
        </>
      ) : null}
    </span>
  );
}

function DeviceCapacityTable({
  organizationId,
  formatNumber,
  liveRunnerCounts,
}: {
  organizationId: string;
  formatNumber: Intl.NumberFormat["format"];
  liveRunnerCounts:
    ReadonlyMap<string, readonly DeviceRunnerCount[]> | undefined;
}) {
  const { t } = useI18n();
  const mobileCards = useMobileTableLayout();
  const capacity = useQuery(WorkService.method.getCapacity, { organizationId });
  const capacityData = usableQueryData(capacity);
  const runnerCounts = useDeviceRunnerCounts(
    capacityData?.devices,
    liveRunnerCounts,
  );
  // After a rejected key, the Overview swaps this table for the key replacement
  // guidance instead of offering a retry that cannot succeed. Other failures
  // keep their retry.
  useRefreshRejectedLink(organizationId, capacity);
  return (
    <QueryBoundary
      query={capacity}
      loading={t("overview.devices.loading")}
      errorTitle={t("overview.devices.loadFailed")}
      retryAriaLabel={t("overview.devices.retry", {
        action: t("common.tryAgain"),
      })}
    >
      {(data) => {
        const duplicateNames = duplicateDeviceNames(data.devices);
        const showsId = (d: DeviceCapacity) =>
          duplicateNames.has(renderedDeviceName(d.name));
        return data.devices.length === 0 ? (
          <Empty title={t("overview.devices.empty.title")}>
            {t("overview.devices.empty.description")}
          </Empty>
        ) : mobileCards ? (
          <ul
            className="data-card-list"
            aria-label={t("overview.devices.table")}
          >
            {data.devices.map((d) => (
              <DeviceCard
                key={d.ownsandDeviceId}
                device={d}
                showId={showsId(d)}
                runners={
                  runnerCounts === undefined
                    ? d.runners
                    : (runnerCounts.get(d.ownsandDeviceId) ?? [])
                }
                formatNumber={formatNumber}
              />
            ))}
          </ul>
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
                    showId={showsId(d)}
                    runners={
                      runnerCounts === undefined
                        ? d.runners
                        : (runnerCounts.get(d.ownsandDeviceId) ?? [])
                    }
                    formatNumber={formatNumber}
                  />
                ))}
              </tbody>
            </table>
          </div>
        );
      }}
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
  showId,
  runners: deviceRunners,
  formatNumber,
}: {
  device: DeviceCapacity;
  showId: boolean;
  runners: readonly DeviceRunnerCount[];
  formatNumber: Intl.NumberFormat["format"];
}) {
  const { lang, t } = useI18n();
  const runners = deviceRunners.reduce((sum, r) => sum + r.count, 0);
  const vcpuUsed = d.allocation?.vcpuCount ?? 0n;
  const vcpuLimit = d.effectiveVcpuLimit;
  const memUsed = d.allocation?.memoryMib ?? 0n;
  const memLimit = d.limits?.memoryMib ?? 0n;
  const diskUsed = d.allocation?.diskGib ?? 0n;
  const diskLimit = d.limits?.diskGib ?? 0n;
  return (
    <tr>
      <td>
        <DeviceIdentity device={d} showId={showId} />
      </td>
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
        {deviceRunners.length > 0 ? (
          <span className="muted">
            {" "}
            {t("overview.devices.runnerBreakdown", {
              runners: new Intl.ListFormat(lang, {
                type: "unit",
                style: "short",
              }).format(
                deviceRunners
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

function DeviceCard({
  device: d,
  showId,
  runners: deviceRunners,
  formatNumber,
}: {
  device: DeviceCapacity;
  showId: boolean;
  runners: readonly DeviceRunnerCount[];
  formatNumber: Intl.NumberFormat["format"];
}) {
  const { lang, t } = useI18n();
  const runners = deviceRunners.reduce((sum, r) => sum + r.count, 0);
  const vcpuUsed = d.allocation?.vcpuCount ?? 0n;
  const vcpuLimit = d.effectiveVcpuLimit;
  const memUsed = d.allocation?.memoryMib ?? 0n;
  const memLimit = d.limits?.memoryMib ?? 0n;
  const diskUsed = d.allocation?.diskGib ?? 0n;
  const diskLimit = d.limits?.diskGib ?? 0n;
  return (
    <li className="data-card">
      <div className="data-card-head">
        <span className="data-card-title">
          <DeviceIdentity device={d} showId={showId} />
        </span>
        <span className="data-card-status">
          <StateBadge
            text={t(enumLabel(labels.deviceState, d.state))}
            tone={
              d.state === DeviceState.ONLINE
                ? BadgeVariant.Success
                : BadgeVariant.Neutral
            }
          />
        </span>
      </div>
      <dl className="data-card-fields">
        <div className="data-card-field">
          <dt>{t("overview.devices.column.platform")}</dt>
          <dd>
            {d.hostOs} · {d.arch}
          </dd>
        </div>
        <div className="data-card-field">
          <dt>{t("overview.devices.column.runners")}</dt>
          <dd>
            {formatNumber(runners)}
            {deviceRunners.length > 0 ? (
              <span className="muted">
                {" "}
                {t("overview.devices.runnerBreakdown", {
                  runners: new Intl.ListFormat(lang, {
                    type: "unit",
                    style: "short",
                  }).format(
                    deviceRunners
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
          </dd>
        </div>
        <div className="data-card-field data-card-field-wide">
          <dt>{t("overview.devices.column.vcpus")}</dt>
          <dd>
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
          </dd>
        </div>
        <div className="data-card-field data-card-field-wide">
          <dt>{t("overview.devices.column.memory")}</dt>
          <dd>
            <div className="meter-cell">
              <span>
                {t("overview.devices.memoryUsage", {
                  used: formatNumber(memUsed),
                  limit: formatNumber(memLimit),
                })}
              </span>
              <ResourceMeter percent={usagePercent(memUsed, memLimit)} />
            </div>
          </dd>
        </div>
        <div className="data-card-field data-card-field-wide">
          <dt>{t("overview.devices.column.disk")}</dt>
          <dd>
            <div className="meter-cell">
              <span>
                {t("overview.devices.diskUsage", {
                  used: formatNumber(diskUsed),
                  limit: formatNumber(diskLimit),
                })}
              </span>
              <ResourceMeter percent={usagePercent(diskUsed, diskLimit)} />
            </div>
          </dd>
        </div>
      </dl>
    </li>
  );
}
