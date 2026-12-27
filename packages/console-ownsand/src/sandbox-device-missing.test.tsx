// SPDX-License-Identifier: Apache-2.0
import {
  DeviceService,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  type ListSandboxesRequest,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const MISSING =
  "build-box-1 is no longer in the device inventory. Select All devices to clear the filter.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** How the next device inventory read behaves. */
type Inventory = "listed" | "absent" | "pending" | "failed" | "partial";

/**
 * A control plane whose inventory reads follow `state.inventory`. `absent`
 * omits the selected device from a complete inventory, `partial` omits it from
 * a first page whose continuation fails, and `pending` and `failed` never
 * reach a successful reply.
 */
function inventoryTransport() {
  const mock = createMockTransport();
  const state: { inventory: Inventory } = { inventory: "listed" };
  const held: ((error: Error) => void)[] = [];
  const requests: ListSandboxesRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "ListSandboxes") {
        requests.push(args[3] as ListSandboxesRequest);
      }
      if (method.name !== "ListDevices" || state.inventory === "listed") {
        return mock.unary(method, ...args);
      }
      if (state.inventory === "pending") {
        throw await new Promise<Error>((reject) => held.push(reject));
      }
      if (state.inventory === "failed") {
        throw new ConnectError("Inventory timeout", Code.Unavailable);
      }
      const { pageToken } = args[3] as { pageToken: string };
      if (state.inventory === "partial" && pageToken !== "") {
        throw new ConnectError("Inventory timeout", Code.Unavailable);
      }
      const response = await mock.unary(method, ...args);
      const { devices } = response.message as ListDevicesResponse;
      return {
        ...response,
        message: {
          ...response.message,
          devices: devices.filter((d) => d.deviceId !== MOCK_IDS.buildBox),
          nextPageToken: state.inventory === "partial" ? "next-page" : "",
        },
      } as typeof response;
    },
  };
  return { transport, state, held, requests };
}

const inventoryKey = createConnectQueryKey({
  schema: DeviceService.method.listDevices,
  cardinality: "infinite",
});
const sandboxesKey = createConnectQueryKey({
  schema: SandboxService.method.listSandboxes,
  cardinality: "infinite",
});

function setup() {
  const fixture = inventoryTransport();
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
    transport: fixture.transport,
    queryClient,
  });
  const refreshInventory = () =>
    act(async () => {
      await queryClient.refetchQueries({ queryKey: inventoryKey });
    });
  const chooseDevice = async (name: string) => {
    fireEvent.click(
      await screen.findByRole("combobox", { name: "Device" }, WAIT),
    );
    fireEvent.click(await screen.findByRole("option", { name }, WAIT));
  };
  /** Selects build-box-1, then confirms its absence from a complete inventory. */
  const confirmAbsence = async () => {
    await screen.findAllByRole("cell", { name: "build-box-1" }, WAIT);
    await chooseDevice("build-box-1");
    expect(screen.queryByText(MISSING)).toBeNull();
    fixture.state.inventory = "absent";
    await refreshInventory();
    await screen.findByText(MISSING, {}, WAIT);
  };
  const expectFilterRequest = async () => {
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: sandboxesKey,
        type: "active",
      });
    });
    expect(fixture.requests.at(-1)?.deviceId).toBe(MOCK_IDS.buildBox);
  };
  return {
    ...fixture,
    queryClient,
    refreshInventory,
    chooseDevice,
    confirmAbsence,
    expectFilterRequest,
  };
}

test(
  "keeps the notice and the device filter while a later inventory read is pending or fails",
  async () => {
    const t = setup();
    await t.confirmAbsence();

    t.state.inventory = "pending";
    void t.queryClient.refetchQueries({ queryKey: inventoryKey });
    await settle();
    expect(t.held).toHaveLength(1);
    expect(screen.getByText(MISSING).getAttribute("role")).toBe("status");
    await t.expectFilterRequest();

    await act(async () => {
      t.held[0]!(new ConnectError("Inventory timeout", Code.Unavailable));
    });
    await screen.findByRole("button", { name: "Try again" }, WAIT);
    expect(screen.getByText(MISSING)).toBeTruthy();
    await t.expectFilterRequest();

    t.state.inventory = "failed";
    await t.refreshInventory();
    await screen.findByRole("button", { name: "Try again" }, WAIT);
    expect(screen.getByText(MISSING)).toBeTruthy();
    await t.expectFilterRequest();
  },
  8 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "keeps the notice while a later inventory read is partial",
  async () => {
    const t = setup();
    await t.confirmAbsence();

    t.state.inventory = "partial";
    await t.refreshInventory();
    await screen.findByText("Some devices are not shown yet.", {}, WAIT);
    expect(screen.getByText(MISSING)).toBeTruthy();
    await t.expectFilterRequest();
  },
  6 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "keeps the notice hidden until a complete inventory confirms absence",
  async () => {
    const t = setup();
    await screen.findAllByRole("cell", { name: "build-box-1" }, WAIT);
    await t.chooseDevice("build-box-1");

    for (const inventory of ["pending", "failed", "partial"] as const) {
      t.state.inventory = inventory;
      if (inventory === "pending") {
        void t.queryClient.refetchQueries({ queryKey: inventoryKey });
        await settle();
        expect(t.held).toHaveLength(1);
      } else {
        await t.refreshInventory();
      }
      expect(screen.queryByText(MISSING)).toBeNull();
    }
  },
  6 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "clears the notice when the inventory lists the device again",
  async () => {
    const t = setup();
    await t.confirmAbsence();

    t.state.inventory = "failed";
    await t.refreshInventory();
    await screen.findByRole("button", { name: "Try again" }, WAIT);
    expect(screen.getByText(MISSING)).toBeTruthy();

    t.state.inventory = "listed";
    await t.refreshInventory();
    await waitFor(() => expect(screen.queryByText(MISSING)).toBeNull(), WAIT);
    expect(screen.getByRole("combobox", { name: "Device" }).textContent).toBe(
      "build-box-1",
    );

    // A later failure cannot bring the notice back without a new confirmation.
    t.state.inventory = "failed";
    await t.refreshInventory();
    await screen.findByRole("button", { name: "Try again" }, WAIT);
    expect(screen.queryByText(MISSING)).toBeNull();
  },
  8 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "clears the notice when the user changes the device filter",
  async () => {
    const t = setup();
    await t.confirmAbsence();

    t.state.inventory = "failed";
    await t.refreshInventory();
    await screen.findByRole("button", { name: "Try again" }, WAIT);
    expect(screen.getByText(MISSING)).toBeTruthy();

    await t.chooseDevice("All devices");
    await waitFor(() => expect(screen.queryByText(MISSING)).toBeNull(), WAIT);
    await waitFor(
      () => expect(t.requests.at(-1)?.deviceId ?? "").toBe(""),
      WAIT,
    );

    // The next failed read cannot show the notice for the cleared filter.
    await t.refreshInventory();
    expect(screen.queryByText(MISSING)).toBeNull();
  },
  8 * WAIT.timeout + TEST_SETUP_MS,
);
