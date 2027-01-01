// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import type { ListSandboxesResponse } from "@delino/ownsand-protos/v1/sandbox_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  onFixtureTeardown,
  renderConsole,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SECOND_DEVICE_ID = "0193a000-0000-7000-8000-0000000000d3";
const SECOND_PAGE_TOKEN = "devices-page-2";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane that lists two sandboxes and returns one online device on
 * the first device page, whose continuation waits while `holding`, fails while
 * `fail`, and lists a second online device while `succeed`.
 */
function pagedDeviceTransport() {
  const mock = createMockTransport();
  const state = {
    tokens: [] as string[],
    phase: "holding" as "holding" | "fail" | "succeed",
    release: undefined as (() => void) | undefined,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListSandboxes") {
        const response = await mock.unary(method, ...rest);
        const { sandboxes } = response.message as ListSandboxesResponse;
        return {
          ...response,
          message: {
            ...response.message,
            sandboxes: sandboxes.slice(0, 2),
            nextPageToken: "",
          } as typeof response.message,
        } as typeof response;
      }
      if (method.name !== "ListDevices") return mock.unary(method, ...rest);
      const input = rest[3] as { pageToken: string };
      state.tokens.push(input.pageToken);
      if (input.pageToken === "") {
        const response = await mock.unary(method, ...rest);
        const { devices } = response.message as ListDevicesResponse;
        const online = devices.filter((d) => d.state === DeviceState.ONLINE);
        const first = online[0];
        if (first === undefined) {
          throw new Error("the seeded online device is missing");
        }
        return {
          ...response,
          message: {
            ...response.message,
            devices: [first],
            nextPageToken: SECOND_PAGE_TOKEN,
          } as typeof response.message,
        } as typeof response;
      }
      if (state.phase === "holding") {
        // Workaround: the console tsconfig lib lacks Promise.withResolvers.
        // Remove this wrapper when the lib target includes ES2024.
        await new Promise<void>((resolve) => {
          state.release = resolve;
        });
        state.release = undefined;
      }
      if (state.phase === "fail") {
        throw new ConnectError("the device page failed", Code.Unavailable);
      }
      // Read the seeded devices so the continuation clones a recorded device.
      const response = await mock.unary(
        method,
        rest[0],
        rest[1],
        rest[2],
        { ...input, pageToken: "" } as never,
        rest[4],
      );
      const { devices } = response.message as ListDevicesResponse;
      const seeded = devices.find((d) => d.state === DeviceState.ONLINE);
      if (seeded === undefined) {
        throw new Error("the seeded online device is missing");
      }
      const second = clone(DeviceSchema, seeded);
      second.deviceId = SECOND_DEVICE_ID;
      second.name = "studio-linux";
      return {
        ...response,
        message: {
          ...response.message,
          devices: [second],
          nextPageToken: "",
        } as typeof response.message,
      } as typeof response;
    },
  };
  const release = () => {
    state.release?.();
  };
  onFixtureTeardown(() => {
    state.phase = "fail";
    release();
  });
  return { transport, state, release };
}

test(
  "uses singular English wording for one online device and plural for two",
  async () => {
    const { transport, state, release } = pagedDeviceTransport();
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });

    await waitFor(
      () => expect(state.tokens).toEqual(["", SECOND_PAGE_TOKEN]),
      WAIT,
    );
    await waitFor(
      () => expect(document.querySelectorAll("table tbody tr")).toHaveLength(2),
      WAIT,
    );
    expect(await screen.findByText("1 device online", {}, WAIT)).toBeTruthy();
    expect(screen.queryByText("2 devices online")).toBeNull();

    await act(async () => {
      state.phase = "fail";
      release();
    });
    await screen.findByText("Some devices are not shown yet.", {}, WAIT);
    expect(screen.getByText("1 device online")).toBeTruthy();

    state.phase = "succeed";
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    await screen.findByText("2 devices online", {}, WAIT);
    expect(screen.queryByText("1 device online")).toBeNull();
  },
  2 * WAIT.timeout + TEST_SETUP_MS,
);
