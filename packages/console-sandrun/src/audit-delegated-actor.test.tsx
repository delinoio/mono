// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rstest, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import {
  AUDIT_SERVICE_CLIENT_ID,
  delegatedAuditTransport,
} from "../e2e/audit-delegated-fixture.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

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
        transport={delegatedAuditTransport(createMockTransport())}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

/** Expects the delegated event to show its service and no other event to. */
function expectOnlyDelegatedEventNamesService(rows: HTMLElement[]) {
  const delegated = rows.filter((row) =>
    within(row).queryByText(AUDIT_SERVICE_CLIENT_ID),
  );
  expect(delegated).toHaveLength(1);
  // The service ID is full visible text with its label, not a hover title.
  expect(delegated[0]!.textContent).toContain(
    `via service ${AUDIT_SERVICE_CLIENT_ID}`,
  );
  const direct = rows.filter((row) => !delegated.includes(row));
  expect(direct.length).toBeGreaterThan(1);
  for (const row of direct) {
    expect(row.textContent).not.toContain("via service");
  }
  // An API key event keeps its own suffix and names no service.
  const keyed = rows.filter((row) => row.textContent?.includes("with API key"));
  expect(keyed).toHaveLength(1);
  expect(keyed[0]!.textContent).not.toContain("via service");
}

test("the Audit table names the service of a delegated event", async () => {
  mockMobileLayout(false);
  renderAudit();
  const table = await screen.findByRole("table", { name: "Audit events" });
  const rows = within(table).getAllByRole("row").slice(1);
  expectOnlyDelegatedEventNamesService(rows);
});

test("the Audit cards name the service of a delegated event", async () => {
  mockMobileLayout(true);
  renderAudit();
  const list = await screen.findByRole("list", { name: "Audit events" });
  await act(async () => {});
  const cards = within(list).getAllByRole("listitem");
  expectOnlyDelegatedEventNamesService(cards);
});
