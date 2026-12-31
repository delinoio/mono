// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { onlineManager, QueryClient } from "@tanstack/react-query";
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
  onlineManager.setOnline(true);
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

/** Renders the Requests page and counts the CancelRequest calls it sends. */
function renderRequests() {
  const mock = createMockTransport();
  const cancels: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "CancelRequest") cancels.push(method.name);
      return mock.unary(method, ...args);
    },
  };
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
  return cancels;
}

describe("destructive confirmations while offline", () => {
  test("never queues a request cancellation that reconnecting would send", async () => {
    const cancels = renderRequests();
    const name = /acme-robotics\/firmware · test \(ubuntu\)/;
    const row = await screen.findByRole("row", { name });
    await click(within(row).getByRole("button", { name: "Cancel" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
    });
    const confirm = within(dialog).getByRole("button", {
      name: "Cancel request",
    }) as HTMLButtonElement;
    expect(confirm.disabled).toBe(false);

    await act(async () => {
      onlineManager.setOnline(false);
    });
    expect(within(dialog).getByText(/You are offline/)).toBeTruthy();
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    // Dismiss the dialog with its remaining Cancel action, then reconnect.
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    await act(async () => {
      onlineManager.setOnline(true);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 80));
    });
    expect(cancels).toEqual([]);
    expect(
      within(screen.getByRole("row", { name })).getByRole("button", {
        name: "Cancel",
      }),
    ).toBeTruthy();
  });

  test("confirms a request cancellation once the network returns", async () => {
    const cancels = renderRequests();
    const name = /acme-robotics\/firmware · test \(ubuntu\)/;
    const row = await screen.findByRole("row", { name });
    await act(async () => {
      onlineManager.setOnline(false);
    });
    await click(within(row).getByRole("button", { name: "Cancel" }));
    const dialog = await screen.findByRole("alertdialog", {
      name: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
    });
    await act(async () => {
      onlineManager.setOnline(true);
    });
    expect(within(dialog).queryByText(/You are offline/)).toBeNull();
    await click(within(dialog).getByRole("button", { name: "Cancel request" }));
    await waitFor(() => expect(cancels).toEqual(["CancelRequest"]));
  });
});
