// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { RunnerState } from "@delino/sandrun-protos/v1/common_pb";
import {
  type DeleteRunnerResponse,
  DeleteRunnerResponseSchema,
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
 * Renders a console page whose list read fails with `Unavailable` once the
 * mutation succeeded, so the page shows what the console cached.
 */
function renderPage(path: string, mutation: string, list: string) {
  const mock = createMockTransport();
  let mutated = false;
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === list && mutated) {
        throw new ConnectError("Fixture rejected the read.", Code.Unavailable);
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

describe("confirmed work mutations with a failed list refresh", () => {
  test("shows a deleted runner as deleting and hides its Delete action", async () => {
    renderPage("runners", "DeleteRunner", "ListRunners");
    const row = await screen.findByRole("row", { name: /00f1/ });
    const busy = () =>
      screen.getByText("Busy runners").closest(".dui-stat-card")?.textContent;
    expect(busy()).toBe("Busy runners1");

    await click(within(row).getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: `Delete runner ${MOCK_IDS.busyRunner}?`,
    });
    await click(within(dialog).getByRole("button", { name: "Delete runner" }));

    await waitFor(() => {
      const updated = within(screen.getByRole("row", { name: /00f1/ }));
      expect(updated.getByText("Deleting")).toBeTruthy();
      expect(updated.queryByRole("button", { name: "Delete" })).toBeNull();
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

    await click(within(row).getByRole("button", { name: "Cancel" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
    });
    await click(within(dialog).getByRole("button", { name: "Cancel request" }));

    await waitFor(() => {
      const updated = within(screen.getByRole("row", { name }));
      expect(updated.getByText("Canceled")).toBeTruthy();
      expect(updated.queryByRole("button", { name: "Cancel" })).toBeNull();
    });
    expect(before).toBe("Queued requests2");
    expect(queued()).toBe("Queued requests1");
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
  });
});
