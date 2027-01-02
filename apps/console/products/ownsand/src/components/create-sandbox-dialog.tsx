// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { useMutation, useTransport } from "@connectrpc/connect-query";
import {
  Code,
  ConnectError,
  createContextValues,
  type Transport,
} from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import {
  NumberInput,
  type NumberInputDraft,
  type NumberInputIntegerBoundsDraft,
} from "delino-ui/number-input";
import { Select, SelectOption } from "delino-ui/select";
import { Textarea } from "delino-ui/textarea";
import {
  BaseImage,
  DeviceState,
  GuestOs,
  NetworkMode,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  cancelUncachedSandboxLists,
  type DispatchDeadline,
  dispatchDeadlineKey,
  dispatchDeadlineRemainingMs,
  invalidateServices,
  isNoDeviceAvailable,
} from "../api.ts";
import { useOrg } from "./shell.tsx";
import {
  ErrorNotice,
  FormDialog,
  isTerminalError,
  ListNoun,
  Loading,
  MorePagesNotice,
  QueryBoundary,
  shortIdText,
  TextWithAccountsLink,
} from "./ui.tsx";
import {
  isDeviceRemovedInCache,
  isDeviceUnavailableInCache,
  useDevices,
} from "../devices.ts";
import {
  deviceOptionLabel,
  deviceSelectLabels,
  errorMessage,
  formatTime,
  labels,
  MAX_INT32,
} from "../format.ts";
import {
  MAX_DISK_GIB,
  MAX_RESOURCE_INT64,
  MIN_MEMORY_MIB,
  parseLabels,
  type ResourceInput,
  resourceErrors,
  type TtlInput,
  ttlErrors,
} from "../forms.ts";
import { useI18n } from "../i18n.ts";
import { RouteId, routePath, useRouter } from "../router.tsx";
import {
  CREATE_RESERVATION_MS,
  type CreateAttempt,
  type CreateForm,
  CreateStatus,
  useCreateAttempts,
} from "../sandbox-create-attempts.tsx";
import { useSnapshots, useTemplates } from "../snapshot-lists.ts";
import { sourcePickerTemplateIdLabels } from "../template-labels.ts";
import { enumText, type Text } from "../text.ts";
import { uuidV7 } from "../../../../src/shared/uuid.ts";
import { DeviceListNotice } from "./device-list-notice.tsx";

const ALL = "all";
const SANDBOX_ID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

/** Ends the replay window of an attempt. */
function expire(attempt: CreateAttempt): CreateAttempt {
  return { ...attempt, status: CreateStatus.Expired };
}

/**
 * Whether the replay window of an uncertain attempt has ended, also before its
 * timer has run.
 */
