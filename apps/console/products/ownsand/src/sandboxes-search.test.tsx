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

function transportWithGreekPrefixDevicesAndLabels(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name === "ListDevices") {
        const { devices } = response.message as ListDevicesResponse;
        const worker = devices.find(
          (device) => device.deviceId === MOCK_IDS.buildBox,
        );
        const greek = devices.find(
          (device) => device.deviceId === MOCK_IDS.studioMac,
        );
        if (!worker || !greek) return response;
        const renamed = (device: typeof worker, name: string) => {
          const copy = clone(DeviceSchema, device);
          copy.name = name;
          return copy;
        };
        return {
          ...response,
          message: {
            ...response.message,
            devices: [renamed(worker, "Worker"), renamed(greek, "ΤΕΣΤ")],
          },
        } as typeof response;
      }
      if (method.name !== "ListSandboxes") return response;

      const { sandboxes } = response.message as ListSandboxesResponse;
      const labeled = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.runningSandbox,
      );
      const onGreekDevice = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.pausedSandbox,
      );
      if (!labeled || !onGreekDevice) return response;
      const first = clone(SandboxSchema, labeled);
      first.labels = { region: "ΤΕΣΤ" };
      const second = clone(SandboxSchema, onGreekDevice);
      second.deviceId = MOCK_IDS.studioMac;
      second.labels = {};
      return {
        ...response,
        message: {
          ...response.message,
          sandboxes: [first, second],
        },
      } as typeof response;
    },
  };
}

function transportWithGermanDevicesAndLabels(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      if (method.name === "ListDevices") {
        const { devices } = response.message as ListDevicesResponse;
        const strasse = devices.find(
          (device) => device.deviceId === MOCK_IDS.buildBox,
        );
        const worker = devices.find(
          (device) => device.deviceId === MOCK_IDS.studioMac,
        );
        if (!strasse || !worker) return response;
        const renamed = (device: typeof strasse, name: string) => {
          const copy = clone(DeviceSchema, device);
          copy.name = name;
          return copy;
        };
        return {
          ...response,
          message: {
            ...response.message,
            devices: [renamed(strasse, "Straße"), renamed(worker, "Worker")],
          },
        } as typeof response;
      }
      if (method.name !== "ListSandboxes") return response;

      const { sandboxes } = response.message as ListSandboxesResponse;
      const strasse = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.runningSandbox,
      );
      const worker = sandboxes.find(
        (sandbox) => sandbox.sandboxId === MOCK_IDS.pausedSandbox,
      );
      if (!strasse || !worker) return response;
      const first = clone(SandboxSchema, strasse);
      first.labels = { city: "Berlin" };
      const second = clone(SandboxSchema, worker);
      second.deviceId = MOCK_IDS.studioMac;
      second.labels = { team: "Fußball" };
      return {
        ...response,
        message: {
          ...response.message,
          sandboxes: [first, second],
        },
      } as typeof response;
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

  test("matches Greek prefixes of device names and label values regardless of case", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithGreekPrefixDevicesAndLabels(),
    });

    await screen.findByRole("table", {}, WAIT);
    await waitFor(() => {
      expect(document.querySelectorAll("tbody tr")).toHaveLength(2);
      const text = screen.getByRole("table").textContent;
      expect(text).toContain("region=ΤΕΣΤ");
      expect(text).toContain("ΤΕΣΤ");
    }, WAIT);

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    for (const query of ["ΤΕ", "ΤΕΣ", "ΤΕΣΤ", "τεσ"]) {
      await act(async () => {
        fireEvent.input(search, { target: { value: query } });
      });
      await waitFor(() => {
        expect(document.querySelectorAll("tbody tr")).toHaveLength(2);
        expect(screen.queryByText("No sandboxes match")).toBeNull();
      }, WAIT);
    }
  });

  test("matches uppercase German device names and label values", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: transportWithGermanDevicesAndLabels(),
    });

    await screen.findByRole("table", {}, WAIT);
    await waitFor(() => {
      expect(document.querySelectorAll("tbody tr")).toHaveLength(2);
      const text = screen.getByRole("table").textContent;
      expect(text).toContain("Straße");
      expect(text).toContain("Worker");
      expect(text).toContain("city=Berlin");
      expect(text).toContain("team=Fußball");
    }, WAIT);

    const search = await screen.findByRole(
      "searchbox",
      { name: "Search sandboxes" },
      WAIT,
    );
    const expectSingleMatch = async (query: string, expected: string) => {
      await act(async () => {
        fireEvent.input(search, { target: { value: "" } });
      });
      await waitFor(
        () => expect(document.querySelectorAll("tbody tr")).toHaveLength(2),
        WAIT,
      );
      await act(async () => {
        fireEvent.input(search, { target: { value: query } });
      });
      await waitFor(() => {
        const matched = document.querySelectorAll("tbody tr");
        expect(matched).toHaveLength(1);
        expect(matched[0]?.textContent).toContain(expected);
        expect(screen.queryByText("No sandboxes match")).toBeNull();
      }, WAIT);
    };

    await expectSingleMatch("Straße", "Straße");
    await expectSingleMatch("STRASSE", "Straße");
    await expectSingleMatch("Fußball", "Fußball");
    await expectSingleMatch("FUSSBALL", "Fußball");
    await expectSingleMatch("TEAM=FUSSBALL", "Fußball");
    await expectSingleMatch("WORKER", "Worker");
    await expectSingleMatch("BERLIN", "Berlin");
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
