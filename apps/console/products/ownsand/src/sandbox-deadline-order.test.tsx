// SPDX-License-Identifier: Apache-2.0
// The idle and maximum deadlines of a running sandbox within one minute must
// show which deadline expires first, including an exact tie.
import { clone } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import type { ListDevicesResponse } from "@delino/ownsand-protos/v1/device_pb";
import {
  type ListSandboxesResponse,
  SandboxSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import deMessages from "../i18n/messages/de.json";
import enMessages from "../i18n/messages/en.json";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const MESSAGES = { en: enMessages, de: deMessages };

const ROWS = [
  [
    "0193a000-0000-7000-8000-000000000f01",
    "2027-01-15T17:00:03Z",
    "2027-01-15T17:00:58Z",
  ],
  [
    "0193a000-0000-7000-8000-000000000f02",
    "2027-01-15T17:00:58Z",
    "2027-01-15T17:00:03Z",
  ],
  [
    "0193a000-0000-7000-8000-000000000f03",
    "2027-01-15T17:00:30Z",
    "2027-01-15T17:00:30Z",
  ],
  [
    "0193a000-0000-7000-8000-000000000f04",
    "2027-01-15T17:00:58Z",
    "2027-01-15T17:01:03Z",
  ],
] as const;

const originalTz = process.env.TZ;

beforeEach(() => {
  process.env.TZ = "UTC";
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  if (originalTz === undefined) {
    delete process.env.TZ;
  } else {
    process.env.TZ = originalTz;
  }
  cleanup();
  window.sessionStorage.clear();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

/** The localized deadline text for `iso` in the browser timezone. */
function expectedTime(
  lang: "en" | "de",
  iso: string,
  seconds: boolean,
): string {
  const date = new Date(iso);
  const local = date.toLocaleString(lang, {
    dateStyle: "medium",
    timeStyle: seconds ? "medium" : "short",
  });
  const offset = new Intl.DateTimeFormat(lang, { timeZoneName: "shortOffset" })
    .formatToParts(date)
    .find((part) => part.type === "timeZoneName")?.value;
  return `${local} ${offset}`;
}

/**
 * The mock control plane with one device and four running sandboxes whose
 * idle and maximum deadlines fall in the same minute or cross a minute
 * boundary.
 */
function deadlineTransport(): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "ListDevices") {
        const response = await mock.unary(method, ...rest);
        const { devices } = response.message as ListDevicesResponse;
        return {
          ...response,
          message: {
            ...response.message,
            devices: devices.filter(
              (device) => device.deviceId === MOCK_IDS.buildBox,
            ),
            nextPageToken: "",
          },
        } as typeof response;
      }
      if (method.name === "ListSandboxes") {
        const response = await mock.unary(method, ...rest);
        const { sandboxes } = response.message as ListSandboxesResponse;
        const base = sandboxes[0];
        if (base === undefined) throw new Error("mock has no sandbox");
        return {
          ...response,
          message: {
            ...response.message,
            sandboxes: ROWS.map(([sandboxId, idle, max]) => {
              const sandbox = clone(SandboxSchema, base);
              sandbox.sandboxId = sandboxId;
              sandbox.deviceId = MOCK_IDS.buildBox;
              sandbox.state = SandboxState.RUNNING;
              sandbox.idleDeadline = timestampFromDate(new Date(idle));
              sandbox.maxDeadline = timestampFromDate(new Date(max));
              sandbox.labels = {};
              return sandbox;
            }),
            nextPageToken: "",
          },
        } as typeof response;
      }
      return mock.unary(method, ...rest);
    },
  };
}

for (const lang of ["en", "de"] as const) {
  test(
    `shows the order of idle and maximum deadlines within one minute (${lang})`,
    async () => {
      const initial = await loadInitialLanguage([lang]);
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport: deadlineTransport(),
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });
      const region = await screen.findByRole(
        "region",
        { name: MESSAGES[lang]["sandboxes.table.label"] },
        WAIT,
      );
      const table = region.querySelector<HTMLTableElement>("table");
      expect(table).not.toBeNull();
      await waitFor(
        () =>
          expect(table!.querySelectorAll("tbody tr")).toHaveLength(ROWS.length),
        WAIT,
      );
      const rows = Array.from(table!.querySelectorAll<HTMLElement>("tbody tr"));
      for (const [index, [, idle, max]] of ROWS.entries()) {
        const row = rows[index]!;
        const cells = within(row).getAllByRole("cell");
        const idleCell = cells[4]!;
        const maxCell = cells[5]!;
        const idleText = expectedTime(lang, idle, true);
        const maxText = expectedTime(lang, max, true);
        expect(idleCell.textContent).toBe(idleText);
        expect(maxCell.textContent).toBe(maxText);
        expect(within(row).getAllByRole("cell", { name: idleText })).toContain(
          idleCell,
        );
        expect(within(row).getAllByRole("cell", { name: maxText })).toContain(
          maxCell,
        );
        expect(idleCell.getAttribute("data-label")).toBe(
          MESSAGES[lang]["sandboxes.table.idleDeadline"],
        );
        expect(maxCell.getAttribute("data-label")).toBe(
          MESSAGES[lang]["sandboxes.table.maxDeadline"],
        );
        const idleTime = idleCell.querySelector("time");
        const maxTime = maxCell.querySelector("time");
        expect(idleTime?.textContent).toBe(idleText);
        expect(maxTime?.textContent).toBe(maxText);
        expect(idleTime?.getAttribute("dateTime")).toBe(
          new Date(idle).toISOString(),
        );
        expect(maxTime?.getAttribute("dateTime")).toBe(
          new Date(max).toISOString(),
        );
      }
      // Row 1: idle expires first. Row 2: maximum expires first. Row 3: tie.
      // Row 4: the deadlines cross a minute boundary and still stay distinct.
      expect(rows[0]!.querySelectorAll("time")[0]!.textContent).not.toBe(
        rows[0]!.querySelectorAll("time")[1]!.textContent,
      );
      expect(rows[1]!.querySelectorAll("time")[0]!.textContent).not.toBe(
        rows[1]!.querySelectorAll("time")[1]!.textContent,
      );
      expect(rows[2]!.querySelectorAll("time")[0]!.textContent).toBe(
        rows[2]!.querySelectorAll("time")[1]!.textContent,
      );
      expect(rows[3]!.querySelectorAll("time")[0]!.textContent).not.toBe(
        rows[3]!.querySelectorAll("time")[1]!.textContent,
      );
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );
}
