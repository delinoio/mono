// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const OWNER = MOCK_USER;
const OTHER_OWNER = "mock-user-nora";
const DEV_SESSION_A = "0193b000-0000-7000-8000-0000000000e9";
const DEV_SESSION_B = "0193b000-0000-7000-8000-0000000000ea";
const DEV_SESSION_C = "0193b000-0000-7000-8000-0000000000eb";
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function renderRequests(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/requests`);
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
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

function sourceText(table: HTMLElement, row: HTMLElement): string | undefined {
  const headers = within(table)
    .getAllByRole("columnheader")
    .map((header) => header.textContent);
  const index = headers.indexOf("Source");
  expect(index).toBeGreaterThanOrEqual(0);
  return within(row).getAllByRole("cell")[index]?.textContent;
}

describe("request source for dev sessions", () => {
  test("shows each owner on the same profile and falls back to the session ID", async () => {
    const common = {
      runnerProfileId: MOCK_IDS.devProfile,
      kind: WorkloadKind.DEV_SESSION,
      state: RequestState.QUEUED,
      priority: Priority.NORMAL,
      queuedAt: at,
    };
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [
            { ...common, requestId: DEV_SESSION_A, ownerUserId: OWNER },
            { ...common, requestId: DEV_SESSION_B, ownerUserId: OTHER_OWNER },
            { ...common, requestId: DEV_SESSION_C, ownerUserId: "" },
          ],
        },
      ],
    });
    renderRequests(transport);
    const table = await screen.findByRole("table", { name: "Requests" });
    const first = await screen.findByRole("row", { name: /0193b000…00e9/ });
    const second = screen.getByRole("row", { name: /0193b000…00ea/ });
    const ownerless = screen.getByRole("row", { name: /0193b000…00eb/ });

    expect(sourceText(table, first)).toBe(OWNER);
    expect(sourceText(table, second)).toBe(OTHER_OWNER);
    expect(sourceText(table, first)).not.toBe(sourceText(table, second));
    expect(sourceText(table, ownerless)).toBe(DEV_SESSION_C);
  });
});
