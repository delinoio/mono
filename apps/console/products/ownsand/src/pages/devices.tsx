// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useIsMutating,
  useQuery as useReactQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { NumberInput, type NumberInputDraft } from "delino-ui/number-input";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  AgentUpdateState,
  Arch,
  DeviceState,
  GuestOs,
  HostOs,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceService,
  type GetDeviceResponse,
  GetDeviceResponseSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  type CSSProperties,
  type FormEvent,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { cancelUncachedSandboxLists, invalidateServices } from "../api.ts";
import { useOpenerRemovalFocus } from "../components/focus.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  DeviceStateBadge,
  Empty,
  ErrorNotice,
  ListNoun,
  Loading,
  MorePagesNotice,
  PageHeader,
  QueryBoundary,
  RefreshFailedNotice,
  TableRegion,
  showsFullError,
  useActionSignInNotice,
} from "../components/ui.tsx";
import {
  applyConfirmedDeviceRemoval,
  cancelUncachedDeviceList,
  deviceListOptions,
  useDevices,
  useReconcileRemovedDevice,
} from "../devices.ts";
import {
  deviceAllocatedVcpu,
  deviceSelectLabels,
  effectiveVcpuLimit,
  formatBytes,
  formatMib,
  formatPercent,
  formatPlainNumber,
  formatTime,
  labels,
  MAX_INT32,
  OVERCOMMIT_PERCENTAGES,
} from "../format.ts";
import {
  type DeviceLimitError,
  DeviceLimitField,
  deviceLimitsInput,
} from "../forms.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import {
  ALL_SNAPSHOT_LISTS,
  cancelUncachedSnapshotLists,
} from "../snapshot-lists.ts";
import { enumText, type Text } from "../text.ts";

function vcpuSummary(d: Device, text: Text): string {
  const l = d.limits;
  if (l === undefined) return "—";
  return text.t("devices.vcpuSummary", {
    allocated: formatPlainNumber(deviceAllocatedVcpu(d), text.lang),
    effective: formatPlainNumber(d.effectiveVcpuLimitCount, text.lang),
    limit: formatPlainNumber(l.vcpuCount, text.lang),
    ratio: formatPlainNumber(l.vcpuOvercommitPercent / 100, text.lang),
  });
}

/**
 * The host OS and architecture of a device, for example `Linux x86-64`.
 * Absent metadata shows one localized placeholder, and a missing part omits
 * its separator.
 */
function platformText(d: Device, text: Text): string {
  const os =
    d.hostOs === HostOs.UNSPECIFIED
      ? undefined
      : enumText(text, labels.hostOs, d.hostOs);
  const arch =
    d.arch === Arch.UNSPECIFIED
      ? undefined
      : enumText(text, labels.arch, d.arch);
  if (os === undefined) {
    return arch ?? enumText(text, labels.hostOs, d.hostOs);
  }
  if (arch === undefined) return os;
  return text.t("devices.platformValue", { os, arch });
}

/**
 * The agent version and its update state, for example `1.4.2 · Up to date`.
 * Absent metadata shows one localized placeholder, and a missing version or
 * state omits its separator.
 */
function agentText(d: Device, text: Text): string {
  const version = d.agentVersion.trim();
  const state =
    d.updateState === AgentUpdateState.UNSPECIFIED
      ? undefined
      : enumText(text, labels.updateState, d.updateState);
  if (version === "") {
    return state ?? enumText(text, labels.updateState, d.updateState);
  }
  if (state === undefined) return version;
  return text.t("devices.agentValue", { version, state });
}

/**
 * Virtualization.framework runs at most two macOS guests on one host, as in
 * `servers/ownsand-api/internal/scheduler`.
 */
const MAX_MACOS_GUESTS = 2;

function meterPercent(allocated: bigint, limit: bigint): number {
  if (allocated <= 0n) return 0;
  if (limit <= 0n) return 100;
  if (allocated >= limit) return 100;
  const whole = Number((allocated * 100n) / limit);
  if (whole > 0) return whole;
  // Integer division drops the fraction of a small nonzero allocation (1 of
  // 128 is 0.78125 percent). Keep that fraction so the meter is not empty.
  // The allocation is below the limit, so the scaled quotient stays below 1e8
  // and converts to a number safely.
  const micros = (allocated * 100_000_000n) / limit;
  return Math.max(Number(micros) / 1_000_000, 0.000001);
}

function meterFillStyle(percent: number, allocated: bigint): CSSProperties {
  return {
    width: `${percent}%`,
    // A positive allocation that is narrower than one pixel would still look
    // empty, so keep a minimum visible fill while zero stays empty.
    minWidth: allocated > 0n ? "1px" : undefined,
  };
}

function meterTone(percent: number): "warning" | "danger" | undefined {
  if (percent >= 90) return "danger";
  if (percent >= 75) return "warning";
  return undefined;
}

