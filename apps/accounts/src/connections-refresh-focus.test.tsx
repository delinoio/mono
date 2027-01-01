// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import {
  type LogtoConnectedAccount,
  type LogtoConnectionsState,
} from "./logto-account.tsx";
import {
  createFakeLogtoAccountClient,
  renderApp,
  settle,
} from "./testing/render.tsx";

const PROVIDERS = [
  { target: "github", name: "GitHub" },
  { target: "google", name: "Google" },
  { target: "apple", name: "Apple" },
] as const;

function connectionsState(
  connectedTargets: readonly string[],
): LogtoConnectionsState {
  const connected = new Set(connectedTargets);
  return {
    apiAvailable: true,
    providers: PROVIDERS.map((provider): LogtoConnectedAccount => ({
      ...provider,
      connected: connected.has(provider.target),
    })),
    otherSignInMethodCount: 0,
  };
}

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

test("Connected accounts: a refreshed provider action reversal moves focus to the provider label and announces the change", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  let response = connectionsState(["github", "google"]);
  let reads = 0;
  const base = createFakeLogtoAccountClient({
    connections: { otherSignInMethodCount: 0 },
  });
  const logtoAccount = {
    ...base,
    async getConnections() {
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

  const list = await screen.findByRole("list", {
    name: "Sign-in providers",
  });
  const row = (name: string) => {
    const item = within(list).getByText(name).closest("li");
    if (!item) throw new Error(`Missing row for ${name}`);
    return item;
  };

  const googleRow = row("Google");
  const originalButton = within(googleRow).getByRole("button", {
    name: "Disconnect",
  }) as HTMLButtonElement;
  originalButton.focus();
  expect(document.activeElement).toBe(originalButton);
  expect(reads).toBe(1);

  // A background refresh reports Google disconnected and Apple connected.
  response = connectionsState(["github", "apple"]);
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  const googleLabel = within(row("Google")).getByText("Google");
  expect(originalButton.isConnected).toBe(false);
  expect(document.activeElement).toBe(googleLabel);
  expect((googleLabel as HTMLElement).tabIndex).toBe(-1);
  expect(
    within(row("Google")).getByRole("button", { name: "Connect" }),
  ).toBeTruthy();
  expect(document.activeElement).not.toBe(originalButton);

  const status = document.querySelector<HTMLElement>(
    'p[role="status"][aria-live="polite"]',
  );
  if (!status) throw new Error("Missing connections status region");
  expect(status.textContent).toContain("Google: Not connected");
  expect(status.textContent).toContain("Apple: Connected");

  // A second background refresh reverses Google again.
  response = connectionsState(["github", "google"]);
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => expect(reads).toBe(3));
  await settle();

  expect(originalButton.isConnected).toBe(false);
  expect(document.activeElement).toBe(googleLabel);
  expect(
    within(row("Google")).getByRole("button", { name: "Disconnect" }),
  ).toBeTruthy();
  expect(document.activeElement).not.toBe(originalButton);
  expect(status.textContent).toContain("Google: Connected");
  expect(status.textContent).toContain("Apple: Not connected");
});
