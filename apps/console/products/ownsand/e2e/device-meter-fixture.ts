// SPDX-License-Identifier: Apache-2.0
import { clone, create } from "@bufbuild/protobuf";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceAllocationSchema,
  DeviceSchema,
  type Device,
} from "@delino/ownsand-protos/v1/device_pb";

export const DEVICE_METER_FIXTURE = "ownsand-e2e-device-meters";

/**
 * A build box with zero vCPUs allocated out of twelve effective vCPUs, 80%
 * memory allocated and 93% disk allocated, for the empty meter track case.
 */
export function withEmptyVcpuMeter(device: Device): Device {
  const result = clone(DeviceSchema, device);
  result.state = DeviceState.ONLINE;
  if (result.capabilities !== undefined) {
    result.capabilities.logicalCpuCount = 12;
    result.capabilities.memoryMib = 10240n;
    result.capabilities.freeDiskBytes = 0n;
  }
  if (result.limits !== undefined) {
    result.limits.vcpuCount = 12;
    result.limits.memoryMib = 10240n;
    result.limits.diskGib = 100n;
    result.limits.vcpuOvercommitPercent = 100;
  }
  result.effectiveVcpuLimitCount = 12n;
  result.allocation = create(DeviceAllocationSchema, {
    vcpuTotalCount: 0n,
    memoryMib: 8192n,
    diskGib: 93n,
    macosGuestCount: 0,
  });
  return result;
}
