// SPDX-License-Identifier: Apache-2.0
// A Mac that supports macOS guests shows the occupied macOS guest slots in the
// allocation details, even when CPU, memory and disk allocation stay the same.
import { clone, create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { focusManager } from "@tanstack/react-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceAllocationSchema,
  DeviceSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const MAC_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.studioMac}`;
const LINUX_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  focusManager.setFocused(undefined);
});

async function refocusWindow() {
  await act(async () => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
}

function allocatedText(): string | null | undefined {
  return screen.getByText("Allocated").nextElementSibling?.textContent;
}

/**
 * Serves studio-mac online with fixed CPU, memory and disk allocation. The
 * test changes the macOS guest count before each window-focus refresh.
 */
function macTransport() {
  const mock = createMockTransport();
  const state = { macosGuestCount: 0, reads: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "GetDevice") return response;
      state.reads += 1;
      const message = response.message as { device?: Device };
      if (message.device === undefined) return response;
      const device = clone(DeviceSchema, message.device);
      device.state = DeviceState.ONLINE;
      device.allocation = create(DeviceAllocationSchema, {
        vcpuTotalCount: 4n,
        memoryMib: 8192n,
        diskGib: 80n,
        macosGuestCount: state.macosGuestCount,
      });
      return {
        ...response,
        message: {
          ...message,
          device,
        } as unknown as typeof response.message,
      };
    },
  };
  return { transport, state };
}

test(
  "reports occupied macOS guest slots when the second slot is taken",
  async () => {
    const { transport, state } = macTransport();
    renderConsole(MAC_PATH, { transport });
    await waitFor(
      () =>
        expect(allocatedText()).toBe(
          "4 vCPU · 8 GiB · 80 GiB disk · 0 of 2 macOS guest slots occupied",
        ),
      WAIT,
    );

    state.macosGuestCount = 1;
    await refocusWindow();
    await waitFor(() => expect(state.reads).toBe(2), WAIT);
    await waitFor(
      () =>
        expect(allocatedText()).toBe(
          "4 vCPU · 8 GiB · 80 GiB disk · 1 of 2 macOS guest slots occupied",
        ),
      WAIT,
    );
    const beforeSecondSlot = allocatedText();

    state.macosGuestCount = 2;
    await refocusWindow();
    await waitFor(() => expect(state.reads).toBe(3), WAIT);
    await waitFor(
      () =>
        expect(allocatedText()).toBe(
          "4 vCPU · 8 GiB · 80 GiB disk · 2 of 2 macOS guest slots occupied",
        ),
      WAIT,
    );
    expect(allocatedText()).not.toBe(beforeSecondSlot);
  },
  WAIT.timeout * 3 + TEST_SETUP_MS,
);

test(
  "omits macOS guest slots on a Linux device",
  async () => {
    renderConsole(LINUX_PATH, { transport: createMockTransport() });
    await waitFor(
      () => expect(allocatedText()).toBe("10 vCPU · 20 GiB · 80 GiB disk"),
      WAIT,
    );
    expect(screen.queryByText(/macOS guest slots/)).toBeNull();
  },
  WAIT.timeout + TEST_SETUP_MS,
);
