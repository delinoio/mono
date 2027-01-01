// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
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

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

async function pressEscape(element: Element) {
  await act(async () => {
    fireEvent.keyDown(element, { key: "Escape" });
  });
  await settle(60);
}

async function openTopUp() {
  const open = within(
    screen.getByRole("region", { name: "Balance" }),
  ).getByRole("button", { name: "Top up" });
  await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
  await click(open);
  return screen.getByRole("dialog");
}

test("identifies the charged billing account in the top-up dialog after switching between namesakes", async () => {
  const api = createFakeApi();
  addBillingAccounts(api, 2);
  const account = api.accounts.get(ACCOUNT_ID)!;
  const [twinId, twin] = [...api.accounts.entries()][1]!;
  const [uniqueId, unique] = [...api.accounts.entries()][2]!;
  const sharedName = "Shared Team";
  // Two owner accounts with the same loaded name, balance and an empty
  // organization preview.
  for (const item of [account, twin]) {
    item.name = sharedName;
    item.balance = 12_345_678n;
    item.linked = [];
  }
  const uniqueName = unique.name;
  expect(new Set([ACCOUNT_ID, twinId, uniqueId]).size).toBe(3);

  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  await screen.findByRole("heading", { name: sharedName, level: 1 });

  // The switcher shows the distinct IDs of the namesakes.
  const trigger = screen.getByRole("button", {
    name: /, Switch billing account$/,
  });
  await click(trigger);
  const item = async (id: string) =>
    (
      await screen.findByText(`Account ID: ${id}`, {
        selector: '[role="menuitem"] *',
      })
    ).closest('[role="menuitem"]')!;
  expect(await item(ACCOUNT_ID)).toBeTruthy();
  expect(await item(twinId)).toBeTruthy();
  expect(screen.queryByText(`Account ID: ${uniqueId}`)).toBeNull();
  await click(trigger);

  // The dialog identifies the first namesake by its account name and ID.
  let topUp = await openTopUp();
  expect(
    within(topUp).getByText(`Billing account: ${sharedName}`),
  ).toBeTruthy();
  expect(within(topUp).getByText(`Account ID: ${ACCOUNT_ID}`)).toBeTruthy();
  expect(within(topUp).queryByText(`Account ID: ${twinId}`)).toBeNull();
  expect(
    (within(topUp).getByRole("button", { name: "Top up" }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);
  expect(
    api.calls.filter((call) => call.method === "CreateTopUp"),
  ).toHaveLength(0);

  // Dismiss it, select the second namesake by ID and open Top up again.
  await pressEscape(topUp);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await click(trigger);
  await click(await item(twinId));
  await waitFor(() =>
    expect(window.location.pathname).toBe(`/billing/${twinId}`),
  );
  await screen.findByRole("heading", { name: sharedName, level: 1 });

  topUp = await openTopUp();
  expect(
    within(topUp).getByText(`Billing account: ${sharedName}`),
  ).toBeTruthy();
  expect(within(topUp).getByText(`Account ID: ${twinId}`)).toBeTruthy();
  expect(within(topUp).queryByText(`Account ID: ${ACCOUNT_ID}`)).toBeNull();
  expect(
    (within(topUp).getByRole("button", { name: "Top up" }) as HTMLButtonElement)
      .disabled,
  ).toBe(false);
  expect(
    api.calls.filter((call) => call.method === "CreateTopUp"),
  ).toHaveLength(0);
  await pressEscape(topUp);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  // An account whose loaded name is unique shows its name without an ID.
  await click(
    screen.getByRole("button", { name: /, Switch billing account$/ }),
  );
  await click(
    await screen.findByText(uniqueName, { selector: '[role="menuitem"]' }),
  );
  await waitFor(() =>
    expect(window.location.pathname).toBe(`/billing/${uniqueId}`),
  );
  await screen.findByRole("heading", { name: uniqueName, level: 1 });
  topUp = await openTopUp();
  expect(
    within(topUp).getByText(`Billing account: ${uniqueName}`),
  ).toBeTruthy();
  expect(within(topUp).queryByText(/Account ID:/)).toBeNull();
  await pressEscape(topUp);
});
