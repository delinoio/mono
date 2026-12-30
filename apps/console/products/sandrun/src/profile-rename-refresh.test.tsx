// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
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

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

function renderProfiles(transport: Transport) {
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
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
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/profiles`);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

/** Opens Edit on the card whose runs-on label belongs to `name`. */
async function openEdit(name: string) {
  const label = await screen.findByLabelText(`runs-on label of ${name}`);
  await click(
    within(label.closest("li")!).getByRole("button", { name: `Edit ${name}` }),
  );
}

describe("runner profile rename followed by a failed list refresh", () => {
  test("keeps the returned profile in the list and the Edit dialog", async () => {
    const mock = createMockTransport();
    let updated = false;
    let failingLists = 0;
    renderProfiles({
      ...mock,
      async unary(method, ...args) {
        if (method.name === "ListRunnerProfiles" && updated) {
          failingLists += 1;
          throw new ConnectError("the list is unavailable", Code.Unavailable);
        }
        const response = await mock.unary(method, ...args);
        if (method.name === "UpdateRunnerProfile") updated = true;
        return response;
      },
    });

    await openEdit("linux-build");
    const dialog = screen.getByRole("dialog", { name: "Edit linux-build" });
    await act(async () => {
      fireEvent.input(within(dialog).getByRole("textbox", { name: "Name" }), {
        target: { value: "linux-renamed" },
      });
    });
    await click(within(dialog).getByRole("button", { name: "Save changes" }));

    // The refetch after the write failed, so the list is still stale.
    expect(failingLists).toBeGreaterThan(0);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      screen.getByLabelText("runs-on label of linux-renamed"),
    ).toBeTruthy();
    expect(screen.queryByLabelText("runs-on label of linux-build")).toBeNull();

    const readsBeforeReopen = failingLists;
    await openEdit("linux-renamed");
    const reopened = screen.getByRole("dialog", { name: "Edit linux-renamed" });
    expect(
      (
        within(reopened).getByRole("textbox", {
          name: "Name",
        }) as HTMLInputElement
      ).value,
    ).toBe("linux-renamed");
    // Reopening the dialog does not need another list read.
    expect(failingLists).toBe(readsBeforeReopen);
  });
});
