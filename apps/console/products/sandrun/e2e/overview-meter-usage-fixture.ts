// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/sandrun-protos/v1/common_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";

export const OVERVIEW_METER_USAGE_FIXTURE = "sandrun-e2e-overview-meter-usage";

/**
 * Three devices whose allocations exercise the device usage meters: a lightly
 * used device below one percent, an idle device and a half-used device.
 */
export function overviewMeterUsageFixture(base: Transport): Transport {
  const fixture = createRouterTransport((router) => {
    router.service(WorkService, {
      getCapacity: () => ({
        devices: [
          {
            ownsandDeviceId: "light-device",
            name: "light-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 128,
              memoryMib: 131072n,
              diskGib: 512n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 128n,
            allocation: {
              vcpuCount: 1n,
              memoryMib: 1024n,
              diskGib: 4n,
            },
          },
          {
            ownsandDeviceId: "idle-device",
            name: "idle-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 128,
              memoryMib: 131072n,
              diskGib: 512n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 128n,
            allocation: {
              vcpuCount: 0n,
              memoryMib: 0n,
              diskGib: 0n,
            },
          },
          {
            ownsandDeviceId: "half-device",
            name: "half-box",
            state: DeviceState.ONLINE,
            hostOs: "linux",
            arch: "amd64",
            limits: {
              vcpuCount: 128,
              memoryMib: 131072n,
              diskGib: 512n,
              vcpuOvercommitPercent: 100,
            },
            effectiveVcpuLimit: 128n,
            allocation: {
              vcpuCount: 64n,
              memoryMib: 65536n,
              diskGib: 256n,
            },
          },
        ],
      }),
    });
  });
  return {
    unary: (method, ...args) =>
      (method.parent === WorkService &&
      method.name === WorkService.method.getCapacity.name
        ? fixture
        : base
      ).unary(method, ...args),
    stream: (method, ...args) => base.stream(method, ...args),
  };
}
