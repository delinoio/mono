// SPDX-License-Identifier: Apache-2.0
import { AccountAppearance } from "@delino/accounts-protos/v1/account_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { toast } from "delino-ui/toast";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

const deferrals = createDeferralRegistry();

function preferencesApi(): FakeApi {
  const api = createFakeApi();
  api.accountPreferences = {
    ...api.accountPreferences,
    language: "en",
    timeZone: "UTC",
    appearance: AccountAppearance.LIGHT,
    billingAndAccountNoticesEnabled: true,
    productUpdatesEnabled: false,
  };
  return api;
}

function toastTitles(): string[] {
  return Array.from(document.querySelectorAll('[data-slot="toast-title"]')).map(
    (title) => title.textContent ?? "",
  );
}

function nonemptyAlerts(): string[] {
  return screen
    .queryAllByRole("alert")
    .filter((alert) => !alert.hasAttribute("data-ui-sdk-announcer"))
    .map((alert) => alert.textContent?.trim() ?? "")
    .filter((text) => text !== "");
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  cleanup();
  deferrals.releaseAll();
  toast.dismiss();
  await settle();
  window.localStorage.clear();
  window.sessionStorage.clear();
  document.documentElement.lang = "en";
  delete document.documentElement.dataset.theme;
});

async function startProductUpdatesSave(api: FakeApi) {
  const held = deferrals.deferNextCall(api, "UpdatePreferences");
  await renderAppWithI18n("/account/preferences", { api });
  const productUpdates = await screen.findByRole("switch", {
    name: "Product updates",
  });
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");
  fireEvent.click(productUpdates);
  expect(productUpdates.getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() => {
    expect(
      api.calls.filter((call) => call.method === "UpdatePreferences"),
    ).toHaveLength(1);
  });
  return held;
}

test("Preferences: reports a failed save after leaving and keeps the error for the next visit", async () => {
  using errorToasts = rs.spyOn(toast, "error");
  const api = preferencesApi();
  const held = await startProductUpdatesSave(api);

  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByRole("heading", { name: "Profile", level: 1 });
  expect(screen.queryByRole("heading", { name: "Preferences" })).toBeNull();

  await act(async () =>
    held.fail(new ConnectError("internal error", Code.Internal)),
  );
  await waitFor(() => expect(errorToasts).toHaveBeenCalledTimes(1));
  expect(errorToasts.mock.calls[0]?.[0]).toBe(
    "Something went wrong. Try again.",
  );
  await waitFor(() =>
    expect(toastTitles()).toContain("Something went wrong. Try again."),
  );
  expect(
    screen.getByRole("heading", { name: "Profile", level: 1 }),
  ).toBeTruthy();
  expect(api.accountPreferences.productUpdatesEnabled).toBe(false);

  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  expect(
    await screen.findByRole("heading", { name: "Preferences", level: 1 }),
  ).toBeTruthy();
  await waitFor(() =>
    expect(nonemptyAlerts()).toContain("Something went wrong. Try again."),
  );
  expect(
    screen
      .getByRole("switch", { name: "Product updates" })
      .getAttribute("aria-checked"),
  ).toBe("false");

  // The retained failure is shown once, not again on a later visit.
  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByRole("heading", { name: "Profile", level: 1 });
  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  await screen.findByRole("heading", { name: "Preferences", level: 1 });
  await settle();
  expect(nonemptyAlerts()).toEqual([]);
});

test("Preferences: keeps the inline error when the save fails while the page stays open", async () => {
  using errorToasts = rs.spyOn(toast, "error");
  const api = preferencesApi();
  const held = await startProductUpdatesSave(api);

  await act(async () =>
    held.fail(new ConnectError("internal error", Code.Internal)),
  );
  await waitFor(() =>
    expect(nonemptyAlerts()).toContain("Something went wrong. Try again."),
  );
  expect(
    screen
      .getByRole("switch", { name: "Product updates" })
      .getAttribute("aria-checked"),
  ).toBe("true");
  expect(errorToasts).not.toHaveBeenCalled();
  expect(api.accountPreferences.productUpdatesEnabled).toBe(false);
});

test("Preferences: clears a retained failure when a later save starts", async () => {
  using errorToasts = rs.spyOn(toast, "error");
  const api = preferencesApi();
  const held = await startProductUpdatesSave(api);

  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByRole("heading", { name: "Profile", level: 1 });
  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  await screen.findByRole("heading", { name: "Preferences", level: 1 });

  // The earlier visit's save fails after the new visit has mounted. The new
  // visit shows the toast and the app retains the failure for a later visit.
  await act(async () =>
    held.fail(new ConnectError("internal error", Code.Internal)),
  );
  await waitFor(() => expect(errorToasts).toHaveBeenCalledTimes(1));
  await settle();
  expect(nonemptyAlerts()).toEqual([]);

  // A successful save on the open visit clears the retained failure.
  const productUpdates = screen.getByRole("switch", {
    name: "Product updates",
  });
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");
  fireEvent.click(productUpdates);
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() =>
    expect(api.accountPreferences.productUpdatesEnabled).toBe(true),
  );
  await settle();

  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByRole("heading", { name: "Profile", level: 1 });
  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  await screen.findByRole("heading", { name: "Preferences", level: 1 });
  await settle();
  expect(nonemptyAlerts()).toEqual([]);
  expect(
    screen
      .getByRole("switch", { name: "Product updates" })
      .getAttribute("aria-checked"),
  ).toBe("true");
});
