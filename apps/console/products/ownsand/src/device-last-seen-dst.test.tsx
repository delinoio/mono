// SPDX-License-Identifier: Apache-2.0
// A device whose last-seen time falls in the repeated hour of a daylight
// saving change must stay distinct from the other occurrence of that hour.
import { clone } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
import { type Device, DeviceSchema } from "@delino/ownsand-protos/v1/device_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { focusManager } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import germanMessages from "../i18n/messages/de.json";
import englishMessages from "../i18n/messages/en.json";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const PATH = `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.studioMac}`;
const MESSAGES = { en: englishMessages, de: germanMessages };

// The successive reads of GetDevice run through the repeated local hour in
// America/Los_Angeles on November 1, 2026: 1:30 and 1:59 PDT, then 1:00 and
// 1:30 PST.
const TIMES = [
  "2026-11-01T08:30:00Z",
  "2026-11-01T08:59:00Z",
  "2026-11-01T09:00:00Z",
  "2026-11-01T09:30:00Z",
].map((iso) => new Date(iso));

const originalTz = process.env.TZ;

beforeEach(() => {
  process.env.TZ = "America/Los_Angeles";
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  if (originalTz === undefined) {
    delete process.env.TZ;
  } else {
    process.env.TZ = originalTz;
  }
  cleanup();
  focusManager.setFocused(undefined);
  window.localStorage.clear();
  window.sessionStorage.clear();
  document.documentElement.lang = "en";
});

/**
 * The mock control plane, except that each GetDevice read returns the
 * Offline studio Mac with the next last-seen time of the sequence.
 */
function advancingLastSeenTransport(times: readonly Date[]) {
  const mock = createMockTransport();
  let reads = 0;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name !== "GetDevice") return response;
      const message = response.message as { device?: Device };
      const index = Math.min(reads, times.length - 1);
      reads += 1;
      const device =
        message.device === undefined
          ? undefined
          : clone(DeviceSchema, message.device);
      if (device !== undefined) {
        device.state = DeviceState.OFFLINE;
        device.lastSeenTime = timestampFromDate(times[index]!);
      }
      return {
        ...response,
        message: { ...message, device } as unknown as typeof response.message,
      };
    },
  };
  return { transport, reads: () => reads };
}

/** The time text for `iso` in the browser language and timezone. */
function expectedTime(lang: "en" | "de", iso: string): string {
  const date = new Date(iso);
  const local = date.toLocaleString(lang, {
    dateStyle: "medium",
    timeStyle: "short",
  });
  const offset = new Intl.DateTimeFormat(lang, { timeZoneName: "shortOffset" })
    .formatToParts(date)
    .find((part) => part.type === "timeZoneName")?.value;
  return `${local} ${offset}`;
}

function headingDescription(): string {
  const header = screen.getByRole("heading", { level: 1 }).closest("header");
  return header?.querySelector("p")?.textContent ?? "";
}

function lastSeenDetail(lang: "en" | "de"): string {
  const term = screen.getByText(MESSAGES[lang]["device.details.lastSeen"], {
    selector: "dt",
  });
  return term.parentElement?.querySelector("dd")?.textContent ?? "";
}

for (const lang of ["en", "de"] as const) {
  test(
    `shows offsets that distinguish the repeated local hour in the heading and details (${lang})`,
    async () => {
      const { transport } = advancingLastSeenTransport(TIMES);
      const initial = await loadInitialLanguage([lang]);
      renderConsole(PATH, {
        transport,
        wrap: (console) => (
          <I18nProvider initial={initial}>{console}</I18nProvider>
        ),
      });
      await screen.findByRole(
        "heading",
        { level: 1, name: "studio-mac" },
        WAIT,
      );
      const label = MESSAGES[lang]["device.details.lastSeen"];
      const shown: string[] = [];
      for (let index = 0; index < TIMES.length; index += 1) {
        if (index > 0) {
          await act(async () => {
            focusManager.setFocused(false);
            focusManager.setFocused(true);
          });
        }
        const want = expectedTime(lang, TIMES[index]!.toISOString());
        await waitFor(() => expect(lastSeenDetail(lang)).toBe(want), WAIT);
        expect(headingDescription()).toContain(`${label}: ${want}`);
        shown.push(lastSeenDetail(lang));
      }
      // The first and last reads show the same local clock time (1:30 AM in
      // English, 01:30 in German), which only the offset tells apart.
      const firstLocal = new Date(TIMES[0]!).toLocaleString(lang, {
        dateStyle: "medium",
        timeStyle: "short",
      });
      const lastLocal = new Date(TIMES[3]!).toLocaleString(lang, {
        dateStyle: "medium",
        timeStyle: "short",
      });
      expect(lastLocal).toBe(firstLocal);
      expect(shown[0]).not.toBe(shown[3]);
      expect(new Set(shown).size).toBe(TIMES.length);
    },
    TIMES.length * WAIT.timeout + TEST_SETUP_MS,
  );
}
