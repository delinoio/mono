// SPDX-License-Identifier: Apache-2.0
// Reopening a device from the inventory must carry a newer limits revision
// into the cached detail form, so a disk-only replacement preserves the
// updated limits.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { clone, create } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  DeviceLimitsSchema,
  DeviceState,
  type DeviceLimitsInput,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceService,
  DeviceSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, TEST_SETUP_MS } from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `${DEVICES_PATH}/${MOCK_IDS.buildBox}`;

interface Limits {
  vcpuCount: number;
  memoryMib: bigint;
  diskGib: bigint;
  vcpuOvercommitPercent: number;
}

const INITIAL: Limits = {
  vcpuCount: 4,
  memoryMib: 4096n,
  diskGib: 100n,
  vcpuOvercommitPercent: 150,
};

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

const input = (label: string) =>
  screen.getByLabelText(label) as HTMLInputElement;

async function loaded(vcpu: string, memory: string, disk: string) {
  await waitFor(() => {
    expect(input("vCPU limit").value).toBe(vcpu);
    expect(input("Memory limit (MiB)").value).toBe(memory);
    expect(input("Disk limit (GiB)").value).toBe(disk);
  }, WAIT);
}

describe("device inventory limits reconciliation", () => {
  test(
    "a newer inventory limits revision updates a reopened detail form and its next replacement",
    async () => {
      const mock = createMockTransport();
      const server = createClient(DeviceService, mock);
      // The seeded device starts at revision 0. Two saves make the detail
      // cache start at revision 2.
      for (let i = 0; i < 2; i++) {
        await server.replaceDeviceLimits({
          organizationId: MOCK_IDS.acme,
          deviceId: MOCK_IDS.buildBox,
          limits: INITIAL,
        });
      }
      const initial = await server.getDevice({
        organizationId: MOCK_IDS.acme,
        deviceId: MOCK_IDS.buildBox,
      });
      expect(initial.device?.limitsRevision).toBe(2n);

      let updated = false;
      const counts = { GetDevice: 0, ListDevices: 0, ReplaceDeviceLimits: 0 };
      const saves: DeviceLimitsInput[] = [];
      const transform = (device: Device): Device => {
        if (!updated || device.deviceId !== MOCK_IDS.buildBox) return device;
        const copy = clone(DeviceSchema, device);
        copy.state = DeviceState.OFFLINE;
        copy.limits = create(DeviceLimitsSchema, {
          vcpuCount: 4,
          memoryMib: 8192n,
          diskGib: 100n,
          vcpuOvercommitPercent: 150,
        });
        copy.effectiveVcpuLimitCount = 6n;
        copy.limitsRevision = 3n;
        return copy;
      };
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name in counts) {
            counts[method.name as keyof typeof counts] += 1;
          }
          if (method.name === "ReplaceDeviceLimits") {
            saves.push((rest[3] as { limits: DeviceLimitsInput }).limits);
            throw new ConnectError("rejected locally", Code.FailedPrecondition);
          }
          const response = await mock.unary(method, ...rest);
          if (method.name === "ListDevices") {
            const message = response.message as { devices?: Device[] };
            return {
              ...response,
              message: {
                ...message,
                devices: message.devices?.map(transform),
              } as unknown as typeof response.message,
            };
          }
          if (method.name === "GetDevice") {
            const message = response.message as { device?: Device };
            return {
              ...response,
              message: {
                ...message,
                device:
                  message.device === undefined
                    ? undefined
                    : transform(message.device),
              } as unknown as typeof response.message,
            };
          }
          return response;
        },
      };

      renderConsole(DETAIL_PATH, {
        transport,
        queryClient: createQueryClient(),
      });
      await loaded("4", "4096", "100");
      expect(screen.getByText("Online")).toBeTruthy();
      expect(counts.GetDevice).toBe(1);

      updated = true;
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Device list" }));
      });
      const rowLink = await screen.findByRole(
        "link",
        { name: "build-box-1" },
        WAIT,
      );
      const row = rowLink.closest("tr");
      if (row === null) throw new Error("expected a device table row");
      await waitFor(() => {
        expect(within(row).getByText("Offline")).toBeTruthy();
        expect(within(row).getByText(/of 8 GiB$/)).toBeTruthy();
      }, WAIT);
      expect(counts.ListDevices).toBeGreaterThan(0);

      await act(async () => {
        fireEvent.click(rowLink);
      });
      await waitFor(() => {
        expect(screen.getByText("Offline")).toBeTruthy();
        expect(input("Memory limit (MiB)").value).toBe("8192");
      }, WAIT);
      await waitFor(() => expect(counts.GetDevice).toBeGreaterThan(1), WAIT);
      expect(input("Disk limit (GiB)").value).toBe("100");
      expect(input("vCPU limit").value).toBe("4");

      await act(async () => {
        fireEvent.input(input("Disk limit (GiB)"), {
          target: { value: "110" },
        });
        fireEvent.blur(input("Disk limit (GiB)"));
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Save limits" }));
      });
      await waitFor(() => expect(saves).toHaveLength(1), WAIT);
      expect(saves[0]).toMatchObject({
        vcpuCount: 4,
        memoryMib: 8192n,
        diskGib: 110n,
        vcpuOvercommitPercent: 150,
      });
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );
});
