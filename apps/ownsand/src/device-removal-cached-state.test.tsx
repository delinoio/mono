// SPDX-License-Identifier: Apache-2.0
// The removal confirmation can be clicked after the query cache reports the
// device as removed and before React renders that change. The handler must
// read the current cache when it submits, not the eligibility of the last
// render.
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  GetDeviceResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.buildBox}`;
const REMOVE = { name: "Remove device" };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function openConfirmation() {
  const mock = createMockTransport({ userId: ADMIN });
  const { transport, seen } = holdingTransport([], () => false, mock);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  renderConsole(DETAIL_PATH, { transport, queryClient, userId: ADMIN });
  fireEvent.click(await screen.findByRole("button", REMOVE, WAIT));
  const dialog = await screen.findByRole("alertdialog", {}, WAIT);
  const confirm = within(dialog).getByRole("button", REMOVE);
  const key = createConnectQueryKey({
    schema: DeviceService.method.getDevice,
    input: { organizationId: MOCK_IDS.acme, deviceId: MOCK_IDS.buildBox },
    transport,
    cardinality: "finite",
  });
  return { queryClient, seen, confirm, key };
}

test(
  "sends no request when the cache reports the device removed before React renders it",
  async () => {
    const { queryClient, seen, confirm, key } = await openConfirmation();
    const cached = queryClient.getQueryData(key) as
      { device?: { state: DeviceState } } | undefined;
    expect(cached?.device?.state).not.toBe(DeviceState.REMOVED);

    await act(async () => {
      queryClient.setQueryData(
        key,
        create(GetDeviceResponseSchema, {
          device: { ...cached!.device, state: DeviceState.REMOVED },
        }),
      );
      // React still shows the old confirmation when this click arrives.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });
    await settle(60);

    expect(seen.RemoveDevice ?? 0).toBe(0);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(window.location.pathname).toBe(DETAIL_PATH);
  },
  5 * WAIT.timeout,
);

test(
  "sends one request and opens the Devices page for an eligible device",
  async () => {
    const { seen, confirm } = await openConfirmation();

    await act(async () => {
      fireEvent.click(confirm);
    });
    await waitFor(() => expect(seen.RemoveDevice).toBe(1), WAIT);
    await waitFor(
      () => expect(window.location.pathname).toBe(DEVICES_PATH),
      WAIT,
    );
  },
  5 * WAIT.timeout,
);
