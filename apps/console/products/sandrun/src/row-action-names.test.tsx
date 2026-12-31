// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { shortIdText } from "./components/ui.tsx";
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

function renderPage(path: string) {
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
        transport={createMockTransport()}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

describe("work row action names", () => {
  test("each runner Delete action names its runner", async () => {
    renderPage("runners");
    const table = await screen.findByRole("table", { name: "Runners" });
    for (const runnerId of [MOCK_IDS.busyRunner, MOCK_IDS.warmRunner]) {
      const shortId = shortIdText(runnerId);
      const row = within(table).getByText(shortId).closest("tr")!;
      const button = within(row).getByRole("button", {
        name: `Delete runner ${shortId}`,
      });
      expect(button.textContent).toBe("Delete");
    }
    const names = within(table)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label") ?? button.textContent);
    expect(new Set(names).size).toBe(2);
  });

  test("each queued request Cancel action names its request", async () => {
    renderPage("requests");
    const table = await screen.findByRole("table", { name: "Requests" });
    for (const requestId of [MOCK_IDS.queuedJob, MOCK_IDS.queuedDev]) {
      const shortId = shortIdText(requestId);
      const row = within(table).getByText(shortId).closest("tr")!;
      const button = within(row).getByRole("button", {
        name: `Cancel request ${shortId}`,
      });
      expect(button.textContent).toBe("Cancel");
    }
    const names = within(table)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label") ?? button.textContent);
    expect(new Set(names).size).toBe(2);
  });
});
