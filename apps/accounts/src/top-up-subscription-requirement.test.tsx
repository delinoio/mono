// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { SubscriptionStatus } from "@delino/accounts-protos/v1/credit_pb";
import { createQueryClient } from "./api.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const REQUIREMENT = "Top-ups need an active subscription.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

describe("top-up subscription requirement", () => {
  test("explains the requirement in the open dialog when the subscription loses active standing", async () => {
    rs.useFakeTimers({ now: Date.now(), toFake: ["Date"] });
    const api = createFakeApi();
    api.userId = OWNER;
    renderApp(`/billing/${ACCOUNT_ID}`, {
      api,
      queryClient: createQueryClient(),
    });
    const open = await screen.findByRole("button", { name: "Top up" });
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await act(async () => {
      fireEvent.click(open);
    });
    await settle(60);
    const dialog = screen.getByRole("dialog");
    const amount = within(dialog).getByRole("textbox", {
      name: "Amount (credits)",
    }) as HTMLInputElement;
    await act(async () => {
      fireEvent.change(amount, { target: { value: "50000" } });
    });
    await settle(60);
    expect(
      within(dialog).getByText("Payment before tax: $50.00."),
    ).toBeTruthy();
    expect(within(dialog).queryByText(REQUIREMENT)).toBeNull();
    const submit = within(dialog).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(submit.disabled).toBe(false);

    api.accounts.get(ACCOUNT_ID)!.subscription.status =
      SubscriptionStatus.PAST_DUE;
    rs.setSystemTime(Date.now() + 18_000);
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await waitFor(() =>
      expect(
        api.calls.filter((call) => call.method === "GetSubscription"),
      ).toHaveLength(2),
    );
    await settle(60);

    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(amount.value).toBe("50000");
    expect(within(dialog).getByRole("status").textContent).toBe(REQUIREMENT);
    expect(
      (
        within(dialog).getByRole("button", {
          name: "Top up",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    expect(
      api.calls.filter((call) => call.method === "CreateTopUp"),
    ).toHaveLength(0);

    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
    const balanceCard = screen.getByRole("region", { name: "Balance" });
    expect(within(balanceCard).getByText(REQUIREMENT)).toBeTruthy();
    expect(screen.getByText("Subscription inactive")).toBeTruthy();
  });
});
