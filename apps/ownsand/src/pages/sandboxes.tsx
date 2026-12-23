// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  Code,
  ConnectError,
  createContextValues,
  type Transport,
} from "@connectrpc/connect";
import {
  hashKey,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import {
  NumberInput,
  type NumberInputDraft,
  type NumberInputIntegerBoundsDraft,
} from "delino-ui/number-input";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { TextField } from "delino-ui/text-field";
import { Textarea } from "delino-ui/textarea";
import {
  BaseImage,
  DeviceState,
  NetworkMode,
  SandboxState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  CreateSandboxRequestSchema,
  type Sandbox,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { useEffect, useMemo, useRef, useState } from "react";
import {
  type DispatchDeadline,
  dispatchDeadlineKey,
  dispatchDeadlineRemainingMs,
  invalidateServices,
  POLL_INTERVAL_MS,
  sandboxEnded,
  sandboxSettling,
} from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  FormDialog,
  ListNoun,
  Loading,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  SandboxStateBadge,
  ShortId,
  TableRegion,
  isTerminalError,
  shortIdText,
} from "../components/ui.tsx";
import { isDeviceUnavailableInCache, useDevices } from "../devices.ts";
import {
  deviceOptionLabel,
  deviceSelectLabels,
  formatMib,
  formatPlainNumber,
  formatTime,
  labels,
  MAX_INT32,
} from "../format.ts";
import {
  MAX_DISK_GIB,
  MAX_RESOURCE_INT64,
  parseLabels,
  resourceErrors,
  ttlErrors,
} from "../forms.ts";
import { useI18n } from "../i18n.ts";
import {
  cancelUncachedList,
  getNextPageParam,
  hasRepeatedContinuation,
  refetchUnlessRetryableOrRepeated,
  rejectedContinuationError,
  repeatedContinuationError,
  useRejectedContinuation,
} from "../pagination.ts";
import { can, Permission } from "../roles.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import { useSnapshots, useTemplates } from "../snapshot-lists.ts";
import { enumText, type Text } from "../text.ts";
import { uuidV7 } from "../uuid.ts";

const ALL = "all";
const CREATE_RESERVATION_MS = 24 * 60 * 60 * 1000;
const SANDBOX_ID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

interface CreateAttempt {
  readonly request: MessageInitShape<typeof CreateSandboxRequestSchema> & {
    organizationId: string;
  };
  readonly wallDeadline: number;
  readonly monotonicDeadline: number;
  status: "pending" | "unconfirmed" | "expired";
  /**
   * The Unauthenticated rejection of the latest replay. While it is set, the
   * session is gone: the dialog offers sign-in and no retry, and the outcome
   * of the first request stays uncertain. The next outcome of any other kind
   * clears it.
   */
  replayAuthError?: ConnectError;
  sourceLabel: string;
  deviceLabel: string | undefined;
}

function createReplayRemainingMs(attempt: CreateAttempt): number {
  return dispatchDeadlineRemainingMs(createReplayDeadline(attempt));
}

function createReplayDeadline(attempt: CreateAttempt): DispatchDeadline {
  return {
    wallMs: attempt.wallDeadline,
    monotonicMs: attempt.monotonicDeadline,
  };
}

/** Whether CreateSandbox rejected the request before reserving a sandbox. */
function isCreateRejection(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    (error.code === Code.InvalidArgument ||
      error.code === Code.FailedPrecondition ||
      error.code === Code.NotFound ||
      error.code === Code.PermissionDenied ||
      error.code === Code.Unauthenticated ||
      error.code === Code.ResourceExhausted)
  );
}

