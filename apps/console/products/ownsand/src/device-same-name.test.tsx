// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { type Device, DeviceSchema } from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const HOST = "build-host";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** The mock API, except that every device has the same name. */
function sameNameTransport(): Transport {
  const mock = createMockTransport({ userId: ADMIN });
  const renamed = (device: Device | undefined) => {
    if (device === undefined) return device;
    const copy = clone(DeviceSchema, device);
    copy.name = HOST;
    return copy;
  };
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      const message = response.message as {
        device?: Device;
        devices?: Device[];
      };
      if (method.name === "GetDevice") {
        return {
          ...response,
          message: {
            ...message,
            device: renamed(message.device),
          } as unknown as typeof response.message,
        };
      }
      if (method.name === "ListDevices") {
        return {
          ...response,
          message: {
            ...message,
            devices: message.devices?.map(renamed),
          } as unknown as typeof response.message,
        };
      }
      return response;
    },
  };
}

describe("devices that share a name", () => {
  test("the list tells them apart by ID", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices`, {
      transport: sameNameTransport(),
      userId: ADMIN,
    });

    const table = await screen.findByRole("table", {}, WAIT);
    const links = within(table).getAllByRole("link");
    const names = links.map((link) => link.textContent);
    expect(names).toHaveLength(2);
    expect(new Set(names).size).toBe(2);
    for (const name of names) {
      expect(name).toMatch(
        new RegExp(`^${HOST} \\([0-9a-f]{8}-[0-9a-f-]{27}\\)$`),
      );
    }
  });

  test("the detail page and the removal confirmation show the ID", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`, {
      transport: sameNameTransport(),
      userId: ADMIN,
    });

    expect((await screen.findByText(MOCK_IDS.buildBox, {}, WAIT)).tagName).toBe(
      "CODE",
    );
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Remove device" }, WAIT),
      );
    });
    expect(
      await screen.findByRole(
        "alertdialog",
        { name: `Remove ${HOST} (${MOCK_IDS.buildBox})?` },
        WAIT,
      ),
    ).toBeTruthy();
  });
});
