// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type DeleteRunnerResponse,
  DeleteRunnerResponseSchema,
  type Request,
} from "@delino/sandrun-protos/v1/work_pb";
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

/**
 * Renders a console page whose list read fails once the
 * mutation succeeded, so the page shows what the console cached.
 */
function renderPage(
  path: string,
  mutation: string,
  list: string,
  mock = createMockTransport(),
  listError = mutation === "DeleteDevSession"
    ? Code.Internal
    : Code.Unavailable,
) {
  let mutated = false;
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === list && mutated) {
        throw new ConnectError("Fixture rejected the read.", listError);
      }
      const response = await mock.unary(method, ...args);
      if (method.name === mutation) mutated = true;
      if (method.name === "DeleteRunner") {
        // The control plane answers `DELETING` until the sandbox is gone,
        // while the mock deletes the runner at once.
        const { runner } = response.message as DeleteRunnerResponse;
        return {
          ...response,
          message: create(DeleteRunnerResponseSchema, {
            runner: runner && { ...runner, state: RunnerState.DELETING },
          }) as typeof response.message,
        };
      }
      return response;
    },
  };
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/${path}`);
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

async function deleteSessionAndGoBack(label: RegExp) {
  const nav = screen.getByRole("navigation", { name: "Organization" });
  await click(within(nav).getByRole("link", { name: "Dev sessions" }));
  const session = await screen.findByRole("row", { name: label });
  await click(within(session).getByRole("button", { name: "Delete" }));
  const dialog = await screen.findByRole("alertdialog");
  await click(
    within(dialog).getByRole("button", { name: "Delete dev session" }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await act(async () => window.history.back());
  await screen.findByText(/The last refresh failed/);
}

describe("confirmed work mutations with a failed list refresh", () => {
  test("retires Cancel on the request of a deleted queued session", async () => {
    renderPage("requests", "DeleteDevSession", "ListRequests");
    const row = await screen.findByRole("row", { name: /00e3/ });
    expect(
      within(row).getByRole("button", { name: /^Cancel request / }),
    ).toBeTruthy();

    await deleteSessionAndGoBack(/msvc build/);

    const updated = within(screen.getByRole("row", { name: /00e3/ }));
    expect(updated.getByText("Canceled")).toBeTruthy();
    expect(
      updated.queryByRole("button", { name: /^Cancel request / }),
    ).toBeNull();
  });

  test("retires Delete on the runner of a deleted running session", async () => {
    const requestId = "0193b000-0000-7000-8000-0000000000e9";
    const runnerId = "0193b000-0000-7000-8000-0000000000f9";
    const work = {
      runnerId,
      runnerProfileId: MOCK_IDS.devProfile,
      kind: WorkloadKind.DEV_SESSION,
      requestId,
    };
    const mock = createMockTransport({
      workFixtures: [
        {
          organizationId: MOCK_IDS.acme,
          requests: [{ ...work, state: RequestState.RUNNING }],
          runners: [{ ...work, state: RunnerState.BUSY }],
          devSessions: [
            {
              devSessionId: requestId,
              runnerId,
              runnerProfileId: MOCK_IDS.devProfile,
              ownerUserId: MOCK_USER,
              label: "running build",
              state: RequestState.RUNNING,
            },
          ],
        },
      ],
    });
    renderPage("runners", "DeleteDevSession", "ListRunners", mock);
    const row = await screen.findByRole("row", { name: /00f9/ });
    expect(within(row).getByText("Busy")).toBeTruthy();
    expect(
      within(row).getByRole("button", { name: /^Delete runner / }),
    ).toBeTruthy();

    await deleteSessionAndGoBack(/running build/);

    const updated = within(screen.getByRole("row", { name: /00f9/ }));
    expect(updated.getByText("Deleting")).toBeTruthy();
    expect(
      updated.queryByRole("button", { name: /^Delete runner / }),
    ).toBeNull();
  });

  test.each([
    {
      initial: RequestState.QUEUED,
      badge: "Queued",
      summaryLabel: "Queued requests",
      before: "Queued requests3",
      after: "Queued requests2",
    },
    {
      initial: RequestState.RUNNING,
      badge: "Running",
      summaryLabel: "Running requests",
      before: "Running requests2",
      after: "Running requests1",
    },
  ])(
    "retires a $badge dev session request after deleting its busy runner and a failed Requests refresh",
    async ({ initial, badge, summaryLabel, before, after }) => {
      const requestId = "0193b000-0000-7000-8000-0000000000e9";
      const runnerId = "0193b000-0000-7000-8000-0000000000f9";
      let requests: Request[] = [];
      const mock = createMockTransport({
        onSeededRequests(organizationId, rows) {
          if (organizationId === MOCK_IDS.acme) requests = rows;
        },
        workFixtures: [
          {
            organizationId: MOCK_IDS.acme,
            requests: [
              {
                requestId,
                runnerId,
                runnerProfileId: MOCK_IDS.devProfile,
                kind: WorkloadKind.DEV_SESSION,
                ownerUserId: MOCK_USER,
                state: initial,
              },
            ],
            runners: [
              {
                runnerId,
                runnerProfileId: MOCK_IDS.devProfile,
                kind: WorkloadKind.DEV_SESSION,
                requestId,
                state: RunnerState.BUSY,
              },
            ],
            devSessions: [
              {
                devSessionId: requestId,
                runnerId,
                runnerProfileId: MOCK_IDS.devProfile,
                ownerUserId: MOCK_USER,
                label: "dev build",
                state: initial,
              },
            ],
          },
        ],
      });
      renderPage(
        "requests",
        "DeleteRunner",
        "ListRequests",
        mock,
        Code.Internal,
      );
      const row = await screen.findByRole("row", { name: /00e9/ });
      expect(within(row).getByText(badge)).toBeTruthy();
      expect(
        within(row).queryByRole("button", { name: /^Cancel request / }) !==
          null,
      ).toBe(initial === RequestState.QUEUED);
      const summary = () =>
        screen.getByText(summaryLabel).closest(".dui-stat-card")?.textContent;
      expect(summary()).toBe(before);

      // The cached Requests list was read before Runners opened. A queued
      // session starts on the busy runner before the deletion.
      const request = requests.find(
        (candidate) => candidate.requestId === requestId,
      );
      if (request === undefined) throw new Error("Missing fixture request");
      request.state = RequestState.RUNNING;

      const nav = screen.getByRole("navigation", { name: "Organization" });
      await click(within(nav).getByRole("link", { name: "Runners" }));
      const runner = await screen.findByRole("row", { name: /00f9/ });
      expect(within(runner).getByText("Busy")).toBeTruthy();
      await click(
        within(runner).getByRole("button", { name: /^Delete runner / }),
      );
      const dialog = await screen.findByRole("alertdialog", {
        name: "Delete this runner?",
      });
      await click(
        within(dialog).getByRole("button", { name: "Delete runner" }),
      );
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await waitFor(() => expect(queryClient?.isMutating()).toBe(0));

      await act(async () => window.history.back());
      await screen.findByText(/The last refresh failed/);
      const updated = within(screen.getByRole("row", { name: /00e9/ }));
      expect(updated.getByText("Ended")).toBeTruthy();
      expect(updated.getByText("Session deleted")).toBeTruthy();
      expect(
        updated.queryByRole("button", { name: /^Cancel request / }),
      ).toBeNull();
      expect(summary()).toBe(after);
    },
  );

  test("shows a deleted runner as deleting and hides its Delete action", async () => {
    renderPage("runners", "DeleteRunner", "ListRunners");
    const row = await screen.findByRole("row", { name: /00f1/ });
    const busy = () =>
      screen.getByText("Busy runners").closest(".dui-stat-card")?.textContent;
    expect(busy()).toBe("Busy runners1");

    await click(within(row).getByRole("button", { name: /^Delete runner / }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete this runner?",
    });
    await click(within(dialog).getByRole("button", { name: "Delete runner" }));

    await waitFor(() => {
      const updated = within(screen.getByRole("row", { name: /00f1/ }));
      expect(updated.getByText("Deleting")).toBeTruthy();
      expect(
        updated.queryByRole("button", { name: /^Delete runner / }),
      ).toBeNull();
    });
    expect(busy()).toBe("Busy runners0");
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
  });

  test("shows a canceled request as canceled and hides its Cancel action", async () => {
    renderPage("requests", "CancelRequest", "ListRequests");
    const name = /acme-robotics\/firmware · test \(ubuntu\)/;
    const row = await screen.findByRole("row", { name });
    const queued = () =>
      screen.getByText("Queued requests").closest(".dui-stat-card")
        ?.textContent;
    const before = queued();

    await click(within(row).getByRole("button", { name: /^Cancel request / }));
    const dialog = await screen.findByRole("alertdialog", {
      name: "Cancel this request?",
    });
    await click(within(dialog).getByRole("button", { name: "Cancel request" }));

    await waitFor(() => {
      const updated = within(screen.getByRole("row", { name }));
      expect(updated.getByText("Canceled")).toBeTruthy();
      expect(
        updated.queryByRole("button", { name: /^Cancel request / }),
      ).toBeNull();
    });
    expect(before).toBe("Queued requests2");
    expect(queued()).toBe("Queued requests1");
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
  });
});
