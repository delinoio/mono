// SPDX-License-Identifier: Apache-2.0
import {
  createClient,
  Code,
  ConnectError,
  type Transport,
} from "@connectrpc/connect";
import {
  BillingService,
  BillingPhase,
} from "@delino/ownsand-protos/v1/billing_pb";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import {
  OrganizationService,
  type Organization,
} from "@delino/ownsand-protos/v1/organization_pb";
import { isRateLimited } from "../ipc.ts";
import {
  checkLimits,
  prepareDevice,
  replaceLimits,
  testDevice,
} from "./device.ts";
import { configuredPool, connectAssistant, linkedPool } from "./execution.ts";
import {
  failures,
  initialState,
  pages,
  type ComputerMode,
  type DeviceStatus,
  type LocalRequest,
  type Limits,
  type SetupState,
  type SetupError,
} from "./types.ts";

type Local = (request: LocalRequest) => Promise<DeviceStatus>;

function classify(error: unknown): SetupError {
  if (typeof error === "string" && failures.some((code) => code === error))
    return error as SetupError;
  if (error === "enrollment_token_invalid" || error === "missing_token")
    return "enrollment_failed";
  if (isRateLimited(error)) return "rate_limited";
  if (error instanceof ConnectError) {
    if (error.code === Code.Unauthenticated) return "unauthenticated";
    if (error.code === Code.PermissionDenied) return "permission_denied";
    if (
      error.code === Code.InvalidArgument ||
      error.code === Code.FailedPrecondition ||
      error.code === Code.AlreadyExists
    )
      return "configuration";
  }
  return "unavailable";
}

function checkOrganization(device: DeviceStatus, organizationId: string) {
  if (
    (device.organizationId && device.organizationId !== organizationId) ||
    (device.pendingOrganizationId &&
      device.pendingOrganizationId !== organizationId)
  )
    throw "organization_conflict";
}

