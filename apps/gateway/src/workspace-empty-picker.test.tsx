// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type Host, setHost, Workspace } from "./embed";
import type { Values } from "./operations";

const emptyDirectory: Values = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
  Teams: [],
  Workspaces: [],
  Permissions: { "org-1": ["view", "manage", "manage_roles"] },
};

const recoveredDirectory: Values = {
  ...emptyDirectory,
  Teams: [
    { ID: "team-1", Name: "Alpha", Organization: "org-1" },
    { ID: "team-2", Name: "Beta", Organization: "org-1" },
  ],
  Workspaces: [
    { ID: "w-1", Name: "Default", Team: "team-1" },
    { ID: "w-2", Name: "Default", Team: "team-2" },
  ],
  Permissions: {
    "org-1": ["view", "manage", "manage_roles"],
    "team-1": ["view", "manage", "manage_roles"],
    "team-2": ["view", "manage", "manage_roles"],
    "w-1": ["view"],
    "w-2": ["view"],
  },
};

const hostedActions = new Set([
  "identity.list",
  "usage.get",
  "team.create",
  "workspace.create",
]);

const originalMatchMedia = window.matchMedia;

function mockMatchMedia(mobile: boolean) {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => ({
      media: query,
      matches: mobile && query.includes("900px"),
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => true,
    }),
  });
}

function host(): Host {
  return {
    origin: "https://api.example",
    token: async () => "access-token",
    actions: hostedActions,
    accountUrl: "https://accounts.example",
    installations: () => <h1 id="title">Managed installations</h1>,
    organizationId: "org-1",
  };
}

afterEach(() => {
  cleanup();
  setHost(undefined);
  window.history.replaceState(null, "", window.location.pathname);
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: originalMatchMedia,
  });
  rs.restoreAllMocks();
});

/** Moves focus to the previous tab stop, as a browser handles Shift+Tab. */
function pressShiftTab() {
  const focusable = Array.from(
    document.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  ).filter((element) => element.tabIndex >= 0);
  const index = focusable.indexOf(document.activeElement as HTMLElement);
  expect(index).toBeGreaterThan(-1);
  const previous = focusable[index - 1];
  expect(previous).toBeTruthy();
  previous.focus();
  return previous;
}

function assertNoOperativeWorkspacePicker() {
  const picker = screen.queryByRole("combobox", { name: "Workspace" });
  expect(picker).toBeNull();

  const refresh = screen.getByRole("button", { name: "Refresh" });
  refresh.focus();
  expect(document.activeElement).toBe(refresh);
  const previous = pressShiftTab();
  expect(previous.tagName).not.toBe("SELECT");
  expect(previous.getAttribute("role")).not.toBe("combobox");
  fireEvent.keyDown(previous, { key: "ArrowDown" });
  expect(screen.queryByRole("combobox", { name: "Workspace" })).toBeNull();
  expect(document.activeElement?.tagName).not.toBe("SELECT");
}

test.each([false, true])(
  "Gateway Cloud explains the empty workspace directory instead of focusing a blank picker (mobile: %s)",
  async (mobile) => {
    mockMatchMedia(mobile);
    setHost(host());
    let directory: Values = emptyDirectory;
    let pendingIdentity: Promise<Response> | undefined;
    let disconnected = false;
    rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
      const { action } = JSON.parse(String(init?.body));
      if (action === "identity.list") {
        if (disconnected) {
          disconnected = false;
          throw new TypeError("Failed to fetch");
        }
        if (pendingIdentity) {
          const pending = pendingIdentity;
          pendingIdentity = undefined;
          return pending;
        }
      }
      return Response.json({
        resultJson: JSON.stringify(
          action === "identity.list"
            ? directory
            : action === "usage.get"
              ? { Requests: 0 }
              : [],
        ),
      });
    });

    window.history.replaceState(null, "", "/");
    render(
      <Workspace
        session={{ ID: "session" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Open Access" }));
    await screen.findByRole("heading", { name: /^Workspaces/ });

    expect(screen.getByText("No workspaces available")).toBeTruthy();
    assertNoOperativeWorkspacePicker();

    // A disconnected refresh keeps the empty explanation and never adds a blank picker.
    disconnected = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Could not verify the result. Check your connection and the current state before retrying.",
    );
    await waitFor(() =>
      expect(screen.queryByText("Loading Access…")).toBeNull(),
    );
    expect(screen.getByText("No workspaces available")).toBeTruthy();
    assertNoOperativeWorkspacePicker();

    // A held retry also keeps the empty state instead of a blank picker.
    directory = recoveredDirectory;
    let release!: (response: Response) => void;
    pendingIdentity = new Promise((resolve) => {
      release = resolve;
    });
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByText("Loading Access…");
    expect(screen.getByText("No workspaces available")).toBeTruthy();
    assertNoOperativeWorkspacePicker();

    // Finishing the retry with two workspaces restores the operative picker.
    release(Response.json({ resultJson: JSON.stringify(recoveredDirectory) }));
    const picker = (await screen.findByRole("combobox", {
      name: "Workspace",
    })) as HTMLSelectElement;
    await waitFor(() =>
      expect(
        within(picker)
          .getAllByRole("option")
          .map((option) => option.textContent),
      ).toEqual(["Default · Alpha", "Default · Beta"]),
    );
    expect(screen.queryByText("No workspaces available")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();

    const refresh = screen.getByRole("button", { name: "Refresh" });
    refresh.focus();
    expect(pressShiftTab()).toBe(picker);
    fireEvent.keyDown(picker, { key: "ArrowDown" });
    expect(document.activeElement).toBe(picker);
    expect(picker.value).toBe("w-1");
  },
);
