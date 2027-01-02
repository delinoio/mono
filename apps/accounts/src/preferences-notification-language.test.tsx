// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test("Preferences: keeps the top-bar language after saving a notification change", async () => {
  const api = createFakeApi();
  api.accountPreferences = { ...api.accountPreferences, language: "en" };
  await renderAppWithI18n("/account/preferences", { api });

  expect(
    (
      await screen.findByRole("switch", { name: "Product updates" })
    ).getAttribute("aria-checked"),
  ).toBe("false");

  // Select a different interface language in the top bar while the account
  // language field still holds the saved English preference.
  fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
  fireEvent.click(await screen.findByRole("option", { name: "Deutsch" }));
  await waitFor(() => expect(document.documentElement.lang).toBe("de"));
  expect(
    screen.getByRole("combobox", {
      name: "Sprache der Benutzeroberfläche",
    }).textContent,
  ).toContain("English");

  const previousToasts = new Set(
    document.querySelectorAll('[data-slot="toast-title"]'),
  );
  fireEvent.click(screen.getByRole("switch", { name: "Produktneuigkeiten" }));
  fireEvent.click(
    screen.getByRole("button", { name: "Einstellungen speichern" }),
  );

  await waitFor(() => {
    expect(api.accountPreferences.productUpdatesEnabled).toBe(true);
  });
  await waitFor(() => {
    const titles = Array.from(
      document.querySelectorAll('[data-slot="toast-title"]'),
    )
      .filter((title) => !previousToasts.has(title))
      .map((title) => title.textContent);
    expect(titles).toEqual(["Einstellungen gespeichert."]);
  });
  await settle();

  expect(
    api.calls.find((call) => call.method === "UpdatePreferences")?.request,
  ).toMatchObject({
    language: "en",
    productUpdatesEnabled: true,
  });
  expect(api.accountPreferences.language).toBe("en");
  expect(document.documentElement.lang).toBe("de");
  expect(
    JSON.parse(window.localStorage.getItem("delino.language.selection")!).lang,
  ).toBe("de");
  expect(
    screen.getByRole("combobox", {
      name: "Sprache der Benutzeroberfläche",
    }).textContent,
  ).toContain("English");
});
