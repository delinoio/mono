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
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ACCOUNT_NAME = "Acme Robotics";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Opens the account from the billing list with the keyboard focus on it. */
async function openAccount() {
  const link = await screen.findByRole("link", {
    name: new RegExp(ACCOUNT_NAME),
  });
  link.focus();
  await act(async () => {
    fireEvent.click(link);
  });
}

function accountHeading() {
  return screen.findByRole("heading", { name: ACCOUNT_NAME, level: 1 });
}

describe("billing account heading focus", () => {
  test("focuses the heading after a first load and with a cached account", async () => {
    const api = createFakeApi();
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp("/billing", { api });

    await openAccount();
    expect(screen.queryByRole("heading", { name: ACCOUNT_NAME })).toBeNull();
    expect(document.activeElement).toBe(document.body);
    await act(async () => read.release());
    const heading = await accountHeading();
    await waitFor(() => expect(document.activeElement).toBe(heading));

    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Billing accounts" }));
    });
    await openAccount();
    await waitFor(async () =>
      expect(document.activeElement).toBe(await accountHeading()),
    );
  });

  test("keeps the focus that the user moved while the account loaded", async () => {
    const api = createFakeApi();
    const read = deferNextCall(api, "GetBillingAccount");
    renderApp("/billing", { api });

    await openAccount();
    const home = screen.getByRole("link", { name: "Delino Accounts" });
    home.focus();
    home.blur();
    await act(async () => read.release());
    await accountHeading();
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("does not move the focus on a direct page load", async () => {
    renderApp(ACCOUNT_PATH, { api: createFakeApi() });
    await accountHeading();
    await settle();
    expect(document.activeElement).toBe(document.body);
  });

  test("focuses the new heading after switching to an uncached account", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 1);
    const next = [...api.accounts.values()].at(-1)!;
    renderApp(ACCOUNT_PATH, { api });
    await accountHeading();

    const read = deferNextCall(api, "GetBillingAccount");
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: /, Switch billing account$/ }),
      );
    });
    const item = await screen.findByText(next.name, {
      selector: '[role="menuitem"]',
    });
    await act(async () => {
      fireEvent.click(item);
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${next.id}`),
    );
    expect(
      screen.queryByRole("heading", { name: next.name, level: 1 }),
    ).toBeNull();
    await act(async () => read.release());
    const heading = await screen.findByRole("heading", {
      name: next.name,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(heading));

    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: /, Switch billing account$/ }),
      );
    });
    const previous = await screen.findByText(ACCOUNT_NAME, {
      selector: '[role="menuitem"]',
    });
    await act(async () => {
      fireEvent.click(previous);
    });
    const previousHeading = await screen.findByRole("heading", {
      name: ACCOUNT_NAME,
      level: 1,
    });
    await waitFor(() => expect(document.activeElement).toBe(previousHeading));
  });
});
