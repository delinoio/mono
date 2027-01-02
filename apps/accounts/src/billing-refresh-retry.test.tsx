// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { act, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  ACCOUNT_PATH,
  calls,
  click,
  holdAcceptance,
  refocus,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

setupBillingTest();

test.each([
  ["Balance", "Credit"],
  ["Credit", "Balance"],
])("%s and %s share one balance retry", async (first, second) => {
  const api = createFakeApi();
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.balance = 500_000n;
  account.linked = [];
  const failure = new ConnectError("balance failed", Code.Internal);
  api.failNext.set("GetBalance", failure);
  renderApp(ACCOUNT_PATH, { api });
  const retry = (name: string) =>
    within(screen.getByRole("region", { name })).getByRole("button", {
      name: "Try again",
    });
  await screen.findAllByRole("button", { name: "Try again" });
  const overview = within(screen.getByRole("main"));
  expect(overview.getAllByRole("alert")).toHaveLength(1);
  expect(calls(api, "GetBalance")).toHaveLength(1);
  await click(retry("Balance"));
  const balance = await screen.findByText("500 credits");
  const grants = screen.getByRole("list", { name: "Credit grants" });
  expect(overview.queryByRole("alert")).toBeNull();

  api.failNext.set("GetBalance", failure);
  await refocus();
  expect(calls(api, "GetBalance")).toHaveLength(3);
  expect(overview.getAllByRole("alert")).toHaveLength(1);
  const held = holdAcceptance();
  api.gates.set("GetBalance", held.promise);
  await click(retry(first));
  await click(retry(second));
  expect(calls(api, "GetBalance")).toHaveLength(4);
  for (const name of [first, second]) {
    expect(retry(name).getAttribute("aria-busy")).toBe("true");
    expect(retry(name).getAttribute("aria-disabled")).toBe("true");
  }
  expect(screen.getByText("500 credits")).toBe(balance);
  expect(screen.getByRole("list", { name: "Credit grants" })).toBe(grants);

  await act(async () => held.resolve());
  await waitFor(() => expect(overview.queryByRole("alert")).toBeNull());
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  expect(calls(api, "GetBalance")).toHaveLength(4);
});

test.each([
  {
    method: "GetBillingAccount",
    path: `${ACCOUNT_PATH}/invoices`,
    content: "No invoices yet",
  },
  {
    method: "ListBillingAccounts",
    path: "/billing",
    content: "Acme Robotics",
  },
])(
  "$method keeps a single retry pending after a failed refresh",
  async ({ method, path, content }) => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.invoices = [];
    renderApp(path, { api });
    const loadedContent = await screen.findByText(content);
    expect(calls(api, method)).toHaveLength(1);

    api.failNext.set(method, new ConnectError("refresh failed", Code.Internal));
    await refocus();
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(calls(api, method)).toHaveLength(2);

    const held = holdAcceptance();
    api.gates.set(method, held.promise);
    await click(retry);
    expect(calls(api, method)).toHaveLength(3);
    await click(retry);
    expect(calls(api, method)).toHaveLength(3);
    expect(retry.getAttribute("aria-busy")).toBe("true");
    expect(screen.getByText(content)).toBe(loadedContent);

    await act(async () => held.resolve());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull(),
    );
    expect(screen.getByText(content)).toBe(loadedContent);
    expect(calls(api, method)).toHaveLength(3);
  },
);
