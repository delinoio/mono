// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/sandrun-protos/v1/common_pb";
import {
  DeviceCapacitySchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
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
