// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { clone } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import {
  DeviceService,
  type GetDeviceResponse,
  GetDeviceResponseSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { type DeviceLimitsInput } from "@delino/ownsand-protos/v1/common_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const BUILD_BOX = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;
const STUDIO_MAC = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.studioMac}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

interface Limits {
  vcpuCount: number;
  memoryMib: bigint;
  diskGib: bigint;
  vcpuOvercommitPercent: number;
}

/**
 * A control plane whose devices have the given limits. `serverChange` sets
 * the limits of a device the way another session would, behind the page's
 * back, and `saves` records the requests of the page. While either failure
 * flag is set, the corresponding RPC fails with `unavailable`. While
 * `heldSave` holds a promise, a save is applied at once but its response
 * is delivered only after the promise settles, as a delayed response is.
 * While `heldRead` holds a promise, a read takes its snapshot at once but is
 * delivered only after the promise settles, so it arrives after a later
 * commit although it began before it. `readsStarted` counts the reads.
 */
async function controlPlane(initial: Limits) {
  const mock = createMockTransport();
  const server = createClient(DeviceService, mock);
  const serverChange = async (deviceId: string, limits: Limits) => {
    await server.replaceDeviceLimits({
      organizationId: MOCK_IDS.acme,
      deviceId,
      limits,
    });
  };
  await serverChange(MOCK_IDS.buildBox, initial);
  const state = {
    failReads: false,
    failSaves: false,
    heldSave: undefined as Promise<void> | undefined,
    heldRead: undefined as Promise<void> | undefined,
    staleRead: undefined as GetDeviceResponse | undefined,
    staleReads: 0,
    readsStarted: 0,
    readsDelivered: 0,
    saves: [] as DeviceLimitsInput[],
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "GetDevice") {
        state.readsStarted += 1;
      }
      if (method.name === "GetDevice" && state.failReads) {
        throw new ConnectError("the device refresh failed", Code.Unavailable);
      }
      if (method.name === "ReplaceDeviceLimits") {
        state.saves.push((rest[3] as { limits: DeviceLimitsInput }).limits);
        if (state.failSaves) {
          throw new ConnectError("the save failed", Code.Unavailable);
        }
      }
      const stale = method.name === "GetDevice" ? state.staleRead : undefined;
      if (stale !== undefined) {
        state.staleRead = undefined;
        state.staleReads += 1;
      }
      const live = await mock.unary(method, ...rest);
      const response =
        stale === undefined
          ? live
          : ({ ...live, message: stale } as unknown as typeof live);
      if (method.name === "ReplaceDeviceLimits") {
        await state.heldSave;
      }
      if (method.name === "GetDevice") {
        await state.heldRead;
        state.readsDelivered += 1;
      }
      return response;
    },
  };
  return { transport, server, serverChange, state };
}

function renderDevice(path: string, transport: Transport, staleTime?: number) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
        ...(staleTime === undefined ? {} : { staleTime }),
      },
      mutations: { retry: false },
    },
  });
  renderConsole(path, { transport, queryClient });
  return queryClient;
}

const input = (label: string) =>
  screen.getByLabelText(label) as HTMLInputElement;

/** Waits until the form shows the limits, before any edit. */
async function loaded(vcpu: string, memory: string, disk: string) {
  await waitFor(() => {
    expect(input("vCPU limit").value).toBe(vcpu);
    expect(input("Memory limit (MiB)").value).toBe(memory);
    expect(input("Disk limit (GiB)").value).toBe(disk);
  }, WAIT);
}

async function commit(label: string, value: string) {
  await act(async () => {
    fireEvent.input(input(label), { target: { value } });
    fireEvent.blur(input(label));
  });
}

const effective = () =>
  screen.getByRole("status", { name: "Effective vCPU limit" }).textContent;

/** Refetches the device as a later poll or a focus refetch of the page would. */
async function refresh(queryClient: QueryClient, expected: () => void) {
  await act(async () => {
    await queryClient.invalidateQueries();
  });
  await waitFor(expected, WAIT);
}

async function save() {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
  });
}

const VCPU_ERROR = "vCPU limit must be a whole number from 0 to 2147483647.";

