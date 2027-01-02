// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/sandrun-protos/v1/common_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  DeviceCapacitySchema,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { shortIdText } from "delino-ui/short-id";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

beforeEach(beforeEachConsoleTest);
afterEach(async () => {
  await afterEachConsoleTest();
  rstest.restoreAllMocks();
});

const FIRST_DEVICE_ID = "0193a000-0000-7000-8000-0000000000a1";
const SECOND_DEVICE_ID = "0193a000-0000-7000-8000-0000000000a2";

function installMatchMedia(mobile: boolean) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? mobile : false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
}

function device(ownsandDeviceId: string, allocatedVcpus: bigint) {
  return create(DeviceCapacitySchema, {
    ownsandDeviceId,
    name: "Build node",
    state: DeviceState.ONLINE,
    hostOs: "linux",
    arch: "amd64",
    limits: {
      vcpuCount: 128,
      memoryMib: 131072n,
      diskGib: 512n,
      vcpuOvercommitPercent: 100,
    },
    effectiveVcpuLimit: 128n,
    allocation: {
      vcpuCount: allocatedVcpus,
      memoryMib: 1024n,
      diskGib: 4n,
    },
    runners: [],
    delegatedRunners: [],
  });
}

function untilAbort(signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    if (signal.aborted) resolve();
    else signal.addEventListener("abort", () => resolve(), { once: true });
  });
}

function capacityTransport(): Transport {
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [device(FIRST_DEVICE_ID, 32n), device(SECOND_DEVICE_ID, 128n)],
      }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        yield { event: { case: "snapshotComplete", value: {} } };
        await untilAbort(signal);
      },
    });
    routes.service(RunnerProfileService, {
      listRunnerProfiles: () => ({ profiles: [], nextPageToken: "" }),
    });
  });
  const mock = createMockTransport();
  const handled = new Set([
    WorkService.method.getCapacity.name,
    RunnerProfileService.method.listRunnerProfiles.name,
  ]);
  return {
    ...mock,
    unary: (method, ...rest) =>
      (handled.has(method.name) ? router : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === WorkService.method.watchQueue.name
        ? router
        : mock
      ).stream(method, ...rest),
  };
}

test.each([false, true])(
  "shows a device identifier for duplicate device names (mobile cards: %s)",
  async (mobile) => {
    if (mobile) installMatchMedia(true);
    renderConsole(`/orgs/${MOCK_IDS.acme}`, {
      transport: capacityTransport(),
    });

    const devices = await screen.findByRole(mobile ? "list" : "table", {
      name: "Devices",
    });
    const rows = within(devices)
      .getAllByText("Build node")
      .map((name) => name.closest(mobile ? "li" : "tr")!);
    expect(rows).toHaveLength(2);
    expect(new Set(rows).size).toBe(2);

    const firstRow = rows.find(
      (row) => within(row).queryByText(shortIdText(FIRST_DEVICE_ID)) !== null,
    );
    const secondRow = rows.find(
      (row) => within(row).queryByText(shortIdText(SECOND_DEVICE_ID)) !== null,
    );
    expect(firstRow).toBeTruthy();
    expect(secondRow).toBeTruthy();
    expect(within(firstRow!).getByTitle(FIRST_DEVICE_ID)).toBeTruthy();
    expect(within(secondRow!).getByTitle(SECOND_DEVICE_ID)).toBeTruthy();
    expect(within(firstRow!).getByText("32 of 128")).toBeTruthy();
    expect(within(secondRow!).getByText("128 of 128")).toBeTruthy();
  },
);
