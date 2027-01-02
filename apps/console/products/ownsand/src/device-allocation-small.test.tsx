// SPDX-License-Identifier: Apache-2.0
// Small nonzero allocations must not round down to an empty meter: a device
// with 1 of 128 vCPUs, 8 MiB of 1 GiB memory and 1 of 128 GiB disk draws
// 0.78125 percent fills, while a zero allocation keeps an empty meter.
import { clone, create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  DeviceLimitsSchema,
  DeviceState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceAllocationSchema,
  DeviceSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { describe, expect, test } from "@rstest/core";
import { screen } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;

interface Allocation {
  vcpu: bigint;
  memoryMib: bigint;
  diskGib: bigint;
}

/** Serves the build-box device with the given allocation and fixed limits. */
function allocationTransport(allocation: Allocation): Transport {
  const mock = createMockTransport();
  const replace = (device: Device): Device => {
    if (device.deviceId !== MOCK_IDS.buildBox) return device;
    const copy = clone(DeviceSchema, device);
    copy.state = DeviceState.ONLINE;
    copy.limits = create(DeviceLimitsSchema, {
      vcpuCount: 128,
      memoryMib: 1024n,
      diskGib: 128n,
      vcpuOvercommitPercent: 100,
    });
    copy.effectiveVcpuLimitCount = 128n;
    copy.allocation = create(DeviceAllocationSchema, {
      vcpuTotalCount: allocation.vcpu,
      memoryMib: allocation.memoryMib,
      diskGib: allocation.diskGib,
    });
    return copy;
  };
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "ListDevices") {
        const message = response.message as { devices?: Device[] };
        return {
          ...response,
          message: {
            ...message,
            devices: message.devices?.map(replace),
          } as unknown as typeof response.message,
        };
      }
      if (method.name === "GetDevice") {
        const message = response.message as { device?: Device };
        return {
          ...response,
          message: {
            ...message,
            device:
              message.device === undefined
                ? undefined
                : replace(message.device),
          } as unknown as typeof response.message,
        };
      }
      return response;
    },
  };
}

function measuredFills(scope: ParentNode): Array<{
  tone: string | null;
  width: string;
  minWidth: string;
}> {
  return Array.from(scope.querySelectorAll<HTMLElement>(".meter-bar-fill")).map(
    (fill) => ({
      tone: fill.getAttribute("data-tone"),
      width: fill.style.width,
      minWidth: fill.style.minWidth,
    }),
  );
}

describe("small device allocation meters", () => {
  const reported = {
    vcpu: 1n,
    memoryMib: 8n,
    diskGib: 1n,
  };
  const expectedFills = [
    { tone: null, width: "0.78125%", minWidth: "1px" },
    { tone: null, width: "0.78125%", minWidth: "1px" },
    { tone: null, width: "0.78125%", minWidth: "1px" },
  ];

  test("keep the reported small nonzero allocations visible in the device list", async () => {
    renderConsole(DEVICES_PATH, {
      transport: allocationTransport(reported),
    });
    const link = await screen.findByRole("link", { name: "build-box-1" }, WAIT);
    const row = link.closest("tr");
    if (row === null) throw new Error("expected a device table row");
    expect(
      screen.getByText("1 of 128 (128 × 1)", { exact: true }),
    ).toBeTruthy();
    expect(screen.getByText("8 MiB of 1 GiB", { exact: true })).toBeTruthy();
    expect(screen.getByText("1 of 128 GiB", { exact: true })).toBeTruthy();
    expect(measuredFills(row)).toEqual(expectedFills);
  });

  test("keep the reported small nonzero allocations visible on the device detail", async () => {
    renderConsole(DETAIL_PATH, {
      transport: allocationTransport(reported),
    });
    const value = await screen.findByText("1 / 128", {}, WAIT);
    const grid = value.closest(".meter-grid");
    if (grid === null) throw new Error("expected the meter grid");
    expect(screen.getByText("8 MiB / 1 GiB", { exact: true })).toBeTruthy();
    expect(screen.getByText("1 of 128 GiB", { exact: true })).toBeTruthy();
    expect(measuredFills(grid)).toEqual(expectedFills);
  });

  test("keep a zero allocation empty in the device list and detail", async () => {
    const transport = allocationTransport({
      vcpu: 0n,
      memoryMib: 0n,
      diskGib: 0n,
    });
    renderConsole(DEVICES_PATH, { transport });
    const link = await screen.findByRole("link", { name: "build-box-1" }, WAIT);
    const row = link.closest("tr");
    if (row === null) throw new Error("expected a device table row");
    const zeroFills = [
      { tone: null, width: "0%", minWidth: "" },
      { tone: null, width: "0%", minWidth: "" },
      { tone: null, width: "0%", minWidth: "" },
    ];
    expect(measuredFills(row)).toEqual(zeroFills);

    renderConsole(DETAIL_PATH, { transport });
    const value = await screen.findByText("0 / 128", {}, WAIT);
    const grid = value.closest(".meter-grid");
    if (grid === null) throw new Error("expected the meter grid");
    expect(measuredFills(grid)).toEqual(zeroFills);
  });
});
