// SPDX-License-Identifier: Apache-2.0
// Destructive confirmations name the selected dev session, runner or request
// so the user can verify the target before committing.
import { timestampNow } from "@bufbuild/protobuf/wkt";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import {
  Priority,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
  type MockTransportOptions,
} from "./mock/mock-api.ts";

const UNLABELED_SESSION_ID = "0193b000-0000-7000-8000-0000000000e9";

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
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

function renderPage(path: string, options?: MockTransportOptions) {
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
        transport={createMockTransport(options)}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

describe("destructive confirmations identify the selected item", () => {
  test("names the labeled dev session by label and full ID", async () => {
    renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`);
    const row = await screen.findByRole("row", { name: /msvc build/ });
    await click(within(row).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Delete dev session msvc build (${MOCK_IDS.queuedDev})?`,
      }),
    ).toBeTruthy();
  });

  test("names an unlabeled dev session by full ID", async () => {
    renderPage(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          devSessions: [
            {
              devSessionId: UNLABELED_SESSION_ID,
              runnerProfileId: MOCK_IDS.devProfile,
              runnerProfileName: "windows-dev",
              ownerUserId: MOCK_USER,
              label: "",
              state: RequestState.RUNNING,
              queuedAt: timestampNow(),
            },
          ],
        },
      ],
    });
    const row = await screen.findByRole("row", { name: /00e9/ });
    await click(within(row).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Delete dev session ${UNLABELED_SESSION_ID}?`,
      }),
    ).toBeTruthy();
  });

  test("names the runner by full ID", async () => {
    renderPage(`/orgs/${MOCK_IDS.acme}/runners`);
    const row = await screen.findByRole("row", { name: /00f2/ });
    await click(within(row).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Delete runner ${MOCK_IDS.warmRunner}?`,
      }),
    ).toBeTruthy();
  });

  test("names a request with a source by source and full ID", async () => {
    renderPage(`/orgs/${MOCK_IDS.acme}/requests`);
    const row = await screen.findByRole("row", {
      name: /acme-robotics\/firmware · test \(ubuntu\)/,
    });
    await click(within(row).getByRole("button", { name: "Cancel" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
      }),
    ).toBeTruthy();
  });

  test("names a dev session request by its owner source and full ID", async () => {
    renderPage(`/orgs/${MOCK_IDS.acme}/requests`);
    const row = await screen.findByRole("row", { name: /windows-dev/ });
    await click(within(row).getByRole("button", { name: "Cancel" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Cancel request ${MOCK_USER} (${MOCK_IDS.queuedDev})?`,
      }),
    ).toBeTruthy();
  });

  test("names a request without a source by full ID", async () => {
    const requestId = "0193b000-0000-7000-8000-0000000000e9";
    renderPage(`/orgs/${MOCK_IDS.acme}/requests`, {
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [
            {
              requestId,
              runnerProfileId: MOCK_IDS.linuxProfile,
              kind: WorkloadKind.GITHUB_JOB,
              sourceKey: "",
              state: RequestState.QUEUED,
              priority: Priority.NORMAL,
              queuedAt: timestampNow(),
            },
          ],
        },
      ],
    });
    const table = await screen.findByRole("table", { name: "Requests" });
    const rows = await within(table).findAllByRole("row");
    const row = rows.find((candidate) => {
      const cells = within(candidate).queryAllByRole("cell");
      return cells.length > 3 && cells[3].textContent === "—";
    });
    expect(row).toBeTruthy();
    await click(within(row!).getByRole("button", { name: "Cancel" }));
    expect(
      await screen.findByRole("alertdialog", {
        name: `Cancel request ${requestId}?`,
      }),
    ).toBeTruthy();
  });
});
