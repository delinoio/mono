// SPDX-License-Identifier: Apache-2.0
import { clone } from "@bufbuild/protobuf";
import { type Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import {
  DeviceSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  SandboxSchema,
  type ListSandboxesResponse,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { renderConsole } from "./test-support.tsx";
import { shortIdText } from "./components/ui.tsx";

const WAIT = { timeout: 10_000 };
const SECOND_DEVICE_ID = "0193a000-0000-7000-8000-0000000000d3";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

function transportWithSameNamedDevices(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListDevices") return response;

      const { devices } = response.message as ListDevicesResponse;
      const buildBox = devices.find(
        (device) => device.deviceId === MOCK_IDS.buildBox,
      );
      if (!buildBox) return response;

      const sameNamedDevice = clone(DeviceSchema, buildBox);
      sameNamedDevice.deviceId = SECOND_DEVICE_ID;
      return {
        ...response,
        message: {
          ...response.message,
          devices: [...devices, sameNamedDevice],
        },
      } as typeof response;
    },
  };
}

function transportWithSameNamedDeviceSandboxes(): Transport {
  const mock = transportWithSameNamedDevices();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListSandboxes") return response;

      const { sandboxes } = response.message as ListSandboxesResponse;
      const duplicate = sandboxes.find(
        (sandbox) => sandbox.deviceId === MOCK_IDS.buildBox,
      );
      if (!duplicate) return response;

      const secondDeviceSandbox = clone(SandboxSchema, duplicate);
      secondDeviceSandbox.deviceId = SECOND_DEVICE_ID;
      return {
        ...response,
        message: {
          ...response.message,
          sandboxes: sandboxes.map((sandbox) =>
            sandbox.sandboxId === duplicate.sandboxId
              ? secondDeviceSandbox
              : sandbox,
          ),
        },
      } as typeof response;
    },
  };
}

function transportWithSandboxLabels(
  labelValues: Record<string, string>,
): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListSandboxes") return response;

      const { sandboxes } = response.message as ListSandboxesResponse;
      for (const sandbox of sandboxes) sandbox.labels = labelValues;
      return response;
    },
  };
}

describe("sandbox search", () => {
  test("distinguishes same-named devices in sandbox rows", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithSameNamedDeviceSandboxes(),
    });

    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(() => {
      const deviceLabels = within(table)
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell")[2]?.textContent);
      expect(
        deviceLabels.filter((label) => label?.startsWith("build-box-1")),
      ).toHaveLength(2);
    }, WAIT);

    const deviceLabels = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[2]?.textContent);
    expect(
      new Set(deviceLabels.filter((label) => label?.startsWith("build-box-1"))),
    ).toEqual(
      new Set([
        `build-box-1 (${MOCK_IDS.buildBox})`,
        `build-box-1 (${SECOND_DEVICE_ID})`,
      ]),
    );
  });

  test("matches the displayed shortened sandbox ID", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`);

    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(
      () =>
        expect(within(table).queryAllByRole("row").length).toBeGreaterThan(1),
      WAIT,
    );

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    const shortened = shortIdText(MOCK_IDS.runningSandbox);
    await act(async () => {
      fireEvent.input(search, { target: { value: shortened } });
    });

    await waitFor(
      () => expect(document.querySelectorAll("tbody tr")).toHaveLength(1),
      WAIT,
    );
    const row = document.querySelector("tbody tr");
    expect(row?.textContent).toContain(shortened);
    expect(row?.querySelector("a")?.getAttribute("href")).toContain(
      MOCK_IDS.runningSandbox,
    );
    expect(screen.queryByText("No sandboxes match")).toBeNull();
  });

  test("matches a device ID when two devices have the same name", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithSameNamedDevices(),
    });

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    await act(async () => {
      fireEvent.input(search, { target: { value: MOCK_IDS.buildBox } });
    });

    await waitFor(
      () => expect(document.querySelectorAll("tbody tr")).toHaveLength(2),
      WAIT,
    );
    expect(screen.queryByText("No sandboxes match")).toBeNull();
  });

  test("matches a sandbox label with its displayed collapsed whitespace", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithSandboxLabels({ n: "a   b" }),
    });

    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(
      () =>
        expect(within(table).queryAllByRole("row").length).toBeGreaterThan(1),
      WAIT,
    );

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    await act(async () => {
      fireEvent.input(search, { target: { value: "n=a b" } });
    });

    await waitFor(
      () =>
        expect(within(table).queryAllByRole("row").length).toBeGreaterThan(1),
      WAIT,
    );
    expect(screen.queryByText("No sandboxes match")).toBeNull();
  });

  test("matches a sandbox label with its displayed escaped separators", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithSandboxLabels({ "ab=c": "z" }),
    });

    const table = await screen.findByRole("table", {}, WAIT);
    await waitFor(
      () =>
        expect(within(table).queryAllByRole("row").length).toBeGreaterThan(1),
      WAIT,
    );

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    await act(async () => {
      fireEvent.input(search, { target: { value: "ab\\=c=z" } });
    });

    await waitFor(
      () =>
        expect(within(table).queryAllByRole("row").length).toBeGreaterThan(1),
      WAIT,
    );
    expect(screen.queryByText("No sandboxes match")).toBeNull();
  });
});
