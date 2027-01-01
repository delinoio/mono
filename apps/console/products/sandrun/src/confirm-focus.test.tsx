// SPDX-License-Identifier: Apache-2.0
// A failed destructive confirmation keeps focus inside the alert and restores
// it to the confirm button for a retry.
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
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
  // `MutationCache.clear` drops mutations without cancelling their gc timers.
  for (const mutation of queryClient?.getMutationCache().getAll() ?? []) {
    mutation.destroy();
  }
  queryClient?.clear();
  queryClient = undefined;
});

/** Renders the Runners page with a `DeleteRunner` request that the test settles. */
function renderRunners() {
  const mock = createMockTransport();
  const calls: { settle(error?: ConnectError): void }[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "DeleteRunner") {
        const error = await new Promise<ConnectError | undefined>((settle) => {
          calls.push({ settle });
        });
        if (error) throw error;
      }
      return mock.unary(method, ...args);
    },
  };
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/runners`);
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
  return calls;
}

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function openDeleteDialog() {
  const row = await screen.findByRole("row", { name: /00f1/ });
  await act(async () => {
    fireEvent.click(
      within(row).getByRole("button", { name: /^Delete runner / }),
    );
  });
  const dialog = await screen.findByRole("alertdialog", {
    name: "Delete this runner?",
  });
  const confirm = within(dialog).getByRole<HTMLButtonElement>("button", {
    name: "Delete runner",
  });
  return { dialog, confirm };
}

describe("destructive confirmation focus", () => {
  test("keeps focus inside the alert and restores it to the retry control after a failure", async () => {
    const calls = renderRunners();
    const { dialog, confirm } = await openDeleteDialog();

    await act(async () => {
      confirm.focus();
      fireEvent.click(confirm);
    });
    await settle();
    expect(calls).toHaveLength(1);
    expect(confirm.disabled).toBe(true);
    // A browser drops the focus of a control that becomes disabled to the
    // body outside the alert. Keep the keyboard focus inside the alert.
    expect(document.activeElement).not.toBe(confirm);
    expect(document.activeElement).not.toBe(document.body);
    expect(dialog.contains(document.activeElement)).toBe(true);

    await act(async () => {
      calls[0].settle(new ConnectError("Runner delete failed", Code.Internal));
    });
    expect(await within(dialog).findByRole("alert")).toBeTruthy();
    expect(confirm.disabled).toBe(false);
    await waitFor(() => expect(document.activeElement).toBe(confirm));
  });

  test("restores the confirm action when the request fails after focus fell to the body", async () => {
    const calls = renderRunners();
    const { dialog, confirm } = await openDeleteDialog();

    await act(async () => {
      confirm.focus();
      fireEvent.click(confirm);
    });
    await settle();
    // Simulate a browser that moved focus of the disabled button to the body.
    await act(async () => {
      document.body.focus();
    });
    expect(document.activeElement).toBe(document.body);

    await act(async () => {
      calls[0].settle(new ConnectError("Runner delete failed", Code.Internal));
    });
    expect(await within(dialog).findByRole("alert")).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(confirm));
  });
});
