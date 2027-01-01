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
import { createQueryClient } from "./api.ts";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  rs.useRealTimers();
  window.localStorage.clear();
  window.sessionStorage.clear();
  document.documentElement.lang = "en";
  delete document.documentElement.dataset.theme;
});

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

async function refreshAfterStaleWindow() {
  rs.setSystemTime(Date.now() + 16_000);
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
}

async function selectOption(pickerName: string, optionName: string) {
  fireEvent.click(await screen.findByRole("combobox", { name: pickerName }));
  fireEvent.click(await screen.findByRole("option", { name: optionName }));
}

async function saveBillingNoticesAfterRefresh(revertEdits: boolean) {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  const api = preferencesApi();
  await renderAppWithI18n("/account/preferences", {
    api,
    queryClient: createQueryClient(),
  });

  const productUpdates = await screen.findByRole("switch", {
    name: "Product updates",
  });
  const billingNotices = screen.getByRole("switch", {
    name: "Billing and account notices",
  });
  expect(screen.getByRole("radio", { name: "Light" })).toBeTruthy();
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");

  if (revertEdits) {
    fireEvent.click(productUpdates);
    expect(productUpdates.getAttribute("aria-checked")).toBe("true");
    fireEvent.click(productUpdates);
    expect(productUpdates.getAttribute("aria-checked")).toBe("false");

    fireEvent.click(screen.getByRole("radio", { name: "Dark" }));
    fireEvent.click(screen.getByRole("radio", { name: "Light" }));

    await selectOption("Time zone", "Asia/Tokyo (UTC+09:00)");
    await selectOption("Time zone", "UTC (UTC+00:00)");
  }

  // Another session changes the shared preferences before the next foreground
  // refresh.
  api.accountPreferences = {
    ...api.accountPreferences,
    timeZone: "Asia/Seoul",
    appearance: AccountAppearance.DARK,
    productUpdatesEnabled: true,
  };
  const reads = api.calls.filter(
    (call) => call.method === "GetPreferences",
  ).length;
  await refreshAfterStaleWindow();
  await waitFor(() => {
    expect(
      api.calls.filter((call) => call.method === "GetPreferences").length,
    ).toBeGreaterThan(reads);
  });
  await settle();

  expect(
    screen.getByRole("radio", { name: "Dark" }).getAttribute("aria-checked"),
  ).toBe("true");
  expect(
    screen.getByRole("combobox", { name: "Time zone" }).textContent,
  ).toContain("Asia/Seoul");
  expect(productUpdates.getAttribute("aria-checked")).toBe("true");
  expect(document.documentElement.dataset.theme).toBe("dark");

  fireEvent.click(billingNotices);
  expect(billingNotices.getAttribute("aria-checked")).toBe("false");
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));

  await waitFor(() => {
    expect(api.accountPreferences.billingAndAccountNoticesEnabled).toBe(false);
  });
  expect(
    api.calls.find((call) => call.method === "UpdatePreferences")?.request,
  ).toMatchObject({
    language: "en",
    timeZone: "Asia/Seoul",
    appearance: AccountAppearance.DARK,
    billingAndAccountNoticesEnabled: false,
    productUpdatesEnabled: true,
  });
  await settle();
}

test("Preferences: a refresh replaces edits reverted to the saved values", async () => {
  await saveBillingNoticesAfterRefresh(true);
});

test("Preferences: a refresh replaces untouched preferences when saving notifications", async () => {
  await saveBillingNoticesAfterRefresh(false);
});

test("Preferences: keeps an edit made while a save is pending over a refresh", async () => {
  rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
  const api = preferencesApi();
  let release: () => void = () => {};
  api.gates.set(
    "UpdatePreferences",
    new Promise<void>((resolve) => {
      release = resolve;
    }),
  );
  await renderAppWithI18n("/account/preferences", {
    api,
    queryClient: createQueryClient(),
  });

  const productUpdates = await screen.findByRole("switch", {
    name: "Product updates",
  });
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");

  // Enable product updates and submit the save.
  fireEvent.click(productUpdates);
  expect(productUpdates.getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() => {
    expect(
      api.calls.filter((call) => call.method === "UpdatePreferences"),
    ).toHaveLength(1);
  });

  // Disable it again before the request settles.
  fireEvent.click(productUpdates);
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");

  // Another session changes an unrelated preference, and a foreground refresh
  // returns the pre-save product updates value before the save settles.
  api.accountPreferences = {
    ...api.accountPreferences,
    timeZone: "Asia/Seoul",
  };
  const reads = api.calls.filter(
    (call) => call.method === "GetPreferences",
  ).length;
  await refreshAfterStaleWindow();
  await waitFor(() => {
    expect(
      api.calls.filter((call) => call.method === "GetPreferences").length,
    ).toBeGreaterThan(reads);
  });
  await settle();
  expect(
    screen.getByRole("combobox", { name: "Time zone" }).textContent,
  ).toContain("Asia/Seoul");
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");

  // The save resolves with product updates enabled, but the newer off edit
  // stays on screen for the next save.
  await act(async () => {
    release();
  });
  await waitFor(() => {
    expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
    expect(
      (
        screen.getByRole("button", {
          name: "Save preferences",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(false);
  });
  await settle();
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");

  api.gates.delete("UpdatePreferences");
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() => {
    expect(api.accountPreferences.productUpdatesEnabled).toBe(false);
  });
  const updates = api.calls.filter(
    (call) => call.method === "UpdatePreferences",
  );
  expect(updates).toHaveLength(2);
  expect(updates[1]?.request).toMatchObject({ productUpdatesEnabled: false });
});
