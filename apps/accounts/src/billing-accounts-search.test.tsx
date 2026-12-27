// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  createFakeApi,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function type(element: Element, value: string) {
  await act(async () => {
    fireEvent.input(element, { target: { value } });
  });
}

describe("billing accounts search", () => {
  test("keeps the search field visible when a refresh shrinks the list to one account while a query is active", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const [secondAccountId, secondAccount] = [...api.accounts.entries()].find(
      ([id]) => id !== ACCOUNT_ID,
    )!;

    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });

    await type(search, secondAccount.name);
    expect(screen.queryByRole("link", { name: /Acme Robotics/ })).toBeNull();
    expect(
      screen.getByRole("link", { name: new RegExp(secondAccount.name) }),
    ).toBeTruthy();

    // Another administrator removes membership from the second account and a
    // background visibility refresh updates the list to only one account.
    api.accounts.delete(secondAccountId);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });

    await screen.findByText("No billing accounts match your search");
    const activeSearch = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    }) as HTMLInputElement;
    expect(activeSearch.value).toBe(secondAccount.name);

    // Clearing the query restores the remaining account and hides the search bar.
    await type(activeSearch, "");
    await waitFor(() =>
      expect(screen.getByRole("link", { name: /Acme Robotics/ })).toBeTruthy(),
    );
    expect(
      screen.queryByRole("searchbox", { name: "Search billing accounts" }),
    ).toBeNull();
  });

  test("finds the same accounts for composed and decomposed spellings", async () => {
    const composed = "Billing QA Caf\u00e9";
    const decomposed = "Billing QA Cafe\u0301";
    const api = createFakeApi();
    addBillingAccounts(api, 2);
    const [first, second] = [...api.accounts.entries()]
      .filter(([id]) => id !== ACCOUNT_ID)
      .map(([, account]) => account);
    first!.name = `${composed} one`;
    second!.name = `${decomposed} two`;

    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });
    const shownAccounts = () =>
      screen
        .getAllByRole("link", { name: /Billing QA|Acme/ })
        .map((link) => link.getAttribute("href"));

    for (const query of [composed, decomposed, decomposed.toUpperCase()]) {
      await type(search, query);
      expect(shownAccounts()).toHaveLength(2);
      expect(screen.queryByRole("link", { name: /Acme Robotics/ })).toBeNull();
    }
  });
});
