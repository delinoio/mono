// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  rstest.restoreAllMocks();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function renderConsole(path: string, mobile: boolean) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? mobile : false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/${path}`);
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
        transport={createMockTransport()}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

describe("work row action accessible names", () => {
  test.each([
    ["table", false],
    ["cards", true],
  ] as const)(
    "names each runner Delete action with its runner ID in the %s layout",
    async (_layout, mobile) => {
      renderConsole("runners", mobile);
      const container = mobile
        ? await screen.findByRole("list", { name: "Runners" })
        : await screen.findByRole("table", { name: "Runners" });
      const buttons = within(container).getAllByRole("button");
      expect(buttons).toHaveLength(2);
      for (const runnerId of [MOCK_IDS.busyRunner, MOCK_IDS.warmRunner]) {
        const button = within(container).getByRole("button", {
          name: `Delete runner ${runnerId}`,
        });
        expect(button.textContent).toBe("Delete");
      }
    },
  );

  test.each([
    ["table", false],
    ["cards", true],
  ] as const)(
    "names each queued request Cancel action with its request ID in the %s layout",
    async (_layout, mobile) => {
      renderConsole("requests", mobile);
      const container = mobile
        ? await screen.findByRole("list", { name: "Requests" })
        : await screen.findByRole("table", { name: "Requests" });
      const buttons = within(container).getAllByRole("button");
      expect(buttons).toHaveLength(2);
      for (const requestId of [MOCK_IDS.queuedJob, MOCK_IDS.queuedDev]) {
        const button = within(container).getByRole("button", {
          name: `Cancel request ${requestId}`,
        });
        expect(button.textContent).toBe("Cancel");
      }
    },
  );
});