function hasLapsed(attempt: CreateAttempt): boolean {
  return (
    attempt.status === CreateStatus.Expired ||
    (attempt.status === CreateStatus.Unconfirmed &&
      createReplayRemainingMs(attempt) <= 0)
  );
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

/** The values that the client-side checks of the create form read. */
interface CheckedValues {
  ttl: TtlInput;
  resources: ResourceInput;
  labelText: string;
}

type CheckedField =
  | keyof ReturnType<typeof ttlErrors>
  | keyof ReturnType<typeof resourceErrors>
  | "labels";

type FieldErrors = Partial<Record<CheckedField, string>>;

/** The checks of a submit that found errors. */
interface Validation {
  /** The fields that the submit reported. Only they show a message. */
  reported: ReadonlySet<CheckedField>;
  /** Follows the form after the submit, so the messages do too. */
  values: CheckedValues;
}

/** Field errors of the checked values, in the language passed in. */
function fieldErrors(
  values: CheckedValues,
  text: Pick<Text, "lang" | "t">,
): FieldErrors {
  const labels = parseLabels(values.labelText, text);
  return {
    ...ttlErrors(values.ttl, text),
    ...resourceErrors(values.resources, text),
    ...("error" in labels ? { labels: labels.error } : {}),
  };
}

/** Reads a TTL field's value from its typed drafts and last accepted value. */
function checkedTtl(
  draft: NumberInputDraft | null,
  bounds: NumberInputIntegerBoundsDraft | null,
  value: number | null,
): number | null {
  const outside = bounds?.valueOutsideBounds() ?? null;
  // An integer too large to parse reads as infinity in its sign. Its range
  // error wins over a malformed grouping in the same draft.
  if (outside !== null && !Number.isFinite(outside)) return outside;
  if (draft?.hasFraction() || draft?.hasMalformedGrouping()) return Number.NaN;
  if (outside !== null) return outside;
  return draft?.isInvalid() ? Number.NaN : value;
}

/** Reads a resource value from its typed draft, or its committed value. */
function displayedResourceValue(
  draft: NumberInputDraft | null,
  value: number | null,
): number | null {
  return draft === null ? value : draft.parsedValue();
}

/** Whether two reads of the form give the same checks. */
function sameCheckedValues(a: CheckedValues, b: CheckedValues): boolean {
  // `Object.is`, because an invalid draft reads as `NaN`.
  return (
    Object.is(a.ttl.idleMinutes, b.ttl.idleMinutes) &&
    Object.is(a.ttl.maxHours, b.ttl.maxHours) &&
    a.ttl.noMaxTtl === b.ttl.noMaxTtl &&
    Object.is(a.resources.vcpu, b.resources.vcpu) &&
    Object.is(a.resources.memory, b.resources.memory) &&
    Object.is(a.resources.disk, b.resources.disk) &&
    a.resources.minDisk === b.resources.minDisk &&
    a.labelText === b.labelText
  );
}

export function CreateSandboxDialog({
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
  // The snapshot sources that boot a Windows guest. A template records no
  // guest OS, so a Windows template is not detected here and the control plane
  // still rejects its Outbound request.
  const windowsSnapshotSources = useMemo(
    () =>
      new Set(
        snapshots.rows
          .filter((snapshot) => snapshot.guestOs === GuestOs.WINDOWS)
          .map((snapshot) => `snapshot:${snapshot.snapshotId}`),
      ),
    [snapshots.rows],
  );
  // The disk that a snapshot source needs: a sandbox from a snapshot needs at
  // least the disk of the sandbox that the snapshot came from, and a template
  // uses the disk of its snapshot. A base image has no minimum, and neither
  // has a source whose snapshot is not in the list (the control plane still
  // checks it).
  const minDiskOf = (value: string): number | undefined => {
    const [kind, id] = value.split(":", 2);
    const snapshotId =
      kind === "template"
        ? templates.rows.find((template) => template.templateId === id)
            ?.snapshotId
        : kind === "snapshot"
          ? id
          : undefined;
    const diskGib = snapshots.rows.find(
      (snapshot) => snapshot.snapshotId === snapshotId,
    )?.resources?.diskGib;
    return diskGib === undefined ? undefined : Number(diskGib);
  };
  // The ready snapshots that hold memory state, by source value. A sandbox
  // restores that state only with the resources and the network mode of the
  // snapshot, on the device that took it.
  const memorySnapshots = useMemo(
    () =>
      new Map(
        snapshots.rows
          .filter(
            (snapshot) =>
              snapshot.state === SnapshotState.READY && snapshot.hasMemoryState,
          )
          .map((snapshot) => [`snapshot:${snapshot.snapshotId}`, snapshot]),
      ),
    [snapshots.rows],
  );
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
  const { store, attempts } = useCreateAttempts(organizationId);
  // The key of the request whose locked view the dialog shows. Without one,
  // the dialog shows the draft below.
  const [shownKey, setShownKey] = useState<string>();
  const attempt = attempts.find((item) => item.key === shownKey);
  // The key of an earlier request that the user chose to review. Only that
  // view offers the way back to the draft.
  const [reviewedKey, setReviewedKey] = useState<string>();
  const sending = useRef(false);
  const [draftSource, setDraftSource] = useState<{
    value: string;
    label?: string;
  } | null>({ value: `base:${BaseImage.LINUX}` });
  const source = draftSource?.value ?? "";
  const vcpuDraft = useRef<NumberInputDraft>(null);
  const memoryDraft = useRef<NumberInputDraft>(null);
  const diskDraft = useRef<NumberInputDraft>(null);
  // Each TTL field keeps two kinds of typed text for the submit to report:
  // fractions and integers outside the bounds.
  const idleTtlDraft = useRef<NumberInputDraft>(null);
  const maxTtlDraft = useRef<NumberInputDraft>(null);
  const idleTtlBoundsDraft = useRef<NumberInputIntegerBoundsDraft>(null);
  const maxTtlBoundsDraft = useRef<NumberInputIntegerBoundsDraft>(null);
  const [vcpu, setVcpu] = useState<number | null>(2);
  const [memory, setMemory] = useState<number | null>(4096);
  const [disk, setDisk] = useState<number | null>(20);
  const [idleMinutes, setIdleMinutes] = useState<number | null>(60);
  const [maxHours, setMaxHours] = useState<number | null>(24);
  const [noMaxTtl, setNoMaxTtl] = useState(false);
  const [network, setNetwork] = useState(String(NetworkMode.OUTBOUND));
  const [device, setDevice] = useState(ALL);
  const [labelText, setLabelText] = useState("");
  const [validation, setValidation] = useState<Validation>();
  const errors: FieldErrors = {};
  if (validation && !attempt) {
    // Derived here, so that a language change also translates the messages.
    const current = fieldErrors(validation.values, i18n);
    for (const field of validation.reported) errors[field] = current[field];
  }
  // The state, and the typed drafts that a field keeps without applying them
  // to the state. It reads the inputs, so only handlers and effects call it.
  const readCheckedValues = (): CheckedValues => ({
    ttl: {
      idleMinutes: checkedTtl(
        idleTtlDraft.current,
        idleTtlBoundsDraft.current,
        idleMinutes,
      ),
      maxHours: checkedTtl(
        maxTtlDraft.current,
        maxTtlBoundsDraft.current,
        maxHours,
      ),
      noMaxTtl,
    },
    resources: {
      vcpu: vcpuDraft.current?.isInvalid()
        ? Number.NaN
        : (vcpuDraft.current?.valueBelowMin() ?? vcpu),
      memory: memoryDraft.current?.isInvalid()
        ? Number.NaN
        : (memoryDraft.current?.valueBelowMin() ?? memory),
      disk: diskDraft.current?.isInvalid()
        ? Number.NaN
        : (diskDraft.current?.valueBelowMin() ?? disk),
      minDisk: minDiskOf(source),
    },
    labelText,
  });
  // After a submit with errors, check the form again after each render, so a
  // field loses its message as soon as its value is valid.
  useLayoutEffect(() => {
    if (!validation || attempt) return;
    const values = readCheckedValues();
    if (!sameCheckedValues(values, validation.values)) {
      setValidation({ ...validation, values });
    }
  });
  // A submit with errors moves the focus to the first invalid field in the form
  // and scrolls the dialog to it. Otherwise the focus stays on Create, and on a
  // short screen every message can be outside the visible part.
  const resourceRow = useRef<HTMLDivElement>(null);
  const focusInvalidField = useRef(false);
  useEffect(() => {
    // Only the submit moves the focus, not the later checks of the fields.
    if (!focusInvalidField.current) return;
    focusInvalidField.current = false;
    const field = resourceRow.current
      ?.closest("form")
      ?.querySelector<HTMLElement>('[aria-invalid="true"]');
    // Center the field, so its label and its message are visible too. The
    // scroll of `focus()` can stop with the field at the edge of the dialog.
    field?.focus({ preventScroll: true });
    field?.scrollIntoView({ block: "center" });
  }, [validation]);
  // A typed draft can change without a state change, for example `2` typed
  // over a kept `0` while the value is still 2. So the number fields render
  // on the events that can change their text, for the validation messages and
  // the restore warning that read the displayed draft.
  const [, setDraftRevision] = useState(0);
  const recheckDrafts = () => {
    setDraftRevision((revision) => revision + 1);
  };
  const draftEvents = {
    onInput: recheckDrafts,
    onBlur: recheckDrafts,
    // Arrow keys and the minus and plus buttons replace a draft without an
    // input event.
    onKeyUp: recheckDrafts,
    onClick: recheckDrafts,
  };
  // The scheduler permanently rejects a Windows guest with outbound access, so
  // the dialog sends No network for a Windows source. The stored choice stays
  // as it is, so a switch back to another source restores it.
  const windowsSource = (value: string) =>
    value === `base:${BaseImage.WINDOWS}` || windowsSnapshotSources.has(value);
  const networkFor = (value: string) =>
    windowsSource(value) ? String(NetworkMode.NONE) : network;
  // A locked view shows the values of its request and leaves the draft as is.
  const shown = attempt?.form ?? {
    source,
    vcpu,
    memory,
    disk,
    idleMinutes,
    maxHours,
    noMaxTtl,
    network: networkFor(source),
    device,
    labelText,
  };
  const shownMinDisk = minDiskOf(shown.source);
  const templateIdLabels = sourcePickerTemplateIdLabels(templates.rows);
  const sourceOptions = [
    ...[BaseImage.LINUX, BaseImage.MACOS, BaseImage.WINDOWS].map((image) => ({
      value: `base:${image}`,
      label: t("sandboxes.source.baseImage", {
        image: enumText(i18n, labels.baseImage, image),
      }),
    })),
    ...templates.rows.map((template) => {
      // Names that look the same also get the template id. It comes before the
      // name, and a shared shortened ID becomes a distinguishing suffix, so
      // the one-line trigger keeps the part that tells the templates apart.
      const id = templateIdLabels.get(template.templateId);
      return {
        value: `template:${template.templateId}`,
        label:
          id === undefined
            ? t("sandboxes.source.template", { name: template.name })
            : t("sandboxes.source.templateWithId", {
                template: id,
                name: template.name,
              }),
      };
    }),
    ...snapshotOptions,
  ];
  const selectedSource = sourceOptions.find(
    (option) => option.value === source,
  );
  const sourceInventory = source.startsWith("template:")
    ? templates
    : source.startsWith("snapshot:")
      ? snapshots
      : undefined;
  const sourceRemoved = !selectedSource && sourceInventory?.isComplete;
  if (open && !attempt && sourceInventory) {
    if (sourceRemoved) {
      setDraftSource(null);
    } else if (selectedSource && selectedSource.label !== draftSource?.label) {
      // Keep the current label, including any disambiguation from later pages.
      setDraftSource(selectedSource);
    }
  }
  const retainedSourceLabel =
    !attempt &&
    !selectedSource &&
    !sourceRemoved &&
    !isTerminalError(sourceInventory?.boundary.error)
      ? draftSource?.label
      : undefined;
  const shownSource = attempt
    ? sourceOptions.find((option) => option.value === shown.source)
    : selectedSource;
  const fallbackSourceLabel = attempt?.sourceLabel ?? retainedSourceLabel;
  // A later template page inserts options above the snapshots while the picker
  // is open. The listbox keeps the highlighted option focused, but inserting
  // options above it moves its element down out of view. Reveal the focused
  // option again so Enter chooses the option that the user can see.
  const sourcePickerOpen = useRef(false);
  const shownSourceValues = useRef("");
  const sourceValues = sourceOptions.map((option) => option.value).join("\n");
  useLayoutEffect(() => {
    const previous = shownSourceValues.current;
    shownSourceValues.current = sourceValues;
    if (!sourcePickerOpen.current || previous === sourceValues) return;
    const active = document.activeElement;
    if (
      active instanceof HTMLElement &&
      active.matches('[role="option"]') &&
      active.closest('[role="listbox"]')
    ) {
      active.scrollIntoView({ block: "nearest" });
    }
  }, [sourceValues]);
  // What a memory snapshot needs, and whether the shown settings meet it. An
  // unspecified network mode of a snapshot reads as outbound, like the console
  // shows it elsewhere.
  const memorySnapshot = memorySnapshots.get(shown.source);
  const memoryRestore = memorySnapshot && {
    vcpus: memorySnapshot.resources?.vcpuCount ?? 0,
    memory: memorySnapshot.resources?.memoryMib ?? 0n,
    disk: memorySnapshot.resources?.diskGib ?? 0n,
    network:
      memorySnapshot.networkMode === NetworkMode.NONE
        ? NetworkMode.NONE
        : NetworkMode.OUTBOUND,
  };
  // Compare the values that the fields show, including a typed draft that the
  // fields have not applied to their state, such as a retained zero.
  const displayedResources = attempt
    ? shown
    : {
        ...shown,
        vcpu: displayedResourceValue(vcpuDraft.current, shown.vcpu),
        memory: displayedResourceValue(memoryDraft.current, shown.memory),
        disk: displayedResourceValue(diskDraft.current, shown.disk),
      };
  const memoryRestoreMismatch =
    memoryRestore !== undefined &&
    (displayedResources.vcpu !== memoryRestore.vcpus ||
      !Number.isSafeInteger(displayedResources.memory) ||
      BigInt(displayedResources.memory!) !== memoryRestore.memory ||
      !Number.isSafeInteger(displayedResources.disk) ||
      BigInt(displayedResources.disk!) !== memoryRestore.disk ||
      Number(displayedResources.network) !== memoryRestore.network ||
      // The scheduler restores memory state only on the device that took the
      // snapshot, and it prefers that device when none is chosen. A snapshot
      // whose device was removed has an empty device ID and matches no device,
      // so it always boots cold.
      memorySnapshot!.deviceId === "" ||
      (shown.device !== ALL && shown.device !== memorySnapshot!.deviceId));
  // Remember each listed device's name and state, so a pending or partial
  // inventory refresh that omits the selected device keeps its option until a
  // complete or terminal read establishes its absence.
  const knownDevices = useRef(
    new Map<string, { name: string; state: DeviceState }>(),
  );
  useEffect(() => {
    for (const item of devices) {
      knownDevices.current.set(item.deviceId, {
        name: item.name,
        state: item.state,
      });
    }
  }, [devices]);
  const selectedDevice = devices.find((item) => item.deviceId === shown.device);
  const rememberedDevice =
    shown.device !== ALL && selectedDevice === undefined
      ? knownDevices.current.get(shown.device)
      : undefined;
  // A device that a detail read or an inventory row reports as REMOVED is not
  // a new placement target, even while a partial inventory hides it.
  const selectedRemoved =
    shown.device !== ALL &&
    (selectedDevice?.state === DeviceState.REMOVED ||
      rememberedDevice?.state === DeviceState.REMOVED ||
      isDeviceRemovedInCache(
        queryClient,
        transport,
        organizationId,
        shown.device,
      ));
  const deviceUnavailable =
    shown.device !== ALL &&
    (selectedRemoved || (!selectedDevice && deviceList.absenceEstablished));
  const retainedDevice =
    shown.device !== ALL && !selectedDevice && !deviceUnavailable
      ? rememberedDevice
      : undefined;
  // A removed device is not a new placement target. A locked attempt keeps
  // its submitted device option, because a retry repeats that request.
  const optionDevices = useMemo(
    () =>
      devices.filter(
        (item) =>
          item.state !== DeviceState.REMOVED ||
          item.deviceId === attempt?.request.placement?.deviceId,
      ),
    [attempt?.request.placement?.deviceId, devices],
  );
  // Each option shows the name and the state. Devices with the same text also
  // show their ID. A retained device joins the same check, so a partial
  // refresh that lists a same-named device keeps both options distinct.
  const deviceOptionLabels = useMemo(() => {
    const rows = optionDevices.map((d) => ({
      deviceId: d.deviceId,
      label: deviceOptionLabel(d.name, d.state, i18n),
    }));
    if (retainedDevice !== undefined && shown.device !== ALL) {
      rows.push({
        deviceId: shown.device,
        label: deviceOptionLabel(
          retainedDevice.name,
          retainedDevice.state,
          i18n,
        ),
      });
    }
    return deviceSelectLabels(rows);
  }, [optionDevices, i18n, retainedDevice, shown.device]);
  const selectedDeviceLabel = deviceOptionLabels.get(shown.device);
  const selectedDeviceState = selectedDevice?.state ?? retainedDevice?.state;
  const liveDeviceSelectionSummary =
    selectedDeviceState !== undefined &&
    selectedDeviceLabel?.endsWith(` (${shown.device})`)
      ? `${shown.device.slice(-8)} · ${enumText(
          i18n,
          labels.deviceState,
          selectedDeviceState,
        )}`
      : undefined;
  const deviceSelectionSummary = attempt
    ? attempt.deviceSelectionSummary
    : liveDeviceSelectionSummary;
  const unlistedDeviceLabel =
    shown.device !== ALL && !selectedDevice
      ? (attempt?.deviceLabel ?? selectedDeviceLabel)
      : undefined;
  const selectedDeviceId = shown.device === ALL ? undefined : shown.device;
  const retryAttempt =
    attempt?.status === CreateStatus.Unconfirmed ? attempt : undefined;
  const expired = attempt?.status === CreateStatus.Expired;
  const recovering = retryAttempt !== undefined || expired;
  const replayAuthError = retryAttempt?.replayAuthError;
  const replayError = attempt?.replayError;
  const fieldsLocked = attempt !== undefined;
  // Do not send a draft while either list is still on its first load. Keep an
  // explicit selection or its removal error visible if a list becomes pending.
  const sourcesPending =
    !fieldsLocked &&
    (templates.boundary.isPending || snapshots.boundary.isPending);
  const sourcePickerPending =
    sourcesPending && draftSource !== null && draftSource.label === undefined;
  // Requests of earlier openings that the draft offers to recover.
  const earlier = fieldsLocked
    ? []
    : attempts.filter(
        (item) => item.status !== CreateStatus.Pending && !item.replaying,
      );

  useEffect(() => {
    const timers: number[] = [];
    attempts.forEach((item, index) => {
      if (item.status !== CreateStatus.Unconfirmed) return;
      const expireOrSchedule = () => {
        const remaining = createReplayRemainingMs(item);
        if (remaining > 0) {
          timers[index] = window.setTimeout(
            expireOrSchedule,
            Math.ceil(remaining),
          );
          return;
        }
        store.update(organizationId, item.key, expire);
      };
      expireOrSchedule();
    });
    return () => timers.forEach((timer) => window.clearTimeout(timer));
  }, [attempts, organizationId, store]);

  // Expired requests whose expiry notice this opening showed. Closing the
  // dialog discards only those, so a notice hidden behind a locked view stays
  // saved until a later opening shows it.
  const shownExpiry = useRef(new Set<string>());
  useEffect(() => {
    if (!open) return;
    const shown = shownExpiry.current;
    for (const item of earlier) {
      if (hasLapsed(item)) shown.add(item.key);
    }
    // The locked view of an expired request shows the same expiry notice.
    if (attempt?.status === CreateStatus.Expired) shown.add(attempt.key);
  }, [open, earlier, attempt]);

  // Reviewing removes the focused button, so the focus moves to the
  // explanation of the locked view instead of leaving the dialog.
  const explanation = useRef<HTMLDivElement>(null);
  const focusExplanation = useRef(false);
  // The request whose explanation this opening already brought into view.
  const shownExplanationKey = useRef<string | undefined>(undefined);
  // Returning to the draft removes the focused button too, so the focus moves
  // back to the notice of the reviewed request.
  const earlierNotices = useRef<HTMLDivElement>(null);
  const focusEarlierKey = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!open) shownExplanationKey.current = undefined;
    let reveal = focusExplanation.current;
    focusExplanation.current = false;
    if (
      open &&
      recovering &&
      attempt !== undefined &&
      shownExplanationKey.current !== attempt.key
    ) {
      shownExplanationKey.current = attempt.key;
      reveal = true;
    }
    if (reveal) {
      const node = explanation.current;
      // The outcome arrives after the form locks, also when Enter submitted
      // from the top of the form. Put the explanation at the top of the panel
      // so the recovery action below it stays in view too.
      node?.focus({ preventScroll: true });
      node?.scrollIntoView({ block: "start" });
    }
    const key = focusEarlierKey.current;
    if (key === undefined) return;
    focusEarlierKey.current = undefined;
    const notice = earlierNotices.current?.querySelector<HTMLElement>(
      `[data-attempt="${key}"]`,
    );
    // An expired request has no review button, so its notice takes the focus.
    (notice?.querySelector("button") ?? notice)?.focus();
  }, [open, shownKey, recovering, attempt]);
  const review = (item: CreateAttempt) => {
    if (createReplayRemainingMs(item) <= 0) {
      store.update(organizationId, item.key, expire);
    }
    focusExplanation.current = true;
    setReviewedKey(item.key);
    setShownKey(item.key);
  };
  // The draft state stayed as it was while the locked view showed the request.
  const backToDraft = () => {
    focusEarlierKey.current = shownKey;
    setReviewedKey(undefined);
    setShownKey(undefined);
  };

  const reset = () => {
    sending.current = false;
    setShownKey(undefined);
    setReviewedKey(undefined);
    setValidation(undefined);
    const shown = shownExpiry.current;
    shownExpiry.current = new Set();
    for (const item of store.list(organizationId)) {
      if (hasLapsed(item) && !item.replaying && shown.has(item.key)) {
        store.remove(organizationId, item.key);
      }
    }
  };

  return (
    <FormDialog
      open={open}
      title={t("sandboxes.createDialog.title")}
      wide
      description={t("sandboxes.createDialog.description")}
      errorResetKey={
        attempt?.status === CreateStatus.Pending ? undefined : shownKey
      }
      revealError
      submitLabel={
        recovering ? t("sandboxes.createDialog.retry") : t("common.create")
      }
      submitDisabled={
        attempt?.status === CreateStatus.Pending ||
        expired ||
        replayAuthError !== undefined ||
        (!fieldsLocked &&
          (sourcesPending || !selectedSource || deviceUnavailable))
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
          if (submission.status !== CreateStatus.Unconfirmed) return;
          // The session is gone: only sign-in can continue this attempt.
          if (submission.replayAuthError) return;
          if (createReplayRemainingMs(submission) <= 0) {
            store.update(organizationId, submission.key, expire);
            return;
          }
        } else {
          if (sourcesPending || !selectedSource || deviceUnavailable) return;
          // The render above can predate an inventory update that landed in
          // the same batch as this click, so check the live cache too.
          if (
            selectedDeviceId !== undefined &&
            isDeviceUnavailableInCache(
              queryClient,
              transport,
              organizationId,
              selectedDeviceId,
            )
          ) {
            return;
          }
          const values = readCheckedValues();
          const reported = Object.keys(
            fieldErrors(values, i18n),
          ) as CheckedField[];
          const parsed = parseLabels(labelText, i18n);
          focusInvalidField.current = reported.length > 0;
          setValidation(
            reported.length > 0
              ? { reported: new Set(reported), values }
              : undefined,
          );
          if (reported.length > 0 || "error" in parsed) {
            return;
          }
          const memoryValue = values.resources.memory;
          const sourceRequest = sourceOf(source);

          // Start the retry window before dispatch. A lost response can
          // hide a reservation made with this key.
          const key = uuidV7();
          const form: CreateForm = {
            source,
            vcpu: vcpu!,
            memory: memoryValue!,
            disk: disk!,
            idleMinutes: idleMinutes!,
            maxHours,
            noMaxTtl,
            network: networkFor(source),
            device: selectedDeviceId ?? ALL,
            labelText,
          };
          submission = {
            key,
            form,
            status: CreateStatus.Pending,
            replaying: false,
            wallDeadline: Date.now() + CREATE_RESERVATION_MS,
            monotonicDeadline: performance.now() + CREATE_RESERVATION_MS,
            sourceLabel: selectedSource.label,
            deviceLabel: selectedDeviceLabel,
            deviceSelectionSummary: liveDeviceSelectionSummary,
            request: {
              organizationId,
              idempotencyKey: key,
              source: sourceRequest,
              resources: {
                vcpuCount: vcpu!,
                memoryMib: BigInt(memoryValue!),
                diskGib: BigInt(disk!),
              },
              idleTtl: { seconds: BigInt(Math.round(idleMinutes! * 60)) },
              // An absent maximum TTL means no maximum lifetime.
              maxTtl: noMaxTtl
                ? undefined
                : { seconds: BigInt(Math.round(maxHours! * 3600)) },
              placement: selectedDeviceId
                ? { deviceId: selectedDeviceId }
                : undefined,
              network: { mode: Number(networkFor(source)) as NetworkMode },
              labels: parsed.labels,
            },
          };
          store.add(submission);
          // The saved request owns its labels. A new draft must not reuse them.
          setLabelText("");
          setShownKey(key);
        }
        if (submission.status === CreateStatus.Unconfirmed) {
          store.update(organizationId, submission.key, (current) => ({
            ...current,
            replaying: true,
          }));
        }
        sending.current = true;
        replayDeadline.current =
          submission.status === CreateStatus.Unconfirmed
            ? createReplayDeadline(submission)
            : undefined;
        // The outcome is recorded whether or not this opening is still
        // open, so a dismissed request stays recoverable.
        const attemptOrg = submission.request.organizationId;
        let res;
        let authError: ConnectError | undefined;
        let replayError: ConnectError | undefined;
        let rejected = false;
        try {
          res = await create.mutateAsync(submission.request);
        } catch (error) {
          // Unavailable is uncertain, except when the control plane says that
          // no device can run the sandbox: it refused before any reservation.
          if (
            submission.status === CreateStatus.Pending &&
            (isCreateRejection(error) || isNoDeviceAvailable(error))
          ) {
            store.remove(attemptOrg, submission.key);
            if (!opening.isCurrent()) return;
            setLabelText(submission.form.labelText);
            setShownKey(undefined);
            throw error;
          }
          rejected = isCreateRejection(error);
          // An error on a replay cannot rule out a reservation from the
          // first request. A placement refusal covers only this delivery, so
          // the dialog shows its reason and keeps the request. Without that
          // reason, Unavailable is ambiguous on the first request too, even
          // when the cached device state is offline.
          authError =
            submission.status === CreateStatus.Unconfirmed &&
            error instanceof ConnectError &&
            error.code === Code.Unauthenticated
              ? error
              : undefined;
          replayError =
            authError === undefined &&
            error instanceof ConnectError &&
            (rejected || isNoDeviceAvailable(error))
              ? error
              : undefined;
        } finally {
          if (opening.isCurrent()) sending.current = false;
        }
        // A lost reply can hide a committed reservation, so only a rejection
        // leaves the lists as they are.
        if (!rejected) {
          // Refresh allocation and sandbox data in the background so
          // navigation can use the reply immediately.
          void invalidateServices(queryClient, DeviceService);
          void cancelUncachedSandboxLists(
            queryClient,
            transport,
            attemptOrg,
          ).then(() => invalidateServices(queryClient, SandboxService));
        }
        const sandboxId = res?.sandbox?.sandboxId;
        const confirmed = sandboxId !== undefined && SANDBOX_ID.test(sandboxId);
        if (confirmed) {
          store.remove(attemptOrg, submission.key);
        } else {
          const deadlineReached = createReplayRemainingMs(submission) <= 0;
          store.update(attemptOrg, submission.key, (current) => ({
            ...current,
            replaying: false,
            replayAuthError: authError,
            replayError,
            status:
              deadlineReached || current.status === CreateStatus.Expired
                ? CreateStatus.Expired
                : CreateStatus.Unconfirmed,
          }));
        }
        // A request of a dismissed opening neither closes the form of a
        // later opening nor moves the user away from the page they went to.
        // History navigation is the same: it ends the visit before React
        // commits the route, so the opening can still look current here.
        if (!confirmed || !opening.isCurrent() || !issuedOnCurrentVisit()) {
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
      {fieldsLocked ? null : (
        <div ref={earlierNotices} className="create-recovery" role="status">
          {earlier.map((item) => {
            const lapsed = hasLapsed(item);
            const values = {
              // Derive the label from the source value so a language change
              // translates the notice too. Fall back to the submitted label
              // when the source is not in the current lists.
              source:
                sourceOptions.find(
                  (option) => option.value === item.form.source,
                )?.label ?? item.sourceLabel,
              time: formatTime(
                timestampFromMs(item.wallDeadline - CREATE_RESERVATION_MS),
                i18n.lang,
              ),
            };
            return (
              <div
                key={item.key}
                className="notice notice-error"
                data-attempt={item.key}
                tabIndex={-1}
              >
                <p>
                  {lapsed
                    ? t("sandboxes.createDialog.earlierExpired", values)
                    : t("sandboxes.createDialog.earlierUnconfirmed", values)}
                </p>
                <p>
                  {t("sandboxes.createDialog.earlierDetails", {
                    labels:
                      item.form.labelText.replace(/\s+/g, " ").trim() || "—",
                    requestId: item.key,
                  })}
                </p>
                {lapsed ? null : (
                  <Button
                    type="button"
                    variant={ButtonVariant.Secondary}
                    onClick={() => review(item)}
                  >
                    {t("sandboxes.createDialog.reviewEarlier", {
                      requestId: item.key,
                    })}
                  </Button>
                )}
              </div>
            );
          })}
        </div>
      )}
      {sourcesPending ? (
        <Loading label={t("sandboxes.createDialog.loadingSources")} />
      ) : null}
      {!sourcePickerPending ? (
        <Select
          label={t("sandboxes.createDialog.source")}
          value={shownSource || fallbackSourceLabel ? shown.source : null}
          placeholder={t("sandboxes.createDialog.chooseSource")}
          description={
            retainedSourceLabel ? (
              <span role="status">
                {t("sandboxes.createDialog.sourceWaiting")}
              </span>
            ) : undefined
          }
          error={
            !fieldsLocked && !draftSource
              ? t("sandboxes.createDialog.sourceUnavailable")
              : undefined
          }
          disabled={fieldsLocked}
          onValueChange={(value) => {
            const option = sourceOptions.find((item) => item.value === value);
            if (option) setDraftSource(option);
          }}
          onOpenChange={(open) => {
            sourcePickerOpen.current = open;
          }}
        >
          {sourceOptions.map(({ value, label }) => (
            <SelectOption key={value} value={value}>
              {label}
            </SelectOption>
          ))}
          {!shownSource && fallbackSourceLabel ? (
            <SelectOption value={shown.source} disabled>
              {fallbackSourceLabel}
            </SelectOption>
          ) : null}
        </Select>
      ) : null}
      {memoryRestore ? (
        <div className="field-helper" role="status">
          <p>
            {t("sandboxes.createDialog.memoryRestoreRequires", {
              vcpus: memoryRestore.vcpus,
              memory: memoryRestore.memory.toString(),
              disk: memoryRestore.disk.toString(),
              network: enumText(i18n, labels.network, memoryRestore.network),
            })}
          </p>
          {memoryRestoreMismatch ? (
            <p className="memory-restore-warning">
              {t("sandboxes.createDialog.memoryRestoreMismatch")}
            </p>
          ) : null}
        </div>
      ) : null}
      {templates.boundary.isPending ? null : (
        <QueryBoundary
          query={templates.boundary}
          loading={t("templates.loading")}
          subject={t("templates.title")}
          retryLabel={t("sandboxes.createDialog.retryTemplates")}
        >
          {() => (
            <MorePagesNotice
              noun={ListNoun.Templates}
              pages={templates.pages}
              subject={t("templates.title")}
              retryLabel={t("sandboxes.createDialog.retryTemplates")}
            />
          )}
        </QueryBoundary>
      )}
      {snapshots.boundary.isPending ? null : (
        <QueryBoundary
          query={snapshots.boundary}
          loading={t("snapshots.loading")}
          subject={t("snapshots.title")}
          retryLabel={t("sandboxes.createDialog.retrySnapshots")}
        >
          {() => (
            <MorePagesNotice
              noun={ListNoun.Snapshots}
              pages={snapshots.pages}
              subject={t("snapshots.title")}
              retryLabel={t("sandboxes.createDialog.retrySnapshots")}
            />
          )}
        </QueryBoundary>
      )}
      <div ref={resourceRow} className="field-row" {...draftEvents}>
        <NumberInput
          label={t("sandboxes.createDialog.vcpus")}
          decrementLabel={t("sandboxes.createDialog.vcpusDecrease")}
          incrementLabel={t("sandboxes.createDialog.vcpusIncrease")}
          locale={i18n.lang}
          value={shown.vcpu}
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
          decrementLabel={t("sandboxes.createDialog.memoryDecrease")}
          incrementLabel={t("sandboxes.createDialog.memoryIncrease")}
          locale={i18n.lang}
          value={shown.memory}
          disabled={fieldsLocked}
          onValueChange={setMemory}
          draftRef={memoryDraft}
          min={MIN_MEMORY_MIB}
          max={MAX_RESOURCE_INT64}
          preserveBelowMin="zero"
          validateDraftBounds="max"
          step={1}
          largeStep={MIN_MEMORY_MIB}
          error={errors.memory}
        />
        <NumberInput
          label={t("sandboxes.createDialog.disk")}
          decrementLabel={t("sandboxes.createDialog.diskDecrease")}
          incrementLabel={t("sandboxes.createDialog.diskIncrease")}
          description={
            shownMinDisk === undefined
              ? undefined
              : t("sandboxes.createDialog.diskMinimum", { min: shownMinDisk })
          }
          locale={i18n.lang}
          value={shown.disk}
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
      <div className="field-row" {...draftEvents}>
        <NumberInput
          label={t("sandboxes.createDialog.idleTtl")}
          description={t("sandboxes.createDialog.idleTtlDescription")}
          decrementLabel={t("sandboxes.createDialog.idleTtlDecrease")}
          incrementLabel={t("sandboxes.createDialog.idleTtlIncrease")}
          locale={i18n.lang}
          value={shown.idleMinutes}
          disabled={fieldsLocked}
          onValueChange={setIdleMinutes}
          draftRef={idleTtlDraft}
          integerBoundsDraftRef={idleTtlBoundsDraft}
          min={1}
          validateDraftBounds="max"
          error={errors.idle}
        />
        <NumberInput
          label={t("sandboxes.createDialog.maxTtl")}
          description={t("sandboxes.createDialog.maxTtlDescription")}
          decrementLabel={t("sandboxes.createDialog.maxTtlDecrease")}
          incrementLabel={t("sandboxes.createDialog.maxTtlIncrease")}
          locale={i18n.lang}
          value={shown.maxHours}
          disabled={fieldsLocked || shown.noMaxTtl}
          onValueChange={setMaxHours}
          draftRef={maxTtlDraft}
          integerBoundsDraftRef={maxTtlBoundsDraft}
          min={1}
          max={168}
          validateDraftBounds="max"
          error={errors.max}
        />
      </div>
      <Checkbox
        label={t("sandboxes.createDialog.noMaxTtl")}
        description={t("sandboxes.createDialog.noMaxTtlDescription")}
        checked={shown.noMaxTtl}
        disabled={fieldsLocked}
        onCheckedChange={(checked) => setNoMaxTtl(checked === true)}
      />
      <div className="field-row">
        <Select
          label={t("sandboxes.createDialog.network")}
          value={shown.network}
          description={
            windowsSource(shown.source)
              ? t("sandboxes.createDialog.networkWindows")
              : undefined
          }
          disabled={fieldsLocked}
          onValueChange={(v) => v && setNetwork(v)}
        >
          <SelectOption
            value={String(NetworkMode.OUTBOUND)}
            disabled={windowsSource(shown.source)}
          >
            {t("sandboxes.createDialog.networkOutbound")}
          </SelectOption>
          <SelectOption value={String(NetworkMode.NONE)}>
            {t("sandboxes.createDialog.networkNone")}
          </SelectOption>
        </Select>
        <Select
          label={t("sandboxes.createDialog.device")}
          value={deviceUnavailable && !fieldsLocked ? null : shown.device}
          description={deviceSelectionSummary}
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
          {optionDevices.map((d) => (
            <SelectOption key={d.deviceId} value={d.deviceId}>
              {/* A locked attempt retries the original request, so its device
              keeps the submitted text while the live inventory changes. */}
              {d.deviceId === attempt?.request.placement?.deviceId &&
              attempt.deviceLabel
                ? attempt.deviceLabel
                : deviceOptionLabels.get(d.deviceId)}
            </SelectOption>
          ))}
          {unlistedDeviceLabel ? (
            <SelectOption value={shown.device}>
              {unlistedDeviceLabel}
            </SelectOption>
          ) : null}
        </Select>
      </div>
      {open ? <DeviceListNotice list={deviceList} /> : null}
      <Textarea
        label={t("sandboxes.createDialog.labels")}
        description={t("sandboxes.createDialog.labelsDescription")}
        value={shown.labelText}
        disabled={fieldsLocked}
        onValueChange={setLabelText}
        rows={3}
        error={errors.labels}
      />
      {recovering ? (
        <div ref={explanation} tabIndex={-1}>
          {replayAuthError ? (
            <ErrorNotice error={replayAuthError}>
              <p>{t("sandboxes.createDialog.unconfirmedRetry")}</p>
            </ErrorNotice>
          ) : (
            <div className="notice notice-error" role="alert">
              <p>
                {expired
                  ? t("sandboxes.createDialog.unconfirmedExpired")
                  : t("sandboxes.createDialog.unconfirmedRetry")}
              </p>
              {replayError === undefined ? null : (
                <p>
                  <TextWithAccountsLink
                    text={
                      isNoDeviceAvailable(replayError)
                        ? t("sandboxes.createDialog.retryNoDevice", {
                            message: replayError.rawMessage,
                          })
                        : errorMessage(replayError, i18n)
                    }
                  />
                </p>
              )}
            </div>
          )}
        </div>
      ) : null}
      {recovering &&
      attempt !== undefined &&
      attempt.key === reviewedKey &&
      !attempt.replaying ? (
        <Button
          type="button"
          variant={ButtonVariant.Secondary}
          onClick={backToDraft}
        >
          {t("sandboxes.createDialog.backToDraft")}
        </Button>
      ) : null}
    </FormDialog>
  );
}
