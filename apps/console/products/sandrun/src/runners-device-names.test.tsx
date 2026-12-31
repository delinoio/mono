// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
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

function renderRunners() {
  const mock = createMockTransport();
  const reads = { capacity: 0 };
  let capacityFailure: ConnectError | undefined;
  const transport: Transport = {
    ...mock,
    unary: async (method, ...rest) => {
      if (
        method.parent === WorkService &&
        method.name === WorkService.method.getCapacity.name
      ) {
        reads.capacity++;
        if (capacityFailure !== undefined) throw capacityFailure;
      }
      return mock.unary(method, ...rest);
    },
  };

  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/runners`);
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
  return {
    transport,
    queryClient,
    reads,
    fail(error: ConnectError | undefined) {
      capacityFailure = error;
    },
  };
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

const deviceShortId = "0193a000…00d1";
const deviceNameNotice = /^Could not load device names\./;

describe("Runners device names", () => {
  test("keeps runners visible and retries after a transient capacity failure", async () => {
    const fixture = renderRunners();
    fixture.fail(new ConnectError("capacity failed", Code.Internal));

    const table = await screen.findByRole("table", { name: "Runners" });
    expect(
      (await within(table).findAllByText(deviceShortId)).length,
    ).toBeGreaterThan(0);
    expect(within(table).queryByText("build-box")).toBeNull();

    const notice = (await screen.findByText(deviceNameNotice)).closest(
      "[role='alert']",
    ) as HTMLElement;
    expect(notice).not.toBeNull();
    expect(
      within(notice).getByText("Could not load device names."),
    ).toBeTruthy();

    fixture.fail(undefined);
    await click(within(notice).getByRole("button", { name: "Try again" }));

    await waitFor(() =>
      expect(within(table).queryAllByText("build-box").length).toBeGreaterThan(
        0,
      ),
    );
    expect(screen.queryByText(deviceNameNotice)).toBeNull();
    expect(within(table).queryAllByText(deviceShortId)).toHaveLength(0);
    expect(fixture.reads.capacity).toBe(2);
  });

  test("keeps the last device names when a refresh fails and retries", async () => {
    const fixture = renderRunners();
    await screen.findAllByText("build-box");

    const capacityKey = createConnectQueryKey({
      schema: WorkService.method.getCapacity,
      input: { organizationId: MOCK_IDS.acme },
      transport: fixture.transport,
      cardinality: "finite",
    });
    fixture.fail(new ConnectError("capacity unavailable", Code.Unavailable));
    await act(async () => {
      await fixture.queryClient.refetchQueries({ queryKey: capacityKey });
    });

    const table = await screen.findByRole("table", { name: "Runners" });
    expect(within(table).queryAllByText("build-box").length).toBeGreaterThan(0);
    expect(screen.queryByText(deviceNameNotice)).toBeNull();
    const alert = (await screen.findByText(/The last refresh failed/)).closest(
      "[role='alert']",
    ) as HTMLElement;
    expect(alert).not.toBeNull();
    expect(
      within(alert).getByText(/SandRun is not available right now/),
    ).toBeTruthy();

    fixture.fail(undefined);
    await click(within(alert).getByRole("button", { name: "Try again" }));

    await waitFor(() =>
      expect(screen.queryByText(/The last refresh failed/)).toBeNull(),
    );
    expect(within(table).queryAllByText("build-box").length).toBeGreaterThan(0);
    expect(fixture.reads.capacity).toBe(3);
  });
});