const FIRST: Limits = {
  vcpuCount: 4,
  memoryMib: 4096n,
  diskGib: 20n,
  vcpuOvercommitPercent: 150,
};
const CHANGED: Limits = {
  vcpuCount: 6,
  memoryMib: 6144n,
  diskGib: 30n,
  vcpuOvercommitPercent: 125,
};

describe("device limits during a refresh", () => {
  test(
    "a refresh keeps the edited field, updates the others and saves all four",
    async () => {
      const { transport, serverChange, state } = await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("Memory limit (MiB)", "8192");
      await serverChange(MOCK_IDS.buildBox, CHANGED);
      await refresh(queryClient, () => {
        expect(input("vCPU limit").value).toBe("6");
        expect(input("Disk limit (GiB)").value).toBe("30");
      });
      expect(input("Memory limit (MiB)").value).toBe("8192");
      // The untouched overcommit select follows the fetched 125%: 6 * 1.25.
      expect(effective()).toContain("7");

      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);
      expect(state.saves[0]?.vcpuCount).toBe(6);
      expect(state.saves[0]?.memoryMib).toBe(8192n);
      expect(state.saves[0]?.diskGib).toBe(30n);
      expect(state.saves[0]?.vcpuOvercommitPercent).toBe(125);
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a refresh keeps an invalid vCPU draft and its validation error",
    async () => {
      rs.useFakeTimers({ toFake: ["Date"] });
      const { transport, serverChange, state } = await controlPlane(FIRST);
      renderDevice(BUILD_BOX, transport, 10_000);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "-5");
      await save();
      const form = input("vCPU limit").closest("form")!;
      await waitFor(() => {
        expect(input("vCPU limit").getAttribute("aria-invalid")).toBe("true");
        expect(within(form).getByText(VCPU_ERROR)).toBeTruthy();
      }, WAIT);
      toast.dismiss();
      expect(state.saves).toHaveLength(0);

      // Another session raises the saved limit. A tab return after the ten
      // second stale time refreshes the untouched fields and keeps the draft.
      await serverChange(MOCK_IDS.buildBox, { ...CHANGED, vcpuCount: 9 });
      rs.setSystemTime(Date.now() + 11_000);
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() => {
        expect(input("Memory limit (MiB)").value).toBe("6144");
        expect(input("Disk limit (GiB)").value).toBe("30");
      }, WAIT);
      expect(input("vCPU limit").value).toBe("-5");
      expect(input("vCPU limit").getAttribute("aria-invalid")).toBe("true");
      expect(within(form).getByText(VCPU_ERROR)).toBeTruthy();
      expect(effective()).toContain("Effective vCPU limit: unavailable");

      await save();
      await within(
        screen.getByRole("region", { name: "Notifications" }),
      ).findByText(VCPU_ERROR, {}, WAIT);
      expect(state.saves).toHaveLength(0);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a saved edit is cleared, so a later change of the server updates the field",
    async () => {
      const { transport, serverChange, state } = await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("Memory limit (MiB)", "8192");
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);
      await waitFor(() => {
        expect(
          (
            screen.getByRole("button", {
              name: "Save limits",
            }) as HTMLButtonElement
          ).disabled,
        ).toBe(false);
      }, WAIT);
      expect(input("Memory limit (MiB)").value).toBe("8192");

      await serverChange(MOCK_IDS.buildBox, CHANGED);
      await refresh(queryClient, () => {
        expect(input("Memory limit (MiB)").value).toBe("6144");
      });
      expect(input("vCPU limit").value).toBe("6");
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a failed readback keeps confirmed limits until a later read succeeds",
    async () => {
      const { transport, serverChange, state } = await controlPlane(FIRST);
      renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "6");
      state.failReads = true;
      await save();

      const refreshNotice = /The last refresh failed/;
      await within(
        screen.getByRole("region", { name: "Notifications" }),
      ).findByText("Device limits saved.", {}, WAIT);
      expect(screen.getByText(refreshNotice)).toBeTruthy();
      expect(input("vCPU limit").value).toBe("6");
      expect(input("Memory limit (MiB)").value).toBe("4096");
      expect(input("Disk limit (GiB)").value).toBe("20");
      expect(input("vCPU limit").disabled).toBe(false);
      expect(input("Memory limit (MiB)").disabled).toBe(false);
      expect(input("Disk limit (GiB)").disabled).toBe(false);

      await commit("Disk limit (GiB)", "30");
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(2), WAIT);
      expect(state.saves[1]).toMatchObject({
        ...FIRST,
        vcpuCount: 6,
        diskGib: 30n,
      });
      await waitFor(
        () => expect(input("Disk limit (GiB)").disabled).toBe(false),
        WAIT,
      );
      await loaded("6", "4096", "30");
      expect(screen.getByText(refreshNotice)).toBeTruthy();

      await serverChange(MOCK_IDS.buildBox, {
        ...FIRST,
        vcpuCount: 8,
        diskGib: 30n,
      });
      state.failReads = false;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await loaded("8", "4096", "30");
      expect(screen.queryByText(refreshNotice)).toBeNull();
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a failed save shows an error and keeps the draft for a retry",
    async () => {
      const { transport, server, serverChange, state } =
        await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("Disk limit (GiB)", "99");
      state.failSaves = true;
      await save();
      await within(
        screen.getByRole("region", { name: "Notifications" }),
      ).findByText(
        "OwnSand is not available right now. Try again in a moment.",
        {},
        WAIT,
      );
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);
      await waitFor(() => {
        expect(
          (
            screen.getByRole("button", {
              name: "Save limits",
            }) as HTMLButtonElement
          ).disabled,
        ).toBe(false);
      }, WAIT);
      expect(input("Disk limit (GiB)").value).toBe("99");
      const saved = await server.getDevice({
        organizationId: MOCK_IDS.acme,
        deviceId: MOCK_IDS.buildBox,
      });
      expect(saved.device?.limits).toMatchObject(FIRST);

      // A refresh after the failure still keeps the edit.
      await serverChange(MOCK_IDS.buildBox, CHANGED);
      await refresh(queryClient, () => {
        expect(input("vCPU limit").value).toBe("6");
      });
      expect(input("Disk limit (GiB)").value).toBe("99");

      state.failSaves = false;
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(2), WAIT);
      expect(state.saves[1]?.vcpuCount).toBe(6);
      expect(state.saves[1]?.diskGib).toBe(99n);
      expect(state.saves[1]?.memoryMib).toBe(6144n);
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a clean form shows the latest limits and another device shows its own",
    async () => {
      const { transport, serverChange } = await controlPlane(FIRST);
      await serverChange(MOCK_IDS.studioMac, {
        vcpuCount: 2,
        memoryMib: 2048n,
        diskGib: 10n,
        vcpuOvercommitPercent: 100,
      });
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await serverChange(MOCK_IDS.buildBox, CHANGED);
      await refresh(queryClient, () => {
        expect(input("Memory limit (MiB)").value).toBe("6144");
      });
      expect(input("vCPU limit").value).toBe("6");
      expect(input("Disk limit (GiB)").value).toBe("30");

      // An edit of this device does not follow the user to the other one.
      await commit("Disk limit (GiB)", "77");
      await act(async () => {
        window.history.pushState(null, "", STUDIO_MAC);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      await loaded("2", "2048", "10");
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a delayed save response keeps a removed device removed when the readback fails",
    async () => {
      const { transport, server, state } = await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "6");
      let release!: () => void;
      state.heldSave = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      // Another session removes the device while the save response is late.
      await server.removeDevice({
        organizationId: MOCK_IDS.acme,
        deviceId: MOCK_IDS.buildBox,
      });
      await refresh(queryClient, () => {
        expect(screen.getByText("Removed")).toBeTruthy();
      });
      expect(input("vCPU limit").disabled).toBe(true);
      expect(screen.queryByRole("button", { name: "Save limits" })).toBeNull();

      state.failReads = true;
      release();
      await within(
        await screen.findByRole("region", { name: "Notifications" }, WAIT),
      ).findByText("Device limits saved.", {}, WAIT);
      await waitFor(() => {
        expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
      }, WAIT);
      // The late response must not bring the management actions back.
      expect(screen.getByText("Removed")).toBeTruthy();
      expect(input("vCPU limit").disabled).toBe(true);
      expect(input("Memory limit (MiB)").disabled).toBe(true);
      expect(input("Disk limit (GiB)").disabled).toBe(true);
      expect(screen.queryByRole("button", { name: "Save limits" })).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Remove device" }),
      ).toBeNull();
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a delayed save response shows the confirmed limits of an active device when the readback fails",
    async () => {
      const { transport, state } = await controlPlane(FIRST);
      renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "6");
      let release!: () => void;
      state.heldSave = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      state.failReads = true;
      release();
      await within(
        await screen.findByRole("region", { name: "Notifications" }, WAIT),
      ).findByText("Device limits saved.", {}, WAIT);
      expect(input("vCPU limit").value).toBe("6");
      expect(input("vCPU limit").disabled).toBe(false);
      expect(screen.getByRole("button", { name: "Save limits" })).toBeTruthy();
      expect(screen.queryByText("Removed")).toBeNull();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a delayed save response keeps newer limits that a read observed and the next save uses them",
    async () => {
      const { transport, serverChange, state } = await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "5");
      let release!: () => void;
      state.heldSave = new Promise<void>((resolve) => {
        release = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      // Another session commits newer limits while the response is late, and
      // the active query reads them.
      await serverChange(MOCK_IDS.buildBox, CHANGED);
      await act(async () => {
        await queryClient.invalidateQueries();
      });
      await waitFor(() => {
        expect(input("Memory limit (MiB)").value).toBe("6144");
      }, WAIT);

      state.failReads = true;
      release();
      await within(
        await screen.findByRole("region", { name: "Notifications" }, WAIT),
      ).findByText("Device limits saved.", {}, WAIT);
      await waitFor(() => {
        expect(screen.getByText(/The last refresh failed/)).toBeTruthy();
      }, WAIT);
      // The earlier response must not bring the older limits back.
      expect(input("vCPU limit").value).toBe("6");
      expect(input("Memory limit (MiB)").value).toBe("6144");
      expect(input("Disk limit (GiB)").value).toBe("30");
      expect(effective()).toContain("7");

      state.heldSave = undefined;
      await commit("Memory limit (MiB)", "9000");
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(2), WAIT);
      expect(state.saves[1]).toMatchObject({
        vcpuCount: 6,
        memoryMib: 9000n,
        diskGib: 30n,
        vcpuOvercommitPercent: 125,
      });
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a stale device readback after the save keeps the confirmed limits for the next save",
    async () => {
      const START: Limits = {
        vcpuCount: 8,
        memoryMib: 4096n,
        diskGib: 100n,
        vcpuOvercommitPercent: 150,
      };
      const { transport, server, serverChange, state } =
        await controlPlane(FIRST);
      // The control plane already saved FIRST as revision 1; this device
      // starts at revision 2.
      await serverChange(MOCK_IDS.buildBox, START);
      renderDevice(BUILD_BOX, transport);
      await loaded("8", "4096", "100");

      // The immediate read after the save returns this older snapshot, as a
      // read that began before the save committed would.
      const stale = clone(
        GetDeviceResponseSchema,
        await server.getDevice({
          organizationId: MOCK_IDS.acme,
          deviceId: MOCK_IDS.buildBox,
        }),
      );
      expect(stale.device?.limitsRevision).toBe(2n);
      expect(stale.device?.limits?.memoryMib).toBe(4096n);

      await commit("Memory limit (MiB)", "8192");
      state.staleRead = stale;
      const readsBefore = state.readsDelivered;
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);
      await waitFor(
        () => expect(state.readsDelivered).toBeGreaterThan(readsBefore),
        WAIT,
      );
      await waitFor(() => {
        expect(
          (
            screen.getByRole("button", {
              name: "Save limits",
            }) as HTMLButtonElement
          ).disabled,
        ).toBe(false);
      }, WAIT);
      expect(state.staleReads).toBe(1);
      expect(state.readsDelivered - readsBefore).toBe(1);
      expect(input("Memory limit (MiB)").value).toBe("8192");

      await commit("Disk limit (GiB)", "110");
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(2), WAIT);
      expect(state.saves[1]).toMatchObject({
        vcpuCount: 8,
        memoryMib: 8192n,
        diskGib: 110n,
        vcpuOvercommitPercent: 150,
      });
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a read that began before the save committed does not count as newer",
    async () => {
      const { transport, state } = await controlPlane(FIRST);
      const queryClient = renderDevice(BUILD_BOX, transport);
      await loaded("4", "4096", "20");
      await commit("vCPU limit", "6");

      // A read takes its snapshot before the save commits, but it arrives
      // after the commit and before the save response.
      let releaseRead!: () => void;
      state.heldRead = new Promise<void>((resolve) => {
        releaseRead = resolve;
      });
      const startedBefore = state.readsStarted;
      const refresh = act(async () => {
        await queryClient.invalidateQueries();
      });
      await waitFor(
        () => expect(state.readsStarted).toBeGreaterThan(startedBefore),
        WAIT,
      );
      let releaseSave!: () => void;
      state.heldSave = new Promise<void>((resolve) => {
        releaseSave = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);
      state.heldRead = undefined;
      const deliveredBefore = state.readsDelivered;
      releaseRead();
      await refresh;
      await waitFor(
        () => expect(state.readsDelivered).toBeGreaterThan(deliveredBefore),
        WAIT,
      );

      state.failReads = true;
      releaseSave();
      await within(
        await screen.findByRole("region", { name: "Notifications" }, WAIT),
      ).findByText("Device limits saved.", {}, WAIT);
      // The confirmed limits are newer than the earlier read.
      expect(input("vCPU limit").value).toBe("6");
      expect(input("Memory limit (MiB)").value).toBe("4096");
      expect(input("Disk limit (GiB)").value).toBe("20");
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );
});

describe("device limits while a save is pending across navigation", () => {
  test(
    "keeps the same device disabled after leaving and returning until the save and readback settle",
    async () => {
      const initial: Limits = {
        vcpuCount: 8,
        memoryMib: 4096n,
        diskGib: 100n,
        vcpuOvercommitPercent: 150,
      };
      const { transport, state } = await controlPlane(initial);
      renderDevice(BUILD_BOX, transport);
      await loaded("8", "4096", "100");
      await commit("Memory limit (MiB)", "8192");

      let releaseSave!: () => void;
      state.heldSave = new Promise<void>((resolve) => {
        releaseSave = resolve;
      });
      await save();
      await waitFor(() => expect(state.saves).toHaveLength(1), WAIT);

      // Leave the device page through the breadcrumb and return with Back.
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Device list" }));
      });
      await screen.findByRole("heading", { level: 1, name: "Devices" }, WAIT);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      await waitFor(
        () => expect(window.location.pathname).toBe(BUILD_BOX),
        WAIT,
      );
      const disk = await waitFor(() => {
        const field = screen.getByLabelText(
          "Disk limit (GiB)",
        ) as HTMLInputElement;
        expect(field.value).toBe("100");
        return field;
      }, WAIT);

      expect(disk.disabled).toBe(true);
      expect(input("vCPU limit").disabled).toBe(true);
      expect(input("Memory limit (MiB)").disabled).toBe(true);
      const button = screen.getByRole("button", {
        name: "Save limits",
      }) as HTMLButtonElement;
      expect(button.disabled).toBe(true);

      // Even a form submission that bypasses the disabled controls sends nothing.
      await act(async () => {
        fireEvent.submit(disk.closest("form")!);
      });
      expect(state.saves).toHaveLength(1);

      // The form stays locked through the readback after the save.
      let releaseRead!: () => void;
      state.heldRead = new Promise<void>((resolve) => {
        releaseRead = resolve;
      });
      const reads = state.readsStarted;
      await act(async () => {
        releaseSave();
      });
      await waitFor(
        () => expect(state.readsStarted).toBeGreaterThan(reads),
        WAIT,
      );
      expect(input("Disk limit (GiB)").disabled).toBe(true);
      expect(button.disabled).toBe(true);
      expect(state.saves).toHaveLength(1);

      await act(async () => {
        releaseRead();
      });
      await waitFor(() => {
        expect(button.disabled).toBe(false);
        expect(input("Disk limit (GiB)").disabled).toBe(false);
      }, WAIT);
      expect(input("Memory limit (MiB)").value).toBe("8192");
      expect(input("Disk limit (GiB)").value).toBe("100");
      expect(state.saves).toHaveLength(1);
    },
    6 * WAIT.timeout + TEST_SETUP_MS,
  );
});
