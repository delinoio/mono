// SPDX-License-Identifier: Apache-2.0
// A transient failure after selecting a known account keeps the target account
// and section visible so the reader can tell which page is retrying.
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { click } from "./testing/billing-harness.ts";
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
});
