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
import { HEAVY_LIST_WAIT_MS } from "./testing/list-rows.ts";
import { renderApp } from "./testing/render.tsx";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

describe("billing account switcher", () => {
  test("loads all pages on demand so accounts beyond the first 200 can be selected", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 200);
    const [laterAccountId, laterAccount] = [...api.accounts.entries()].at(-1)!;
    expect(laterAccountId).not.toBe(ACCOUNT_ID);

    renderApp(ACCOUNT_PATH, { api });
    await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });

    // On-demand: opening the account page alone does not list accounts.
    expect(
      api.calls.filter((call) => call.method === "ListBillingAccounts"),
    ).toHaveLength(0);

    await click(screen.getByRole("button", { name: "Switch billing account" }));

    const laterItem = await screen.findByText(
      laterAccount.name,
      { selector: '[role="menuitem"]' },
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    expect(
      api.calls
        .filter((call) => call.method === "ListBillingAccounts")
        .map((call) => call.request.pageToken),
    ).toEqual(["", expect.stringMatching(/./)]);

    await click(laterItem);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${laterAccountId}`),
    );
    expect(
      await screen.findByRole("heading", { name: laterAccount.name, level: 1 }),
    ).toBeTruthy();
  });
});
