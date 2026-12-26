// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { RunnerState } from "@delino/sandrun-protos/v1/common_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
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
    queryClient.clear();
  }
});

function renderConsole(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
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
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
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
}

test.each([
  ["warm and waiting-for-work runners", 2, 3, 0, "5"],
  ["only waiting-for-work runners", 0, 3, 0, "3"],
  ["only busy runners", 0, 0, 2, "0"],
  ["no runners", 0, 0, 0, "0"],
])(
  "counts the same warm runners as the Runners page with %s",
  async (_name, warm, waiting, busy, expected) => {
    const runners = [
      ...Array<RunnerState>(warm).fill(RunnerState.WARM),
      ...Array<RunnerState>(waiting).fill(RunnerState.WAITING_FOR_WORK),
      ...Array<RunnerState>(busy).fill(RunnerState.BUSY),
    ].map((state, index) => ({ runnerId: `runner-${index}`, state }));
    const router = createRouterTransport((routes) => {
      routes.service(WorkService, {
        listRunners: () => ({ runners }),
        async *watchQueue(
          _request,
          { signal },
        ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
          for (const value of runners) {
            yield { event: { case: "runner", value } };
          }
          yield { event: { case: "snapshotComplete", value: {} } };
          // Keep the stream open until the Overview page unmounts.
          if (!signal.aborted) {
            await new Promise<void>((resolve) => {
              signal.addEventListener("abort", () => resolve(), {
                once: true,
              });
            });
          }
        },
      });
    });
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      unary: (method, ...rest) =>
        (method.name === "ListRunners" ? router : mock).unary(method, ...rest),
      stream: (method, ...rest) =>
        (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, transport);
    const stateCount = (label: string) =>
      screen.getByText(label, { selector: "dt" }).nextElementSibling
        ?.textContent;
    const warmCard = await screen.findByRole("button", {
      name: /Warm runners/,
    });
    expect(warmCard.textContent).toBe(`Warm runners${expected}`);
    expect(
      screen.getByRole("button", { name: /Busy runners/ }).textContent,
    ).toBe(`Busy runners${busy}`);
    expect(stateCount("Warm")).toBe(`${warm}`);
    expect(stateCount("Waiting for work")).toBe(`${waiting}`);

    await act(async () => {
      fireEvent.click(warmCard);
    });
    await screen.findByRole("heading", { level: 1, name: "Runners" });
    await waitFor(() =>
      expect(
        screen.getByText("Warm runners").closest(".dui-stat-card")?.textContent,
      ).toBe(`Warm runners${expected}`),
    );
  },
);
