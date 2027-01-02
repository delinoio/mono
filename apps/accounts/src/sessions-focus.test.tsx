// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { createQueryClient } from "./api.ts";
import { SessionDeviceKind, type LogtoSession } from "./logto-account.tsx";
import {
  createFakeLogtoAccountClient,
  renderApp,
  settle,
} from "./testing/render.tsx";

const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

function tabbableElements() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

function device(id: string, name: string): LogtoSession {
  return {
    id,
    device: { name },
    kind: SessionDeviceKind.Mobile,
    location: "Seoul, KR",
    ip: "198.51.100.18",
    lastActiveAt: "2026-12-26T12:00:00Z",
    current: false,
  };
}

function activeSessionsSection() {
  return screen
    .getByRole("heading", { name: "Active sessions", level: 2 })
    .closest("section")!;
}

function sessionsStatus() {
  const status = document.querySelector<HTMLElement>(
    'main p[role="status"][aria-live="polite"]',
  );
  if (!status) throw new Error("Missing sessions status region");
  return status;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

describe("sessions refresh focus", () => {
  test("moves focus to a surviving row and announces a refresh that removes the focused row", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const logtoAccount = createFakeLogtoAccountClient({
      sessions: {
        sessions: [
          device("sess-one", "Safari on iPhone"),
          device("sess-two", "Firefox on Linux"),
        ],
        authorizedApps: [],
      },
    });
    renderApp("/account/sessions", {
      logtoAccount,
      queryClient: createQueryClient(),
    });
    await screen.findByText("Firefox on Linux");
    const list = screen.getByRole("list", { name: "Active sessions" });
    const safariAction = within(list).getByRole("button", {
      name: "Sign out Safari on iPhone",
    });
    const firefoxAction = within(list).getByRole("button", {
      name: "Sign out Firefox on Linux",
    });

    await act(async () => {
      safariAction.focus();
    });
    await pressTab();
    expect(document.activeElement).toBe(firefoxAction);

    logtoAccount.sessions.sessions = logtoAccount.sessions.sessions.slice(0, 1);
    rs.setSystemTime(Date.now() + 16_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        within(activeSessionsSection()).queryByText("Firefox on Linux"),
      ).toBeNull(),
    );
    await settle(60);

    expect(document.activeElement).toBe(safariAction);
    expect(sessionsStatus().textContent).toBe("Active sessions updated.");
  });

  test("moves focus to the list heading when the last device row disappears", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const logtoAccount = createFakeLogtoAccountClient({
      sessions: {
        sessions: [device("sess-one", "Safari on iPhone")],
        authorizedApps: [],
      },
    });
    renderApp("/account/sessions", {
      logtoAccount,
      queryClient: createQueryClient(),
    });
    const list = await screen.findByRole("list", { name: "Active sessions" });
    const button = within(list).getByRole("button", {
      name: "Sign out Safari on iPhone",
    });
    await act(async () => {
      button.focus();
    });

    logtoAccount.sessions.sessions = [];
    rs.setSystemTime(Date.now() + 16_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await screen.findByText("No active sessions found.");
    await settle(60);

    const heading = screen.getByRole("heading", {
      name: "Active sessions",
      level: 2,
    });
    expect(document.activeElement).toBe(heading);
    expect(heading.tabIndex).toBe(-1);
    expect(sessionsStatus().textContent).toBe("Active sessions updated.");
  });

  test("leaves focus on another control when a refresh removes a row", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const logtoAccount = createFakeLogtoAccountClient({
      sessions: {
        sessions: [
          device("sess-one", "Safari on iPhone"),
          device("sess-two", "Firefox on Linux"),
        ],
        authorizedApps: [],
      },
    });
    renderApp("/account/sessions", {
      logtoAccount,
      queryClient: createQueryClient(),
    });
    await screen.findByText("Firefox on Linux");
    const list = screen.getByRole("list", { name: "Active sessions" });
    const firefoxAction = within(list).getByRole("button", {
      name: "Sign out Firefox on Linux",
    });
    const other = screen.getByRole("button", {
      name: "Sign out other devices",
    });
    await act(async () => {
      firefoxAction.focus();
    });
    await act(async () => {
      other.focus();
    });

    logtoAccount.sessions.sessions = logtoAccount.sessions.sessions.slice(0, 1);
    rs.setSystemTime(Date.now() + 16_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        within(activeSessionsSection()).queryByText("Firefox on Linux"),
      ).toBeNull(),
    );
    await settle(60);

    expect(document.activeElement).toBe(other);
  });
});