/** Route `sandboxes`: the sandbox list with filters and creation. */
export function SandboxesPage() {
  const { organizationId, name: orgName, role } = useOrg();
  const i18n = useI18n();
  const { t, lang } = i18n;
  const queryClient = useQueryClient();
  const [state, setState] = useState<string>(ALL);
  const [search, setSearch] = useState("");
  // `missing` becomes true once a complete inventory omits the selected device.
  // It stays true across later pending, partial or failed inventory reads until
  // the inventory lists the device again or the user changes the filter.
  const [deviceFilter, setDeviceFilter] = useState<{
    id: string;
    name: string | undefined;
    missing: boolean;
  } | null>(null);
  // The saved "Show ended sandboxes" preference. It applies only under All states.
  const [includeEnded, setIncludeEnded] = useState(false);
  const [creating, setCreating] = useState(false);
  const deviceList = useDevices(organizationId);
  const { devices } = deviceList;
  const deviceNames = useMemo(
    () => new Map(devices.map((d) => [d.deviceId, d.name])),
    [devices],
  );
  // The filter shows the name alone, so devices with the same name need the
  // ID in their option text.
  const filterLabels = useMemo(
    () =>
      deviceSelectLabels(
        devices.map((d) => ({ deviceId: d.deviceId, label: d.name })),
      ),
    [devices],
  );
  const deviceId = deviceFilter?.id;
  const deviceName =
    deviceId === undefined ? undefined : deviceNames.get(deviceId);
  // Keep the last name shown for the selected device across inventory refreshes.
  // Only a complete inventory can establish absence, and only a listed device
  // clears it: pending, partial and failed reads leave the flag unchanged.
  if (deviceFilter) {
    const listed = deviceNames.has(deviceFilter.id);
    const missing = listed
      ? false
      : deviceFilter.missing || deviceList.isComplete;
    const name = deviceName ?? deviceFilter.name;
    if (name !== deviceFilter.name || missing !== deviceFilter.missing) {
      setDeviceFilter({ id: deviceFilter.id, name, missing });
    }
  }
  const missingDeviceLabel = deviceFilter?.missing
    ? deviceFilter.name || deviceFilter.id
    : undefined;
  // An explicit state decides whether ended sandboxes show: DELETED and FAILED
  // select only ended rows, and any other state selects none. Only All states
  // lets the saved preference decide, so the request sends it only there.
  const explicitState =
    state === ALL ? undefined : (Number(state) as SandboxState);
  const stateIsEnded =
    explicitState === SandboxState.DELETED ||
    explicitState === SandboxState.FAILED;
  const effectiveIncludeEnded =
    explicitState === undefined ? includeEnded : stateIsEnded;
  const transport = useTransport();
  const listOptions = createInfiniteQueryOptions(
    SandboxService.method.listSandboxes,
    {
      organizationId,
      pageSize: 50,
      pageToken: "",
      state: explicitState,
      deviceId,
      includeEnded: explicitState === undefined ? includeEnded : false,
    },
    {
      transport,
      pageParamKey: "pageToken",
      // A token that the chain already used ends paging, so **Show more**
      // never sends it again (see `repeatedContinuation` below).
      getNextPageParam,
    },
  );
  const list = useInfiniteQuery({
    ...listOptions,
    refetchOnWindowFocus: refetchUnlessRetryableOrRepeated,
    refetchOnReconnect: refetchUnlessRetryableOrRepeated,
    refetchInterval: (query) => {
      // A terminal error (not found, permission denied, unauthenticated)
      // cannot clear on its own, so stale settling rows must not poll.
      if (isTerminalError(query.state.error)) return false;
      if (!refetchUnlessRetryableOrRepeated(query)) return false;
      return query.state.data?.pages.some((p) =>
        p.sandboxes.some(sandboxSettling),
      )
        ? POLL_INTERVAL_MS
        : false;
    },
  });
  const listKey = hashKey(listOptions.queryKey);
  const { data: listData, isSuccess: listSucceeded } = list;
  const previousDeleting = useRef({ key: listKey, ids: new Set<string>() });
  useEffect(() => {
    if (previousDeleting.current.key !== listKey) {
      previousDeleting.current = { key: listKey, ids: new Set() };
    }
    if (!listSucceeded || listData === undefined) return;

    // A failed refresh can keep stale rows on screen. Only a successful
    // response with an explicit terminal row confirms an allocation change.
    const before = previousDeleting.current.ids;
    const deleting = new Set<string>();
    let settled = false;
    for (const page of listData.pages) {
      for (const sandbox of page.sandboxes) {
        if (sandbox.state === SandboxState.DELETING) {
          deleting.add(sandbox.sandboxId);
        } else if (before.has(sandbox.sandboxId) && sandboxEnded(sandbox)) {
          settled = true;
        }
      }
    }
    previousDeleting.current.ids = deleting;
    if (settled) void invalidateServices(queryClient, DeviceService);
  }, [listData, listKey, listSucceeded, queryClient]);

  const pendingNextPages = useRef(new Set<string>());

  async function requestNextPage() {
    const pending = pendingNextPages.current;
    if (pending.has(listKey)) return;

    // Supersede a background refresh. Guard the continuation before React
    // can disable the button, and hold the guard for this query until it settles.
    pending.add(listKey);
    try {
      await list.fetchNextPage({ cancelRefetch: true });
    } finally {
      pending.delete(listKey);
    }
  }
  const sandboxes = list.data?.pages.flatMap((p) => p.sandboxes) ?? [];
  const normalizedSearch = search.trim().toLowerCase();
  const visibleSandboxes =
    normalizedSearch === ""
      ? sandboxes
      : sandboxes.filter((s) => {
          if (s.sandboxId.toLowerCase().includes(normalizedSearch)) return true;
          const dName = deviceNames.get(s.deviceId);
          if (dName && dName.toLowerCase().includes(normalizedSearch)) {
            return true;
          }
          return Object.entries(s.labels).some(
            ([k, v]) =>
              `${k}=${v}`.toLowerCase().includes(normalizedSearch) ||
              k.toLowerCase().includes(normalizedSearch) ||
              v.toLowerCase().includes(normalizedSearch),
          );
        });
  const onlineDeviceCount = devices.filter(
    (d) => d.state === DeviceState.ONLINE,
  ).length;
  const runningCount = sandboxes.filter(
    (s) => s.state === SandboxState.RUNNING,
  ).length;
  const pausedCount = sandboxes.filter(
    (s) => s.state === SandboxState.PAUSED,
  ).length;
  const startingCount = sandboxes.filter(
    (s) => s.state === SandboxState.CREATING,
  ).length;
  const activeVcpus = sandboxes.reduce(
    (sum, s) =>
      s.state === SandboxState.RUNNING || s.state === SandboxState.CREATING
        ? sum + (s.resources?.vcpuCount ?? 0)
        : sum,
    0,
  );
  // A rejected `page_token` fails the same way on every retry, so Show more
  // gives way to a restart from the first page. The loaded rows stay until the
  // restart succeeds.
  const rejection = useRejectedContinuation(list);
  const restartRejectedList = () => list.refetch({ cancelRefetch: false });
  // A successful response can repeat a token that the chain already used. The
  // query then offers no next page, so the list keeps its rows, hides **Show
  // more** and offers a restart from the first page, like a rejected token.
  const repeatedContinuation = hasRepeatedContinuation(list.data);
  // A failed "Show more" request is not a failed refresh of the list: the
  // loaded rows stay, and the error and its retry sit next to the button
  // (`QueryBoundary` would offer `refetch`, which reads the first page again
  // and never requests the failed continuation token). A terminal error
  // (`not_found`, `permission_denied`, `unauthenticated`) still takes the
  // boundary's full-error path, like every other list.
  const nextPageFailed =
    list.isFetchNextPageError && !isTerminalError(list.error);
  // The query keeps the rejected error while the restart is in flight.
  const rejectionShown = rejection !== null && !isTerminalError(list.error);
  const repeatedShown = repeatedContinuation && !isTerminalError(list.error);
  const boundaryQuery = {
    data: list.data,
    error:
      nextPageFailed || (rejection !== null && list.error === rejection)
        ? null
        : list.error,
    isPending: list.isPending,
    isFetching: list.isFetching,
    refetch: list.refetch,
  };

  return (
    <>
      <PageHeader
        title={t("sandboxes.title")}
        description={t("sandboxes.description")}
        action={
          <Button onClick={() => setCreating(true)}>
            {t("sandboxes.create")}
          </Button>
        }
      />
      {!deviceList.boundary.isPending && !deviceList.boundary.error ? (
        <div className="status-strip">
          <span className="status-strip-copy">
            <strong>{orgName}</strong>
            <span className="muted" aria-hidden="true">
              ·
            </span>
            <span className="muted">
              {t("sandboxes.status.devicesOnline", {
                count: formatPlainNumber(onlineDeviceCount, lang),
              })}
            </span>
          </span>
          <div className="actions">
            {can(role, Permission.ViewBilling) ? (
              <Link
                to={`${routePath({ id: RouteId.Settings, organizationId })}?tab=billing`}
              >
                {t("sandboxes.status.viewBilling")} →
              </Link>
            ) : null}
          </div>
        </div>
      ) : null}
      {!list.isPending && !list.error && sandboxes.length > 0 ? (
        <div className="kpi-strip">
          <StatGrid>
            <StatCard
              label={t("sandboxes.kpi.running")}
              value={formatPlainNumber(runningCount, lang)}
              tone={runningCount > 0 ? StatTone.Success : StatTone.Default}
            />
            <StatCard
              label={t("sandboxes.kpi.paused")}
              value={formatPlainNumber(pausedCount, lang)}
            />
            <StatCard
              label={t("sandboxes.kpi.starting")}
              value={formatPlainNumber(startingCount, lang)}
              tone={startingCount > 0 ? StatTone.Warning : StatTone.Default}
            />
            <StatCard
              label={t("sandboxes.kpi.activeVcpus")}
              value={t("sandboxes.kpi.vcpuUnit", {
                count: formatPlainNumber(activeVcpus, lang),
              })}
              tone={activeVcpus > 0 ? StatTone.Accent : StatTone.Default}
            />
          </StatGrid>
        </div>
      ) : null}
      <div className="filters">
        <div className="filters-search">
          <TextField
            label={t("sandboxes.filters.search")}
            placeholder={t("sandboxes.filters.searchPlaceholder")}
            value={search}
            onValueChange={setSearch}
            type="search"
            autoComplete="off"
          />
        </div>
        <Select
          label={t("sandboxes.filters.state")}
          value={state}
          onValueChange={(v) => setState(v ?? ALL)}
        >
          <SelectOption value={ALL}>
            {t("sandboxes.filters.allStates")}
          </SelectOption>
          {Object.values(SandboxState)
            .filter((v): v is SandboxState => typeof v === "number" && v !== 0)
            .map((v) => (
              <SelectOption key={v} value={String(v)}>
                {enumText(i18n, labels.sandboxState, v)}
              </SelectOption>
            ))}
        </Select>
        <Select
          label={t("sandboxes.filters.device")}
          value={deviceId ?? ALL}
          onValueChange={(id) =>
            setDeviceFilter(
              id === null || id === ALL
                ? null
                : { id, name: deviceNames.get(id), missing: false },
            )
          }
        >
          <SelectOption value={ALL}>
            {t("sandboxes.filters.allDevices")}
          </SelectOption>
          {devices.map((d) => (
            <SelectOption key={d.deviceId} value={d.deviceId}>
              {filterLabels.get(d.deviceId)}
            </SelectOption>
          ))}
        </Select>
        <Checkbox
          label={t("sandboxes.filters.showEnded")}
          checked={effectiveIncludeEnded}
          disabled={explicitState !== undefined}
          onCheckedChange={(checked) => setIncludeEnded(checked === true)}
        />
      </div>
      <div className="muted device-filter-status" role="status">
        {missingDeviceLabel
          ? t("sandboxes.filters.deviceMissing", {
              device: missingDeviceLabel,
              allDevices: t("sandboxes.filters.allDevices"),
            })
          : null}
      </div>
      {creating ? null : <DeviceListNotice list={deviceList} />}
      <QueryBoundary query={boundaryQuery} loading={t("sandboxes.loading")}>
        {() => (
          <>
            {visibleSandboxes.length === 0 ? (
              <Empty title={t("sandboxes.empty.title")}>
                {t("sandboxes.empty.description")}
                {deviceList.isComplete &&
                devices.length === 0 &&
                can(role, Permission.ManageEnrollmentTokens) ? (
                  <div className="empty-actions">
                    <Link
                      className="button-link"
                      to={routePath({
                        id: RouteId.EnrollmentTokens,
                        organizationId,
                      })}
                    >
                      {t("devices.add")}
                    </Link>
                  </div>
                ) : null}
              </Empty>
            ) : (
              <TableRegion label={t("sandboxes.table.label")}>
                <table className="table">
                  <thead>
                    <tr>
                      <th scope="col">{t("sandboxes.table.sandbox")}</th>
                      <th scope="col">{t("sandboxes.table.state")}</th>
                      <th scope="col">{t("sandboxes.table.device")}</th>
                      <th scope="col">{t("sandboxes.table.resources")}</th>
                      <th scope="col">{t("sandboxes.table.idleDeadline")}</th>
                      <th scope="col">{t("sandboxes.table.maxDeadline")}</th>
                      <th scope="col">{t("sandboxes.table.labels")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleSandboxes.map((s) => (
                      <SandboxRow
                        key={s.sandboxId}
                        sandbox={s}
                        organizationId={organizationId}
                        deviceName={deviceNames.get(s.deviceId)}
                      />
                    ))}
                  </tbody>
                </table>
              </TableRegion>
            )}
            {rejectionShown ? (
              <ErrorNotice
                error={rejectedContinuationError}
                onRetry={restartRejectedList}
              />
            ) : repeatedShown ? (
              <ErrorNotice
                error={repeatedContinuationError}
                onRetry={restartRejectedList}
              />
            ) : nextPageFailed && !list.isFetchingNextPage ? (
              <ErrorNotice error={list.error} onRetry={requestNextPage} />
            ) : null}
            {list.hasNextPage && !rejectionShown ? (
              <Button
                variant={ButtonVariant.Secondary}
                disabled={list.isFetchingNextPage}
                pendingAnnouncement={t("common.loading")}
                onClick={requestNextPage}
              >
                {t("common.showMore")}
              </Button>
            ) : null}
          </>
        )}
      </QueryBoundary>
      <CreateSandboxDialog
        open={creating}
        onOpenChange={setCreating}
        deviceList={deviceList}
      />
    </>
  );
}

