// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import {
  BaseImage,
  DeviceState,
  NetworkMode,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { uuidV7 } from "../ipc.ts";
import { minimum, resources, type Limits, type DeviceStatus } from "./types.ts";

export function checkLimits(limits: Limits, device: DeviceStatus) {
  for (const field of ["vcpuCount", "memoryMib", "diskGib"] as const) {
    if (!Number.isSafeInteger(limits[field]) || limits[field] < minimum[field])
      throw "limits";
  }
  if (
    limits.vcpuCount > Math.min(2147483647, device.cpuCount) ||
    limits.memoryMib > device.memoryMib
  )
    throw "limits";
}

export async function replaceLimits(
  transport: Transport,
  device: DeviceStatus,
  limits: Limits,
) {
  checkLimits(limits, device);
  const { deviceId, organizationId } = device;
  const response = await createClient(
    DeviceService,
    transport,
  ).replaceDeviceLimits({
    organizationId,
    deviceId,
    limits: resources(limits),
    preserveVcpuOvercommit: true,
  });
  if (
    response.device?.deviceId !== deviceId ||
    response.device.organizationId !== organizationId
  )
    throw "limits";
}

const wait = () => new Promise<void>((resolve) => setTimeout(resolve, 1500));

export async function prepareDevice(
  transport: Transport,
  device: DeviceStatus,
  requested: Limits,
  initialize: boolean,
) {
  const { deviceId, organizationId } = device;
  const devices = createClient(DeviceService, transport);
  for (let attempt = 0; attempt < 40; ++attempt) {
    if (attempt) await wait();
    const { device: registered } = await devices.getDevice({
      organizationId,
      deviceId,
    });
    if (
      !registered ||
      registered.organizationId !== organizationId ||
      registered.deviceId !== deviceId ||
      registered.state === DeviceState.REMOVED
    )
      throw "enrollment_failed";
    if (
      registered.state !== DeviceState.ONLINE ||
      !registered.capabilities?.builtBaseImages.includes(BaseImage.LINUX)
    )
      continue;
    const current = registered.limits;
    if (!current) throw "limits";
    if (
      initialize &&
      current.vcpuCount === 0 &&
      current.memoryMib === 0n &&
      current.diskGib === 0n
    ) {
      await replaceLimits(transport, device, requested);
      return requested;
    }
    const limits = {
      vcpuCount: current.vcpuCount,
      memoryMib: Number(current.memoryMib),
      diskGib: Number(current.diskGib),
    };
    checkLimits(limits, device);
    return limits;
  }
  throw "unavailable";
}

export async function testDevice(
  transport: Transport,
  { organizationId, deviceId }: DeviceStatus,
) {
  const sandboxes = createClient(SandboxService, transport);
  const createRequest = {
    organizationId,
    idempotencyKey: uuidV7(),
    placement: { deviceId },
    source: { source: { case: "baseImage" as const, value: BaseImage.LINUX } },
    resources: resources(minimum),
    idleTtl: { seconds: 120n },
    maxTtl: { seconds: 300n },
    network: { mode: NetworkMode.OUTBOUND },
    labels: { purpose: "lino-setup" },
  };
  let sandbox;
  try {
    sandbox = (await sandboxes.createSandbox(createRequest)).sandbox;
  } catch (error) {
    // A failed response can follow a successful reservation. Look up this
    // exact request to clean it up without creating another sandbox.
    sandbox = (
      await sandboxes
        .getSandboxByCreateRequest({ createRequest })
        .catch(() => undefined)
    )?.sandbox;
    if (!sandbox) throw error;
  }
  if (
    !sandbox?.sandboxId ||
    sandbox.organizationId !== organizationId ||
    sandbox.deviceId !== deviceId
  )
    throw "test_failed";
  const sandboxId = sandbox.sandboxId;
  try {
    for (
      let attempt = 0;
      attempt < 80 && sandbox?.state === SandboxState.CREATING;
      ++attempt
    ) {
      await wait();
      sandbox = (await sandboxes.getSandbox({ organizationId, sandboxId }))
        .sandbox;
    }
    if (
      sandbox?.sandboxId !== sandboxId ||
      sandbox.deviceId !== deviceId ||
      sandbox.organizationId !== organizationId ||
      sandbox.state !== SandboxState.RUNNING
    )
      throw "test_failed";
  } finally {
    await sandboxes.deleteSandbox({ organizationId, sandboxId });
  }
}