function deviceNeedsLimits(d: Device): boolean {
  const l = d.limits;
  if (l === undefined) return true;
  return l.vcpuCount === 0 || l.memoryMib === 0n || l.diskGib === 0n;
}

/**
 * The newer of two devices of the same ID. A `REMOVED` device is newer than
 * any active state. Between active devices, the larger `limits_revision` is
 * newer; a response without a revision cannot be ordered and replaces the
 * cached device.
 */
function keepNewerDevice(
  incoming: Device,
  current: Device | undefined,
): Device {
  if (current === undefined) return incoming;
  if (incoming.state === DeviceState.REMOVED) return incoming;
  if (current.state === DeviceState.REMOVED) return current;
  if (
    incoming.limitsRevision === undefined ||
    current.limitsRevision === undefined
  ) {
    return incoming;
  }
  return current.limitsRevision > incoming.limitsRevision ? current : incoming;
}

function formatMibHelper(raw: string, lang: string): string | undefined {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return undefined;
  try {
    const mib = BigInt(trimmed);
    if (mib === 0n) return undefined;
    return formatMib(mib, lang);
  } catch {
    return undefined;
  }
}

/** Route `devices`: devices with state, limits, allocation and agent version. */
export function DevicesPage() {
  const { organizationId, role } = useOrg();
  const { devices, boundary, pages } = useDevices(organizationId);
  const i18n = useI18n();
  const { t, lang } = i18n;
  const onlineCount = devices.filter(
    (d) => d.state === DeviceState.ONLINE,
  ).length;
  const offlineCount = devices.filter(
    (d) => d.state === DeviceState.OFFLINE,
  ).length;
  const totalVcpuAllocated = devices.reduce(
    (sum, d) => sum + deviceAllocatedVcpu(d),
    0n,
  );
  const totalVcpuEffective = devices.reduce(
    (sum, d) => sum + d.effectiveVcpuLimitCount,
    0n,
  );
  const totalMemoryAllocated = devices.reduce(
    (sum, d) => sum + (d.allocation?.memoryMib ?? 0n),
    0n,
  );
  const totalMemoryLimit = devices.reduce(
    (sum, d) => sum + (d.limits?.memoryMib ?? 0n),
    0n,
  );
  // A device name is not unique. Devices that show the same name also show
  // their ID, so a link in this list never stands for two devices.
  const deviceLabels = deviceSelectLabels(
    devices.map((d) => ({ deviceId: d.deviceId, label: d.name || d.deviceId })),
  );
  return (
    <>
      <PageHeader
        title={t("devices.title")}
        description={t("devices.description")}
        action={
          can(role, Permission.ManageEnrollmentTokens) ? (
            <Link
              className="button-link"
              to={routePath({ id: RouteId.Enrollment, organizationId })}
            >
              {t("devices.add")}
            </Link>
          ) : undefined
        }
      />
      {showsFullError(boundary) ? null : (
        <MorePagesNotice noun={ListNoun.Devices} pages={pages} />
      )}
      <QueryBoundary query={boundary} loading={t("devices.loading")}>
        {() =>
          // The empty state means that the organization has no device at all.
          // While the inventory is incomplete, MorePagesNotice shows the
          // loading status or the retry of the failed page.
          devices.length === 0 ? (
            pages.isIncomplete ? null : (
              <Empty title={t("devices.empty.title")}>
                {t("devices.empty.description")}
                {can(role, Permission.ManageEnrollmentTokens) ? (
                  <div className="empty-actions">
                    <Link
                      className="button-link"
                      to={routePath({
                        id: RouteId.Enrollment,
                        organizationId,
                      })}
                    >
                      {t("devices.add")}
                    </Link>
                  </div>
                ) : null}
              </Empty>
            )
          ) : (
            <>
              <div className="kpi-strip">
                <StatGrid>
                  <StatCard
                    label={t("devices.kpi.online")}
                    value={formatPlainNumber(onlineCount, lang)}
                    tone={onlineCount > 0 ? StatTone.Success : StatTone.Default}
                  />
                  <StatCard
                    label={t("devices.kpi.offline")}
                    value={formatPlainNumber(offlineCount, lang)}
                    tone={
                      offlineCount > 0 ? StatTone.Warning : StatTone.Default
                    }
                  />
                  <StatCard
                    label={t("devices.kpi.vcpus")}
                    value={`${formatPlainNumber(totalVcpuAllocated, lang)} / ${formatPlainNumber(totalVcpuEffective, lang)}`}
                    tone={StatTone.Accent}
                  />
                  <StatCard
                    label={t("devices.kpi.memory")}
                    value={t("devices.memoryAllocated", {
                      allocated: formatMib(totalMemoryAllocated, lang),
                      limit: formatMib(totalMemoryLimit, lang),
                    })}
                  />
                </StatGrid>
              </div>
              <TableRegion label={t("devices.table.label")}>
                <table className="table table-responsive-cards">
                  <thead>
                    <tr>
                      <th scope="col">{t("devices.table.device")}</th>
                      <th scope="col">{t("devices.table.state")}</th>
                      <th scope="col">{t("devices.table.platform")}</th>
                      <th scope="col">{t("devices.table.vcpus")}</th>
                      <th scope="col">{t("devices.table.memory")}</th>
                      <th scope="col">{t("devices.table.disk")}</th>
                      <th scope="col">{t("devices.table.agent")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {devices.map((d) => {
                      const vcpuAlloc = deviceAllocatedVcpu(d);
                      const vcpuPct = meterPercent(
                        vcpuAlloc,
                        BigInt(d.effectiveVcpuLimitCount),
                      );
                      const memAlloc = d.allocation?.memoryMib ?? 0n;
                      const memPct = meterPercent(
                        memAlloc,
                        d.limits?.memoryMib ?? 0n,
                      );
                      const diskAlloc = d.allocation?.diskGib ?? 0n;
                      const diskPct = meterPercent(
                        diskAlloc,
                        d.limits?.diskGib ?? 0n,
                      );
                      return (
                        <tr key={d.deviceId}>
                          <td data-card-slot="title">
                            <div className="list-title-row">
                              <Link
                                className="resource-card-link"
                                to={routePath({
                                  id: RouteId.Device,
                                  organizationId,
                                  deviceId: d.deviceId,
                                })}
                              >
                                {deviceLabels.get(d.deviceId)}
                              </Link>
                              {d.state !== DeviceState.REMOVED &&
                              deviceNeedsLimits(d) ? (
                                <Badge variant={BadgeVariant.Warning}>
                                  {t("devices.needsLimits")}
                                </Badge>
                              ) : null}
                            </div>
                          </td>
                          <td data-card-slot="status">
                            <DeviceStateBadge state={d.state} />
                          </td>
                          <td
                            data-card-slot="full"
                            data-label={t("devices.table.platform")}
                          >
                            {platformText(d, i18n)}
                          </td>
                          <td
                            data-card-slot="meter"
                            data-label={t("devices.table.vcpus")}
                          >
                            <div className="cell-meter">
                              <span className="cell-meter-text">
                                {vcpuSummary(d, i18n)}
                              </span>
                              <div
                                className="cell-meter-track"
                                aria-hidden="true"
                              >
                                <div
                                  className="meter-bar-fill"
                                  data-tone={meterTone(vcpuPct)}
                                  style={meterFillStyle(vcpuPct, vcpuAlloc)}
                                />
                              </div>
                            </div>
                          </td>
                          <td
                            data-card-slot="meter"
                            data-label={t("devices.table.memory")}
                          >
                            <div className="cell-meter">
                              <span className="cell-meter-text">
                                {t("devices.memoryAllocated", {
                                  allocated: formatMib(
                                    d.allocation?.memoryMib ?? 0n,
                                    lang,
                                  ),
                                  limit: formatMib(
                                    d.limits?.memoryMib ?? 0n,
                                    lang,
                                  ),
                                })}
                              </span>
                              <div
                                className="cell-meter-track"
                                aria-hidden="true"
                              >
                                <div
                                  className="meter-bar-fill"
                                  data-tone={meterTone(memPct)}
                                  style={meterFillStyle(memPct, memAlloc)}
                                />
                              </div>
                            </div>
                          </td>
                          <td
                            data-card-slot="meter"
                            data-label={t("devices.table.disk")}
                          >
                            <div className="cell-meter">
                              <span className="cell-meter-text">
                                {t("devices.diskAllocated", {
                                  allocated: formatPlainNumber(
                                    d.allocation?.diskGib ?? 0n,
                                    lang,
                                  ),
                                  limit: formatPlainNumber(
                                    d.limits?.diskGib ?? 0n,
                                    lang,
                                  ),
                                })}
                              </span>
                              <div
                                className="cell-meter-track"
                                aria-hidden="true"
                              >
                                <div
                                  className="meter-bar-fill"
                                  data-tone={meterTone(diskPct)}
                                  style={meterFillStyle(diskPct, diskAlloc)}
                                />
                              </div>
                            </div>
                          </td>
                          <td
                            data-card-slot="meta"
                            data-label={t("devices.table.agent")}
                          >
                            {agentText(d, i18n)}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableRegion>
            </>
          )
        }
      </QueryBoundary>
    </>
  );
}

/**
 * The unsaved edits of the device limits form. A field that is `undefined`
 * is untouched; `vcpu` is `null` when the user blanked the input.
 */
interface DeviceLimitsDraft {
  vcpu?: number | null;
  memory?: string;
  disk?: string;
  overcommit?: string;
}

/**
 * Route `device`: the per-device admin settings. Admins change the limits
 * (including vCPU overcommit) and remove the device; members read them.
 */
export function DevicePage({ deviceId }: { deviceId: string }) {
  const { organizationId, role } = useOrg();
  const { signInError, startAction } = useActionSignInNotice();
  const i18n = useI18n();
  const { t, lang, rich } = i18n;
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const deviceOptions = createQueryOptions(
    DeviceService.method.getDevice,
    { organizationId, deviceId },
    { transport },
  );
  const query = useReactQuery({
    ...deviceOptions,
    // A device read that began before a limits save committed can arrive
    // after the console cached the confirmed device. Compare the limits
    // revision where the reply is written and keep the newer cached device.
    structuralSharing: (previous, next) => {
      const read = next as GetDeviceResponse;
      const cached = previous as GetDeviceResponse | undefined;
      const device =
        read.device === undefined
          ? undefined
          : keepNewerDevice(read.device, cached?.device);
      return deviceOptions.structuralSharing(
        previous,
        device === read.device
          ? read
          : create(GetDeviceResponseSchema, { device }),
      );
    },
  });
  // Another session's removal reaches this page as a GetDevice tombstone.
  // Drop the device from the shared inventory before the next picker mounts.
  useReconcileRemovedDevice(organizationId, query.data?.device);
  // A cached detail read stays fresh for the console's stale time. When the
  // shared device inventory already read a newer limits revision or state,
  // adopt that row before painting and read the current detail, so a reopened
  // form shows the newer state and carries its limits into the next save. An
  // older inventory row never replaces a newer detail.
  useLayoutEffect(() => {
    const key = createQueryOptions(
      DeviceService.method.getDevice,
      { organizationId, deviceId },
      { transport },
    ).queryKey;
    const detail = queryClient.getQueryState<GetDeviceResponse>(key);
    const cached = detail?.data?.device;
    if (cached === undefined) return;
    const inventory = queryClient.getQueryState<
      InfiniteData<ListDevicesResponse>
    >(deviceListOptions(transport, organizationId).queryKey);
    const row = inventory?.data?.pages
      .flatMap((page) => page.devices)
      .find((device) => device.deviceId === deviceId);
    if (row === undefined) return;
    const newer = keepNewerDevice(row, cached);
    if (
      newer === cached ||
      (newer.state !== DeviceState.REMOVED &&
        cached.state !== DeviceState.REMOVED &&
        row.limitsRevision === cached.limitsRevision &&
        (inventory?.dataUpdatedAt ?? 0) < (detail?.dataUpdatedAt ?? 0))
    ) {
      return;
    }
    queryClient.setQueryData<GetDeviceResponse>(
      key,
      create(GetDeviceResponseSchema, { device: newer }),
    );
    // Cancel an older detail read that can still finish with the old state.
    void queryClient.refetchQueries({ queryKey: key, exact: true });
  }, [deviceId, organizationId, queryClient, transport]);
  // Identifies a limits save of one device in the shared mutation cache, so
  // the form stays locked when the page unmounts and mounts again during the
  // save and its readback.
  const pendingKey = [
    DeviceService.method.replaceDeviceLimits.name,
    organizationId,
    deviceId,
  ] as const;
  const update = useMutation(DeviceService.method.replaceDeviceLimits, {
    mutationKey: pendingKey,
    onSuccess: ({ device }, { organizationId, deviceId }) => {
      const key = createConnectQueryKey({
        schema: DeviceService.method.getDevice,
        input: { organizationId, deviceId },
        transport,
        cardinality: "finite",
      });
      // A save response can arrive after the device was removed or after a
      // read that observed limits that another session committed later.
      // Arrival times cannot tell that read from a delayed read that began
      // before this save committed, so compare the limits revision that the
      // server assigns in the transaction of each limits change. Keep the
      // newer cached device; a save response without a revision cannot
      // replace the cached device. Keep the confirmed device otherwise so a
      // failed readback still shows the saved limits.
      if (device?.limitsRevision !== undefined) {
        queryClient.setQueryData<GetDeviceResponse>(key, (cached) => {
          if (cached?.device === undefined) {
            return create(GetDeviceResponseSchema, { device });
          }
          const keep = keepNewerDevice(device, cached.device);
          return keep === cached.device
            ? cached
            : create(GetDeviceResponseSchema, { device: keep });
        });
      }
      return invalidateServices(queryClient, DeviceService);
    },
  });
  const pendingSave =
    useIsMutating({
      mutationKey: pendingKey,
      exact: true,
    }) > 0;
  const remove = useMutation(DeviceService.method.removeDevice, {
    onSuccess: (
      { device },
      { organizationId: submittedOrganizationId, deviceId: submittedDeviceId },
    ) => {
      if (
        device !== undefined &&
        submittedOrganizationId !== undefined &&
        submittedDeviceId !== undefined
      ) {
        applyConfirmedDeviceRemoval(
          queryClient,
          transport,
          submittedOrganizationId,
          submittedDeviceId,
          device,
        );
      }
      // Removing a device ends its sandboxes and deletes its local snapshots
      // and templates. Refresh all three services in the background so the
      // confirmation can navigate even while GetDevice is still pending.
      const refresh = () =>
        void invalidateServices(
          queryClient,
          DeviceService,
          SandboxService,
          SnapshotService,
        );
      if (submittedOrganizationId === undefined) {
        refresh();
        return;
      }
      // Invalidation reuses a pending fetch that has no cached data, so list
      // reads that started before the removal could still cache the removed
      // device, its ended sandboxes and its deleted local snapshots and
      // templates. Cancel those uncached reads of the submitted organization
      // first. Cancelling marks each matching query idle before its promise
      // settles, so start the refresh in the same tick: the active device
      // detail read must start before the confirmation navigates away and
      // unmounts it. Cached lists keep their pages.
      void cancelUncachedDeviceList(
        queryClient,
        transport,
        submittedOrganizationId,
      );
      void cancelUncachedSandboxLists(
        queryClient,
        transport,
        submittedOrganizationId,
      );
      void cancelUncachedSnapshotLists(
        queryClient,
        transport,
        submittedOrganizationId,
        ALL_SNAPSHOT_LISTS,
      );
      refresh();
    },
  });
  // The fields the user has edited and not saved yet. A field that is absent
  // (`undefined`) is untouched and shows the cached limit, so a refresh
  // that changes the limits updates it and never replaces an edit.
  const vcpuDraft = useRef<NumberInputDraft>(null);
  const [draft, setDraft] = useState<DeviceLimitsDraft>({});
  const [fieldError, setFieldError] = useState<DeviceLimitError | null>(null);
  const formElement = useRef<HTMLFormElement>(null);
  const focusInvalidField = useRef(false);
  // A save that fails draft validation moves the focus to the invalid field
  // and scrolls it into view. Otherwise the inline error pushes the focused
  // Save limits button below a short viewport. Only that save moves the
  // focus, not a later render.
  useEffect(() => {
    if (!focusInvalidField.current) return;
    focusInvalidField.current = false;
    const field = formElement.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]',
    );
    // Center the field, so its label and its message are visible too.
    field?.focus({ preventScroll: true });
    field?.scrollIntoView({ block: "center" });
  }, [fieldError]);
  // Whether the text in the vCPU input fails draft validation. The input
  // keeps such text, and the committed draft stays at the previous valid
  // value, so the effective limit preview must not use that value.
  const [vcpuDraftInvalid, setVcpuDraftInvalid] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  // The Remove device button that opened the confirmation. The response can
  // arrive after Escape; its refresh removes the button that the focus
  // returned to, so the page heading takes the focus then.
  const [removeOpener, setRemoveOpener] = useState<HTMLElement | null>(null);
  const openerRemovalFocus = useOpenerRemovalFocus(organizationId);
  const device = query.data?.device;
  const showError = query.data === undefined || showsFullError(query);
  const admin =
    !showError &&
    device !== undefined &&
    can(role, Permission.ManageDevices) &&
    device.state !== DeviceState.REMOVED;
  if (!admin && confirmRemove) {
    setConfirmRemove(false);
  }
  // `update.isPending` lasts until the refetch that follows the save has
  // settled (the mutation awaits `onSuccess`), so it also covers the moment
  // when the saved limits are read back. The fields are disabled for that
  // whole window, so no edit can be made between the submit and the clearing
  // of the saved draft. `pendingSave` reads the shared mutation cache, so the
  // same device stays disabled when the page unmounts during the save and
  // mounts again after Back. `saving` and the cache check in `save` are the
  // synchronous guards for a second submit in the same tick, before React
  // renders the disabled button, and after a remount during the save.
  const saving = useRef(false);
  // `save` closes over the translator of the render that started it, and a
  // save outlives a language change and this page: the provider commits the
  // new translator once the selected catalog has loaded, while the mutation
  // or its readback is still pending and also after the device page unmounts.
  // The confirmation reads the translator that the provider holds through the
  // stable `t`, so it is in the language active when the save completes. A
  // handler that needs the render's own text keeps `t`.
  const latestT = useLatestTranslate();
  const pending = update.isPending || pendingSave;
  // A form that became read-only (the role lost the permission or the device
  // was removed) shows the saved limits, never an unsaved edit. Discard the
  // edit, like the removal confirmation above, so regaining edit access starts
  // from the saved limits. A save in flight settles its own edit first. A full
  // error shows no form, and a refresh during a permitted edit keeps the draft.
  if (
    !admin &&
    !showError &&
    !pending &&
    (fieldError !== null ||
      vcpuDraftInvalid ||
      Object.values(draft).some((v) => v !== undefined))
  ) {
    setDraft({});
    setFieldError(null);
    setVcpuDraftInvalid(false);
  }

  if (query.isPending) return <Loading label={t("device.loading")} />;
  if (showError)
    return (
      <ErrorNotice error={query.error} onRetry={() => void query.refetch()} />
    );
  const d = device!;
  // The shown value of each field is its edit, else the cached limit. A
  // read-only form has no edit to show, also in the render that precedes the
  // discard above. Memory and disk are the digits of the stored int64 limits:
  // a number cannot hold a value above 2^53 exactly, so saving another limit
  // would otherwise round them.
  const edits: DeviceLimitsDraft = admin ? draft : {};
  const vcpu =
    edits.vcpu !== undefined ? edits.vcpu : (d.limits?.vcpuCount ?? null);
  const memory = edits.memory ?? (d.limits ? String(d.limits.memoryMib) : "");
  const disk = edits.disk ?? (d.limits ? String(d.limits.diskGib) : "");
  const overcommit =
    edits.overcommit ??
    (d.limits ? String(d.limits.vcpuOvercommitPercent || 100) : "100");
  // A blank vCPU limit cannot be saved, and a read-only form has no draft to
  // validate: it always shows the saved limits.
  const vcpuInvalid = admin && vcpuDraftInvalid;
  const effective =
    vcpuInvalid || vcpu === null
      ? null
      : effectiveVcpuLimit(vcpu, Number(overcommit));

  const errorOf = (field: DeviceLimitField) =>
    fieldError?.field === field
      ? t(fieldError.error, fieldError.values)
      : undefined;

  // Editing a field clears its error: the message describes the old value.
  const clearError = (field: DeviceLimitField) =>
    setFieldError((current) => (current?.field === field ? null : current));

  const edit =
    <K extends keyof DeviceLimitsDraft>(field: DeviceLimitField, key: K) =>
    (value: NonNullable<DeviceLimitsDraft[K]> | null) => {
      setDraft((current) => ({ ...current, [key]: value }));
      clearError(field);
    };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (
      saving.current ||
      queryClient.isMutating({ mutationKey: pendingKey, exact: true }) > 0
    ) {
      return;
    }
    // ReplaceDeviceLimits needs every value. A blank field is not zero: the
    // form asks for the value instead of sending a silent zero.
    const input = deviceLimitsInput({
      vcpu: vcpuDraft.current?.isInvalid()
        ? Number.NaN
        : (vcpuDraft.current?.valueBelowMin() ?? vcpu),
      memoryMib: memory,
      diskGib: disk,
      overcommitPercent: Number(overcommit),
    });
    if ("error" in input) {
      focusInvalidField.current = true;
      setFieldError(input);
      toast.error(t(input.error, input.values));
      return;
    }
    setFieldError(null);
    saving.current = true;
    const action = startAction();
    try {
      await update.mutateAsync({
        organizationId,
        deviceId,
        limits: input.limits,
      });
      action.reportSuccess();
      // The cache holds the confirmed or refreshed limits. Drop the submitted
      // edits. An edit that differs from what was submitted stays.
      setDraft((current) => ({
        vcpu:
          current.vcpu === input.limits.vcpuCount ? undefined : current.vcpu,
        memory: current.memory === memory ? undefined : current.memory,
        disk: current.disk === disk ? undefined : current.disk,
        overcommit:
          current.overcommit === overcommit ? undefined : current.overcommit,
      }));
      toast.success(latestT("device.limitsSaved"));
    } catch (error) {
      // The draft stays as the user left it and the form is usable again.
      action.reportActionError(error);
    } finally {
      saving.current = false;
    }
  };

  const vcpuAlloc = deviceAllocatedVcpu(d);
  const vcpuPct = meterPercent(
    BigInt(vcpuAlloc),
    BigInt(d.effectiveVcpuLimitCount),
  );
  const memAlloc = d.allocation?.memoryMib ?? 0n;
  const memLimit = d.limits?.memoryMib ?? 0n;
  const memPct = meterPercent(memAlloc, memLimit);
  const diskAlloc = d.allocation?.diskGib ?? 0n;
  const diskLimit = d.limits?.diskGib ?? 0n;
  const diskPct = meterPercent(diskAlloc, diskLimit);
  const memoryHelper = formatMibHelper(memory, lang);
  const macosGuestCount = d.allocation?.macosGuestCount ?? 0;
  // Eligible Macs show their two macOS guest slots even while the slots are
  // empty; a device that allocates macOS guests shows the count as well.
  const showMacOSGuests =
    d.capabilities?.macosGuestsSupported === true ||
    (d.capabilities?.guestOses.includes(GuestOs.MACOS) ?? false) ||
    macosGuestCount > 0;
  const guestList =
    new Intl.ListFormat(lang, { type: "unit", style: "short" }).format(
      d.capabilities?.guestOses.map((g) => enumText(i18n, labels.guestOs, g)) ??
        [],
    ) || "—";

  return (
    <>
      {query.error ? <RefreshFailedNotice query={query} /> : null}
      <p className="breadcrumb">
        <Link
          to={routePath({ id: RouteId.Devices, organizationId })}
          aria-label={t("devices.table.label")}
        >
          {t("nav.devices")}
        </Link>
        <span className="muted" aria-hidden="true">
          /
        </span>
        <span className="muted">{d.name || d.deviceId}</span>
      </p>
      <PageHeader
        title={d.name || t("device.title")}
        description={
          <span className="header-meta-row">
            <DeviceStateBadge state={d.state} />
            <span>{platformText(d, i18n)}</span>
            <span aria-hidden="true">·</span>
            <span>{agentText(d, i18n)}</span>
            <span aria-hidden="true">·</span>
            <span>
              {t("device.details.lastSeen")}: {formatTime(d.lastSeenTime, lang)}
            </span>
          </span>
        }
      />
      {signInError ? <ErrorNotice error={signInError} /> : null}
      <div className="meter-grid">
        <div className="meter-card">
          <span className="meter-card-label">{t("devices.table.vcpus")}</span>
          <span className="meter-card-value">
            {formatPlainNumber(vcpuAlloc, lang)} /{" "}
            {formatPlainNumber(d.effectiveVcpuLimitCount, lang)}
          </span>
          <div className="meter-bar-track" aria-hidden="true">
            <div
              className="meter-bar-fill"
              data-tone={meterTone(vcpuPct)}
              style={meterFillStyle(vcpuPct, vcpuAlloc)}
            />
          </div>
          <span className="meter-card-sub">
            {d.capabilities
              ? i18n.plural(
                  "device.meter.hostCpus",
                  d.capabilities.logicalCpuCount,
                  {
                    cpus: formatPlainNumber(
                      d.capabilities.logicalCpuCount,
                      lang,
                    ),
                  },
                )
              : "—"}
          </span>
        </div>
        <div className="meter-card">
          <span className="meter-card-label">{t("devices.table.memory")}</span>
          <span className="meter-card-value">
            {formatMib(memAlloc, lang)} / {formatMib(memLimit, lang)}
          </span>
          <div className="meter-bar-track" aria-hidden="true">
            <div
              className="meter-bar-fill"
              data-tone={meterTone(memPct)}
              style={meterFillStyle(memPct, memAlloc)}
            />
          </div>
          <span className="meter-card-sub">
            {d.capabilities
              ? t("device.meter.hostMemory", {
                  memory: formatMib(d.capabilities.memoryMib, lang),
                })
              : "—"}
          </span>
        </div>
        <div className="meter-card">
          <span className="meter-card-label">{t("devices.table.disk")}</span>
          <span className="meter-card-value">
            {t("devices.diskAllocated", {
              allocated: formatPlainNumber(diskAlloc, lang),
              limit: formatPlainNumber(diskLimit, lang),
            })}
          </span>
          <div className="meter-bar-track" aria-hidden="true">
            <div
              className="meter-bar-fill"
              data-tone={meterTone(diskPct)}
              style={meterFillStyle(diskPct, diskAlloc)}
            />
          </div>
          <span className="meter-card-sub">
            {d.capabilities
              ? t("device.meter.hostDisk", {
                  disk: formatBytes(d.capabilities.freeDiskBytes, lang),
                })
              : "—"}
          </span>
        </div>
      </div>
      <dl className="details">
        <Detail term={t("device.details.platform")}>
          {platformText(d, i18n)}
        </Detail>
        <Detail term={t("device.details.agent")}>{agentText(d, i18n)}</Detail>
        <Detail term={t("device.details.lastSeen")}>
          {formatTime(d.lastSeenTime, lang)}
        </Detail>
        <Detail term={t("device.details.capacity")}>
          {d.capabilities
            ? i18n.plural(
                "device.capacityValue",
                d.capabilities.logicalCpuCount,
                {
                  cpus: formatPlainNumber(d.capabilities.logicalCpuCount, lang),
                  memory: formatMib(d.capabilities.memoryMib, lang),
                  disk: formatBytes(d.capabilities.freeDiskBytes, lang),
                },
              )
            : "—"}
        </Detail>
        <Detail term={t("device.details.guests")}>{guestList}</Detail>
        <Detail term={t("device.details.allocated")}>
          {t("sandboxes.resourcesValue", {
            vcpu: formatPlainNumber(vcpuAlloc, lang),
            memory: formatMib(memAlloc, lang),
            disk: formatPlainNumber(diskAlloc, lang),
          })}
          {showMacOSGuests
            ? ` · ${t("device.macosGuestsValue", {
                occupied: formatPlainNumber(macosGuestCount, lang),
                limit: formatPlainNumber(MAX_MACOS_GUESTS, lang),
              })}`
            : null}
        </Detail>
        {/* A name is not unique, so the ID tells apart devices that share it. */}
        <Detail term={t("device.details.id")}>
          {/* Not the nowrap `id` class: the full ID must wrap inside the cell at 320 px. */}
          <code>{d.deviceId}</code>
        </Detail>
      </dl>
      <section className="section" aria-labelledby="limits-title">
        <h2 id="limits-title">{t("device.limits.title")}</h2>
        <p className="muted">{t("device.limits.description")}</p>
        <form ref={formElement} className="form" onSubmit={save}>
          <div className="field-grid-2">
            <NumberInput
              // The input keeps its own text. A new key for the read-only
              // form and for the editable form drops text that never
              // reached the draft, such as a blank or out-of-range vCPU.
              key={admin ? "editable" : "read-only"}
              label={t("device.limits.vcpu")}
              decrementLabel={t("common.decrease")}
              incrementLabel={t("common.increase")}
              locale={lang}
              value={vcpu}
              onValueChange={edit(DeviceLimitField.Vcpu, "vcpu")}
              onInput={() => clearError(DeviceLimitField.Vcpu)}
              draftRef={vcpuDraft}
              preserveBelowMin
              validateDraftBounds
              onDraftChange={(invalid) => {
                setVcpuDraftInvalid(invalid);
                // The SDK emits no numeric change for text outside the bounds.
                // Keep the value shown before the invalid draft in the draft
                // state, so a refresh that changes the saved limit does not
                // replace the typed text with the new limit.
                if (invalid) {
                  setDraft((current) =>
                    current.vcpu === undefined ? { ...current, vcpu } : current,
                  );
                }
              }}
              min={0}
              max={MAX_INT32}
              error={errorOf(DeviceLimitField.Vcpu)}
              disabled={!admin || pending}
            />
            <div>
              <TextField
                label={t("device.limits.memory")}
                value={memory}
                onValueChange={edit(DeviceLimitField.Memory, "memory")}
                inputMode="numeric"
                error={errorOf(DeviceLimitField.Memory)}
                disabled={!admin || pending}
              />
              {memoryHelper ? (
                <p className="field-helper">{`= ${memoryHelper}`}</p>
              ) : null}
            </div>
            <TextField
              label={t("device.limits.disk")}
              value={disk}
              onValueChange={edit(DeviceLimitField.Disk, "disk")}
              inputMode="numeric"
              error={errorOf(DeviceLimitField.Disk)}
              disabled={!admin || pending}
            />
            <Select
              label={t("device.limits.overcommit")}
              value={overcommit}
              onValueChange={(v) =>
                v && setDraft((c) => ({ ...c, overcommit: v }))
              }
              disabled={!admin || pending}
            >
              {OVERCOMMIT_PERCENTAGES.map((p) => (
                <SelectOption key={p} value={String(p)}>
                  {p === 100
                    ? t("device.limits.overcommitNone", {
                        percent: formatPercent(p, lang),
                      })
                    : t("device.limits.overcommitValue", {
                        percent: formatPercent(p, lang),
                        ratio: formatPlainNumber(p / 100, lang),
                      })}
                </SelectOption>
              ))}
            </Select>
          </div>
          <div className="callout callout-row">
            <p
              style={{ margin: 0 }}
              role="status"
              aria-label={t("device.limits.effective")}
            >
              {effective === null
                ? t("device.limits.effectiveUnavailable")
                : rich("device.limits.effectiveValue", {
                    value: (
                      <strong>{formatPlainNumber(effective, lang)}</strong>
                    ),
                  })}
            </p>
            {admin ? (
              <Button type="submit" disabled={pending}>
                {t("device.limits.save")}
              </Button>
            ) : null}
          </div>
        </form>
      </section>
      {admin ? (
        <section className="section danger-zone" aria-labelledby="remove-title">
          <div className="danger-zone-row">
            <div className="danger-zone-copy">
              <h2 id="remove-title">{t("device.remove.title")}</h2>
              <p className="muted">{t("device.remove.description")}</p>
            </div>
            <Button
              variant={ButtonVariant.Danger}
              onClick={(event) => {
                setRemoveOpener(event.currentTarget);
                setConfirmRemove(true);
              }}
            >
              {t("device.remove.button")}
            </Button>
          </div>
        </section>
      ) : null}
      <ConfirmDialog
        open={admin && confirmRemove}
        onOpenChange={setConfirmRemove}
        title={
          d.name
            ? // The ID follows the name, because another device can have the same
              // name and the removal cannot be undone.
              t("device.remove.dialogTitle", {
                name: `${d.name} (${d.deviceId})`,
              })
            : t("device.remove.dialogTitleUnnamed")
        }
        description={t("device.remove.dialogDescription")}
        confirmLabel={t("device.remove.button")}
        onClosed={openerRemovalFocus.closed}
        onConfirm={async (opening) => {
          if (!admin) return;
          // The cache can report the device as removed after the last render
          // and before this click. Read the current cache, not `admin`.
          const cached = queryClient.getQueryData(
            createConnectQueryKey({
              schema: DeviceService.method.getDevice,
              input: { organizationId, deviceId },
              transport,
              cardinality: "finite",
            }),
          );
          if (cached?.device?.state === DeviceState.REMOVED) return;
          // Watch before awaiting so Escape while the request runs still
          // hands the focus to the heading when the late response removes the
          // opener that the dialog returned the focus to.
          openerRemovalFocus.watch(removeOpener);
          await remove.mutateAsync({ organizationId, deviceId });
          // Keep the current route if the dialog has closed. The mutation
          // has already started the cache refresh.
          if (opening.isCurrent()) {
            navigate(routePath({ id: RouteId.Devices, organizationId }));
          }
        }}
      />
    </>
  );
}
