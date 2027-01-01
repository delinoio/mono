// SPDX-License-Identifier: Apache-2.0
// The host capacity labels use singular CPU wording for a host with one
// logical CPU and plural wording for two, both in the vCPU meter and in the
// device detail list.
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { type Device, DeviceSchema } from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { cleanup, screen } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const DETAIL_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Serves the build-box device with `logicalCpuCount` logical CPUs. */
function capacityTransport(logicalCpuCount: number): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "GetDevice") return response;
      const message = response.message as { device?: Device };
      if (message.device === undefined) return response;
      const device = clone(DeviceSchema, message.device);
      if (device.capabilities !== undefined) {
        device.capabilities.logicalCpuCount = logicalCpuCount;
      }
      return {
        ...response,
        message: {
          ...message,
          device,
        } as unknown as typeof response.message,
      };
    },
  };
}

test(
  "uses singular CPU wording for one logical CPU in both capacity labels",
  async () => {
    renderConsole(DETAIL_PATH, { transport: capacityTransport(1) });
    expect(
      await screen.findByText("Host capacity: 1 CPU", {}, WAIT),
    ).toBeTruthy();
    expect(screen.queryByText("Host capacity: 1 CPUs")).toBeNull();
    const capacity = (await screen.findByText("Host capacity", {}, WAIT))
      .nextElementSibling;
    expect(capacity?.textContent).toMatch(/^1 CPU · /);
  },
  WAIT.timeout + TEST_SETUP_MS,
);

test(
  "uses plural CPU wording for two logical CPUs in both capacity labels",
  async () => {
    renderConsole(DETAIL_PATH, { transport: capacityTransport(2) });
    expect(
      await screen.findByText("Host capacity: 2 CPUs", {}, WAIT),
    ).toBeTruthy();
    expect(screen.queryByText("Host capacity: 2 CPU")).toBeNull();
    const capacity = (await screen.findByText("Host capacity", {}, WAIT))
      .nextElementSibling;
    expect(capacity?.textContent).toMatch(/^2 CPUs · /);
  },
  WAIT.timeout + TEST_SETUP_MS,
);
