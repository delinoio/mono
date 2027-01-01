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
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

const TARGETS = Array.from(
  { length: 50 },
  (_, index) =>
    `0193b000-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
);
const TARGET_34 = TARGETS[33]!;

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  window.sessionStorage.clear();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function installMatchMedia(initialMatches: boolean) {
  let matches = initialMatches;
  const listeners = new Set<(event: MediaQueryListEvent) => void>();
  rstest.spyOn(window, "matchMedia").mockImplementation((query) => {
    const isTarget = query === MOBILE_TABLE_QUERY;
    return {
      get matches() {
        return isTarget ? matches : false;
      },
      media: query,
      onchange: null,
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (isTarget && typeof listener === "function") {
          listeners.add(listener as (event: MediaQueryListEvent) => void);
        }
      },
      removeEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (isTarget && typeof listener === "function") {
          listeners.delete(listener as (event: MediaQueryListEvent) => void);
        }
      },
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    } as MediaQueryList;
  });
  return {
    setMatches(next: boolean) {
      matches = next;
      const event = {
        matches: next,
        media: MOBILE_TABLE_QUERY,
      } as MediaQueryListEvent;
      for (const listener of listeners) listener(event);
    },
  };
}

function longAuditTransport(): Transport {
  const base = createMockTransport();
  const events = TARGETS.map((targetId, index) =>
    create(AuditEventSchema, {
      auditEventId: `0193b100-0000-7000-8000-${String(index + 1).padStart(12, "0")}`,
      organizationId: MOCK_IDS.acme,
      action: AuditAction.DEV_SESSION_CREATED,
      actorUserId: MOCK_USER,
      targetKind: AuditTargetKind.DEV_SESSION,
      targetId,
      subjectUserId: MOCK_USER,
      createTime: timestampFromMs(Date.UTC(2027, 0, 2) - index * 1000),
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
  return render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={longAuditTransport()}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

test("keeps the focused audit copy control across the card breakpoint", async () => {
  const media = installMatchMedia(false);
  const writeText = rstest
    .spyOn(window.navigator.clipboard, "writeText")
    .mockResolvedValue(undefined);
  renderAudit();

  const table = await screen.findByRole("table", { name: "Audit events" });
  const tableCopy = within(table).getByRole("button", {
    name: `Copy Dev session ${TARGET_34}`,
  });
  act(() => {
    tableCopy.focus();
  });
  expect(document.activeElement).toBe(tableCopy);

  await act(async () => {
    media.setMatches(true);
  });
  await waitFor(() =>
    expect(screen.queryByRole("table", { name: "Audit events" })).toBeNull(),
  );
  const list = screen.getByRole("list", { name: "Audit events" });
  const cardCopy = within(list).getByRole("button", {
    name: `Copy Dev session ${TARGET_34}`,
  });
  expect(cardCopy).not.toBe(tableCopy);
  expect(document.activeElement).toBe(cardCopy);
  fireEvent.click(cardCopy);
  await waitFor(() => expect(writeText).toHaveBeenCalledWith(TARGET_34));

  await act(async () => {
    media.setMatches(false);
  });
  await waitFor(() =>
    expect(screen.queryByRole("list", { name: "Audit events" })).toBeNull(),
  );
  const tableAgain = screen.getByRole("table", { name: "Audit events" });
  const tableCopyAgain = within(tableAgain).getByRole("button", {
    name: `Copy Dev session ${TARGET_34}`,
  });
  expect(document.activeElement).toBe(tableCopyAgain);
  fireEvent.click(tableCopyAgain);
  await waitFor(() => expect(writeText).toHaveBeenCalledTimes(2));
  expect(writeText).toHaveBeenLastCalledWith(TARGET_34);
});
