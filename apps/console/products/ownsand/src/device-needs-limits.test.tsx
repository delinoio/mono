// SPDX-License-Identifier: Apache-2.0
// The device list shows "Needs limits" while the device cannot accept work:
// every required resource limit must be positive, not only one of them.
import { clone, create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type DeviceLimits,
  DeviceLimitsSchema,
} from "@delino/ownsand-protos/v1/common_pb";
import { type Device, DeviceSchema } from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Serves `build-box-1` with the given limits; `undefined` omits them. */
function limitsTransport(limits: Partial<DeviceLimits> | undefined): Transport {
  const mock = createMockTransport({ userId: ADMIN });
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "ListDevices") return response;
      const message = response.message as { devices?: Device[] };
      return {
        ...response,
        message: {
          ...message,
          devices: message.devices?.map((device) => {
            if (device.deviceId !== MOCK_IDS.buildBox) return device;
            const copy = clone(DeviceSchema, device);
            copy.limits =
              limits === undefined
                ? undefined
                : create(DeviceLimitsSchema, {
                    vcpuCount: 8,
                    memoryMib: 8192n,
                    diskGib: 10n,
                    vcpuOvercommitPercent: 100,
                    ...limits,
                  });
            return copy;
          }),
        } as unknown as typeof response.message,
      };
    },
  };
}

async function showsNeedsLimits(
  limits: Partial<DeviceLimits> | undefined,
): Promise<boolean> {
  renderConsole(DEVICES_PATH, {
    transport: limitsTransport(limits),
    userId: ADMIN,
  });
  const link = await screen.findByRole("link", { name: "build-box-1" }, WAIT);
  const row = link.closest("tr");
  if (row === null) throw new Error("expected a device table row");
  return within(row).queryByText("Needs limits") !== null;
}

describe("device limits badge", () => {
  test.each([
    ["no limits", undefined, true],
    ["all limits zero", { vcpuCount: 0, memoryMib: 0n, diskGib: 0n }, true],
    ["only vCPU positive", { vcpuCount: 8, memoryMib: 0n, diskGib: 0n }, true],
    [
      "only memory positive",
      { vcpuCount: 0, memoryMib: 8192n, diskGib: 0n },
      true,
    ],
    ["only disk positive", { vcpuCount: 0, memoryMib: 0n, diskGib: 10n }, true],
    [
      "vCPU and memory positive, disk zero",
      { vcpuCount: 8, memoryMib: 8192n, diskGib: 0n },
      true,
    ],
    [
      "vCPU and disk positive, memory zero",
      { vcpuCount: 8, memoryMib: 0n, diskGib: 10n },
      true,
    ],
    [
      "memory and disk positive, vCPU zero",
      { vcpuCount: 0, memoryMib: 8192n, diskGib: 10n },
      true,
    ],
    [
      "all limits positive",
      { vcpuCount: 8, memoryMib: 8192n, diskGib: 10n },
      false,
    ],
  ])("%s", async (_name, limits, expected) => {
    expect(await showsNeedsLimits(limits)).toBe(expected);
  });
});
