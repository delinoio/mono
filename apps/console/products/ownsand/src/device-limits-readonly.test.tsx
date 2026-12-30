// SPDX-License-Identifier: Apache-2.0
// When the device limits form becomes read-only (the caller's role loses the
// device permission, or a refresh reports the device as removed), it shows
// the saved limits and the effective vCPU figure derived from them, never an
// unsaved edit. Regaining edit access starts from the saved limits, and a
// refresh during a permitted edit still keeps the edit.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  createClient,
  type Transport,
  type UnaryResponse,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DeviceState, Role } from "@delino/ownsand-protos/v1/common_pb";
import {
  DeviceService,
  type GetDeviceResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  OrganizationService,
  type GetOrganizationResponse,
} from "@delino/ownsand-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const ADMIN = "user-admin-jun";
const DETAIL_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;
const SAVED = {
  vcpuCount: 4,
  memoryMib: 4096n,
  diskGib: 20n,
  vcpuOvercommitPercent: 150,
};

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A control plane for an administrator whose `callerRole` and whose device
 * state can change behind the page's back.
 */
async function start() {
  const mock = createMockTransport({ userId: ADMIN });
  await createClient(DeviceService, mock).replaceDeviceLimits({
    organizationId: MOCK_IDS.acme,
    deviceId: MOCK_IDS.buildBox,
    limits: SAVED,
  });
  const server = { role: Role.ADMIN, removed: false };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "GetOrganization") {
        const { organization } = response.message as GetOrganizationResponse;
        if (organization?.organizationId !== MOCK_IDS.acme) return response;
        return {
          ...response,
          message: {
            ...response.message,
            organization: { ...organization, callerRole: server.role },
          },
        } as UnaryResponse<never, never>;
      }
      if (method.name === "GetDevice" && server.removed) {
        const { device } = response.message as GetDeviceResponse;
        return {
          ...response,
          message: {
            ...response.message,
            device: device && { ...device, state: DeviceState.REMOVED },
          },
        } as UnaryResponse<never, never>;
      }
      return response;
    },
  };
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  renderConsole(DETAIL_PATH, { transport, queryClient, userId: ADMIN });
  const refetchRole = async () => {
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: createConnectQueryKey({
          schema: OrganizationService.method.getOrganization,
          input: { organizationId: MOCK_IDS.acme },
          cardinality: "finite",
        }),
      });
    });
  };
  const refetchDevice = async () => {
    await act(async () => {
      await queryClient.refetchQueries({
        queryKey: createConnectQueryKey({
          schema: DeviceService.method.getDevice,
          input: {
            organizationId: MOCK_IDS.acme,
            deviceId: MOCK_IDS.buildBox,
          },
          cardinality: "finite",
        }),
      });
    });
  };
  return { server, refetchRole, refetchDevice };
}

const input = (label: string) =>
  screen.getByLabelText(label) as HTMLInputElement;

const effective = () =>
  screen.getByRole("status", { name: "Effective vCPU limit" }).textContent;

async function commit(label: string, value: string) {
  await act(async () => {
    fireEvent.input(input(label), { target: { value } });
    fireEvent.blur(input(label));
  });
}

/** Waits for the saved limits, then edits every field to another value. */
async function editEveryField() {
  await waitFor(() => expect(input("vCPU limit").value).toBe("4"), WAIT);
  expect(input("Memory limit (MiB)").value).toBe("4096");
  expect(input("Disk limit (GiB)").value).toBe("20");
  await commit("vCPU limit", "10");
  await commit("Memory limit (MiB)", "9999");
  await commit("Disk limit (GiB)", "77");
  // The overcommit select is a Base UI trigger: choose another option.
  fireEvent.click(screen.getByRole("combobox", { name: /overcommit/i }));
  fireEvent.click(await screen.findByRole("option", { name: /400%/ }, WAIT));
  await waitFor(() => expect(effective()).toContain("40"), WAIT);
}

function expectSaved() {
  expect(input("vCPU limit").value).toBe("4");
  expect(input("Memory limit (MiB)").value).toBe("4096");
  expect(input("Disk limit (GiB)").value).toBe("20");
  // floor(4 * 150 / 100)
  expect(effective()).toContain("6");
  expect(effective()).not.toContain("40");
}

describe("device limits form that becomes read-only", () => {
  test(
    "a role that loses the permission shows the saved limits and regains from them",
    async () => {
      const { server, refetchRole } = await start();
      await editEveryField();

      server.role = Role.MEMBER;
      await refetchRole();
      await within(document.querySelector(".sidenav-org")!).findByText(
        "Member",
        {},
        WAIT,
      );
      await waitFor(() => {
        expect(input("vCPU limit").disabled).toBe(true);
        expectSaved();
      }, WAIT);
      expect(input("Memory limit (MiB)").disabled).toBe(true);
      expect(input("Disk limit (GiB)").disabled).toBe(true);
      expect(screen.queryByRole("button", { name: "Save limits" })).toBeNull();

      server.role = Role.ADMIN;
      await refetchRole();
      await screen.findByRole("button", { name: "Save limits" }, WAIT);
      expect(input("vCPU limit").disabled).toBe(false);
      expectSaved();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a removed device shows the saved limits",
    async () => {
      const { server, refetchDevice } = await start();
      await editEveryField();

      server.removed = true;
      await refetchDevice();
      await waitFor(() => {
        expect(input("vCPU limit").disabled).toBe(true);
        expectSaved();
      }, WAIT);
      expect(screen.queryByRole("button", { name: "Save limits" })).toBeNull();
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  // The input keeps these texts for the form to report, so each one can
  // outlive the draft: it is a fraction, a value below the minimum, or an
  // integer beyond the int32 range.
  test.each(["2.5", "-1", "99999999999999999999"])(
    "the invalid vCPU text %s does not stay visible in the read-only form",
    async (text) => {
      const { server, refetchRole } = await start();
      await waitFor(() => expect(input("vCPU limit").value).toBe("4"), WAIT);
      await commit("vCPU limit", text);
      expect(input("vCPU limit").value).toBe(text);

      server.role = Role.MEMBER;
      await refetchRole();
      await waitFor(() => {
        expect(input("vCPU limit").disabled).toBe(true);
        expect(input("vCPU limit").value).toBe("4");
      }, WAIT);
      expect(effective()).toContain("6");

      server.role = Role.ADMIN;
      await refetchRole();
      await waitFor(
        () => expect(input("vCPU limit").disabled).toBe(false),
        WAIT,
      );
      expect(input("vCPU limit").value).toBe("4");
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "a refresh that keeps the permission keeps the edit",
    async () => {
      const { server, refetchRole } = await start();
      await editEveryField();

      server.role = Role.OWNER;
      await refetchRole();
      await within(document.querySelector(".sidenav-org")!).findByText(
        "Owner",
        {},
        WAIT,
      );
      expect(input("vCPU limit").disabled).toBe(false);
      expect(input("vCPU limit").value).toBe("10");
      expect(input("Memory limit (MiB)").value).toBe("9999");
      expect(input("Disk limit (GiB)").value).toBe("77");
      expect(effective()).toContain("40");
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});
