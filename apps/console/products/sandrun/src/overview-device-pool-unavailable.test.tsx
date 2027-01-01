// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const queryClients = new Set<QueryClient>();

afterEach(async () => {
  cleanup();
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    await queryClient.cancelQueries();
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    queryClient.clear();
  }
});

test("names OwnSand when the device pool is unavailable and keeps the live queue", async () => {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    unary: async (method, ...rest) => {
      if (
        method.parent === WorkService &&
        method.name === WorkService.method.getCapacity.name
      ) {
        throw new ConnectError(
          "OwnSand is unavailable; try again",
          Code.Unavailable,
        );
      }
      return mock.unary(method, ...rest);
    },
  };
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}`);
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
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.add(queryClient);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
  const queue = await screen.findByRole("table", {
    name: "Waiting requests",
  });
  const rows = within(queue).getAllByRole("row").slice(1);
  expect(rows.map((r) => r.children[2]!.textContent)).toEqual([
    "GitHub job",
    "Dev session",
  ]);
  const pool = within(
    await screen.findByRole("region", { name: "Device pool" }),
  );
  const alert = await pool.findByRole("alert");
  expect(alert.textContent).toContain("OwnSand is unavailable; try again");
  expect(alert.textContent).not.toContain("SandRun is not available right now");
});
