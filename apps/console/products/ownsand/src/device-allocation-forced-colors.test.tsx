// SPDX-License-Identifier: Apache-2.0
// The device allocation meters draw their track and fill as backgrounds only.
// Forced colors replace both backgrounds with Canvas, so the CSS keeps the
// track outlined and the fill in the system highlight color, including the
// warning and danger ranges.
import { readFileSync } from "node:fs";
import { clone, create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  DeviceLimitsSchema,
  DeviceState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Device,
  DeviceAllocationSchema,
  DeviceSchema,
} from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen } from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const DEVICES_PATH = `/orgs/${MOCK_IDS.acme}/devices`;
const DETAIL_PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`;
const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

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

test("keeps device allocation bar tracks and fills visible in forced colors", () => {
  const track = forcedColorsDeclaration(/\.meter-bar-track\b/);
  const cellTrack = forcedColorsDeclaration(/\.cell-meter-track\b/);
  const fill = forcedColorsDeclaration(/\.meter-bar-fill(?![\w-])/);
  const warning = forcedColorsDeclaration(
    /\.meter-bar-fill\[data-tone="warning"\]/,
  );
  const danger = forcedColorsDeclaration(
    /\.meter-bar-fill\[data-tone="danger"\]/,
  );

  for (const declarations of [track, cellTrack]) {
    expect(declarations).toMatch(/background:\s*Canvas\b/);
    expect(declarations).toMatch(/border:\s*1px solid CanvasText\b/);
  }
  for (const declarations of [fill, warning, danger]) {
    expect(declarations).toMatch(/forced-color-adjust:\s*none\b/);
    expect(declarations).toMatch(/background:\s*Highlight\b/);
  }
});

/** Serves the build-box device with the reported allocation values. */
function allocationTransport(): Transport {
  const mock = createMockTransport();
  const replace = (device: Device): Device => {
    if (device.deviceId !== MOCK_IDS.buildBox) return device;
    const copy = clone(DeviceSchema, device);
    copy.state = DeviceState.ONLINE;
    copy.limits = create(DeviceLimitsSchema, {
      vcpuCount: 12,
      memoryMib: 4096n,
      diskGib: 100n,
      vcpuOvercommitPercent: 100,
    });
    copy.effectiveVcpuLimitCount = 12n;
    copy.allocation = create(DeviceAllocationSchema, {
      vcpuTotalCount: 6n,
      memoryMib: 3277n,
      diskGib: 93n,
    });
    return copy;
  };
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "ListDevices") {
        const message = response.message as { devices?: Device[] };
        return {
          ...response,
          message: {
            ...message,
            devices: message.devices?.map(replace),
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
                : replace(message.device),
          } as unknown as typeof response.message,
        };
      }
      return response;
    },
  };
}

function measuredFills(scope: ParentNode): Array<[string | null, string]> {
  return Array.from(scope.querySelectorAll<HTMLElement>(".meter-bar-fill")).map(
    (fill) => [fill.getAttribute("data-tone"), fill.style.width],
  );
}

const REPORTED_FILLS: Array<[string | null, string]> = [
  [null, "50%"],
  ["warning", "80%"],
  ["danger", "93%"],
];

describe("device allocation meters", () => {
  test("maps the reported allocation to the three fills in the device list", async () => {
    renderConsole(DEVICES_PATH, { transport: allocationTransport() });
    const link = await screen.findByRole("link", { name: "build-box-1" }, WAIT);
    const row = link.closest("tr");
    if (row === null) throw new Error("expected a device table row");
    expect(measuredFills(row)).toEqual(REPORTED_FILLS);
    expect(row.querySelectorAll(".cell-meter-track")).toHaveLength(3);
  });

  test("draws the reported allocation with all three fills on the device detail", async () => {
    renderConsole(DETAIL_PATH, { transport: allocationTransport() });
    const value = await screen.findByText("6 / 12", {}, WAIT);
    const grid = value.closest(".meter-grid");
    if (grid === null) throw new Error("expected the meter grid");
    expect(measuredFills(grid)).toEqual(REPORTED_FILLS);
    expect(grid.querySelectorAll(".meter-bar-track")).toHaveLength(3);
  });
});
