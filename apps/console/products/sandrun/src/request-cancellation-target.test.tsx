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

const REQUEST_A = "0193b000-0000-7000-8000-0000000000e7";
const REQUEST_B = "0193b000-0000-7000-8000-0000000000e8";
const SOURCE_A = "Job 1";
const SOURCE_B = "Job 2";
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

describe("request cancellation confirmation target", () => {
  test("identifies two queued requests with different IDs, sources and start attempts", async () => {
    const mock = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [
            {
              requestId: REQUEST_A,
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              sourceKey: SOURCE_A,
              state: RequestState.QUEUED,
              priority: Priority.NORMAL,
              queuedAt: at,
              startAttempts: 1,
            },
            {
              requestId: REQUEST_B,
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              sourceKey: SOURCE_B,
              state: RequestState.QUEUED,
              priority: Priority.NORMAL,
              queuedAt: at,
              startAttempts: 2,
            },
          ],
        },
      ],
    });
    const cancellations: string[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "CancelRequest") cancellations.push(method.name);
        return mock.unary(method, ...args);
      },
    };
    renderRequests(transport);
    const table = await screen.findByRole("table", { name: "Requests" });
    const firstRow = await screen.findByRole("row", { name: /Job 1/ });
    const secondRow = within(table).getByRole("row", { name: /Job 2/ });

    await act(async () => {
      fireEvent.click(
        within(firstRow).getByRole("button", {
          name: `Cancel request ${REQUEST_A}`,
        }),
      );
    });
    const firstDialog = await screen.findByRole("alertdialog", {
      name: "Cancel this request?",
    });
    const firstText = firstDialog.textContent ?? "";
    expect(firstText).toContain(REQUEST_A);
    expect(firstText).toContain(SOURCE_A);
    expect(firstText).not.toContain(REQUEST_B);
    expect(firstText).not.toContain(SOURCE_B);

    await act(async () => fireEvent.keyDown(firstDialog, { key: "Escape" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

    await act(async () => {
      fireEvent.click(
        within(secondRow).getByRole("button", {
          name: `Cancel request ${REQUEST_B}`,
        }),
      );
    });
    const secondDialog = await screen.findByRole("alertdialog", {
      name: "Cancel this request?",
    });
    const secondText = secondDialog.textContent ?? "";
    expect(secondText).toContain(REQUEST_B);
    expect(secondText).toContain(SOURCE_B);
    expect(secondText).not.toContain(REQUEST_A);
    expect(secondText).not.toContain(SOURCE_A);
    expect(secondText).not.toBe(firstText);
    expect(cancellations).toEqual([]);
  });
});
