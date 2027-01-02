// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import { createFakeApi } from "./testing/fake-api.ts";
import {
  deferNextCall,
  deferNextReply,
} from "./testing/form-submit-deferral.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

// Keep the normal app provider while simulating slow and unavailable catalogs.
const loadJapanese = rs.fn<() => Promise<void>>();

rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang: string) => {
        if (lang === "ko") throw new Error("catalog unavailable");
        if (lang === "ja") await loadJapanese();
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

test("Preferences ignores a pre-save reply on a later visit while the saved language loads", async () => {
  const api = createFakeApi();
  const update = deferNextCall(api, "UpdatePreferences");
  let releaseCatalog!: () => void;
  const catalog = new Promise<void>((resolve) => {
    releaseCatalog = resolve;
  });
  loadJapanese.mockReturnValue(catalog);
  await renderAppWithI18n("/account/preferences", { api });
  fireEvent.click(
    await screen.findByRole("combobox", { name: "Interface language" }),
  );
  fireEvent.click(await screen.findByRole("option", { name: "日本語" }));
  fireEvent.click(
    screen.getByRole("switch", { name: "Billing and account notices" }),
  );
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  const updates = () =>
    api.calls.filter(({ method }) => method === "UpdatePreferences");
  await waitFor(() => expect(updates()).toHaveLength(1));

  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByRole("heading", { name: "Profile", level: 1 });
  const read = deferNextReply(api, "GetPreferences");
  try {
    fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
    const save = await screen.findByRole<HTMLButtonElement>("button", {
      name: "Save preferences",
    });
    expect(await read.captured).toMatchObject({
      preferences: { billingAndAccountNoticesEnabled: true },
    });
    await act(async () => update.release());
    await waitFor(() => {
      expect(loadJapanese).toHaveBeenCalled();
      expect(save.disabled).toBe(false);
    });

    // The catalog blocks the first save's confirmation read. Deliver the old
    // snapshot now, then save only a change to product updates.
    await act(async () => read.release());
    await settle();
    fireEvent.click(screen.getByRole("switch", { name: "Product updates" }));
    fireEvent.click(save);
    await waitFor(() => expect(updates()).toHaveLength(2));
    expect(updates()[1]?.request).toMatchObject({
      language: "ja",
      billingAndAccountNoticesEnabled: false,
      productUpdatesEnabled: true,
    });
  } finally {
    update.release();
    read.release();
    await act(async () => releaseCatalog());
    await settle();
  }
  expect(api.accountPreferences.billingAndAccountNoticesEnabled).toBe(false);
});
