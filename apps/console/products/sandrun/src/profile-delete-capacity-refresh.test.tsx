// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  DeviceState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  DeviceCapacitySchema,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

const DEVICE_ID = MOCK_IDS.linuxDevice;

function device(allocated: boolean) {
  return create(DeviceCapacitySchema, {
    ownsandDeviceId: DEVICE_ID,
    name: "build-box",
    state: DeviceState.ONLINE,
    hostOs: "linux",
    arch: "amd64",
    limits: {
      vcpuCount: 8,
      memoryMib: 8192n,
      diskGib: 100n,
      vcpuOvercommitPercent: 100,
    },
    effectiveVcpuLimit: 8n,
    allocation: allocated
      ? { vcpuCount: 1n, memoryMib: 1024n, diskGib: 64n }
      : { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
    runners: allocated
      ? [{ state: RunnerState.WAITING_FOR_WORK, count: 1 }]
      : [],
    delegatedRunners: [],
  });
}

async function deviceRow(): Promise<HTMLElement> {
  const table = await screen.findByRole("table", { name: "Devices" });
  return within(table).getByText("build-box").closest("tr")!;
}

function expectUsage(
  row: HTMLElement,
  usage: { vcpus: string; memory: string; disk: string; runners: string },
) {
  expect(within(row).getByText(usage.vcpus)).toBeTruthy();
  expect(within(row).getByText(usage.memory)).toBeTruthy();
  expect(within(row).getByText(usage.disk)).toBeTruthy();
  expect(within(row).getAllByRole("cell").at(-1)!.textContent).toBe(
    usage.runners,
  );
}

/**
 * Opens Overview, deletes the profile or the runner that retires the idle
 * runner, then returns to Overview within the fresh cache window. The queue
 * stream and capacity read report the retired runner and released allocation
 * after the deletion.
 */
test.each([
  ["runner profile deletion", "profiles"],
  ["direct runner deletion", "runners"],
] as const)("refreshes device capacity after %s", async (_name, source) => {
  const mock = createMockTransport();
  const state = { retired: false, capacityReads: 0 };
  const runner = {
    runnerId: MOCK_IDS.warmRunner,
    organizationId: MOCK_IDS.acme,
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    state: RunnerState.WAITING_FOR_WORK,
    ownsandDeviceId: DEVICE_ID,
  };
  const stream = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => {
        state.capacityReads += 1;
        return { devices: [device(!state.retired)] };
      },
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        if (!state.retired) {
          yield { event: { case: "runner", value: runner } };
        }
        yield { event: { case: "snapshotComplete", value: {} } };
        if (!signal.aborted) {
          await new Promise<void>((resolve) => {
            signal.addEventListener("abort", () => resolve(), { once: true });
          });
        }
      },
    });
  });
  const deletion =
    source === "profiles"
      ? RunnerProfileService.method.deleteRunnerProfile.name
      : WorkService.method.deleteRunner.name;
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === WorkService.method.getCapacity.name) {
        return stream.unary(method, ...args);
      }
      const response = await mock.unary(method, ...args);
      if (method.name === deletion) state.retired = true;
      return response;
    },
    stream: (method, ...args) =>
      (method.name === "WatchQueue" ? stream : mock).stream(method, ...args),
  };
  // Keep the overview capacity fresh for the whole test, so only the deletion
  // can make the reopened Overview read it again.
  renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport, staleTime: Infinity });

  const warmCard = () =>
    screen.getByRole("button", { name: /Warm runners/ }).textContent;
  await waitFor(() =>
    expect(
      screen.getByRole("status", { name: "Queue updates" }).textContent,
    ).toBe("Live"),
  );
  expect(warmCard()).toBe("Warm runners1");
  expectUsage(await deviceRow(), {
    vcpus: "1 of 8",
    memory: "1,024 of 8,192 MiB",
    disk: "64 of 100 GiB",
    runners: "1 (Waiting for work 1)",
  });
  expect(state.capacityReads).toBe(1);

  if (source === "profiles") {
    await click(screen.getByRole("link", { name: "Runner profiles" }));
    const list = await screen.findByRole("list", { name: "Runner profiles" });
    await click(
      within(list).getByRole("button", { name: "Delete linux-build" }),
    );
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete linux-build?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete profile" }));
    await waitFor(() =>
      expect(screen.queryByText(/^linux-build · /)).toBeNull(),
    );
  } else {
    await click(screen.getByRole("link", { name: "Runners" }));
    const row = await screen.findByRole("row", { name: /0193b000…00f2/ });
    await click(within(row).getByRole("button", { name: /^Delete runner / }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete this runner?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete runner" }));
    await waitFor(() =>
      expect(screen.queryByRole("row", { name: /0193b000…00f2/ })).toBeNull(),
    );
  }

  await click(screen.getByRole("link", { name: "Overview" }));
  await waitFor(() =>
    expect(
      screen.getByRole("status", { name: "Queue updates" }).textContent,
    ).toBe("Live"),
  );
  expect(warmCard()).toBe("Warm runners0");
  await waitFor(() => expect(state.capacityReads).toBe(2));
  expectUsage(await deviceRow(), {
    vcpus: "0 of 8",
    memory: "0 of 8,192 MiB",
    disk: "0 of 100 GiB",
    runners: "0",
  });
});
