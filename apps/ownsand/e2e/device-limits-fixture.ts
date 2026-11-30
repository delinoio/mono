// SPDX-License-Identifier: Apache-2.0
import { toJson } from "@bufbuild/protobuf";
import { ConnectError, createClient } from "@connectrpc/connect";
import {
  DeviceSchema,
  DeviceService,
} from "@delino/ownsand-protos/v1/device_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

const client = createClient(DeviceService, createMockTransport());
const request = { organizationId: MOCK_IDS.acme, deviceId: MOCK_IDS.buildBox };

const deviceLimitsRpc = {
  async get() {
    const { device } = await client.getDevice(request);
    if (!device) throw new Error("GetDevice returned no device");
    return toJson(DeviceSchema, device);
  },
  async replace({
    vcpuCount,
    vcpuOvercommitPercent,
    preserveVcpuOvercommit,
  }: {
    vcpuCount: number;
    vcpuOvercommitPercent?: number;
    preserveVcpuOvercommit?: boolean;
  }) {
    try {
      const { device } = await client.replaceDeviceLimits({
        ...request,
        limits: {
          vcpuCount,
          memoryMib: 32768n,
          diskGib: 250n,
          vcpuOvercommitPercent,
        },
        preserveVcpuOvercommit,
      });
      if (!device) throw new Error("ReplaceDeviceLimits returned no device");
      return toJson(DeviceSchema, device);
    } catch (error) {
      if (error instanceof ConnectError) return { code: error.code };
      throw error;
    }
  },
  async remove() {
    const { device } = await client.removeDevice(request);
    if (!device) throw new Error("RemoveDevice returned no device");
    return toJson(DeviceSchema, device);
  },
};

declare global {
  interface Window {
    deviceLimitsRpc: typeof deviceLimitsRpc;
  }
}

window.deviceLimitsRpc = deviceLimitsRpc;
