// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { AuditAction, AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { afterEach, expect, rs, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

let queryClient: QueryClient | undefined;

afterEach(async () => {
  cleanup();
  rs.restoreAllMocks();
  window.sessionStorage.clear();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function mockMobileLayout(matches: boolean) {
  rs.spyOn(window, "matchMedia").mockImplementation(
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

function repeatedAuditTransport() {
  const pageTokens: string[] = [];
  const events = ["event-1", "event-2", "event-3"].map((auditEventId) => ({
    auditEventId,
    action: AuditAction.DEV_SESSION_CREATED,
    targetId: auditEventId,
  }));
  const audit = createRouterTransport((router) => {
    router.service(AuditService, {
      listAuditEvents(req) {
        pageTokens.push(req.pageToken);
        return req.pageToken === ""
          ? { events, nextPageToken: "cursor-1" }
          : { events: [events[2]!], nextPageToken: req.pageToken };
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (method.name === AuditService.method.listAuditEvents.name
        ? audit
        : mock
      ).unary(method, ...args),
  };
  return { transport, pageTokens };
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

function renderAudit(transport: Transport) {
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
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

test.each([
  { layout: "table", mobile: false },
  { layout: "cards", mobile: true },
])(
  "stops an Audit continuation that repeats its cursor and event in $layout layout",
  async ({ mobile }) => {
    mockMobileLayout(mobile);
    const { transport, pageTokens } = repeatedAuditTransport();
    renderAudit(transport);

    if (mobile) {
      const list = await screen.findByRole("list", { name: "Audit events" });
      expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    } else {
      const table = await screen.findByRole("table", { name: "Audit events" });
      expect(within(table).getAllByRole("row")).toHaveLength(4);
    }

    // Click Show more whenever it remains. A repeated page must neither append
    // the duplicate event nor keep the continuation available.
    for (let attempt = 0; attempt < 2; attempt += 1) {
      const showMore = screen.queryByRole("button", { name: "Show more" });
      if (showMore === null) break;
      await click(showMore);
    }

    expect(pageTokens).toEqual(["", "cursor-1"]);
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    if (mobile) {
      const list = screen.getByRole("list", { name: "Audit events" });
      const cards = within(list).getAllByRole("listitem");
      expect(cards).toHaveLength(3);
      expect(new Set(cards.map((card) => card.textContent)).size).toBe(3);
    } else {
      const table = screen.getByRole("table", { name: "Audit events" });
      expect(within(table).getAllByRole("row")).toHaveLength(4);
    }
  },
);