function DeviceListNotice({ list }: { list: ReturnType<typeof useDevices> }) {
  const { t } = useI18n();
  return (
    <QueryBoundary query={list.boundary} loading={t("devices.loading")}>
      {() => <MorePagesNotice noun={ListNoun.Devices} pages={list.pages} />}
    </QueryBoundary>
  );
}

/**
 * The resources of a sandbox in one line, for example
 * `2 vCPU · 4 GiB · 20 GiB disk`. `key` selects the wording; its
 * placeholders are `vcpu`, `memory` and `disk`.
 */
export function resourcesText(
  resources: Sandbox["resources"],
  text: Text,
  key:
    | "sandboxes.resourcesValue"
    | "sandbox.resourcesValue" = "sandboxes.resourcesValue",
): string {
  if (resources === undefined) return "—";
  return text.t(key, {
    vcpu: formatPlainNumber(resources.vcpuCount, text.lang),
    memory: formatMib(resources.memoryMib, text.lang),
    disk: formatPlainNumber(resources.diskGib, text.lang),
  });
}

function SandboxRow({
  sandbox: s,
  organizationId,
  deviceName,
}: {
  sandbox: Sandbox;
  organizationId: string;
  deviceName: string | undefined;
}) {
  const i18n = useI18n();
  const ended = sandboxEnded(s);
  return (
    <tr>
      <td>
        <Link
          to={routePath({
            id: RouteId.Sandbox,
            organizationId,
            sandboxId: s.sandboxId,
          })}
        >
          <ShortId id={s.sandboxId} />
        </Link>
      </td>
      <td>
        <SandboxStateBadge state={s.state} lastKnownState={s.lastKnownState} />
      </td>
      <td>{deviceName ?? <ShortId id={s.deviceId} />}</td>
      <td>{resourcesText(s.resources, i18n)}</td>
      <td>{ended ? "—" : formatTime(s.idleDeadline, i18n.lang)}</td>
      <td>{ended ? "—" : formatTime(s.maxDeadline, i18n.lang)}</td>
      <td className="wrap">
        <LabelList labels={s.labels} />
      </td>
    </tr>
  );
}

