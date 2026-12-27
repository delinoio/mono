// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { createMockTransport } from "./mock/mock-api.ts";
import { settle, testConfig } from "./test-support.tsx";

/** The signed-out auth state: the page shows the sign-in screen. */
const SIGNED_OUT: Auth = {
  isLoading: false,
  isAuthenticated: false,
  userId: undefined,
  signIn: async () => {},
  signInFailed: false,
  signOut: async () => {},
  signOutFailed: false,
  getAccessToken: async () => undefined,
};

function renderSignedOut(path: string) {
  window.history.replaceState(null, "", path);
  return render(
    <AuthContextProvider value={SIGNED_OUT}>
      <Console config={testConfig} transport={createMockTransport()} />
    </AuthContextProvider>,
  );
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  (document.activeElement as HTMLElement | null)?.blur();
});

afterEach(() => {
  cleanup();
  document.body.replaceChildren();
});

describe("the sign-in heading as a focus target", () => {
  test("is focusable by script and is not a Tab stop", async () => {
    renderSignedOut("/");
    const heading = await screen.findByRole("heading", { level: 1 });
    expect(heading.getAttribute("tabindex")).toBe("-1");
    // An initial load leaves the focus alone.
    expect(document.activeElement).toBe(document.body);
  });

  test("takes the focus when the missing-link page opens the sign-in screen", async () => {
    renderSignedOut("/invitations/accept");
    const link = await screen.findByRole("link", {
      name: "Go to your organizations",
    });
    await act(async () => {
      link.focus();
      fireEvent.click(link);
    });
    await settle(30);
    expect(window.location.pathname).toBe("/");
    const heading = await screen.findByRole("heading", { level: 1 });
    expect(heading.textContent).toBe("OwnSand");
    expect(document.activeElement).toBe(heading);
  });
});
