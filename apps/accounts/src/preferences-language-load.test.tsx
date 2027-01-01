// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

// Keep the normal app provider but let a test block the Japanese catalog for
// the saved-language synchronization on Preferences entry.
const japaneseCatalog = { failing: true };

rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang: string) => {
        if (lang === "ja" && japaneseCatalog.failing) {
          throw new Error("catalog unavailable");
        }
        return options.load(lang);
      },
    }),
}));

afterEach(() => {
  japaneseCatalog.failing = true;
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test("Preferences reports a saved language whose catalog cannot load", async () => {
  const errors: unknown[][] = [];
  const spy = rs
    .spyOn(console, "error")
    .mockImplementation((...args: unknown[]) => {
      errors.push(args);
    });
  try {
    const api = createFakeApi();
    api.accountPreferences = { ...api.accountPreferences, language: "ja" };
    await renderAppWithI18n("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    await settle();

    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    await screen.findByRole("heading", { name: "Preferences", level: 1 });

    await waitFor(() => {
      expect(
        document.querySelector('[role="alert"].topbar-language-error')
          ?.textContent,
      ).toBe("Could not load 日本語.");
    });
    expect(document.documentElement.lang).toBe("en");
    expect(
      errors.some(([event]) => event === "language_selection_failed"),
    ).toBe(true);

    const preferencesReads = api.calls.filter(
      (call) => call.method === "GetPreferences",
    ).length;
    japaneseCatalog.failing = false;

    fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    fireEvent.click(await screen.findByRole("option", { name: "日本語" }));
    await waitFor(() => expect(document.documentElement.lang).toBe("ja"));
    await waitFor(() =>
      expect(document.querySelector(".topbar-language-error")).toBeNull(),
    );
    expect(
      api.calls.filter((call) => call.method === "GetPreferences"),
    ).toHaveLength(preferencesReads);
  } finally {
    spy.mockRestore();
  }
});
