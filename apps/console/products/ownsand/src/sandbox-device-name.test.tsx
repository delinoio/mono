// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { focusManager, QueryClient } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import {
  DeviceService,
  type GetDeviceResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import { createQueryClient } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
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
  focusManager.setFocused(undefined);
  rs.useRealTimers();
});

/**
 * Moves the focus away from the window and back, as a user does when they
 * switch to another tab and return. React Query refetches a stale entry
 * that has an observer when the focus returns.
 */
async function refocusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
  await settle(60);
}

/**
 * A control plane whose GetDevice names the device `state.name`, or returns
 * `not_found` while `state.missing` is set. GetSandbox stays healthy.
 */
function transportWithNamedDevice(state: { name: string; missing: boolean }) {
  const mock = createMockTransport();
  const calls = { GetDevice: 0, GetSandbox: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "GetSandbox") calls.GetSandbox += 1;
      if (method.name !== "GetDevice") return mock.unary(method, ...rest);
      calls.GetDevice += 1;
      if (state.missing) {
        throw new ConnectError("device not found", Code.NotFound);
      }
      const response = await mock.unary(method, ...rest);
      const { device } = response.message as GetDeviceResponse;
      return {
        ...response,
        message: {
          ...response.message,
          device: { ...device, name: state.name },
        },
      } as typeof response;
    },
  };
  return { transport, calls };
}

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
    "drops the cached host name when the device lookup returns not_found",
    async () => {
      const startMs = Date.UTC(2027, 0, 1);
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(startMs);
      const state = { name: "Test host", missing: false };
      const { transport, calls } = transportWithNamedDevice(state);
      renderConsole(SANDBOX, { transport, queryClient: createQueryClient() });

      const placement = await screen.findByRole(
        "region",
        { name: "Placement & source" },
        WAIT,
      );
      const hostLink = await within(placement).findByRole(
        "link",
        { name: "Test host" },
        WAIT,
      );
      expect(hostLink.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );

      // Return to the tab after the 10 s stale time with the sandbox healthy
      // and the device lookup now reporting not_found.
      rs.setSystemTime(startMs + 11_000);
      state.missing = true;
      await refocusWindow();

      await waitFor(() => expect(calls.GetDevice).toBe(2), WAIT);
      const fallback = await within(placement).findByRole(
        "link",
        { name: MOCK_IDS.buildBox },
        WAIT,
      );
      expect(fallback.textContent).toBe(MOCK_IDS.buildBox);
      expect(fallback.getAttribute("href")).toContain(
        `/devices/${MOCK_IDS.buildBox}`,
      );
      expect(
        within(placement).queryByRole("link", { name: "Test host" }),
      ).toBeNull();
      expect(calls.GetSandbox).toBeGreaterThan(1);

      // A later successful refresh replaces the fallback with the new name.
      state.missing = false;
      state.name = "Recovered host";
      rs.setSystemTime(startMs + 22_000);
      await refocusWindow();

      await waitFor(() => expect(calls.GetDevice).toBe(3), WAIT);
      expect(
        await within(placement).findByRole(
          "link",
          { name: "Recovered host" },
          WAIT,
        ),
      ).toBeTruthy();
      expect(
        within(placement).queryByRole("link", { name: MOCK_IDS.buildBox }),
      ).toBeNull();
    },
    TEST_SETUP_MS + 5 * WAIT.timeout,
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
