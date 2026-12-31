// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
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
import { PAGE_SIZE } from "./api.ts";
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

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

function renderRequests(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/requests`);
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

describe("requests summary cards", () => {
  // Two Ended, one Canceled, one Failed and one Expired row must report
  // Ended = 2 and Failed = 1, not the combined terminal groups.
  test("counts ended and failed rows apart from canceled and expired", async () => {
    const now = Date.now();
    const endedAt = (seconds: number) => timestampFromMs(now + seconds * 1000);
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [
            {
              requestId: "resume-queued-fixture",
              sourceKey: "Resume queued fixture",
              state: RequestState.RESUME_QUEUED,
              queuedAt: endedAt(-300),
            },
            {
              requestId: "starting-fixture",
              sourceKey: "Starting fixture",
              state: RequestState.STARTING,
              queuedAt: endedAt(-200),
            },
            {
              requestId: "ended-fixture-1",
              sourceKey: "Ended fixture 1",
              state: RequestState.ENDED,
              queuedAt: endedAt(-500),
              endedAt: endedAt(-100),
            },
            {
              requestId: "ended-fixture-2",
              sourceKey: "Ended fixture 2",
              state: RequestState.ENDED,
              queuedAt: endedAt(-400),
              endedAt: endedAt(-90),
            },
            {
              requestId: "canceled-fixture",
              sourceKey: "Canceled fixture",
              state: RequestState.CANCELED,
              queuedAt: endedAt(-600),
              endedAt: endedAt(-80),
            },
            {
              requestId: "expired-fixture",
              sourceKey: "Expired fixture",
              state: RequestState.EXPIRED,
              queuedAt: endedAt(-700),
              endedAt: endedAt(-70),
            },
            {
              requestId: "failed-fixture",
              sourceKey: "Failed fixture",
              state: RequestState.FAILED,
              queuedAt: endedAt(-800),
              endedAt: endedAt(-60),
            },
          ],
        },
      ],
    });
    renderRequests(transport);
    const card = (label: string) =>
      screen.getByText(label).closest(".dui-stat-card")?.textContent;
    await screen.findByRole("table", { name: "Requests" });

    // The Queued and Running cards keep their combined active groups:
    // `RESUME_QUEUED` counts as queued and `STARTING` as running.
    await waitFor(() => {
      expect(card("Queued requests")).toBe("Queued requests3");
      expect(card("Running requests")).toBe("Running requests2");
    });

    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));
    await screen.findByRole("row", { name: /Expired fixture/ });

    // Default Acme fixtures also add one Ended request. Canceled and
    // Expired rows appear in no summary card.
    await waitFor(() => {
      expect(card("Ended requests")).toBe("Ended requests3");
      expect(card("Failed requests")).toBe("Failed requests1");
    });
  });

  test("labels counts as loaded rows until the last page loads", async () => {
    const mock = createMockTransport();
    const queued = Array.from({ length: PAGE_SIZE }, (_, index) => ({
      requestId: `queued-fixture-${index + 1}`,
      sourceKey: `Queued fixture ${index + 1}`,
      state: RequestState.QUEUED,
    }));
    const pages = createRouterTransport((router) => {
      router.service(WorkService, {
        listRequests(request) {
          return request.pageToken === ""
            ? { requests: queued, nextPageToken: "page-2" }
            : {
                requests: [
                  {
                    requestId: "running-fixture",
                    sourceKey: "Running fixture",
                    state: RequestState.RUNNING,
                  },
                ],
              };
        },
      });
    });
    const transport: Transport = {
      ...mock,
      unary: (method, ...args) =>
        (method.name === WorkService.method.listRequests.name
          ? pages
          : mock
        ).unary(method, ...args),
    };
    renderRequests(transport);
    const cardValue = (label: string) =>
      screen
        .getByText(label)
        .closest(".dui-stat-card")
        ?.querySelector(".dui-stat-value")?.textContent;

    await screen.findByRole("table", { name: "Requests" });
    await waitFor(() => {
      expect(cardValue("Queued requests")).toBe("50");
      expect(cardValue("Running requests")).toBe("0");
    });
    expect(screen.getAllByText("Loaded requests only")).toHaveLength(4);

    await click(screen.getByRole("button", { name: "Show more" }));
    await waitFor(() => {
      expect(cardValue("Running requests")).toBe("1");
      expect(screen.queryByText("Loaded requests only")).toBeNull();
    });
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });
});
