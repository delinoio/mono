// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";
import { afterEach, expect, rstest, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const BASE_MS = Date.UTC(2027, 0, 1, 21, 0, 0);
const EVENT_SECONDS = [15, 25, 35] as const;

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  window.sessionStorage.clear();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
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

/** Three audit events for the same user within one minute. */
function secondsApartAuditTransport(): Transport {
  const base = createMockTransport();
  const events = EVENT_SECONDS.map((seconds) =>
    create(AuditEventSchema, {
      auditEventId: `019b0000-0000-7000-8000-0000000000${seconds}`,
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId: MOCK_IDS.queuedDev,
      subjectUserId: MOCK_USER,
      createTime: timestampFromMs(BASE_MS + seconds * 1000),
    }),
  ).toReversed();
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

function renderAudit() {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/audit`);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  queryClient = client;
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={secondsApartAuditTransport()}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

function shortZoneName(date: Date): string {
  const part = new Intl.DateTimeFormat("en", {
    timeZoneName: "short",
  })
    .formatToParts(date)
    .find((candidate) => candidate.type === "timeZoneName");
  expect(part).toBeDefined();
  return part!.value;
}

function expectPreciseAuditTimes(times: string[]) {
  expect(times).toHaveLength(EVENT_SECONDS.length);
  expect(new Set(times).size).toBe(EVENT_SECONDS.length);
  // The Audit page lists events newest first.
  for (const [index, seconds] of [...EVENT_SECONDS].reverse().entries()) {
    const date = new Date(BASE_MS + seconds * 1000);
    const second = String(seconds).padStart(2, "0");
    const text = times[index]!;
    expect(text).toMatch(new RegExp(`:\\d{2}:${second}(?:\\s|$)`));
    expect(text).toContain(shortZoneName(date));
  }
}

test("the Audit table shows precise times for events seconds apart", async () => {
  mockMobileLayout(false);
  renderAudit();
  const table = await screen.findByRole("table", { name: "Audit events" });
  const times = within(table)
    .getAllByRole("row")
    .slice(1)
    .map(
      (row) => within(row).getAllByRole("cell")[0]!.textContent?.trim() ?? "",
    );
  expectPreciseAuditTimes(times);
});

test("the Audit cards show precise times for events seconds apart", async () => {
  mockMobileLayout(true);
  renderAudit();
  const list = await screen.findByRole("list", { name: "Audit events" });
  await act(async () => {});
  const times = within(list)
    .getAllByRole("listitem")
    .map((card) => card.querySelector("time")?.textContent?.trim() ?? "");
  expectPreciseAuditTimes(times);
});
