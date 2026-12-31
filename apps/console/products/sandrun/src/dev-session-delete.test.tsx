// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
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
import {
  DEV_SESSION_READ_MODES,
  DEV_SESSION_REFRESH_CASES,
  DEV_SESSION_REFRESH_SESSION_ID,
  devSessionRefreshFixture,
  type DevSessionRefreshMode,
} from "../e2e/dev-session-refresh-fixture.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const SESSION = new RegExp(DEV_SESSION_REFRESH_CASES[1].session);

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

async function renderConsole(
  transport: Transport,
  row: string | RegExp = SESSION,
) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/dev-sessions`);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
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
  await screen.findByRole("row", { name: row });
  return client;
}

async function renderSessions(mode: DevSessionRefreshMode) {
  const { transport, control } = devSessionRefreshFixture(
    createMockTransport,
    mode,
  );
  const client = await renderConsole(transport);
  return { client, control };
}

const endedFilter = () =>
  screen.getByRole("checkbox", { name: "Show ended dev sessions" });

async function confirmDelete() {
  const row = screen.getByRole("row", { name: SESSION });
  const opener = within(row).getByRole("button", { name: "Delete" });
  await act(async () => {
    opener.focus();
  });
  await click(opener);
  const dialog = await screen.findByRole("alertdialog", {
    name: `Delete dev session ${DEV_SESSION_REFRESH_CASES[1].session} (${DEV_SESSION_REFRESH_SESSION_ID})?`,
  });
  await click(
    within(dialog).getByRole("button", { name: "Delete dev session" }),
  );
  return dialog;
}

/** Loads the history list, then returns to the active list. */
async function primeHistory() {
  await click(endedFilter());
  await screen.findByRole("row", { name: /compiler check/ });
  await click(endedFilter());
}

async function expectEndedInHistory() {
  await click(endedFilter());
  await waitFor(() => {
    const row = within(screen.getByRole("row", { name: SESSION }));
    expect(row.getByRole("cell", { name: "Ended" })).toBeTruthy();
    expect(row.getByRole("cell", { name: "Session deleted" })).toBeTruthy();
    expect(row.queryByRole("button", { name: "Delete" })).toBeNull();
  });
}

describe("direct dev session deletion", () => {
  test.each(DEV_SESSION_READ_MODES)(
    "shows the confirmed result while the refresh is in %s",
    async (mode) => {
      await renderSessions(mode);
      await primeHistory();

      await confirmDelete();

      await waitFor(() =>
        expect(screen.queryByRole("row", { name: SESSION })).toBeNull(),
      );
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByRole("row", { name: /msvc build/ })).toBeTruthy();
      await waitFor(() =>
        expect(document.activeElement).toBe(
          screen.getByRole("heading", { level: 1 }),
        ),
      );
      await expectEndedInHistory();
    },
  );

  test("ignores a list read that started before the deletion", async () => {
    const { client, control } = await renderSessions("hold-read");
    await primeHistory();
    control.holdStaleReads();
    await act(async () => {
      void client.refetchQueries({ type: "active" });
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(control.pendingReads().map((read) => read.key)).toContain(
      "stale-read",
    );

    await confirmDelete();
    await act(async () => {
      control.releaseStaleReads();
      await new Promise((resolve) => setTimeout(resolve, 40));
    });

    expect(screen.queryByRole("row", { name: SESSION })).toBeNull();
    await expectEndedInHistory();
  });

  test("keeps the row and shows the error after a rejected deletion", async () => {
    await renderSessions("fail-delete");

    const dialog = await confirmDelete();

    expect(
      await within(dialog).findByText("Fixture rejected deletion."),
    ).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Cancel" }));
    const row = within(screen.getByRole("row", { name: SESSION }));
    expect(row.getByRole("cell", { name: "Running" })).toBeTruthy();
    const opener = row.getByRole("button", { name: "Delete" });
    expect(opener).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(opener));
  });

  test("moves focus to the page heading after deleting the last active dev session", async () => {
    await renderConsole(createMockTransport(), /msvc build/);
    const row = screen.getByRole("row", { name: /msvc build/ });
    const opener = within(row).getByRole("button", { name: "Delete" });
    await act(async () => {
      opener.focus();
    });
    await click(opener);
    const dialog = await screen.findByRole("alertdialog", {
      name: `Delete dev session msvc build (${MOCK_IDS.queuedDev})?`,
    });
    await click(
      within(dialog).getByRole("button", { name: "Delete dev session" }),
    );

    await waitFor(() =>
      expect(screen.queryByRole("row", { name: /msvc build/ })).toBeNull(),
    );
    expect(screen.getByText("No dev sessions")).toBeTruthy();
    await waitFor(() =>
      expect(document.activeElement).toBe(
        screen.getByRole("heading", { level: 1 }),
      ),
    );
  });
});