export function LabelList({
  labels: values,
}: {
  labels: Record<string, string>;
}) {
  const { t } = useI18n();
  const entries = Object.entries(values);
  if (entries.length === 0)
    return <span className="muted">{t("sandboxes.labels.none")}</span>;
  return (
    <ul className="labels" aria-label={t("sandboxes.labels.list")}>
      {entries.map(([k, v]) => (
        <li key={k}>
          <Badge>
            {k}={v}
          </Badge>
        </li>
      ))}
    </ul>
  );
}

/** The source of a new sandbox, as one select value. */
function sourceOf(value: string) {
  const [kind, id] = value.split(":", 2) as [string, string];
  if (kind === "template")
    return { source: { case: "templateId" as const, value: id } };
  if (kind === "snapshot")
    return { source: { case: "snapshotId" as const, value: id } };
  return {
    source: { case: "baseImage" as const, value: Number(id) as BaseImage },
  };
}

/** Field errors of one submit, in the language passed in. */
type Validation = (text: Pick<Text, "t">) => Record<string, string>;

function CreateSandboxDialog({
  open,
  onOpenChange,
  deviceList,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  deviceList: ReturnType<typeof useDevices>;
}) {
  const { organizationId } = useOrg();
  const i18n = useI18n();
  const { t } = i18n;
  const { devices } = deviceList;
  const { navigate, isCurrentVisit } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const templates = useTemplates(organizationId, "picker", open);
  const snapshots = useSnapshots(organizationId, "picker", open);
  const snapshotOptions = useMemo(() => {
    const labelCounts = new Map<string, number>();
    const readySnapshots = snapshots.rows
      .filter((snapshot) => snapshot.state === SnapshotState.READY)
      .map((snapshot) => {
        const id = snapshot.snapshotId;
        const time = formatTime(snapshot.createTime, i18n.lang);
        const label = t("sandboxes.source.snapshot", {
          id: shortIdText(id),
          time,
        });
        labelCounts.set(label, (labelCounts.get(label) ?? 0) + 1);
        return { id, time, label };
      });
    return readySnapshots.map(({ id, time, label }) => ({
      value: `snapshot:${id}`,
      label:
        labelCounts.get(label) === 1
          ? label
          : t("sandboxes.source.snapshot", { id, time }),
    }));
  }, [snapshots.rows, i18n.lang, t]);
  // A replay carries its deadline so that the transport can refuse to send
  // it when preparing the request (for example refreshing the access token)
  // outlasts the idempotency reservation. Initial requests carry none.
  const baseTransport = useTransport();
  const replayDeadline = useRef<DispatchDeadline | undefined>(undefined);
  const createTransport = useMemo<Transport>(
    () => ({
      ...baseTransport,
      unary: (method, signal, timeout, header, input, contextValues) => {
        const values = contextValues ?? createContextValues();
        values.set(dispatchDeadlineKey, replayDeadline.current);
        return baseTransport.unary(
          method,
          signal,
          timeout,
          header,
          input,
          values,
        );
      },
    }),
    [baseTransport],
  );
  const create = useMutation(SandboxService.method.createSandbox, {
    transport: createTransport,
  });
  const [attempt, setAttempt] = useState<CreateAttempt>();
  const sending = useRef(false);
  const [source, setSource] = useState(`base:${BaseImage.LINUX}`);
  const vcpuDraft = useRef<NumberInputDraft>(null);
  const memoryDraft = useRef<NumberInputDraft>(null);
  const diskDraft = useRef<NumberInputDraft>(null);
  const idleTtlDraft = useRef<NumberInputIntegerBoundsDraft>(null);
  const maxTtlDraft = useRef<NumberInputIntegerBoundsDraft>(null);
  const [vcpu, setVcpu] = useState<number | null>(2);
  const [memory, setMemory] = useState<number | null>(4096);
  const [disk, setDisk] = useState<number | null>(20);
  const [idleMinutes, setIdleMinutes] = useState<number | null>(60);
  const [maxHours, setMaxHours] = useState<number | null>(24);
  const [network, setNetwork] = useState(String(NetworkMode.OUTBOUND));
  const [device, setDevice] = useState(ALL);
  const [labelText, setLabelText] = useState("");
  const [validation, setValidation] = useState<Validation>();
  const errors = validation?.(i18n) ?? {};
  const sourceRequest = sourceOf(source);
  const sourceOptions = [
    ...[BaseImage.LINUX, BaseImage.MACOS, BaseImage.WINDOWS].map((image) => ({
      value: `base:${image}`,
      label: t("sandboxes.source.baseImage", {
        image: enumText(i18n, labels.baseImage, image),
      }),
    })),
    ...templates.rows.map((template) => ({
      value: `template:${template.templateId}`,
      label: t("sandboxes.source.template", { name: template.name }),
    })),
    ...snapshotOptions,
  ];
  const selectedSource = sourceOptions.find(
    (option) => option.value === source,
  );
  // Each option shows the name and the state. Devices with the same text also
  // show their ID.
  const deviceOptionLabels = useMemo(
    () =>
      deviceSelectLabels(
        devices.map((d) => ({
          deviceId: d.deviceId,
          label: deviceOptionLabel(d.name, d.state, i18n),
        })),
      ),
    [devices, i18n],
  );
  const selectedDevice = devices.find((item) => item.deviceId === device);
  const deviceUnavailable = device !== ALL && !selectedDevice;
  const retryAttempt = attempt?.status === "unconfirmed" ? attempt : undefined;
  const expired = attempt?.status === "expired";
  const recovering = retryAttempt !== undefined || expired;
  const replayAuthError = retryAttempt?.replayAuthError;
  const fieldsLocked = attempt !== undefined;

  useEffect(() => {
    if (!retryAttempt) return;
    let timer: number;
    const expireOrSchedule = () => {
      const remaining = createReplayRemainingMs(retryAttempt);
      if (remaining > 0) {
        timer = window.setTimeout(expireOrSchedule, Math.ceil(remaining));
        return;
      }
      setAttempt((current) =>
        current === retryAttempt ? { ...current, status: "expired" } : current,
      );
    };
    expireOrSchedule();
    return () => window.clearTimeout(timer);
  }, [retryAttempt]);

  const reset = () => {
    sending.current = false;
    setAttempt(undefined);
    setValidation(undefined);
    setLabelText("");
  };

  return (
    <FormDialog
      open={open}
      title={t("sandboxes.createDialog.title")}
      wide
      description={t("sandboxes.createDialog.description")}
      submitLabel={
        recovering ? t("sandboxes.createDialog.retry") : t("common.create")
      }
      submitDisabled={
        attempt?.status === "pending" ||
        expired ||
        replayAuthError !== undefined ||
        (!fieldsLocked && (!selectedSource || deviceUnavailable))
      }
      onOpenChange={(next) => {
        onOpenChange(next);
        if (!next) reset();
      }}
      onSubmit={async (opening) => {
        if (sending.current) return;
        // This render's router value belongs to the visit that issued the
        // request, so it also tells whether the user went Back or Forward
        // before the reply. The dialog opening only ends once React commits
        // that route change.
        const issuedOnCurrentVisit = isCurrentVisit;
        let submission = attempt;
        if (submission) {
          if (submission.status !== "unconfirmed") return;
          // The session is gone: only sign-in can continue this attempt.
          if (submission.replayAuthError) return;
          if (createReplayRemainingMs(submission) <= 0) {
            setAttempt({ ...submission, status: "expired" });
            return;
          }
        } else {
          if (!selectedSource || deviceUnavailable) return;
          // The render above can predate an inventory update that landed in
          // the same batch as this click, so check the live cache too.
          if (
            selectedDevice &&
            isDeviceUnavailableInCache(
              queryClient,
              transport,
              organizationId,
              selectedDevice.deviceId,
            )
          ) {
            return;
          }
          // The inputs are read once. The messages are derived from them with
          // the language that is active when they are shown, so a language
          // that loads after the submit translates the visible errors too.
          const ttlInput = {
            idleMinutes:
              idleTtlDraft.current?.valueOutsideBounds() ?? idleMinutes,
            maxHours: maxTtlDraft.current?.valueOutsideBounds() ?? maxHours,
          };
          const memoryValue = memoryDraft.current?.isInvalid()
            ? Number.NaN
            : (memoryDraft.current?.valueBelowMin() ?? memory);
          const resourceInput = {
            vcpu: vcpuDraft.current?.isInvalid()
              ? Number.NaN
              : (vcpuDraft.current?.valueBelowMin() ?? vcpu),
            memory: memoryValue,
            disk: diskDraft.current?.isInvalid()
              ? Number.NaN
              : (diskDraft.current?.valueBelowMin() ?? disk),
          };
          const labelInput = labelText;
          const validate: Validation = (text) => {
            const next: Record<string, string> = {};
            const ttl = ttlErrors(ttlInput, text);
            if (ttl.idle) next.idle = ttl.idle;
            if (ttl.max) next.max = ttl.max;
            Object.assign(next, resourceErrors(resourceInput, text));
            const labels = parseLabels(labelInput, text);
            if ("error" in labels) next.labels = labels.error;
            return next;
          };
          const parsed = parseLabels(labelInput, i18n);
          setValidation(() => validate);
          if (Object.keys(validate(i18n)).length > 0 || "error" in parsed) {
            return;
          }

          // Start the retry window before dispatch. A lost response can
          // hide a reservation made with this key.
          submission = {
            status: "pending",
            wallDeadline: Date.now() + CREATE_RESERVATION_MS,
            monotonicDeadline: performance.now() + CREATE_RESERVATION_MS,
            sourceLabel: selectedSource.label,
            deviceLabel: selectedDevice
              ? deviceOptionLabels.get(selectedDevice.deviceId)
              : undefined,
            request: {
              organizationId,
              idempotencyKey: uuidV7(),
              source: sourceRequest,
              resources: {
                vcpuCount: vcpu!,
                memoryMib: BigInt(memoryValue!),
                diskGib: BigInt(disk!),
              },
              idleTtl: { seconds: BigInt(Math.round(idleMinutes! * 60)) },
              maxTtl: { seconds: BigInt(Math.round(maxHours! * 3600)) },
              placement: selectedDevice
                ? { deviceId: selectedDevice.deviceId }
                : undefined,
              network: { mode: Number(network) as NetworkMode },
              labels: parsed.labels,
            },
          };
          setAttempt(submission);
        }
        sending.current = true;
        replayDeadline.current =
          submission.status === "unconfirmed"
            ? createReplayDeadline(submission)
            : undefined;
        let res;
        let authError: ConnectError | undefined;
        try {
          res = await create.mutateAsync(submission.request);
        } catch (error) {
          if (!opening.isCurrent()) return;
          if (submission.status === "pending" && isCreateRejection(error)) {
            setAttempt(undefined);
            throw error;
          }
          // An error on a replay cannot rule out a reservation from the
          // first request. Unavailable is also ambiguous on the first
          // request, even when the cached device state is offline.
          authError =
            submission.status === "unconfirmed" &&
            error instanceof ConnectError &&
            error.code === Code.Unauthenticated
              ? error
              : undefined;
        } finally {
          if (opening.isCurrent()) sending.current = false;
        }
        if (res) {
          // Refresh allocation and sandbox data in the background so
          // navigation can use the reply immediately.
          void invalidateServices(queryClient, DeviceService);
          const listKey = createConnectQueryKey({
            schema: SandboxService.method.listSandboxes,
            cardinality: "infinite",
            input: { organizationId: submission.request.organizationId },
          });
          void cancelUncachedList(queryClient, listKey, { exact: false }).then(
            () => invalidateServices(queryClient, SandboxService),
          );
        }
        // A request of a dismissed opening neither closes the form of a
        // later opening nor moves the user away from the page they went to.
        // History navigation is the same: it ends the visit before React
        // commits the route, so the opening can still look current here.
        if (!opening.isCurrent() || !issuedOnCurrentVisit()) return;
        const sandboxId = res?.sandbox?.sandboxId;
        if (!sandboxId || !SANDBOX_ID.test(sandboxId)) {
          const deadlineReached = createReplayRemainingMs(submission) <= 0;
          setAttempt((current) => ({
            ...submission,
            replayAuthError: authError,
            status:
              deadlineReached || current?.status === "expired"
                ? "expired"
                : "unconfirmed",
          }));
          return;
        }
        onOpenChange(false);
        reset();
        navigate(
          routePath({
            id: RouteId.Sandbox,
            organizationId,
            sandboxId,
          }),
        );
      }}
    >
      {!fieldsLocked &&
      (templates.boundary.isPending || snapshots.boundary.isPending) ? (
        // Render the source picker once its options are known, so the
        // trigger shows the selected option's name from the start.
        <Loading label={t("sandboxes.createDialog.loadingSources")} />
      ) : (
        <Select
          label={t("sandboxes.createDialog.source")}
          value={selectedSource || fieldsLocked ? source : null}
          placeholder={t("sandboxes.createDialog.chooseSource")}
          disabled={fieldsLocked}
          onValueChange={(v) => v && setSource(v)}
        >
          {sourceOptions.map(({ value, label }) => (
            <SelectOption key={value} value={value}>
              {label}
            </SelectOption>
          ))}
          {!selectedSource && attempt ? (
            <SelectOption value={source}>{attempt.sourceLabel}</SelectOption>
          ) : null}
        </Select>
      )}
      {templates.boundary.isPending ? null : (
        <QueryBoundary
          query={templates.boundary}
          loading={t("templates.loading")}
        >
          {() => (
            <MorePagesNotice
              noun={ListNoun.Templates}
              pages={templates.pages}
            />
          )}
        </QueryBoundary>
      )}
      {snapshots.boundary.isPending ? null : (
        <QueryBoundary
          query={snapshots.boundary}
          loading={t("snapshots.loading")}
        >
          {() => (
            <MorePagesNotice
              noun={ListNoun.Snapshots}
              pages={snapshots.pages}
            />
          )}
        </QueryBoundary>
      )}
      <div className="field-row">
        <NumberInput
          label={t("sandboxes.createDialog.vcpus")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={vcpu}
          disabled={fieldsLocked}
          onValueChange={setVcpu}
          draftRef={vcpuDraft}
          min={1}
          max={MAX_INT32}
          preserveBelowMin
          validateDraftBounds="max"
          error={errors.vcpu}
        />
        <NumberInput
          label={t("sandboxes.createDialog.memory")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={memory}
          disabled={fieldsLocked}
          onValueChange={setMemory}
          draftRef={memoryDraft}
          min={256}
          max={MAX_RESOURCE_INT64}
          preserveBelowMin="zero"
          validateDraftBounds="max"
          step={1}
          largeStep={256}
          error={errors.memory}
        />
        <NumberInput
          label={t("sandboxes.createDialog.disk")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={disk}
          disabled={fieldsLocked}
          onValueChange={setDisk}
          draftRef={diskDraft}
          min={1}
          max={MAX_DISK_GIB}
          preserveBelowMin
          validateDraftBounds="max"
          error={errors.disk}
        />
      </div>
      <div className="field-row">
        <NumberInput
          label={t("sandboxes.createDialog.idleTtl")}
          description={t("sandboxes.createDialog.idleTtlDescription")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={idleMinutes}
          disabled={fieldsLocked}
          onValueChange={setIdleMinutes}
          integerBoundsDraftRef={idleTtlDraft}
          min={1}
          error={errors.idle}
        />
        <NumberInput
          label={t("sandboxes.createDialog.maxTtl")}
          description={t("sandboxes.createDialog.maxTtlDescription")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={maxHours}
          disabled={fieldsLocked}
          onValueChange={setMaxHours}
          integerBoundsDraftRef={maxTtlDraft}
          min={1}
          max={168}
          error={errors.max}
        />
      </div>
      <div className="field-row">
        <Select
          label={t("sandboxes.createDialog.network")}
          value={network}
          disabled={fieldsLocked}
          onValueChange={(v) => v && setNetwork(v)}
        >
          <SelectOption value={String(NetworkMode.OUTBOUND)}>
            {t("sandboxes.createDialog.networkOutbound")}
          </SelectOption>
          <SelectOption value={String(NetworkMode.NONE)}>
            {t("sandboxes.createDialog.networkNone")}
          </SelectOption>
        </Select>
        <Select
          label={t("sandboxes.createDialog.device")}
          value={deviceUnavailable && !fieldsLocked ? null : device}
          placeholder={t("sandboxes.createDialog.chooseDevice")}
          error={
            deviceUnavailable && !fieldsLocked
              ? t("sandboxes.createDialog.deviceUnavailable", {
                  anyDevice: t("sandboxes.createDialog.anyDevice"),
                })
              : undefined
          }
          disabled={fieldsLocked}
          onValueChange={(v) => v && setDevice(v)}
        >
          <SelectOption value={ALL}>
            {t("sandboxes.createDialog.anyDevice")}
          </SelectOption>
          {devices.map((d) => (
            <SelectOption key={d.deviceId} value={d.deviceId}>
              {/* A locked attempt retries the original request, so its device
              keeps the submitted text while the live inventory changes. */}
              {d.deviceId === attempt?.request.placement?.deviceId &&
              attempt.deviceLabel
                ? attempt.deviceLabel
                : deviceOptionLabels.get(d.deviceId)}
            </SelectOption>
          ))}
          {!selectedDevice && attempt?.deviceLabel ? (
            <SelectOption value={device}>{attempt.deviceLabel}</SelectOption>
          ) : null}
        </Select>
      </div>
      {open ? <DeviceListNotice list={deviceList} /> : null}
      <Textarea
        label={t("sandboxes.createDialog.labels")}
        description={t("sandboxes.createDialog.labelsDescription")}
        value={labelText}
        disabled={fieldsLocked}
        onValueChange={setLabelText}
        rows={3}
        error={errors.labels}
      />
      {replayAuthError ? (
        <ErrorNotice error={replayAuthError}>
          <p>{t("sandboxes.createDialog.unconfirmedRetry")}</p>
        </ErrorNotice>
      ) : recovering ? (
        <div className="notice notice-error" role="alert">
          <p>
            {expired
              ? t("sandboxes.createDialog.unconfirmedExpired")
              : t("sandboxes.createDialog.unconfirmedRetry")}
          </p>
        </div>
      ) : null}
    </FormDialog>
  );
}
