// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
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
    name: "Disconnect Google",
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
    within(row("Google")).getByRole("button", { name: "Connect Google" }),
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
    within(row("Google")).getByRole("button", { name: "Disconnect Google" }),
  ).toBeTruthy();
  expect(document.activeElement).not.toBe(originalButton);
  expect(status.textContent).toContain("Google: Connected");
  expect(status.textContent).toContain("Apple: Not connected");
});

test("Connected accounts: a background refresh announces an additional provider linked and unlinked", async () => {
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
  await screen.findByRole("list", { name: "Sign-in providers" });
  const status = document.querySelector<HTMLElement>(
    'p[role="status"][aria-live="polite"]',
  );
  if (!status) throw new Error("Missing connections status region");
  expect(reads).toBe(1);
  expect(status.textContent).toBe("");

  // Linking an additional provider adds its row and announces it.
  response = {
    ...connectionsState(["github", "google"]),
    providers: [
      ...connectionsState(["github", "google"]).providers,
      { target: "custom", name: "Custom", connected: true },
    ],
  };
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => expect(reads).toBe(2));
  await settle();

  expect(screen.getByText("Custom")).toBeTruthy();
  expect(status.textContent).toContain("Custom: Connected");

  // Unlinking the additional provider removes its row and announces it.
  response = connectionsState(["github", "google"]);
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  await waitFor(() => expect(reads).toBe(3));
  await settle();

  expect(screen.queryByText("Custom")).toBeNull();
  expect(status.textContent).toContain("Custom: Not connected");
  expect(status.textContent).not.toContain("Custom: Connected");
});

test("Connected accounts: a confirmed disconnect returns focus to the provider row label", async () => {
  const logtoAccount = createFakeLogtoAccountClient({
    connections: { otherSignInMethodCount: 0 },
  });
  renderApp("/account/connections", { logtoAccount });
  const list = await screen.findByRole("list", {
    name: "Sign-in providers",
  });
  const row = (name: string) => {
    const item = within(list).getByText(name).closest("li");
    if (!item) throw new Error(`Missing row for ${name}`);
    return item;
  };
  const disconnect = within(row("Google")).getByRole("button", {
    name: "Disconnect Google",
  }) as HTMLButtonElement;

  // Cancelling returns focus to the unchanged Disconnect action.
  await act(async () => {
    disconnect.focus();
    fireEvent.click(disconnect);
  });
  let dialog = await screen.findByRole("alertdialog");
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(document.activeElement).toBe(disconnect);

  // Confirming replaces the opener with Connect, so focus moves to the row.
  await act(async () => {
    disconnect.focus();
    fireEvent.click(disconnect);
  });
  dialog = await screen.findByRole("alertdialog");
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Disconnect" }));
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  await settle();

  expect(
    within(row("Google")).getByRole("button", { name: "Connect Google" }),
  ).toBeTruthy();
  expect(document.activeElement).toBe(
    within(row("Google")).getByText("Google"),
  );
});

test("Connected accounts: a stale disconnect completion does not change a later dialog return focus", async () => {
  let resolveGoogle!: () => void;
  // Workaround: tsconfig lib is ES2023, which lacks Promise.withResolvers.
  // Remove this wrapper when the lib includes ES2024.
  const googleGate = new Promise<void>((resolve) => {
    resolveGoogle = resolve;
  });
  const base = createFakeLogtoAccountClient({
    connections: { otherSignInMethodCount: 1 },
  });
  const logtoAccount = {
    ...base,
    async disconnectProvider(target: string) {
      if (target === "google") await googleGate;
      return base.disconnectProvider(target);
    },
  };
  renderApp("/account/connections", { logtoAccount });
  const list = await screen.findByRole("list", {
    name: "Sign-in providers",
  });
  const row = (name: string) => {
    const item = within(list).getByText(name).closest("li");
    if (!item) throw new Error(`Missing row for ${name}`);
    return item;
  };
  const googleDisconnect = within(row("Google")).getByRole("button", {
    name: "Disconnect Google",
  }) as HTMLButtonElement;
  const githubDisconnect = within(row("GitHub")).getByRole("button", {
    name: "Disconnect GitHub",
  }) as HTMLButtonElement;

  // Confirm Google's disconnect, then dismiss its dialog while pending.
  await act(async () => {
    googleDisconnect.focus();
    fireEvent.click(googleDisconnect);
  });
  let dialog = await screen.findByRole("alertdialog");
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Disconnect" }));
  });
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  // Open GitHub's dialog while Google's request is still pending.
  await act(async () => {
    githubDisconnect.focus();
    fireEvent.click(githubDisconnect);
  });
  dialog = await screen.findByRole("alertdialog");
  expect(dialog.textContent).toContain("GitHub");

  // Google's late completion must not replace GitHub's return target.
  await act(async () => {
    resolveGoogle();
  });
  await waitFor(() =>
    expect(
      within(row("Google")).getByRole("button", { name: "Connect Google" }),
    ).toBeTruthy(),
  );
  await settle();

  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  });
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(document.activeElement).toBe(githubDisconnect);
});
