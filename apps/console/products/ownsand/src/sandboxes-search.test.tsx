// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import { type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  DeviceSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SECOND_DEVICE_ID = "0193a000-0000-7000-8000-0000000000d3";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

function transportWithSameNamedDevices(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListDevices") return response;

      const { devices } = response.message as ListDevicesResponse;
      const buildBox = devices.find(
        (device) => device.deviceId === MOCK_IDS.buildBox,
      );
      if (!buildBox) return response;

      const sameNamedDevice = clone(DeviceSchema, buildBox);
      sameNamedDevice.deviceId = SECOND_DEVICE_ID;
      return {
        ...response,
        message: {
          ...response.message,
          devices: [...devices, sameNamedDevice],
        },
      } as typeof response;
    },
  };
}

describe("sandbox search", () => {
  test("matches a device ID when two devices have the same name", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithSameNamedDevices(),
    });

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    await act(async () => {
      fireEvent.input(search, { target: { value: MOCK_IDS.buildBox } });
    });

    await waitFor(
      () => expect(document.querySelectorAll("tbody tr")).toHaveLength(2),
      WAIT,
    );
    expect(screen.queryByText("No sandboxes match")).toBeNull();
  });
});
