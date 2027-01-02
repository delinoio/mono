// SPDX-License-Identifier: Apache-2.0
// Removing a device leaves a scrubbed GetDevice tombstone while an active
// ListDevices row disappears. Returning to the removed device shows one
// localized placeholder for each absent metadata group, without dangling
// separators or repeated unknown labels.
import { clone, create, isMessage } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentUpdateState,
  Arch,
  DeviceState,
  HostOs,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceSchema,
  GetDeviceResponseSchema,
  ListDevicesResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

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

function headerMetaValues(): (string | null)[] {
  const header = screen
    .getByRole("heading", { name: "Device" })
    .closest("header");
  if (header === null) throw new Error("expected the device page header");
  const meta = header.querySelector(".header-meta-row");
  if (meta === null) throw new Error("expected the device header metadata row");
  return Array.from(meta.children, (child) => child.textContent);
}

function detailValue(term: string): string | null | undefined {
  return screen.getByText(term, { selector: "dt", exact: true })
    .nextElementSibling?.textContent;
}

test(
  "shows single placeholders without dangling separators after device removal",
  async () => {
    const mock = createMockTransport({ userId: ADMIN });
    let removed = false;
    let listDevicesAfterRemoval = 0;
    let getDeviceAfterRemoval = 0;
    let tombstone: Device | undefined;
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (method.name === "RemoveDevice") {
          removed = true;
        }
        if (
          method.name === "ListDevices" &&
          isMessage(response.message, ListDevicesResponseSchema)
        ) {
          if (removed) {
            listDevicesAfterRemoval++;
            response.message.devices.splice(0);
            response.message.nextPageToken = "";
          } else {
            const active = response.message.devices.filter(
              (device) => device.deviceId === MOCK_IDS.buildBox,
            );
            response.message.devices.splice(
              0,
              response.message.devices.length,
              ...active,
            );
            response.message.nextPageToken = "";
          }
        }
        if (
          method.name === "GetDevice" &&
          isMessage(response.message, GetDeviceResponseSchema)
        ) {
          if (removed) {
            getDeviceAfterRemoval++;
            if (response.message.device !== undefined) {
              tombstone = clone(DeviceSchema, response.message.device);
            }
          }
        }
        return response;
      },
    };
    renderConsole(DEVICES_PATH, { transport, userId: ADMIN });

    // The active device lists its platform and agent metadata.
    const activeLink = await screen.findByRole(
      "link",
      { name: "build-box-1" },
      WAIT,
    );
    const activeRow = activeLink.closest("tr");
    if (activeRow === null) throw new Error("expected a device row");
    expect(within(activeRow).getByText("Linux x86-64")).toBeTruthy();
    expect(within(activeRow).getByText("1.4.2 · Up to date")).toBeTruthy();

    fireEvent.click(activeLink);
    await waitFor(
      () => expect(window.location.pathname).toBe(DETAIL_PATH),
      WAIT,
    );
    await screen.findByRole("heading", { name: "build-box-1" }, WAIT);
    expect(detailValue("Platform")).toBe("Linux x86-64");
    expect(detailValue("Agent")).toBe("1.4.2 · Up to date");

    // Removing the device refreshes ListDevices to no rows and GetDevice to
    // the documented scrubbed tombstone.
    fireEvent.click(await screen.findByRole("button", REMOVE, WAIT));
    const dialog = await screen.findByRole("alertdialog", {}, WAIT);
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", REMOVE));
    });
    await waitFor(
      () => expect(window.location.pathname).toBe(DEVICES_PATH),
      WAIT,
    );
    await screen.findByText("No devices yet", {}, WAIT);
    await waitFor(
      () => expect(listDevicesAfterRemoval).toBeGreaterThan(0),
      WAIT,
    );

    // Browser Back shows the removed device tombstone.
    await act(async () => {
      window.history.back();
    });
    await settle(20);
    await waitFor(
      () => expect(window.location.pathname).toBe(DETAIL_PATH),
      WAIT,
    );
    await screen.findByText("Removed", { exact: true }, WAIT);
    await waitFor(() => expect(getDeviceAfterRemoval).toBeGreaterThan(0), WAIT);
    expect(tombstone?.state).toBe(DeviceState.REMOVED);
    expect(tombstone?.name).toBe("");
    expect(tombstone?.hostOs).toBe(HostOs.UNSPECIFIED);
    expect(tombstone?.arch).toBe(Arch.UNSPECIFIED);
    expect(tombstone?.agentVersion).toBe("");
    expect(tombstone?.updateState).toBe(AgentUpdateState.UNSPECIFIED);

    expect(headerMetaValues()).toEqual([
      "Removed",
      "Unknown",
      "·",
      "Unknown",
      "·",
      "Last seen: —",
    ]);
    expect(detailValue("Platform")).toBe("Unknown");
    expect(detailValue("Agent")).toBe("Unknown");
    expect(document.body.textContent).not.toContain("Unknown Unknown");
    expect(document.body.textContent).not.toContain("· ·");
    expect(document.body.textContent).not.toContain("· Unknown");
  },
  5 * WAIT.timeout,
);

test(
  "suppresses a missing platform or agent separator in device rows",
  async () => {
    const mock = createMockTransport({ userId: ADMIN });
    const scrub = (device: Device, fields: Partial<Device>) => {
      const copy = clone(DeviceSchema, device);
      Object.assign(copy, fields);
      return copy;
    };
    const transport: Transport = {
      ...mock,
      async unary(method, ...rest) {
        const response = await mock.unary(method, ...rest);
        if (
          method.name !== "ListDevices" ||
          !isMessage(response.message, ListDevicesResponseSchema)
        ) {
          return response;
        }
        response.message.devices.splice(
          0,
          response.message.devices.length,
          ...response.message.devices.map((device) => {
            if (device.deviceId === MOCK_IDS.buildBox) {
              return create(DeviceSchema, {
                deviceId: device.deviceId,
                organizationId: device.organizationId,
                createTime: device.createTime,
                state: DeviceState.REMOVED,
                hostOs: HostOs.UNSPECIFIED,
                arch: Arch.UNSPECIFIED,
                agentVersion: "",
                updateState: AgentUpdateState.UNSPECIFIED,
                limits: { vcpuOvercommitPercent: 100 },
                limitsRevision: 0n,
                allocation: { vcpuTotalCount: 0n },
              });
            }
            if (device.deviceId === MOCK_IDS.studioMac) {
              return scrub(device, {
                hostOs: HostOs.MACOS,
                arch: Arch.UNSPECIFIED,
                agentVersion: "",
                updateState: AgentUpdateState.UP_TO_DATE,
              });
            }
            return device;
          }),
        );
        response.message.nextPageToken = "";
        return response;
      },
    };
    renderConsole(DEVICES_PATH, { transport, userId: ADMIN });

    const removedRow = (
      await screen.findByRole("link", { name: MOCK_IDS.buildBox }, WAIT)
    ).closest("tr");
    const partialRow = screen
      .getByRole("link", { name: "studio-mac" })
      .closest("tr");
    if (removedRow === null || partialRow === null) {
      throw new Error("expected device rows");
    }
    expect(
      removedRow.querySelector('[data-label="Platform"]')?.textContent,
    ).toBe("Unknown");
    expect(removedRow.querySelector('[data-label="Agent"]')?.textContent).toBe(
      "Unknown",
    );
    expect(
      partialRow.querySelector('[data-label="Platform"]')?.textContent,
    ).toBe("macOS");
    expect(partialRow.querySelector('[data-label="Agent"]')?.textContent).toBe(
      "Up to date",
    );
  },
  5 * WAIT.timeout,
);
