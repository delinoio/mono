// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  DeviceSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

/** The ID of the second device that is named like the seeded build box. */
export const DUPLICATE_DEVICE_ID = "0192f3c4-0000-7000-8000-0000000000d1";

/**
 * A control plane that lists a second online device named `build-box-1`, so
 * the Device filter and the Create a sandbox picker have two devices with the
 * same visible text.
 */
export function sandboxDeviceLabelsTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListDevices") return response;
      const { devices } = response.message as ListDevicesResponse;
      const buildBox = devices.find((d) => d.deviceId === MOCK_IDS.buildBox);
      if (buildBox === undefined) return response;
      const duplicate = clone(DeviceSchema, buildBox);
      duplicate.deviceId = DUPLICATE_DEVICE_ID;
      return {
        ...response,
        message: { ...response.message, devices: [...devices, duplicate] },
      } as typeof response;
    },
  };
}
