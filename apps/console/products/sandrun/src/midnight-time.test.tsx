// SPDX-License-Identifier: Apache-2.0
// Pause and audit times in the last half millisecond before midnight stay on
// November 30 in both table and card layouts.
import { create } from "@bufbuild/protobuf";
import {
  type Timestamp,
  TimestampSchema,
  timestampFromMs,
} from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  DeviceState,
  GuestOs,
  RequestState,
} from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const DAY_SECONDS = BigInt(Date.UTC(2026, 10, 30, 23, 59, 59) / 1000);
// Seconds 23:59:59.999000, .999499, .999500 and .999999 as nanoseconds.
const PAUSE_NANOS = [
  999_000_000, 999_499_000, 999_500_000, 999_999_000,
] as const;
const NOV_30_MS = Date.UTC(2026, 10, 30, 23, 59, 59, 999);
const ISO_TIME = new Date(NOV_30_MS).toISOString();

/** The expected text for the date at the start of the last millisecond. */
function pausedDate(): string {
  return new Date(NOV_30_MS).toLocaleString("en", {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

function preciseDate(): string {
  return new Date(NOV_30_MS).toLocaleString("en", {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    second: "2-digit",
    timeZoneName: "short",
  });
}

const originalTz = process.env.TZ;

beforeEach(() => {
  beforeEachConsoleTest();
  process.env.TZ = "UTC";
});

afterEach(async () => {
  await afterEachConsoleTest();
  if (originalTz === undefined) {
    delete process.env.TZ;
  } else {
    process.env.TZ = originalTz;
  }
  rstest.restoreAllMocks();
});

function mockMobileLayout(matches: boolean) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? matches : false,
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

function atNanos(nanos: number): Timestamp {
  return create(TimestampSchema, { seconds: DAY_SECONDS, nanos });
}

function midnightTransport(): Transport {
  const base = createMockTransport({
    workFixtures: [
      {
        organizationId: MOCK_IDS.acme,
        devSessions: PAUSE_NANOS.map((nanos, index) => ({
          devSessionId: `019b0000-0000-7000-8000-00000000010${index}`,
          runnerProfileId: MOCK_IDS.linuxDevProfile,
          ownerUserId: MOCK_USER,
          label: `paused-${nanos}`,
          guestOs: GuestOs.LINUX,
          workspacePath: "/work",
          state: RequestState.PAUSED,
          queuedAt: timestampFromMs(Date.UTC(2026, 10, 30, 23, 50)),
          pausedAt: atNanos(nanos),
          deviceState: DeviceState.ONLINE,
        })),
      },
    ],
  });
  const events = PAUSE_NANOS.map((nanos, index) =>
    create(AuditEventSchema, {
      auditEventId: `019b0000-0000-7000-8000-00000000020${index}`,
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_PAUSED,
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId: `019b0000-0000-7000-8000-00000000010${index}`,
      subjectUserId: MOCK_USER,
      createTime: atNanos(nanos),
    }),
  );
  return {
    ...base,
    async unary(method, signal, timeoutMs, header, input, contextValues) {
      const response = await base.unary(
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      );
      if (method.name === AuditService.method.listAuditEvents.name) {
        const message = response.message as ListAuditEventsResponse;
        message.events = events;
        message.nextPageToken = "";
      }
      return response;
    },
  };
}

test.each([false, true])(
  "Dev Sessions shows pause times before midnight on November 30 (cards: %s)",
  async (mobile) => {
    mockMobileLayout(mobile);
    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
      transport: midnightTransport(),
    });
    const container = mobile
      ? await screen.findByRole("list", { name: "Dev sessions" })
      : await screen.findByRole("table", { name: "Dev sessions" });
    const expected = pausedDate();
    expect(expected).toBe("Nov 30, 2026, 11:59 PM");
    for (const nanos of PAUSE_NANOS) {
      const item = within(container)
        .getByText(`paused-${nanos}`)
        .closest(mobile ? "li" : "tr")!;
      expect(
        within(item as HTMLElement).getByText(`Paused: ${expected}`),
      ).toBeTruthy();
    }
  },
);

test.each([false, true])(
  "Audit shows times before midnight on November 30 (cards: %s)",
  async (mobile) => {
    mockMobileLayout(mobile);
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, {
      transport: midnightTransport(),
    });
    const container = mobile
      ? await screen.findByRole("list", { name: "Audit events" })
      : await screen.findByRole("table", { name: "Audit events" });
    const times = mobile
      ? within(container)
          .getAllByRole("listitem")
          .map((card) => card.querySelector("time"))
      : within(container)
          .getAllByRole("row")
          .slice(1)
          .map((row) => row.querySelector("time"));
    const expected = preciseDate();
    expect(expected).toBe("Nov 30, 2026, 11:59:59 PM UTC");
    expect(times).toHaveLength(PAUSE_NANOS.length);
    for (const time of times) {
      expect(time).not.toBeNull();
      expect(time!.textContent).toBe(expected);
      expect(time!.getAttribute("datetime")).toBe(ISO_TIME);
    }
  },
);
