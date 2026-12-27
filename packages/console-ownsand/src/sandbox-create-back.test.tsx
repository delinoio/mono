// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const DEVICES = `/orgs/${MOCK_IDS.acme}/devices`;
const SANDBOXES = `/orgs/${MOCK_IDS.acme}/sandboxes`;

/** jsdom fires no popstate for pushState, so the test dispatches it. */
function goBackTo(path: string) {
  window.history.pushState(null, "", path);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

async function submitHeldCreate(destination: string) {
  const { transport, calls } = holdingTransport(["CreateSandbox"]);
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  const invalidate = rs.spyOn(queryClient, "invalidateQueries");
  // The user reaches the Sandboxes page from `destination`, so Back returns
  // there.
  renderConsole(destination, { transport, queryClient });
  await screen.findByRole("heading", { name: "Devices" });
  await act(async () => {
    window.history.pushState(null, "", SANDBOXES);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  await settle(60);
  const dialog = await screen.findByRole("dialog", {
    name: "Create a sandbox",
  });
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
  });
  expect(calls.CreateSandbox).toHaveLength(1);
  return { calls, invalidate };
}

function invalidatedServices(invalidate: ReturnType<typeof rs.spyOn>) {
  const keys = invalidate.mock.calls.map((call) =>
    JSON.stringify((call[0] as { queryKey?: unknown } | undefined)?.queryKey),
  );
  const has = (schema: typeof DeviceService | typeof SandboxService) =>
    keys.includes(
      JSON.stringify(createConnectQueryKey({ schema, cardinality: undefined })),
    );
  return { devices: has(DeviceService), sandboxes: has(SandboxService) };
}

describe("create sandbox reply after Back", () => {
  test("keeps the page Back returned to when the reply arrives in the same batch", async () => {
    const { calls, invalidate } = await submitHeldCreate(DEVICES);

    // Back and the reply land before React commits the route change.
    let entries = 0;
    await act(async () => {
      goBackTo(DEVICES);
      entries = window.history.length;
      calls.CreateSandbox![0]!.settle();
      await new Promise((resolve) => setTimeout(resolve, 60));
    });
    await settle(60);

    expect(window.location.pathname).toBe(DEVICES);
    expect(window.history.length).toBe(entries);
    expect(
      await screen.findByRole("heading", { name: "Devices" }),
    ).toBeTruthy();
    // The created sandbox still reaches the cache.
    expect(invalidatedServices(invalidate)).toEqual({
      devices: true,
      sandboxes: true,
    });
  });

  test("closes the dialog and opens the sandbox when the reply arrives on the same visit", async () => {
    const { calls, invalidate } = await submitHeldCreate(DEVICES);

    await act(async () => {
      calls.CreateSandbox![0]!.settle();
      await new Promise((resolve) => setTimeout(resolve, 60));
    });
    await settle(60);

    expect(window.location.pathname).toMatch(/\/sandboxes\/[0-9a-f-]{36}$/);
    expect(
      screen.queryByRole("dialog", { name: "Create a sandbox" }),
    ).toBeNull();
    expect(invalidatedServices(invalidate)).toEqual({
      devices: true,
      sandboxes: true,
    });
  });
});
