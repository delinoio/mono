// SPDX-License-Identifier: Apache-2.0
// Reconciling a removed-device tombstone into the cached device inventory must
// keep a failed continuation read intact: its error, update time, incomplete
// notice and rejected continuation token must survive until a successful read.
import { isMessage } from "@bufbuild/protobuf";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  ListDevicesResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { deviceListOptions } from "./devices.ts";
import { createMockTransportFactory, MOCK_IDS } from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  renderConsole,
  settle,
  TEST_SETUP_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const ORGANIZATION_ID = MOCK_IDS.acme;
const DEVICES_PATH = `/orgs/${ORGANIZATION_ID}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.studioMac}`;
const SANDBOXES_PATH = `/orgs/${ORGANIZATION_ID}/sandboxes`;
const REJECTED_TOKEN = "rejected-token";
const NOT_SHOWN = "Some devices are not shown yet.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane whose first device page names the token that its
 * continuation rejects with `invalid_argument`. While `failFirstPage` is set,
 * a first-page read fails with `internal`; after `recover`, the first page is
 * complete and omits the removed device.
 */
function inventoryTransport(includeTarget: boolean) {
  const factory = createMockTransportFactory({
    devicePlacement: {
      [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
    },
  });
  const base = factory(ADMIN);
  const state = {
    tokens: [] as string[],
    failFirstPage: false,
    recovered: false,
  };
  const transport: Transport = {
    ...base,
    async unary(method, ...rest) {
      if (method.name !== "ListDevices") return base.unary(method, ...rest);
      const input = rest[3] as { pageToken: string };
      state.tokens.push(input.pageToken);
      if (input.pageToken === REJECTED_TOKEN) {
        throw new ConnectError("invalid page token", Code.InvalidArgument);
      }
      if (state.failFirstPage) {
        throw new ConnectError("the page failed", Code.Internal);
      }
      const response = await base.unary(method, ...rest);
      if (isMessage(response.message, ListDevicesResponseSchema)) {
        const devices = state.recovered
          ? response.message.devices
          : response.message.devices.filter(
              (device) =>
                includeTarget || device.deviceId !== MOCK_IDS.studioMac,
            );
        response.message.devices.splice(
          0,
          response.message.devices.length,
          ...devices,
        );
        response.message.nextPageToken = state.recovered ? "" : REJECTED_TOKEN;
      }
      return response;
    },
  };
  const removeTarget = () =>
    createClient(DeviceService, factory())
      .removeDevice({
        organizationId: ORGANIZATION_ID,
        deviceId: MOCK_IDS.studioMac,
      })
      .then(() => undefined);
  return { factory, transport, state, removeTarget };
}

async function removeTargetAndOpenDetail(removeTarget: () => Promise<void>) {
  // Another administrator removes studio-mac while the list cache stays.
  await removeTarget();
  await act(async () => {
    window.history.pushState(null, "", DETAIL_PATH);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await waitFor(() => expect(window.location.pathname).toBe(DETAIL_PATH), WAIT);
  await screen.findByText("Removed", { exact: true }, WAIT);
}

async function openSandboxes() {
  fireEvent.click(await screen.findByRole("link", { name: "Sandboxes" }, WAIT));
  await waitFor(
    () => expect(window.location.pathname).toBe(SANDBOXES_PATH),
    WAIT,
  );
}

for (const { name, includeTarget } of [
  { name: "listed", includeTarget: true },
  { name: "already absent", includeTarget: false },
]) {
  test(
    `keeps the rejected device-list continuation when the removed device is ${name}`,
    async () => {
      const { transport, state, removeTarget } =
        inventoryTransport(includeTarget);
      const { queryClient } = renderConsole(DEVICES_PATH, {
        transport,
        queryClient: createQueryClient(),
        userId: ADMIN,
      });
      await screen.findByText(NOT_SHOWN, {}, WAIT);
      expect(state.tokens).toEqual(["", REJECTED_TOKEN]);
      const key = deviceListOptions(transport, ORGANIZATION_ID).queryKey;
      const before = queryClient
        .getQueryCache()
        .find({ queryKey: key, exact: true })?.state;
      expect(before?.error).toBeTruthy();

      await removeTargetAndOpenDetail(removeTarget);
      await settle(30);
      const after = queryClient
        .getQueryCache()
        .find({ queryKey: key, exact: true })?.state;
      expect(after?.error).toBe(before?.error);
      expect(after?.dataUpdatedAt).toBe(before?.dataUpdatedAt);

      await openSandboxes();
      await screen.findByText(NOT_SHOWN, {}, WAIT);
      expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
      await settle(100);
      expect(state.tokens).toEqual(["", REJECTED_TOKEN]);

      state.recovered = true;
      state.tokens.length = 0;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(
        () => expect(screen.queryByText(NOT_SHOWN)).toBeNull(),
        WAIT,
      );
      expect(state.tokens).toEqual([""]);
    },
    DEFAULT_WAIT_MS + 5 * WAIT.timeout + TEST_SETUP_MS,
  );
}

test(
  "keeps a rejected continuation token after a failed restart through removal reconciliation",
  async () => {
    const { transport, state, removeTarget } = inventoryTransport(true);
    renderConsole(DEVICES_PATH, {
      transport,
      queryClient: createQueryClient(),
      userId: ADMIN,
    });
    await screen.findByText(NOT_SHOWN, {}, WAIT);
    expect(state.tokens).toEqual(["", REJECTED_TOKEN]);

    // A failed restart leaves the rejection recorded only for the cached data.
    state.tokens.length = 0;
    state.failFirstPage = true;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    });
    await screen.findByText(/The last refresh failed/, {}, WAIT);
    await settle(60);
    expect(state.tokens).toEqual([""]);
    expect(screen.getByText(NOT_SHOWN)).toBeTruthy();

    await removeTargetAndOpenDetail(removeTarget);
    state.tokens.length = 0;
    await openSandboxes();
    await screen.findByText(NOT_SHOWN, {}, WAIT);
    await screen.findByText(/The last refresh failed/, {}, WAIT);
    await settle(100);
    // A remount may refresh the first page, but must not resend the rejected token.
    expect(state.tokens).toEqual([""]);

    state.tokens.length = 0;
    state.failFirstPage = false;
    state.recovered = true;
    await act(async () => {
      fireEvent.click(
        screen.getAllByRole("button", { name: "Try again" }).at(-1)!,
      );
    });
    await waitFor(() => expect(screen.queryByText(NOT_SHOWN)).toBeNull(), WAIT);
    expect(state.tokens).toEqual([""]);
  },
  DEFAULT_WAIT_MS + 6 * WAIT.timeout + TEST_SETUP_MS,
);
