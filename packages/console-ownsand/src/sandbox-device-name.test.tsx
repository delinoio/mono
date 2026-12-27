// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import {
  DeviceService,
  type GetDeviceResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
/** Budget for each wait of the fallback case; finite and explicit. */
const LOOKUP_WAIT = { timeout: 5_000 };
const SANDBOX = `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane whose first ListDevices page never contains any device and
 * only offers a continuation token, so a name read from that page cannot
 * resolve.
 */
function transportWithoutListedDevices(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListDevices") {
        const response = await mock.unary(method, ...rest);
        return {
          ...response,
          message: {
            ...response.message,
            devices: [],
            nextPageToken: "next-page",
          },
        } as typeof response;
      }
      return mock.unary(method, ...rest);
    },
  };
}

/**
 * A control plane whose GetDevice response succeeds with a blank device name,
 * as the server reports a removed device. The first ListDevices page offers no
 * device, so the name comes from GetDevice alone.
 */
function transportWithBlankDeviceName(): Transport {
  const listless = transportWithoutListedDevices();
  return {
    ...listless,
    async unary(method, ...rest) {
      const response = await listless.unary(method, ...rest);
      if (method.name !== "GetDevice") return response;
      // The mock answers GetDevice with a GetDeviceResponse; blank its name.
      const { device } = response.message as GetDeviceResponse;
      return {
        ...response,
        message: { ...response.message, device: { ...device, name: "" } },
      } as typeof response;
    },
  };
}

describe("sandbox detail device name", () => {
  test(
    "shows the device name when the device is not on the first list page",
    async () => {
      renderConsole(SANDBOX, { transport: transportWithoutListedDevices() });
      const link = await screen.findByRole(
        "link",
        { name: "build-box-1" },
        WAIT,
      );
      expect(link.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );
    },
    // Setup allowance plus the longest wait: the runner must outlast the
    // Testing Library lookup so a missing link reports the lookup failure.
    TEST_SETUP_MS + WAIT.timeout,
  );

  test(
    "keeps the device id as the link label when the name is unavailable",
    async () => {
      // Hold GetDevice so the link is first observed in the loading state,
      // then fail it and check the link again once the lookup has finished.
      const held = holdingTransport(
        ["GetDevice"],
        () => true,
        transportWithoutListedDevices(),
      );
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      renderConsole(SANDBOX, { transport: held.transport, queryClient });
      await waitFor(
        () => expect(held.calls.GetDevice?.length).toBe(1),
        LOOKUP_WAIT,
      );
      // The loading render already labels the link with the device id.
      await screen.findByRole("link", { name: MOCK_IDS.buildBox }, LOOKUP_WAIT);

      await act(async () => {
        held.calls.GetDevice?.[0]?.settle(
          new ConnectError("device unavailable", Code.Unavailable),
        );
      });
      // The page also registers a disabled GetDevice query with an empty
      // device id, so select the lookup of the sandbox's device by its input.
      const lookup = queryClient.getQueryCache().find({
        queryKey: createConnectQueryKey({
          schema: DeviceService.method.getDevice,
          cardinality: "finite",
          input: { organizationId: MOCK_IDS.acme, deviceId: MOCK_IDS.buildBox },
        }),
        exact: false,
      });
      expect(lookup).toBeDefined();
      await waitFor(
        () => expect(lookup?.state.status).toBe("error"),
        LOOKUP_WAIT,
      );

      // Query the live DOM after the terminal state: the link must keep the
      // device id as its label and still point at the device.
      const link = await screen.findByRole(
        "link",
        { name: MOCK_IDS.buildBox },
        LOOKUP_WAIT,
      );
      expect(link.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );
      expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
      expect(held.calls.GetDevice).toHaveLength(1);
    },
    // Setup allowance plus the three sequential waits (call, link, error)
    // and the final link lookup.
    TEST_SETUP_MS + 4 * LOOKUP_WAIT.timeout,
  );

  test(
    "labels the device link with the device id when the response name is blank",
    async () => {
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      renderConsole(SANDBOX, {
        transport: transportWithBlankDeviceName(),
        queryClient,
      });
      // Wait for the successful GetDevice lookup of the sandbox's device.
      const lookup = () =>
        queryClient.getQueryCache().find({
          queryKey: createConnectQueryKey({
            schema: DeviceService.method.getDevice,
            cardinality: "finite",
            input: {
              organizationId: MOCK_IDS.acme,
              deviceId: MOCK_IDS.buildBox,
            },
          }),
          exact: false,
        });
      await waitFor(
        () => expect(lookup()?.state.status).toBe("success"),
        LOOKUP_WAIT,
      );
      expect(
        (lookup()?.state.data as { device?: { name: string } }).device?.name,
      ).toBe("");

      // Query the live DOM after the successful response: the blank name must
      // not leave an empty link, and the link must still open the device.
      const link = await screen.findByRole(
        "link",
        { name: MOCK_IDS.buildBox },
        LOOKUP_WAIT,
      );
      expect(link.textContent).toBe(MOCK_IDS.buildBox);
      expect(link.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );
    },
    // Setup allowance plus the lookup wait and the final link lookup.
    TEST_SETUP_MS + 2 * LOOKUP_WAIT.timeout,
  );
});
