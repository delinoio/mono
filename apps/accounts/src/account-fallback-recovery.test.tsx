// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import {
  type LogtoConnectionsState,
  type LogtoSecurityState,
  type LogtoSessionsState,
} from "./logto-account.tsx";
import {
  createFakeLogtoAccountClient,
  renderApp,
  settle,
} from "./testing/render.tsx";

const UNAVAILABLE_SESSIONS: LogtoSessionsState = {
  apiAvailable: false,
  sessions: [],
  authorizedApps: [],
};

const UNAVAILABLE_CONNECTIONS: LogtoConnectionsState = {
  apiAvailable: false,
  providers: [],
  otherSignInMethodCount: 0,
};

const UNAVAILABLE_SECURITY: LogtoSecurityState = {
  apiAvailable: false,
  hasPassword: false,
  passkeys: [],
  mfaEnabled: false,
  connectedProviderCount: 0,
};

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  rs.useRealTimers();
  window.sessionStorage.clear();
  window.localStorage.clear();
});

async function refreshAfterStaleWindow() {
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
}

function statusRegion() {
  const status = document.querySelector<HTMLElement>(
    'main p[role="status"][aria-live="polite"]',
  );
  if (!status) throw new Error("Missing account status region");
  return status;
}

test("Sessions: announces recovery and focuses the active sessions heading when the fallback notice clears", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  let response = UNAVAILABLE_SESSIONS;
  let reads = 0;
  const base = createFakeLogtoAccountClient();
  const logtoAccount = {
    ...base,
    async getSessions(): Promise<LogtoSessionsState> {
      reads += 1;
      return {
        ...response,
        sessions: response.sessions.map((session) => ({ ...session })),
        authorizedApps: response.authorizedApps.map((app) => ({ ...app })),
      };
    },
  };

  renderApp("/account/sessions", {
    logtoAccount,
    queryClient: createQueryClient(),
  });
  const noticeAction = await screen.findByRole("button", {
    name: "Open sign-in settings",
  });
  await act(async () => {
    noticeAction.focus();
  });
  expect(document.activeElement).toBe(noticeAction);
  const status = statusRegion();
  expect(status.textContent).toBe("");

  response = { apiAvailable: true, sessions: [], authorizedApps: [] };
  await refreshAfterStaleWindow();
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  const heading = screen.getByRole("heading", {
    name: "Active sessions",
    level: 2,
  });
  expect(document.activeElement).toBe(heading);
  expect(heading.tabIndex).toBe(-1);
  expect(statusRegion()).toBe(status);
  expect(status.textContent).toBe("Active sessions updated.");
  const section = heading.closest("section");
  if (!section) throw new Error("Missing active sessions section");
  expect(within(section).getByText("No active sessions found.")).toBeTruthy();
  expect(screen.getByText("No authorized applications.")).toBeTruthy();
});

test("Connected accounts: announces recovery and focuses the providers heading when the fallback notice clears", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  let response = UNAVAILABLE_CONNECTIONS;
  let reads = 0;
  const base = createFakeLogtoAccountClient();
  const logtoAccount = {
    ...base,
    async getConnections(): Promise<LogtoConnectionsState> {
      reads += 1;
      return {
        ...response,
        providers: response.providers.map((provider) => ({ ...provider })),
      };
    },
  };

  renderApp("/account/connections", {
    logtoAccount,
    queryClient: createQueryClient(),
  });
  const noticeAction = await screen.findByRole("button", {
    name: "Open sign-in settings",
  });
  await act(async () => {
    noticeAction.focus();
  });
  expect(document.activeElement).toBe(noticeAction);
  const status = statusRegion();
  expect(status.textContent).toBe("");

  response = {
    apiAvailable: true,
    providers: [
      { target: "github", name: "GitHub", connected: false },
      { target: "google", name: "Google", connected: false },
      { target: "apple", name: "Apple", connected: false },
    ],
    otherSignInMethodCount: 0,
  };
  await refreshAfterStaleWindow();
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  const heading = screen.getByRole("heading", {
    name: "Sign-in providers",
    level: 2,
  });
  expect(document.activeElement).toBe(heading);
  expect(heading.tabIndex).toBe(-1);
  expect(statusRegion()).toBe(status);
  expect(status.textContent).toBe("Connected accounts updated.");
  expect(screen.getByText("GitHub")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Connect GitHub" })).toBeTruthy();
});

test("Security: announces recovery and focuses the passkeys heading when the fallback notice clears", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  let response = UNAVAILABLE_SECURITY;
  let reads = 0;
  const base = createFakeLogtoAccountClient();
  const logtoAccount = {
    ...base,
    async getSecurity(): Promise<LogtoSecurityState> {
      reads += 1;
      return {
        ...response,
        passkeys: response.passkeys.map((passkey) => ({ ...passkey })),
      };
    },
  };

  renderApp("/account/security", {
    logtoAccount,
    queryClient: createQueryClient(),
  });
  const noticeAction = await screen.findByRole("button", {
    name: "Open sign-in settings",
  });
  await act(async () => {
    noticeAction.focus();
  });
  expect(document.activeElement).toBe(noticeAction);
  const status = statusRegion();
  expect(status.textContent).toBe("");

  response = {
    apiAvailable: true,
    hasPassword: false,
    passkeys: [],
    mfaEnabled: false,
    connectedProviderCount: 0,
  };
  await refreshAfterStaleWindow();
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  const heading = screen.getByRole("heading", { name: "Passkeys", level: 2 });
  expect(document.activeElement).toBe(heading);
  expect(heading.tabIndex).toBe(-1);
  expect(statusRegion()).toBe(status);
  expect(status.textContent).toBe("Security settings updated.");
  expect(screen.getByText("No passkeys registered yet")).toBeTruthy();
});

test("Sessions: leaves focus outside the fallback notice when it clears", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  let response = UNAVAILABLE_SESSIONS;
  let reads = 0;
  const base = createFakeLogtoAccountClient();
  const logtoAccount = {
    ...base,
    async getSessions(): Promise<LogtoSessionsState> {
      reads += 1;
      return response;
    },
  };

  renderApp("/account/sessions", {
    logtoAccount,
    queryClient: createQueryClient(),
  });
  await screen.findByRole("button", { name: "Open sign-in settings" });
  const status = statusRegion();
  expect(status.textContent).toBe("");
  const signOut = screen.getByRole("button", { name: "Sign out" });
  await act(async () => {
    signOut.focus();
  });

  response = { apiAvailable: true, sessions: [], authorizedApps: [] };
  await refreshAfterStaleWindow();
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  expect(document.activeElement).toBe(signOut);
  expect(statusRegion()).toBe(status);
  expect(status.textContent).toBe("Active sessions updated.");
});
