// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  type MockInstance,
  rs,
  test,
} from "@rstest/core";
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
import { toast } from "delino-ui/toast";
import { QUERY_STALE_TIME_MS } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

let queryClient: QueryClient | undefined;
let success: MockInstance;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  success.mockRestore();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

async function type(element: HTMLElement, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

function renderProfiles(path = `/orgs/${MOCK_IDS.acme}/profiles`) {
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: QUERY_STALE_TIME_MS },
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
  window.history.replaceState(null, "", path);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={createMockTransport()}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

async function createProfile(name: string) {
  await click(
    await screen.findByRole("button", { name: "Create runner profile" }),
  );
  const dialog = await screen.findByRole("dialog", {
    name: "Create a runner profile",
  });
  await type(within(dialog).getByRole("textbox", { name: "Name" }), name);
  await click(within(dialog).getByRole("button", { name: "Create profile" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
}

describe("runner profile creation feedback", () => {
  test("switches a hiding workload filter and confirms the new profile", async () => {
    const name = "a".repeat(40);
    renderProfiles();
    await screen.findByText("linux-build · GitHub job · Linux");
    await click(screen.getByRole("radio", { name: "Dev session" }));
    expect(screen.queryByText("linux-build · GitHub job · Linux")).toBeNull();

    await createProfile(name);

    expect(success).toHaveBeenCalledWith(`Runner profile ${name} created.`);
    expect(
      screen
        .getByRole("radio", { name: "GitHub job" })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      await screen.findByText(new RegExp(`^${name} · GitHub job`)),
    ).toBeTruthy();
    expect(window.location.search).toBe("?kind=1");
  });

  test("confirms a profile that the current filter already shows", async () => {
    renderProfiles();
    await screen.findByText("linux-build · GitHub job · Linux");

    await createProfile("visible-profile");

    expect(success).toHaveBeenCalledWith(
      "Runner profile visible-profile created.",
    );
    expect(
      screen.getByRole("radio", { name: "All" }).getAttribute("aria-checked"),
    ).toBe("true");
    expect(
      await screen.findByText(/^visible-profile · GitHub job/),
    ).toBeTruthy();
    expect(window.location.search).toBe("");
  });
});
