// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { Transport } from "@connectrpc/connect";
import { NetworkMode } from "@delino/ownsand-protos/v1/common_pb";
import type { ListSnapshotsResponse } from "@delino/ownsand-protos/v1/snapshot_pb";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * The mock transport with a memory snapshot that was captured with 4 vCPUs,
 * 8192 MiB of memory, 40 GiB of disk and no network.
 */
function transportWithLargeSnapshot(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      const reply = await mock.unary(method, ...rest);
      if (method.name === "ListSnapshots") {
        const message = reply.message as unknown as ListSnapshotsResponse;
        for (const snapshot of message.snapshots) {
          snapshot.resources = {
            ...snapshot.resources!,
            vcpuCount: 4,
            memoryMib: 8192n,
            diskGib: 40n,
          };
          snapshot.networkMode = NetworkMode.NONE;
        }
      }
      return reply;
    },
  };
}

async function openForm(transport: Transport) {
  renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
  });
  await settle(60);
  return within(
    await screen.findByRole("dialog", { name: "Create a sandbox" }),
  );
}

async function chooseSnapshot(dialog: ReturnType<typeof within>) {
  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Source" }));
  });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("option", { name: /^Snapshot 0193a000…00b1 · / }),
    );
  });
}

const REQUIRES =
  "This snapshot holds memory state. A sandbox restores it only on the device that took the snapshot, with these settings: ";
const MISMATCH =
  "The current settings or device do not match, so the sandbox starts from the snapshot disk and does not restore memory state.";

test("a memory snapshot shows the settings that restore it and warns about the form defaults", async () => {
  const dialog = await openForm(transportWithLargeSnapshot());
  expect(dialog.queryByText(MISMATCH)).toBeNull();

  await chooseSnapshot(dialog);

  expect(
    dialog.getByText(
      `${REQUIRES}4 vCPUs, 8192 MiB memory, 40 GiB disk, network: No network.`,
    ),
  ).toBeTruthy();
  // The defaults are 2 vCPUs, 4096 MiB and outbound access.
  expect(dialog.getByText(MISMATCH)).toBeTruthy();
});

test("the warning goes away once the settings match", async () => {
  const dialog = await openForm(transportWithLargeSnapshot());
  await chooseSnapshot(dialog);
  expect(dialog.getByText(MISMATCH)).toBeTruthy();

  for (const [label, value] of [
    ["vCPUs", "4"],
    ["Memory (MiB)", "8192"],
    ["Disk (GiB)", "40"],
  ]) {
    await act(async () => {
      fireEvent.change(dialog.getByLabelText(label), { target: { value } });
      fireEvent.blur(dialog.getByLabelText(label));
    });
  }
  expect(dialog.getByText(MISMATCH)).toBeTruthy();

  await act(async () => {
    fireEvent.click(dialog.getByRole("combobox", { name: "Network" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name: "No network" }));
  });
  await waitFor(() => expect(dialog.queryByText(MISMATCH)).toBeNull());
  expect(dialog.getByText(new RegExp(`^${REQUIRES}`))).toBeTruthy();
});

test("a source without memory state shows neither the settings nor the warning", async () => {
  const dialog = await openForm(createMockTransport());
  expect(dialog.queryByText(new RegExp(`^${REQUIRES}`))).toBeNull();
  expect(dialog.queryByText(MISMATCH)).toBeNull();
});

test("a memory snapshot that matches the form shows the settings without a warning", async () => {
  const dialog = await openForm(createMockTransport());
  await chooseSnapshot(dialog);
  expect(
    dialog.getByText(
      `${REQUIRES}2 vCPUs, 4096 MiB memory, 20 GiB disk, network: Outbound.`,
    ),
  ).toBeTruthy();
  expect(dialog.queryByText(MISMATCH)).toBeNull();
});

test("the warning follows typed resource values that differ, including a retained zero", async () => {
  const dialog = await openForm(createMockTransport());
  await chooseSnapshot(dialog);
  expect(dialog.queryByText(MISMATCH)).toBeNull();

  const vcpus = dialog.getByLabelText("vCPUs");
  await act(async () => {
    fireEvent.change(vcpus, { target: { value: "0" } });
    fireEvent.blur(vcpus);
  });
  expect((vcpus as HTMLInputElement).value).toBe("0");
  expect(dialog.getByText(MISMATCH)).toBeTruthy();

  await act(async () => {
    fireEvent.change(vcpus, { target: { value: "3" } });
    fireEvent.blur(vcpus);
  });
  expect(dialog.getByText(MISMATCH)).toBeTruthy();

  await act(async () => {
    fireEvent.change(vcpus, { target: { value: "2" } });
    fireEvent.blur(vcpus);
  });
  expect(dialog.queryByText(MISMATCH)).toBeNull();

  for (const [label, matching] of [
    ["Memory (MiB)", "4096"],
    ["Disk (GiB)", "20"],
  ]) {
    const field = dialog.getByLabelText(label);
    await act(async () => {
      fireEvent.change(field, { target: { value: "0" } });
      fireEvent.blur(field);
    });
    expect((field as HTMLInputElement).value).toBe("0");
    expect(dialog.getByText(MISMATCH)).toBeTruthy();
    await act(async () => {
      fireEvent.change(field, { target: { value: matching } });
      fireEvent.blur(field);
    });
    expect(dialog.queryByText(MISMATCH)).toBeNull();
  }
});

test("a memory snapshot whose device was removed always warns, even when the settings match", async () => {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const reply = await mock.unary(method, ...rest);
      if (method.name === "ListSnapshots") {
        const message = reply.message as unknown as ListSnapshotsResponse;
        // The control plane clears the device ID of a snapshot when its device
        // is removed, so the snapshot has no device that can restore it.
        for (const snapshot of message.snapshots) snapshot.deviceId = "";
      }
      return reply;
    },
  };
  const dialog = await openForm(transport);
  await chooseSnapshot(dialog);
  expect(
    dialog.getByText(
      `${REQUIRES}2 vCPUs, 4096 MiB memory, 20 GiB disk, network: Outbound.`,
    ),
  ).toBeTruthy();
  expect(dialog.getByText(MISMATCH)).toBeTruthy();
});
