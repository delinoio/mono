// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { type Transport } from "@connectrpc/connect";
import {
  RequestState,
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
  test("counts every terminal state and follows the state filter", async () => {
    const now = Date.now();
    const at = (seconds: number) => timestampFromMs(now + seconds * 1000);
    // The default Acme fixture adds one Ended request. The other terminal
    // fixtures complete the page with one Canceled, one Expired and one
    // Failed row.
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [
            {
              requestId: "resume-queued-fixture",
              sourceKey: "Resume queued fixture",
              state: RequestState.RESUME_QUEUED,
              queuedAt: at(-300),
            },
            {
              requestId: "starting-fixture",
              sourceKey: "Starting fixture",
              state: RequestState.STARTING,
              queuedAt: at(-200),
            },
            {
              requestId: "canceled-fixture",
              sourceKey: "Canceled fixture",
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              state: RequestState.CANCELED,
              queuedAt: at(-600),
              endedAt: at(-80),
            },
            {
              requestId: "expired-fixture",
              sourceKey: "Expired fixture",
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              state: RequestState.EXPIRED,
              queuedAt: at(-700),
              endedAt: at(-70),
            },
            {
              requestId: "failed-fixture",
              sourceKey: "Failed fixture",
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              state: RequestState.FAILED,
              queuedAt: at(-800),
              endedAt: at(-60),
            },
          ],
        },
      ],
    });
    renderRequests(transport);
    const card = (label: string) =>
      screen.getByText(label).closest(".dui-stat-card")?.textContent;
    const expectCards = (counts: {
      queued: number;
      running: number;
      ended: number;
      canceled: number;
      expired: number;
      failed: number;
    }) =>
      waitFor(() => {
        expect(card("Queued requests")).toBe(`Queued requests${counts.queued}`);
        expect(card("Running requests")).toBe(
          `Running requests${counts.running}`,
        );
        expect(card("Ended requests")).toBe(`Ended requests${counts.ended}`);
        expect(card("Canceled requests")).toBe(
          `Canceled requests${counts.canceled}`,
        );
        expect(card("Expired requests")).toBe(
          `Expired requests${counts.expired}`,
        );
        expect(card("Failed requests")).toBe(`Failed requests${counts.failed}`);
      });
    const chooseState = async (name: string) => {
      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name }));
    };
    await screen.findByRole("table", { name: "Requests" });

    // The Queued and Running cards keep their combined active groups:
    // `RESUME_QUEUED` counts as queued and `STARTING` as running.
    await expectCards({
      queued: 3,
      running: 2,
      ended: 0,
      canceled: 0,
      expired: 0,
      failed: 0,
    });

    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));
    await screen.findByRole("row", { name: /Expired fixture/ });
    await expectCards({
      queued: 3,
      running: 2,
      ended: 1,
      canceled: 1,
      expired: 1,
      failed: 1,
    });

    // Each terminal state filter names its rows in its own summary card.
    await chooseState("Expired");
    await screen.findByRole("row", { name: /Expired fixture/ });
    await expectCards({
      queued: 0,
      running: 0,
      ended: 0,
      canceled: 0,
      expired: 1,
      failed: 0,
    });
    expect(
      screen
        .getByRole("checkbox", { name: "Show ended requests" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(screen.queryByRole("row", { name: /Failed fixture/ })).toBeNull();

    await chooseState("Failed");
    await screen.findByRole("row", { name: /Failed fixture/ });
    await expectCards({
      queued: 0,
      running: 0,
      ended: 0,
      canceled: 0,
      expired: 0,
      failed: 1,
    });

    await chooseState("Canceled");
    await screen.findByRole("row", { name: /Canceled fixture/ });
    await expectCards({
      queued: 0,
      running: 0,
      ended: 0,
      canceled: 1,
      expired: 0,
      failed: 0,
    });

    await chooseState("Ended");
    await screen.findByRole("row", { name: /deploy/ });
    await expectCards({
      queued: 0,
      running: 0,
      ended: 1,
      canceled: 0,
      expired: 0,
      failed: 0,
    });

    await chooseState("All states");
    await expectCards({
      queued: 3,
      running: 2,
      ended: 1,
      canceled: 1,
      expired: 1,
      failed: 1,
    });
    expect(
      screen
        .getByRole("checkbox", { name: "Show ended requests" })
        .getAttribute("aria-checked"),
    ).toBe("true");
  });
});
