// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { type Transport } from "@connectrpc/connect";
import {
  GuestOs,
  Priority,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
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

function renderPage(path: string, transport: Transport) {
  window.history.replaceState(null, "", path);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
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

const card = (label: string) =>
  screen.getByText(label).closest(".dui-stat-card")?.textContent;

describe("work summary loaded-only labels", () => {
  test("labels Requests summary cards while more pages remain", async () => {
    // The default Acme fixtures include one RUNNING request after the queued
    // fixtures, so the first page holds only queued requests.
    const requests = Array.from({ length: 50 }, (_, index) => ({
      requestId: `0193b000-0000-7000-8000-${(0x100 + index)
        .toString(16)
        .padStart(12, "0")}`,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      sourceKey: `queued fixture ${index}`,
      state: RequestState.QUEUED,
      priority: Priority.HIGH,
      queuedAt: timestampFromMs(Date.now() - 3_600_000 - index * 1000),
    }));
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests,
        },
      ],
    });
    renderPage(`/orgs/${MOCK_IDS.acme}/requests`, transport);
    await screen.findByRole("table", { name: "Requests" });

    await waitFor(() => {
      expect(card("Queued requests")).toBe(
        "Queued requests50Loaded requests only",
      );
      expect(card("Running requests")).toBe(
        "Running requests0Loaded requests only",
      );
    });
    expect(screen.getAllByText("Loaded requests only")).toHaveLength(6);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    });
    await waitFor(() => {
      expect(card("Running requests")).toBe("Running requests1");
    });
    expect(card("Queued requests")).toBe("Queued requests52");
    expect(screen.queryByText("Loaded requests only")).toBeNull();
  });

  test("labels Runners summary cards while more pages remain", async () => {
    // The default Acme fixtures include one BUSY runner after the warm
    // fixtures, so the first page holds only warm runners.
    const runners = Array.from({ length: 50 }, (_, index) => ({
      runnerId: `0193b000-0000-7000-8000-${(1 + index)
        .toString(16)
        .padStart(12, "0")}`,
      runnerProfileId: MOCK_IDS.linuxProfile,
      kind: WorkloadKind.GITHUB_JOB,
      guestOs: GuestOs.LINUX,
      state: RunnerState.WARM,
      createdAt: timestampFromMs(Date.now() - 60_000 - index * 1000),
    }));
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          runners,
        },
      ],
    });
    renderPage(`/orgs/${MOCK_IDS.acme}/runners`, transport);
    await screen.findByRole("table", { name: "Runners" });

    await waitFor(() => {
      expect(card("Busy runners")).toBe("Busy runners0Loaded runners only");
      expect(card("Warm runners")).toBe("Warm runners50Loaded runners only");
    });
    expect(screen.getAllByText("Loaded runners only")).toHaveLength(4);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    });
    await waitFor(() => {
      expect(card("Busy runners")).toBe("Busy runners1");
    });
    expect(card("Warm runners")).toBe("Warm runners51");
    expect(screen.queryByText("Loaded runners only")).toBeNull();
  });
});
