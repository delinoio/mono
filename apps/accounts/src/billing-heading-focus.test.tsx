// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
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
});
