// SPDX-License-Identifier: Apache-2.0
// A device removed by another administrator is reported by GetDevice as a
// REMOVED tombstone. The console reconciles the shared device inventory with
// that tombstone before offering placement targets, and a create request never
// targets a device that the cache reports removed.
import { create, isMessage } from "@bufbuild/protobuf";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  GetDeviceResponseSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  type CreateSandboxRequest,
  ListSandboxesResponseSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  ListSnapshotsResponseSchema,
  ListTemplatesResponseSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import type { InfiniteData } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import {
  createMockTransport,
  createMockTransportFactory,
  MOCK_IDS,
} from "./mock/mock-api.ts";
import {
  renderConsole,
  settle,
  TEST_SETUP_MS,
  DEFAULT_WAIT_MS,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const ORGANIZATION_ID = MOCK_IDS.acme;
const DEVICES_PATH = `/orgs/${ORGANIZATION_ID}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.studioMac}`;
const SANDBOXES_PATH = `/orgs/${ORGANIZATION_ID}/sandboxes`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test(
  "excludes a device that another administrator removed from new sandbox placements",
  async () => {
    const factory = createMockTransportFactory({
      devicePlacement: {
        [MOCK_IDS.studioMac]: { state: DeviceState.ONLINE },
      },
    });
    const base = factory(ADMIN);
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
          throw new ConnectError(
            "CreateSandbox is blocked in this test",
            Code.PermissionDenied,
          );
        }
        const response = await base.unary(method, ...rest);
        if (
          method.name === "ListSandboxes" &&
          isMessage(response.message, ListSandboxesResponseSchema)
        ) {
          response.message.sandboxes.splice(0);
          response.message.nextPageToken = "";
        }
        if (
          method.name === "ListSnapshots" &&
          isMessage(response.message, ListSnapshotsResponseSchema)
        ) {
          response.message.snapshots.splice(0);
          response.message.nextPageToken = "";
        }
        if (
          method.name === "ListTemplates" &&
          isMessage(response.message, ListTemplatesResponseSchema)
        ) {
          response.message.templates.splice(0);
          response.message.nextPageToken = "";
        }
        return response;
      },
    };
    renderConsole(DEVICES_PATH, {
      transport,
      queryClient: createQueryClient(),
      userId: ADMIN,
    });
    await screen.findByRole("link", { name: "studio-mac" }, WAIT);
    expect(screen.getByRole("link", { name: "build-box-1" })).toBeTruthy();

    // Another administrator removes studio-mac while the list stays fresh.
    await createClient(DeviceService, factory()).removeDevice({
      organizationId: ORGANIZATION_ID,
      deviceId: MOCK_IDS.studioMac,
    });

    fireEvent.click(screen.getByRole("link", { name: "studio-mac" }));
    await waitFor(
      () => expect(window.location.pathname).toBe(DETAIL_PATH),
      WAIT,
    );
    await screen.findByText("Removed", { exact: true }, WAIT);

    fireEvent.click(
      await screen.findByRole("link", { name: "Sandboxes" }, WAIT),
    );
    await waitFor(
      () => expect(window.location.pathname).toBe(SANDBOXES_PATH),
      WAIT,
    );
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
      );
    });
    const dialog = await screen.findByRole(
      "dialog",
      { name: "Create a sandbox" },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Device" }));
    });
    const options = await screen.findAllByRole("option", {}, WAIT);
    expect(options.map((option) => option.textContent)).toEqual([
      "Any device that fits",
      "build-box-1 (Online)",
    ]);
    expect(requests).toEqual([]);
  },
  DEFAULT_WAIT_MS + 4 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "sends no request when a cached removed tombstone lands in the same batch as Create",
  async () => {
    const mock = createMockTransport({ userId: ADMIN });
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
        }
        return mock.unary(method, ...rest);
      },
    };
    const current = await createClient(DeviceService, mock).getDevice({
      organizationId: ORGANIZATION_ID,
      deviceId: MOCK_IDS.buildBox,
    });
    const { queryClient } = renderConsole(SANDBOXES_PATH, {
      transport,
      queryClient: createQueryClient(),
      userId: ADMIN,
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
      );
    });
    await settle(60);
    const dialog = await screen.findByRole(
      "dialog",
      { name: "Create a sandbox" },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Device" }));
    });
    const option = await screen.findByRole(
      "option",
      { name: "build-box-1 (Online)" },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(option);
    });
    const createButton = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Create",
    });
    expect(createButton.disabled).toBe(false);

    await act(async () => {
      queryClient.setQueryData(
        createConnectQueryKey({
          schema: DeviceService.method.getDevice,
          input: {
            organizationId: ORGANIZATION_ID,
            deviceId: MOCK_IDS.buildBox,
          },
          transport,
          cardinality: "finite",
        }),
        create(GetDeviceResponseSchema, {
          device: current.device && {
            ...current.device,
            state: DeviceState.REMOVED,
          },
        }),
      );
      fireEvent.click(createButton);
    });
    await settle(60);
    expect(requests).toEqual([]);
  },
  DEFAULT_WAIT_MS + 3 * WAIT.timeout + TEST_SETUP_MS,
);

test(
  "excludes and blocks a selected device whose inventory row becomes REMOVED",
  async () => {
    const mock = createMockTransport({ userId: ADMIN });
    const requests: CreateSandboxRequest[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        if (method.name === "CreateSandbox") {
          requests.push(rest[3] as CreateSandboxRequest);
        }
        return mock.unary(method, ...rest);
      },
    };
    const { queryClient } = renderConsole(SANDBOXES_PATH, {
      transport,
      queryClient: createQueryClient(),
      userId: ADMIN,
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Create sandbox" }, WAIT),
      );
    });
    await settle(60);
    const dialog = await screen.findByRole(
      "dialog",
      { name: "Create a sandbox" },
      WAIT,
    );
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("combobox", { name: "Device" }));
    });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole(
          "option",
          { name: "build-box-1 (Online)" },
          WAIT,
        ),
      );
    });
    const createButton = within(dialog).getByRole<HTMLButtonElement>("button", {
      name: "Create",
    });
    expect(createButton.disabled).toBe(false);
    const inventoryKey = createConnectQueryKey({
      schema: DeviceService.method.listDevices,
      cardinality: "infinite",
    });

    await act(async () => {
      queryClient.setQueriesData<InfiniteData<ListDevicesResponse>>(
        { queryKey: inventoryKey },
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              devices: page.devices.map((device) =>
                device.deviceId === MOCK_IDS.buildBox
                  ? { ...device, state: DeviceState.REMOVED }
                  : device,
              ),
            })),
          },
      );
      fireEvent.click(createButton);
    });
    await settle(60);
    expect(requests).toEqual([]);
    const unavailable = /The selected device is unavailable/;
    await waitFor(
      () => expect(within(dialog).getByText(unavailable)).toBeTruthy(),
      WAIT,
    );
    expect(createButton.disabled).toBe(true);
    expect(screen.queryByRole("option", { name: /build-box-1/ })).toBeNull();
  },
  DEFAULT_WAIT_MS + 4 * WAIT.timeout + TEST_SETUP_MS,
);
