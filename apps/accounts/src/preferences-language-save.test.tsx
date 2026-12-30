// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import { createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

// Keep the normal app provider but make the selected Korean catalog fail to
// load, as it can when a language chunk is unavailable in the browser.
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang: string) => {
        if (lang === "ko") throw new Error("catalog unavailable");
        return options.load(lang);
      },
    }),
}));

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test("Preferences acknowledges a saved language when its catalog fails to load", async () => {
  const api = createFakeApi();
  await renderAppWithI18n("/account/preferences", { api });

  fireEvent.click(
    await screen.findByRole("combobox", { name: "Interface language" }),
  );
  fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));

  await waitFor(() => {
    expect(api.accountPreferences.language).toBe("ko");
    expect(screen.getByText("Preferences saved.")).toBeTruthy();
    expect(screen.getByText("Could not load 한국어.")).toBeTruthy();
  });
  await settle();
  expect(document.documentElement.lang).toBe("en");
  expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
});