export function createSetup(
  transport: Transport,
  local: Local,
  userId?: string,
) {
  let state = initialState;
  let closed = false;
  let pendingInitialization = "";
  let tested = "";
  let returnStep: SetupState["step"] = "idle";
  let refreshRecovery:
    { step: "ready" | "vendor"; deviceId: string } | undefined;
  const storageKey = userId
    ? JSON.stringify(["lino.computer", userId])
    : undefined;
  let savedDeviceId = "";
  const listeners = new Set<() => void>();
  const update = (patch: Partial<SetupState>) => {
    if (closed) return;
    state = { ...state, ...patch };
    listeners.forEach((listener) => listener());
  };
  const enrollmentKey = storageKey && storageKey + ".new-device";
  function pendingDevice(id: string) {
    pendingInitialization = id;
    if (!enrollmentKey || closed) return;
    try {
      if (id) localStorage.setItem(enrollmentKey, id);
      else localStorage.removeItem(enrollmentKey);
    } catch {
      // A restart with storage disabled leaves limits for the owner to set.
    }
  }
  function persist() {
    if (!storageKey || closed) return;
    const { mode, limits, organizationId, device } = state;
    savedDeviceId = device?.deviceId ?? "";
    try {
      localStorage.setItem(
        storageKey,
        JSON.stringify({
          mode,
          limits,
          organizationId,
          deviceId: savedDeviceId,
        }),
      );
    } catch {
      // With storage disabled the next launch asks for the mode again.
    }
  }
  function restore() {
    if (!storageKey) return;
    try {
      if (enrollmentKey)
        pendingInitialization = localStorage.getItem(enrollmentKey) ?? "";
      const saved = JSON.parse(localStorage.getItem(storageKey) ?? "null");
      if (saved?.mode === "chat") update({ mode: "chat", step: "ready" });
      if (
        (saved?.mode === "both" || saved?.mode === "worker") &&
        typeof saved.organizationId === "string" &&
        saved.organizationId &&
        typeof saved.deviceId === "string" &&
        saved.deviceId &&
        [
          saved.limits.vcpuCount,
          saved.limits.memoryMib,
          saved.limits.diskGib,
        ].every(Number.isSafeInteger)
      ) {
        savedDeviceId = saved.deviceId;
        update({
          mode: saved.mode,
          limits: saved.limits,
          organizationId: saved.organizationId,
          step: "checking",
        });
      }
    } catch {
      // Corrupt local preferences never trigger a setup action.
    }
  }
  restore();

  const guarded: Transport = {
    ...transport,
    unary(...args) {
      if (closed) throw "unauthenticated";
      return transport.unary(...args);
    },
  };
  const organizations = createClient(OrganizationService, guarded);
  const accounts = createClient(BillingService, guarded);
  const devices = createClient(DeviceService, guarded);
  async function device(request: LocalRequest) {
    if (closed) throw "unauthenticated";
    const current = await local(request);
    if (closed) throw "unauthenticated";
    if (request.organizationId)
      checkOrganization(current, request.organizationId);
    update({ device: current });
    return current;
  }

  async function action(work: () => Promise<void>) {
    if (state.busy || closed) return;
    refreshRecovery = undefined;
    update({ busy: true, error: undefined });
    try {
      await work();
    } catch (error) {
      if (error === "organization_conflict" || error === "unsupported") {
        update({
          mode: "chat",
          step: error === "unsupported" ? "unsupported" : "conflict",
          device: undefined,
          organizationId: "",
        });
      } else if (error === "billing_required") {
        update({ step: "billing" });
      } else {
        update({ step: "error", error: classify(error) });
      }
    } finally {
      update({ busy: false });
    }
  }

  async function select(current: DeviceStatus, choice?: string) {
    const all = await pages(async (pageToken) => {
      const { organizations: items, nextPageToken } =
        await organizations.listOrganizations({ pageToken, pageSize: 200 });
      return { items, nextPageToken };
    });
    const registered = current.organizationId || current.pendingOrganizationId;
    if (registered && !all.some((o) => o.organizationId === registered))
      throw "organization_conflict";
    const configured = await configuredPool(guarded);
    const pool = configured?.poolId;
    if (pool && registered && registered !== pool)
      throw "organization_conflict";
    if (pool && !all.some((o) => o.organizationId === pool))
      throw "permission_denied";
    update({
      organizations: all
        .filter((o) => !pool || o.organizationId === pool)
        .map((o) => ({ id: o.organizationId, name: o.name })),
    });
    if (choice || pool) {
      if (pool && choice && pool !== choice) throw "organization_conflict";
      const org = all.find((o) => o.organizationId === (choice || pool));
      if (!org) throw "permission_denied";
      return { org, configured };
    }
    // OwnSand does not distinguish a personal organization from a sole team.
    // Let the user choose before granting the organization access to this device.
    update({ step: "organization" });
  }

  async function billing(org: Organization, accountId?: string) {
    const { organizationId } = org;
    const { billing: status } = accountId
      ? await accounts.linkBillingAccount({
          organizationId,
          billingAccountId: accountId,
        })
      : await accounts.getBillingStatus({ organizationId });
    if (!status) throw "configuration";
    update({ billingLinked: status.linked });
    if (status.linked && status.phase === BillingPhase.ALLOWED) return true;
    const billingAccounts =
      !status.linked && org.callerRole === Role.OWNER
        ? await pages(async (pageToken) => {
            const { billingAccounts, nextPageToken } =
              await accounts.listLinkableBillingAccounts({
                organizationId,
                pageToken,
                pageSize: 200,
              });
            return {
              items: billingAccounts.map((a) => ({
                id: a.billingAccountId,
                name: a.name,
              })),
              nextPageToken,
            };
          })
        : [];
    update({ step: "billing", billingAccounts });
    return false;
  }

  function enrollmentIntent(organizationId: string) {
    return `enrolling:${organizationId}`;
  }

  async function enroll(organizationId: string, pending: boolean) {
    function submit(token?: string) {
      // The service can finish registration even if the reply never arrives.
      pendingDevice(enrollmentIntent(organizationId));
      return device({ action: "enroll", organizationId, token });
    }
    if (pending) {
      try {
        return await submit();
      } catch (error) {
        // A lost reply can hide a successful registration. Only a missing
        // or rejected token permits retry with a fresh one for the same key.
        if (error !== "missing_token" && error !== "enrollment_token_invalid")
          throw error;
      }
    }
    const { enrollmentToken } = await devices.createEnrollmentToken({
      organizationId,
      ttl: { seconds: 86400n },
    });
    if (!enrollmentToken) throw "enrollment_failed";
    return submit(enrollmentToken);
  }

  async function setup(
    mode: ComputerMode,
    choice?: string,
    accountId?: string,
    limits = state.limits,
  ) {
    update({
      mode,
      step: "checking",
      organizationId: "",
      runnerOrganizationId: "",
      billingAccounts: [],
      billingLinked: false,
      limits,
    });
    if (mode === "chat") {
      update({ step: "ready", device: undefined });
      persist();
      return;
    }
    let current = await device({ action: "status" });
    if (!current.supported) throw "unsupported";
    const selected = await select(current, choice);
    if (!selected) return;
    const { org, configured } = selected;
    const { organizationId } = org;
    const runnerOrganizationId =
      configured?.runnerOrganizationId ?? organizationId;
    checkOrganization(current, organizationId);
    update({ organizationId, runnerOrganizationId });
    if (
      !current.deviceId &&
      org.callerRole !== Role.OWNER &&
      org.callerRole !== Role.ADMIN
    )
      throw "permission_denied";
    if (
      !configured &&
      (await linkedPool(guarded, organizationId)) !== organizationId
    )
      throw "configuration";
    if (!(await billing(org, accountId))) return;

    if (!current.installed || current.needsRepair) {
      update({ step: "installing" });
      current = await device({
        action: current.installed ? "repair" : "install",
        organizationId,
      });
      if (!current.installed || current.needsRepair) throw "install_failed";
      if (!current.supported) throw "unsupported";
    }
    if (!current.deviceId) {
      update({ step: "enrolling" });
      checkLimits(limits, current);
      current = await enroll(organizationId, !!current.pendingOrganizationId);
    }
    if (!current.deviceId || current.organizationId !== organizationId)
      throw "enrollment_failed";
    if (pendingInitialization === enrollmentIntent(organizationId))
      pendingDevice(current.deviceId);
    if (current.newWorkPaused) throw "paused";
    if (!current.linuxReady) {
      update({ step: "image" });
      const installed = await device({ action: "image", organizationId });
      if (
        !installed.linuxReady ||
        installed.deviceId !== current.deviceId ||
        installed.organizationId !== organizationId
      )
        throw "image_failed";
      current = installed;
    }
    update({ step: "limits" });
    const effective = await prepareDevice(
      guarded,
      current,
      limits,
      pendingInitialization === current.deviceId,
    );
    pendingDevice("");
    update({ limits: effective });
    if (tested !== current.deviceId) {
      update({ step: "testing" });
      await testDevice(guarded, current);
      tested = current.deviceId;
    }
    update({ step: "connecting" });
    if (!current.connected) await managed();
    const ready = await connectAssistant(
      guarded,
      runnerOrganizationId,
      !!configured,
    );
    update({ step: ready ? "ready" : "vendor" });
    if (ready) persist();
  }

  async function managed() {
    const { organizationId, device: prior } = state;
    if (!organizationId || !prior?.deviceId || state.mode === "chat")
      throw "permission_denied";
    const current = await device({ action: "status", organizationId });
    if (
      current.deviceId !== prior.deviceId ||
      current.organizationId !== organizationId
    )
      throw "organization_conflict";
    return current;
  }
  async function intake(command: "resume" | "pause") {
    const { organizationId } = await managed();
    await device({ action: command, organizationId });
    if (command === "resume" && state.step === "error")
      await setup(state.mode, organizationId);
  }

  let refreshing = false;
  async function refresh() {
    const before = state;
    const { step, organizationId } = before;
    if (
      closed ||
      refreshing ||
      before.busy ||
      before.mode === "chat" ||
      !organizationId
    )
      return;
    let target = refreshRecovery;
    if (step === "ready" || step === "checking" || step === "vendor") {
      target = {
        step: step === "vendor" ? "vendor" : "ready",
        deviceId: before.device?.deviceId || savedDeviceId,
      };
    } else if (step !== "error" || !target) {
      return;
    }
    refreshing = true;
    try {
      const current = await local({ action: "status" });
      if (closed || state !== before) return;
      checkOrganization(current, organizationId);
      if (!current.installed || current.needsRepair || !current.deviceId)
        throw "install_failed";
      if (!current.supported) throw "unsupported";
      if (!current.linuxReady) throw "image_failed";
      if (
        current.organizationId !== organizationId ||
        current.deviceId !== target.deviceId
      )
        throw "organization_conflict";
      refreshRecovery = undefined;
      update({ device: current, step: target.step, error: undefined });
    } catch (error) {
      if (closed || state !== before) return;
      if (error === "organization_conflict" || error === "unsupported") {
        refreshRecovery = undefined;
        update({
          mode: "chat",
          step: error === "unsupported" ? "unsupported" : "conflict",
          device: undefined,
          organizationId: "",
          error: undefined,
        });
      } else {
        refreshRecovery = target;
        update({ step: "error", error: classify(error), device: undefined });
      }
    } finally {
      refreshing = false;
    }
  }

  return {
    snapshot: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    active(value: boolean) {
      closed = !value;
    },
    actions: {
      start: (mode: ComputerMode, limits?: Limits) =>
        action(() => setup(mode, undefined, undefined, limits)),
      chooseOrganization: (id: string) => action(() => setup(state.mode, id)),
      linkBilling: (id: string) =>
        action(async () => {
          if (
            state.step !== "billing" ||
            !state.billingAccounts.some((a) => a.id === id)
          )
            throw "permission_denied";
          await setup(state.mode, state.organizationId, id);
        }),
      retry: () => action(() => setup(state.mode, state.organizationId)),
      refresh,
      pause: () => action(() => intake("pause")),
      resume: () => action(() => intake("resume")),
      setLimits: (limits: Limits) =>
        action(async () => {
          const current = await managed();
          await replaceLimits(guarded, current, limits);
          update({ limits });
          if (state.step === "ready") persist();
          else await setup(state.mode, state.organizationId);
        }),
      inspectRemoval: () =>
        action(async () => {
          const current = await managed();
          const impact = await device({
            action: "impact",
            organizationId: current.organizationId,
          });
          if (!impact.confirmation || impact.deviceId !== current.deviceId)
            throw "impact_changed";
          returnStep = state.step;
          update({ step: "removal" });
        }),
      confirmRemoval: () =>
        action(async () => {
          if (state.step !== "removal" || !state.device?.confirmation)
            throw "impact_changed";
          const {
            organizationId,
            device: { confirmation },
          } = state;
          await managed();
          await device({ action: "uninstall", organizationId, confirmation });
          update({
            ...initialState,
            mode: "chat",
            step: "ready",
            device: undefined,
          });
          persist();
        }),
      cancelRemoval: () => {
        if (state.step === "removal" && !state.busy)
          update({ step: returnStep });
      },
    },
  };
}
