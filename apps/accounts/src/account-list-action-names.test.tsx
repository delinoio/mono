// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import {
  SessionBrowser,
  SessionDeviceKind,
  SessionOperatingSystem,
} from "./logto-account.tsx";
import { createFakeLogtoAccountClient, renderApp } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
});

test("Sessions: names the affected device and application in each list action", async () => {
  const logtoAccount = createFakeLogtoAccountClient({
    sessions: {
      sessions: [
        {
          id: "sess-iphone",
          device: {
            browser: SessionBrowser.Safari,
            os: SessionOperatingSystem.IPhone,
          },
          kind: SessionDeviceKind.Mobile,
          current: false,
        },
        {
          id: "sess-linux",
          device: {
            browser: SessionBrowser.Chrome,
            os: SessionOperatingSystem.Linux,
          },
          kind: SessionDeviceKind.Browser,
          current: false,
        },
        {
          id: "sess-windows",
          device: {
            browser: SessionBrowser.Firefox,
            os: SessionOperatingSystem.Windows,
          },
          kind: SessionDeviceKind.Browser,
          current: false,
        },
        {
          id: "sess-macos",
          device: {
            browser: SessionBrowser.Edge,
            os: SessionOperatingSystem.MacOS,
          },
          kind: SessionDeviceKind.Browser,
          current: false,
        },
        {
          id: "sess-opera",
          device: {
            browser: SessionBrowser.Opera,
            os: SessionOperatingSystem.Android,
          },
          kind: SessionDeviceKind.Mobile,
          current: false,
        },
        {
          id: "sess-android",
          device: {
            browser: SessionBrowser.Chrome,
            os: SessionOperatingSystem.Android,
          },
          kind: SessionDeviceKind.Mobile,
          current: false,
        },
        {
          id: "sess-cli",
          device: { name: "DeliDev CLI on macOS" },
          kind: SessionDeviceKind.DeviceAuth,
          current: false,
        },
      ],
      authorizedApps: [
        { id: "grant-notes", name: "Notes", scopes: "openid profile" },
        { id: "grant-cli", name: "Delino CLI", scopes: "openid profile" },
        { id: "grant-run", name: "SandRun", scopes: "openid" },
      ],
    },
  });
  renderApp("/account/sessions", { logtoAccount });

  const names = [
    "Sign out Safari on iPhone",
    "Sign out Chrome on Linux",
    "Sign out Firefox on Windows",
    "Sign out Edge on macOS",
    "Sign out Opera on Android",
    "Sign out Chrome on Android",
    "Revoke DeliDev CLI on macOS",
    "Revoke access Notes",
    "Revoke access Delino CLI",
    "Revoke access SandRun",
  ];
  for (const name of names) {
    const button = await screen.findByRole("button", { name });
    button.focus();
    expect(document.activeElement).toBe(button);
  }
  const activeList = screen.getByRole("list", { name: "Active sessions" });
  expect(
    within(activeList).queryByRole("button", { name: "Sign out" }),
  ).toBeNull();
  expect(
    within(activeList).queryByRole("button", { name: "Revoke" }),
  ).toBeNull();
  const appsList = screen.getByRole("list", {
    name: "Authorized applications",
  });
  expect(
    within(appsList).queryByRole("button", { name: "Revoke access" }),
  ).toBeNull();
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

test("Connected accounts: names the affected provider in each list action", async () => {
  const logtoAccount = createFakeLogtoAccountClient({
    connections: {
      providers: [
        {
          target: "github",
          name: "GitHub",
          connected: true,
          identityLabel: "@alexkim",
        },
        {
          target: "google",
          name: "Google",
          connected: true,
          identityLabel: "alex@delino.io",
        },
        {
          target: "apple",
          name: "Apple",
          connected: true,
          identityLabel: "alex@icloud.com",
        },
      ],
      otherSignInMethodCount: 0,
    },
  });
  renderApp("/account/connections", { logtoAccount });

  for (const name of [
    "Disconnect GitHub",
    "Disconnect Google",
    "Disconnect Apple",
  ]) {
    const button = await screen.findByRole("button", { name });
    button.focus();
    expect(document.activeElement).toBe(button);
  }
  expect(screen.queryByRole("button", { name: "Disconnect" })).toBeNull();
  expect(screen.queryByRole("alertdialog")).toBeNull();
});

test("Connected accounts: keeps focus on actions without activating them", async () => {
  const logtoAccount = createFakeLogtoAccountClient({
    connections: {
      providers: [
        {
          target: "github",
          name: "GitHub",
          connected: true,
          identityLabel: "@alexkim",
        },
        { target: "google", name: "Google", connected: false },
      ],
      otherSignInMethodCount: 1,
    },
  });
  renderApp("/account/connections", { logtoAccount });

  const disconnect = await screen.findByRole("button", {
    name: "Disconnect GitHub",
  });
  disconnect.focus();
  expect(document.activeElement).toBe(disconnect);

  const connect = screen.getByRole("button", { name: "Connect Google" });
  connect.focus();
  expect(document.activeElement).toBe(connect);

  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(logtoAccount.openedUrls).toHaveLength(0);
  expect(
    logtoAccount.connections.providers.find(
      (provider) => provider.target === "github",
    )?.connected,
  ).toBe(true);
});
