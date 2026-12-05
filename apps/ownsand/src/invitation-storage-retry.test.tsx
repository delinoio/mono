// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { PENDING_INVITATION_KEY, pendingInvitation } from "./invitation.ts";
import {
  createMockTransport,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
} from "./mock/mock-api.ts";
import { settle, testConfig } from "./test-support.tsx";

const SECRET = MOCK_INVITATION_SECRET;
const STORAGE_UNAVAILABLE =
  "Sign-in is unavailable because your browser blocks local storage.";

function authValue(options: {
  signedIn?: boolean;
  storageUnavailable?: boolean;
}): Auth {
  const signedIn = options.signedIn ?? false;
  return {
    isLoading: false,
    isAuthenticated: signedIn,
    ...(options.storageUnavailable
      ? { storageUnavailable: true as const }
      : {}),
    userId: signedIn ? MOCK_USER : undefined,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
}

function renderAt(path: string, auth: Auth) {
  window.history.replaceState(null, "", path);
  return render(
    <AuthContextProvider value={auth}>
      <Console
        config={testConfig}
        transport={createMockTransport()}
        queryClient={
          new QueryClient({
            defaultOptions: {
              queries: { retry: false },
              mutations: { retry: false },
            },
          })
        }
      />
    </AuthContextProvider>,
  );
}

/** Replaces `window.location.reload` so that the test sees the call. */
function stubReload() {
  const reload = rs.fn();
  Object.defineProperty(window.location, "reload", {
    configurable: true,
    value: reload,
  });
  return reload;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

const realSessionStorage = window.sessionStorage;

function restoreSessionStorage() {
  Object.defineProperty(window, "sessionStorage", {
    configurable: true,
    value: realSessionStorage,
  });
}

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  // A failed assertion must not leave the denied storage for later tests.
  restoreSessionStorage();
});

describe("invitation route while local storage is blocked", () => {
  test("Try again keeps the secret so the reload reaches the sign-in step", async () => {
    const reload = stubReload();
    renderAt(
      `/invitations/accept#secret=${SECRET}`,
      authValue({ storageUnavailable: true }),
    );
    expect(await screen.findByText(STORAGE_UNAVAILABLE)).toBeTruthy();
    // The fragment is gone from the address, and nothing is stored yet.
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(reload).toHaveBeenCalledTimes(1);
    expect(pendingInvitation.read()).toBe(SECRET);

    // The reload: no fragment, storage works again.
    cleanup();
    renderAt("/invitations/accept", authValue({}));
    expect(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    ).toBeTruthy();
    expect(screen.queryByText(/needs an invitation link/)).toBeNull();
  });

  test("Try again after a reload reaches the accept step for a signed-in user", async () => {
    stubReload();
    renderAt(
      `/invitations/accept#secret=${SECRET}`,
      authValue({ storageUnavailable: true }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    cleanup();
    renderAt("/invitations/accept", authValue({ signedIn: true }));
    expect(
      await screen.findByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
  });

  test("tells the user to open the original link when no storage works", async () => {
    const reload = stubReload();
    Object.defineProperty(window, "sessionStorage", {
      configurable: true,
      get() {
        throw new DOMException("denied", "SecurityError");
      },
    });
    renderAt(
      `/invitations/accept#secret=${SECRET}`,
      authValue({ storageUnavailable: true }),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(reload).not.toHaveBeenCalled();
    const alert = await screen.findByText(/open the original invitation link/);
    expect(alert.textContent).not.toMatch(/admin/i);
    restoreSessionStorage();
    expect(realSessionStorage.getItem(PENDING_INVITATION_KEY)).toBeNull();
  });

  test("Try again without an invitation link just reloads", async () => {
    const reload = stubReload();
    renderAt("/invitations/accept", authValue({ storageUnavailable: true }));
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(reload).toHaveBeenCalledTimes(1);
    expect(pendingInvitation.read()).toBeUndefined();
  });
});

describe("invitation route controls after the storage retry change", () => {
  test("a signed-out visit with a link stores nothing and removes the fragment", async () => {
    renderAt(`/invitations/accept#secret=${SECRET}`, authValue({}));
    expect(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    ).toBeTruthy();
    await settle(30);
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("a visit without a link and without a stored secret shows the missing-link message", async () => {
    renderAt("/invitations/accept", authValue({}));
    expect(await screen.findByText(/needs an invitation link/)).toBeTruthy();
  });
});
