// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderApp, renderAppWithI18n } from "./testing/render.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  document.title = "";
});

afterEach(() => {
  cleanup();
  document.documentElement.lang = "en";
});

describe("document title", () => {
  test("identifies the active account section", async () => {
    renderApp("/account", { api: createFakeApi() });
    await waitFor(() =>
      expect(document.title).toBe("Profile · Delino Accounts"),
    );
    const nav = await screen.findByRole("navigation", {
      name: "Account sections",
    });
    fireEvent.click(within(nav).getByRole("link", { name: "Security" }));
    await waitFor(() =>
      expect(document.title).toBe("Security · Delino Accounts"),
    );
  });

  test("identifies the active billing account section", async () => {
    renderApp(`/billing/${ACCOUNT_ID}/usage`, { api: createFakeApi() });
    await waitFor(() => expect(document.title).toBe("Usage · Delino Accounts"));
    const nav = await screen.findByRole("navigation", {
      name: "Billing account sections",
    });
    fireEvent.click(within(nav).getByRole("link", { name: "Invoices" }));
    await waitFor(() =>
      expect(document.title).toBe("Invoices · Delino Accounts"),
    );
  });

  test("identifies a missing page", async () => {
    renderApp("/missing", { api: createFakeApi() });
    await screen.findByRole("heading", { name: "Page not found" });
    expect(document.title).toBe("Page not found · Delino Accounts");
  });

  test("uses the selected language", async () => {
    const api = createFakeApi();
    api.accountPreferences.language = "ko";
    await renderAppWithI18n("/account", { api });
    await waitFor(() =>
      expect(document.title).toBe("프로필 · Delino Accounts"),
    );
  });
});
