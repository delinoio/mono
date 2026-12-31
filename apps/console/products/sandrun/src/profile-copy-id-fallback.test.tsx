// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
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
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

let queryClient: QueryClient | undefined;
let success: MockInstance;
let error: MockInstance;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  success = rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  error = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  success.mockRestore();
  error.mockRestore();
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

async function linuxBuildCard() {
  const label = await screen.findByLabelText("runs-on label of linux-build");
  return label.closest("li")!;
}

describe("runner profile Copy ID fallback", () => {
  test("shows the full identifier as selectable text when the clipboard write fails", async () => {
    renderProfiles(createMockTransport());
    const card = await linuxBuildCard();
    expect(within(card).queryByText(MOCK_IDS.linuxProfile)).toBeNull();

    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockRejectedValue(
        new DOMException("Clipboard write denied", "NotAllowedError"),
      );
    try {
      await click(
        within(card).getByRole("button", { name: "Copy ID for linux-build" }),
      );
    } finally {
      writeText.mockRestore();
    }

    expect(error).toHaveBeenCalledWith(
      "Copy failed. Select the text and copy it.",
    );
    const fallback = within(card).getByText(MOCK_IDS.linuxProfile);
    expect(fallback.tagName).toBe("CODE");
    expect(fallback.closest('[hidden], [aria-hidden="true"]')).toBeNull();
  });

  test("removes the identifier fallback after a later copy succeeds", async () => {
    renderProfiles(createMockTransport());
    const card = await linuxBuildCard();
    const button = within(card).getByRole("button", {
      name: "Copy ID for linux-build",
    });
    const writeText = rs
      .spyOn(window.navigator.clipboard, "writeText")
      .mockRejectedValueOnce(
        new DOMException("Clipboard write denied", "NotAllowedError"),
      )
      .mockResolvedValueOnce(undefined);
    try {
      await click(button);
      expect(within(card).getByText(MOCK_IDS.linuxProfile)).toBeTruthy();
      await click(button);
      expect(writeText).toHaveBeenLastCalledWith(MOCK_IDS.linuxProfile);
    } finally {
      writeText.mockRestore();
    }

    expect(within(card).queryByText(MOCK_IDS.linuxProfile)).toBeNull();
    expect(success).toHaveBeenCalledWith("Copied");
  });
});
