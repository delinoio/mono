// SPDX-License-Identifier: Apache-2.0
// A transient failure after selecting a known account keeps the target account
// and section visible so the reader can tell which page is retrying.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { click } from "./testing/billing-harness.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import {
  addBillingAccounts,
  createFakeApi,
  type FakeAccount,
} from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const GENERIC_ERROR = "Something went wrong. Try again.";

function threeAccountApi() {
  const api = createFakeApi();
  addBillingAccounts(api, 2);
  const accounts = [...api.accounts.values()];
  const names = ["Alpha", "Beta", "Gamma"];
  accounts.forEach((account, index) => {
    account.name = names[index]!;
    account.usage = [];
    account.linked = [];
  });
  return { api, accounts: accounts as [FakeAccount, FakeAccount, FakeAccount] };
}

async function switchAccount(name: string) {
  await click(
    screen.getByRole("button", { name: /, Switch billing account$/ }),
  );
  await click(await screen.findByText(name, { selector: '[role="menuitem"]' }));
}

async function expectRecoveryIdentity(account: FakeAccount) {
  await screen.findByText(GENERIC_ERROR);
  expect(screen.getByRole("heading", { name: "Usage", level: 1 })).toBeTruthy();
  expect(
    screen
      .getByRole("link", { name: "Usage", current: "page" })
      .getAttribute("href"),
  ).toBe(`/billing/${account.id}/usage`);
  expect(screen.getByRole("link", { name: account.name })).toBeTruthy();
  expect(
    screen.getByRole("button", {
      name: `${account.name}, Switch billing account`,
    }),
  ).toBeTruthy();
}

async function goBack(first: FakeAccount) {
  await act(async () => {
    window.history.back();
  });
  await waitFor(() =>
    expect(window.location.pathname).toBe(`/billing/${first.id}/usage`),
  );
  await screen.findByRole("heading", { name: "Usage", level: 1 });
  expect(screen.getByRole("link", { name: first.name })).toBeTruthy();
  await settle();
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("billing account switch failure identity", () => {
  test("keeps the target name and section visible through Back, Forward and retry", async () => {
    const { api, accounts } = threeAccountApi();
    const [first, second, third] = accounts;

    renderApp(`/billing/${first.id}/usage`, { api });
    await screen.findByRole("heading", { name: "Usage", level: 1 });
    await settle();

    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("internal error", Code.Internal),
    );
    await switchAccount(second.name);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${second.id}/usage`),
    );
    await expectRecoveryIdentity(second);

    await goBack(first);

    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("internal error", Code.Internal),
    );
    await switchAccount(third.name);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${third.id}/usage`),
    );
    await expectRecoveryIdentity(third);

    await goBack(first);

    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("internal error", Code.Internal),
    );
    await act(async () => {
      window.history.forward();
    });
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${third.id}/usage`),
    );
    await expectRecoveryIdentity(third);

    await click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByText(GENERIC_ERROR)).toBeNull());
    expect(
      screen.getByRole("heading", { name: "Usage", level: 1 }),
    ).toBeTruthy();
    expect(screen.getByRole("link", { name: third.name })).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: `${third.name}, Switch billing account`,
      }),
    ).toBeTruthy();
  });

  test("keeps the open language menu and its focus through a gone-account recovery retry", async () => {
    const { api, accounts } = threeAccountApi();
    const [first, second] = accounts;

    renderApp(`/billing/${first.id}/usage`, { api });
    await screen.findByRole("heading", { name: "Usage", level: 1 });
    await settle();

    api.failNext.set(
      "GetBillingAccount",
      new ConnectError("the account is gone", Code.NotFound),
    );
    await switchAccount(second.name);
    await waitFor(() =>
      expect(window.location.pathname).toBe(`/billing/${second.id}/usage`),
    );
    await screen.findByText(
      "This item was not found, or you no longer have access to it.",
    );
    expect(screen.getByRole("link", { name: second.name })).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: `${second.name}, Switch billing account`,
      }),
    ).toBeTruthy();

    // The gone read returned data, so the recovery view stays while the retry
    // is pending. Focus the language control and open its menu meanwhile.
    const held = deferNextCall(api, "GetBillingAccount");
    await click(screen.getByRole("button", { name: "Try again" }));
    const language = screen.getByRole("combobox", { name: "Language" });
    await act(async () => {
      language.focus();
      fireEvent.keyDown(language, { key: "ArrowDown" });
    });
    expect(language.getAttribute("aria-expanded")).toBe("true");
    const options = await screen.findAllByRole("option");
    expect(options).toHaveLength(8);
    const focusedOption = await waitFor(() => {
      expect(options).toContain(document.activeElement);
      return document.activeElement!;
    });

    await act(async () => held.release());
    await waitFor(() =>
      expect(
        screen.queryByRole("link", { name: "Go to your billing accounts" }),
      ).toBeNull(),
    );
    const loadedLanguage = screen.getByRole("combobox", { name: "Language" });
    expect(loadedLanguage).toBe(language);
    expect(loadedLanguage.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getAllByRole("option")).toHaveLength(8);
    expect(document.activeElement).toBe(focusedOption);
  });
});
