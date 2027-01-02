// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  DeviceState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DeviceCapacitySchema,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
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

function device(
  ownsandDeviceId: string,
  name: string,
  allocation: {
    vcpuCount: bigint;
    memoryMib: bigint;
    diskGib: bigint;
  },
) {
  return create(DeviceCapacitySchema, {
    ownsandDeviceId,
    name,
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
    allocation,
  });
}

function capacityTransport(): Transport {
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      getCapacity: () => ({
        devices: [
          device("light-device", "light-box", {
            vcpuCount: 1n,
            memoryMib: 1024n,
            diskGib: 4n,
          }),
          device("idle-device", "idle-box", {
            vcpuCount: 0n,
            memoryMib: 0n,
            diskGib: 0n,
          }),
          device("half-device", "half-box", {
            vcpuCount: 64n,
            memoryMib: 65536n,
            diskGib: 256n,
          }),
        ],
      }),
    });
  });
  const mock = createMockTransport();
  return {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === WorkService.method.getCapacity.name
        ? router
        : mock
      ).unary(method, ...rest),
  };
}

function meterWidths(container: HTMLElement): string[] {
  return Array.from(container.querySelectorAll<HTMLElement>(".meter-fill")).map(
    (fill) => fill.style.width,
  );
}

function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>((settle) => {
    resolve = settle;
  });
  return { promise, resolve };
}

function untilAbort(signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    if (signal.aborted) resolve();
    else signal.addEventListener("abort", () => resolve(), { once: true });
  });
}

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

function forcedColorsDeclaration(selectorPattern: RegExp): string {
  const blocks = Array.from(
    css.matchAll(/@media \(forced-colors: active\) \{\n([\s\S]*?)\n\}/g),
    (match) => match[1]!,
  );
  for (const block of blocks) {
    for (const [, selectors, declarations] of block.matchAll(
      /(?:^|\n)\s*([^{}]+?)\s*\{([^{}]*)\}/g,
    )) {
      if (selectorPattern.test(selectors!)) return declarations!;
    }
  }
  return "";
}

test("keeps device usage meter fills visible against their tracks in forced colors", () => {
  const track = forcedColorsDeclaration(/\.meter-track\b/);
  const fill = forcedColorsDeclaration(/\.meter-fill(?![\w-])/);
  const high = forcedColorsDeclaration(/\.meter-fill\[data-high="true"\]/);
  expect(track).toMatch(/background:\s*Canvas\b/);
  expect(track).toMatch(/border:\s*1px solid CanvasText\b/);
  expect(fill).toMatch(/forced-color-adjust:\s*none\b/);
  expect(fill).toMatch(/background:\s*Highlight\b/);
  expect(high).toMatch(/background:\s*Highlight\b/);
});

test.each([false, true])(
  "refreshes device usage and runner counts when the live runner set changes (mobile cards: %s)",
  async (mobile) => {
    if (mobile) installMatchMedia(true);
    const started = deferred();
    const ended = deferred();
    let busy = false;
    let capacityReads = 0;
    const deviceId = MOCK_IDS.linuxDevice;
    const runner = {
      runnerId: "0193b000-0000-7000-8000-0000000000f1",
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      ownsandDeviceId: deviceId,
    };
    const queue = createRouterTransport((routes) => {
      routes.service(WorkService, {
        getCapacity: () => {
          capacityReads++;
          return {
            devices: [
              create(DeviceCapacitySchema, {
                ownsandDeviceId: deviceId,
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
                allocation: busy
                  ? { vcpuCount: 2n, memoryMib: 2048n, diskGib: 10n }
                  : { vcpuCount: 0n, memoryMib: 0n, diskGib: 0n },
                runners: busy ? [{ state: RunnerState.BUSY, count: 1 }] : [],
                delegatedRunners: [],
              }),
            ],
          };
        },
        async *watchQueue(
          _request,
          { signal },
        ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
          yield { event: { case: "snapshotComplete", value: {} } };
          await Promise.race([started.promise, untilAbort(signal)]);
          if (signal.aborted) return;
          busy = true;
          yield {
            event: {
              case: "runner",
              value: { ...runner, state: RunnerState.BUSY },
            },
          };
          yield { event: { case: "snapshotComplete", value: {} } };
          await Promise.race([ended.promise, untilAbort(signal)]);
          if (signal.aborted) return;
          busy = false;
          yield {
            event: {
              case: "runner",
              value: { ...runner, state: RunnerState.DELETED },
            },
          };
          yield { event: { case: "snapshotComplete", value: {} } };
          await untilAbort(signal);
        },
      });
    });
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      unary: (method, ...rest) =>
        (method.name === WorkService.method.getCapacity.name
          ? queue
          : mock
        ).unary(method, ...rest),
      stream: (method, ...rest) =>
        (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });

    const devices = await screen.findByRole(mobile ? "list" : "table", {
      name: "Devices",
    });
    const row = within(devices)
      .getByText("build-box")
      .closest(mobile ? "li" : "tr")!;
    const runnerCount = () =>
      mobile
        ? within(row).getByText("SandRun runners", { selector: "dt" })
            .nextElementSibling?.textContent
        : within(row).getAllByRole("cell").at(-1)!.textContent;
    const busyCard = () =>
      screen.getByRole("button", { name: /Busy runners/ }).textContent;
    await waitFor(() =>
      expect(
        screen.getByRole("status", { name: "Queue updates" }).textContent,
      ).toBe("Live"),
    );
    expect(runnerCount()).toBe("0");
    expect(within(row).getByText("0 of 8")).toBeTruthy();
    expect(within(row).getByText("0 of 8,192 MiB")).toBeTruthy();
    expect(within(row).getByText("0 of 100 GiB")).toBeTruthy();
    expect(busyCard()).toBe("Busy runners0");
    expect(capacityReads).toBe(1);

    started.resolve();
    await waitFor(() => expect(capacityReads).toBe(2));
    await waitFor(() => expect(runnerCount()).toBe("1 (Busy 1)"));
    expect(within(row).getByText("2 of 8")).toBeTruthy();
    expect(within(row).getByText("2,048 of 8,192 MiB")).toBeTruthy();
    expect(within(row).getByText("10 of 100 GiB")).toBeTruthy();
    expect(busyCard()).toBe("Busy runners1");

    ended.resolve();
    await waitFor(() => expect(capacityReads).toBe(3));
    await waitFor(() => expect(runnerCount()).toBe("0"));
    expect(within(row).getByText("0 of 8")).toBeTruthy();
    expect(within(row).getByText("0 of 8,192 MiB")).toBeTruthy();
    expect(within(row).getByText("0 of 100 GiB")).toBeTruthy();
    expect(busyCard()).toBe("Busy runners0");
  },
);

test.each([false, true])(
  "draws nonzero device usage below one percent (mobile cards: %s)",
  async (mobile) => {
    if (mobile) installMatchMedia(true);
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport: capacityTransport() });

    const devices = await screen.findByRole(mobile ? "list" : "table", {
      name: "Devices",
    });
    const row = (name: string) =>
      within(devices)
        .getByText(name)
        .closest(mobile ? "li" : "tr")!;

    expect(meterWidths(row("light-box"))).toEqual([
      "0.78125%",
      "0.78125%",
      "0.78125%",
    ]);
    expect(meterWidths(row("idle-box"))).toEqual(["0%", "0%", "0%"]);
    expect(meterWidths(row("half-box"))).toEqual(["50%", "50%", "50%"]);
  },
);
