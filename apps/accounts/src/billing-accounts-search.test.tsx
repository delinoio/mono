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
import { renderApp, settle } from "./testing/render.tsx";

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
  test("ignores spaces and Unicode NEXT LINE at the edges of a query", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const [first, second] = api.accounts.values();
    first!.name = "Billing QA WA";
    second!.name = "Billing QA WB";

    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Billing QA WA/ });
    await screen.findByRole("link", { name: /Billing QA WB/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });

    for (const query of ["WA", "\u0085WA\u0085", " WA "]) {
      await type(search, query);
      expect(screen.getByRole("link", { name: /Billing QA WA/ })).toBeTruthy();
      expect(screen.queryByRole("link", { name: /Billing QA WB/ })).toBeNull();
    }
  });

  test("announces no matches in a status region and clears it when matches return", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.name = "Test one";
    addBillingAccounts(api, 1);
    const other = [...api.accounts.entries()].find(
      ([id]) => id !== ACCOUNT_ID,
    )![1];
    other.name = "Another";

    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Test one/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });
    search.focus();
    const statusText = () =>
      screen
        .getAllByRole("status")
        .map((element) => element.textContent)
        .join("");

    expect(statusText()).toBe("");

    await type(search, "Missing");
    expect(screen.queryByRole("link", { name: /Test one/ })).toBeNull();
    expect(screen.queryByRole("link", { name: /Another/ })).toBeNull();
    expect(statusText()).toBe("No billing accounts match your search");
    expect(document.activeElement).toBe(search);

    await type(search, "Test");
    expect(screen.getByRole("link", { name: /Test one/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Another/ })).toBeNull();
    expect(statusText()).toBe("");
    expect(document.activeElement).toBe(search);

    await type(search, "");
    expect(screen.getByRole("link", { name: /Test one/ })).toBeTruthy();
    expect(screen.getByRole("link", { name: /Another/ })).toBeTruthy();
    expect(statusText()).toBe("");
    expect(document.activeElement).toBe(search);
  });

  test("waits for every page before declaring that a search has no matches", async () => {
    const api = createFakeApi();
    // The seeded account and 200 more make a one-row continuation page.
    addBillingAccounts(api, 200);
    const thirdId = "0193a1b2-0001-7000-8000-000000000200";
    api.accounts.get(thirdId)!.name = "Third";

    let requests = 0;
    const held: Array<() => void> = [];
    api.gates.set("ListBillingAccounts", {
      then(resolve: () => void) {
        requests += 1;
        if (requests === 1) resolve();
        else held.push(resolve);
      },
    } as unknown as Promise<unknown>);

    renderApp("/billing", { api });
    const firstAccount = await screen.findByRole("link", {
      name: /Acme Robotics/,
    });
    expect(firstAccount).toBeTruthy();
    await screen.findByText("Loading more");

    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });
    await type(search, "Third");

    expect(
      screen.queryByText("No billing accounts match your search"),
    ).toBeNull();
    expect(screen.getByText("Loading more")).toBeTruthy();

    await act(async () => {
      for (const resolve of held.splice(0)) resolve();
    });

    expect(await screen.findByRole("link", { name: /Third/ })).toBeTruthy();
    expect(
      screen.queryByText("No billing accounts match your search"),
    ).toBeNull();
  });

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

  test("restores the query and filtered list after browser Back from an account", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 3);
    const [targetId, target] = [...api.accounts.entries()].find(
      ([, account]) => account.name === "Account 0002",
    )!;
    target.name = "ZZZZ Holdings";
    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });
    await type(search, "ZZZZ");
    const link = screen.getByRole("link", { name: /ZZZZ Holdings/ });
    expect(link.getAttribute("href")).toBe(`/billing/${targetId}`);
    expect(screen.queryByRole("link", { name: /Acme Robotics/ })).toBeNull();

    await act(async () => {
      fireEvent.click(link);
    });
    await screen.findByRole("heading", { name: "ZZZZ Holdings", level: 1 });

    await act(async () => {
      window.history.back();
    });
    await settle(20);
    await screen.findByRole("heading", { name: "Billing accounts", level: 1 });
    const restored = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    }) as HTMLInputElement;
    expect(restored.value).toBe("ZZZZ");
    expect(screen.getByRole("link", { name: /ZZZZ Holdings/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /Acme Robotics/ })).toBeNull();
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

  test("matches Greek name prefixes regardless of letter case or sigma form", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 3);
    const added = [...api.accounts.entries()]
      .filter(([id]) => id !== ACCOUNT_ID)
      .map(([, account]) => account);
    added[0]!.name = "ΟΣΑ";
    added[1]!.name = "οσα";
    added[2]!.name = "Other";

    renderApp("/billing", { api });
    await screen.findByRole("link", { name: /Acme Robotics/ });
    const search = screen.getByRole("searchbox", {
      name: "Search billing accounts",
    });
    const greekMatches = () => screen.getAllByRole("link", { name: /ΟΣΑ|οσα/ });
    const expectGreekMatches = () => {
      expect(greekMatches()).toHaveLength(2);
      expect(screen.queryByRole("link", { name: /Other/ })).toBeNull();
      expect(screen.queryByRole("link", { name: /Acme Robotics/ })).toBeNull();
    };

    for (const query of ["Ο", "ΟΣ", "ΟΣΑ"]) {
      await type(search, query);
      expectGreekMatches();
    }
    await type(search, "οσ");
    expectGreekMatches();
  });
});
