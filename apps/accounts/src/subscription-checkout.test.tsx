// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  checkoutUrl,
  createFakeApi,
  numbered,
} from "./testing/fake-api.ts";
import type { Checkout } from "./checkout.tsx";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import {
  fakeCheckout,
  renderApp,
  renderAppWithI18n,
  settle,
} from "./testing/render.tsx";

const CHECKOUT_URL = checkoutUrl(ACCOUNT_ID);

function startableApi() {
  const api = createFakeApi();
  api.accounts.get(ACCOUNT_ID)!.subscription = {
    status: SubscriptionStatus.NONE,
    cancelAtPeriodEnd: false,
  };
  addBillingAccounts(api, 1);
  const secondId = [...api.accounts.keys()].find((id) => id !== ACCOUNT_ID)!;
  return { api, secondId };
}

function hold() {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

async function startSubscription() {
  const button = await screen.findByRole("button", {
    name: "Start subscription",
  });
  await act(async () => {
    fireEvent.click(button);
  });
  await settle();
}

async function goTo(accountId: string) {
  await act(async () => {
    window.history.pushState(null, "", `/billing/${accountId}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("subscription checkout", () => {
  for (const [status, label] of [
    [SubscriptionStatus.NONE, "Start subscription"],
    [SubscriptionStatus.PENDING, "Continue checkout"],
  ] as const) {
    test(`guards ${label} through the navigation to checkout and restores it on return`, async () => {
      const { api } = startableApi();
      api.accounts.get(ACCOUNT_ID)!.subscription.status = status;
      const request = deferNextCall(api, "StartSubscription");
      const checkout = fakeCheckout();
      renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
      const button = await screen.findByRole("button", { name: label });
      const startCount = () =>
        api.calls.filter((call) => call.method === "StartSubscription").length;
      await act(async () => {
        fireEvent.click(button);
        fireEvent.click(button);
      });
      expect(startCount()).toBe(1);
      expect(button.getAttribute("aria-disabled")).toBe("true");
      expect(checkout.opened).toEqual([]);

      await act(async () => request.release());
      await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
      // The destination is still opening. Another activation must not start
      // a second checkout request.
      const continuation = await screen.findByRole("button", {
        name: "Continue checkout",
      });
      expect(continuation.getAttribute("aria-disabled")).toBe("true");
      await act(async () => fireEvent.click(continuation));
      await settle();
      expect(startCount()).toBe(1);
      expect(checkout.opened).toEqual([CHECKOUT_URL]);

      // A first load pageshow does not end the pending navigation.
      await act(async () => {
        window.dispatchEvent(new Event("pageshow"));
      });
      expect(continuation.getAttribute("aria-disabled")).toBe("true");

      // The browser can show this page again, for example after its back
      // button, so the action works again.
      await act(async () => {
        window.dispatchEvent(
          Object.assign(new Event("pageshow"), { persisted: true }),
        );
      });
      await waitFor(() => {
        expect(continuation.getAttribute("aria-disabled")).not.toBe("true");
      });
      await act(async () => fireEvent.click(continuation));
      await waitFor(() => {
        expect(checkout.opened).toEqual([CHECKOUT_URL, CHECKOUT_URL]);
      });
      expect(startCount()).toBe(2);
    });
  }

  test("restores the action when the browser cancels the checkout navigation", async () => {
    const { api } = startableApi();
    const request = deferNextCall(api, "StartSubscription");
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    const button = await screen.findByRole("button", {
      name: "Start subscription",
    });
    await act(async () => fireEvent.click(button));
    await act(async () => request.release());
    await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
    const continuation = await screen.findByRole("button", {
      name: "Continue checkout",
    });
    expect(continuation.getAttribute("aria-disabled")).toBe("true");
    await act(async () => checkout.cancel());
    await waitFor(() => {
      expect(continuation.getAttribute("aria-disabled")).not.toBe("true");
    });
    await act(async () => fireEvent.click(continuation));
    await waitFor(() => {
      expect(checkout.opened).toEqual([CHECKOUT_URL, CHECKOUT_URL]);
    });
    expect(
      api.calls.filter((call) => call.method === "StartSubscription"),
    ).toHaveLength(2);
  });

  for (const stage of ["request", "checkout"] as const) {
    test(`allows a retry when the ${stage} fails`, async () => {
      const { api } = startableApi();
      const fake = fakeCheckout();
      const request = deferNextCall(api, "StartSubscription");
      const error = new ConnectError("down", Code.Unavailable);
      let failOpening = stage === "checkout";
      const checkout: Checkout = {
        open(...args) {
          if (failOpening) {
            failOpening = false;
            throw error;
          }
          return fake.open(...args);
        },
      };
      renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
      await startSubscription();
      await act(async () => {
        if (stage === "request") request.fail(error);
        else request.release();
      });
      await screen.findByText(/Delino Accounts is not available/);
      expect(fake.opened).toEqual([]);
      const retry = await screen.findByRole("button", {
        name: stage === "request" ? "Start subscription" : "Continue checkout",
      });
      expect(retry.getAttribute("aria-disabled")).not.toBe("true");
      await act(async () => fireEvent.click(retry));
      await waitFor(() => expect(fake.opened).toEqual([CHECKOUT_URL]));
      expect(
        api.calls.filter((call) => call.method === "StartSubscription"),
      ).toHaveLength(2);
    });
  }

  for (const [status, label] of [
    [SubscriptionStatus.NONE, "Start subscription"],
    [SubscriptionStatus.PENDING, "Continue checkout"],
  ] as const) {
    test(`reads the subscription again when ${label} finds an existing one`, async () => {
      const { api } = startableApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.subscription.status = status;
      const request = deferNextCall(api, "StartSubscription");
      const checkout = fakeCheckout();
      renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
      const button = await screen.findByRole("button", { name: label });
      await settle();
      // Another administrator activates the subscription after this page
      // cached its status.
      account.subscription.status = SubscriptionStatus.ACTIVE;
      await act(async () => fireEvent.click(button));
      await act(async () =>
        request.fail(
          new ConnectError(
            "the billing account already has a subscription",
            Code.AlreadyExists,
          ),
        ),
      );
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: label })).toBeNull(),
      );
      await screen.findByRole("button", { name: "Cancel subscription" });
      expect(
        screen.getByText("the billing account already has a subscription"),
      ).toBeTruthy();
      expect(checkout.opened).toEqual([]);
    });
  }

  for (const strict of [false, true]) {
    test(`opens the checkout once for the current account${strict ? " in StrictMode" : ""}`, async () => {
      const { api } = startableApi();
      const held = deferNextCall(api, "StartSubscription");
      const checkout = fakeCheckout();
      renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout, strict });
      await startSubscription();
      expect(checkout.opened).toEqual([]);
      held.release();
      await settle(60);
      expect(checkout.opened).toEqual([CHECKOUT_URL]);
    });
  }

  for (const [status, label] of [
    [SubscriptionStatus.NONE, "Start subscription"],
    [SubscriptionStatus.PENDING, "Continue checkout"],
  ] as const) {
    test(`opens the checkout for ${label} while a credit read is pending`, async () => {
      const { api } = startableApi();
      api.accounts.get(ACCOUNT_ID)!.subscription.status = status;
      const readStarted = hold();
      const readRelease = hold();
      let holdBalance = false;
      const unary = api.transport.unary.bind(api.transport);
      api.transport.unary = async (method, ...args) => {
        if (
          method.parent.typeName === CreditService.typeName &&
          method.name === CreditService.method.getBalance.name &&
          holdBalance
        ) {
          readStarted.resolve();
          await readRelease.promise;
        }
        return unary(method, ...args);
      };
      const checkout = fakeCheckout();
      renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
      const button = await screen.findByRole("button", { name: label });
      await settle();
      holdBalance = true;
      await act(async () => fireEvent.click(button));
      // The post-start credit read began and is still held, yet the checkout
      // already opened.
      await act(async () => readStarted.promise);
      await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
      await act(async () => readRelease.resolve());
      await screen.findByText(
        "Waiting for Paddle to confirm the first payment.",
        { exact: false },
      );
    });
  }

  test("opens the checkout in the language selected while the request is pending", async () => {
    const { api } = startableApi();
    const held = deferNextCall(api, "StartSubscription");
    const checkout = fakeCheckout();
    await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await act(async () => {
      fireEvent.click(screen.getByRole("combobox", { name: "Language" }));
    });
    await act(async () => {
      fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
    });
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "언어" })).toBeTruthy(),
    );
    held.release();
    await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
    expect(checkout.locales).toEqual(["ko"]);
  });

  test("keeps the usual language when no language switch happens", async () => {
    const { api } = startableApi();
    const checkout = fakeCheckout();
    await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
    expect(checkout.locales).toEqual(["en"]);
  });

  test("does not open a checkout when the response arrives after the user left the account", async () => {
    const { api, secondId } = startableApi();
    const held = deferNextCall(api, "StartSubscription");
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await goTo(secondId);
    await screen.findByRole("heading", {
      name: `Account ${numbered(1)}`,
      level: 1,
    });
    held.release();
    await settle(60);
    expect(checkout.opened).toEqual([]);
    // The request itself completed; only the checkout was dropped.
    expect(
      api.calls.filter((c) => c.method === "StartSubscription"),
    ).toHaveLength(1);
  });

  test("a later checkout for the current account still opens after a stale one was dropped", async () => {
    const { api, secondId } = startableApi();
    const held = deferNextCall(api, "StartSubscription");
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await goTo(secondId);
    await screen.findByRole("heading", {
      name: `Account ${numbered(1)}`,
      level: 1,
    });
    held.release();
    await settle(60);
    expect(checkout.opened).toEqual([]);
    // Back on the first account, the started subscription is PENDING, so
    // the page offers to continue its checkout, which opens now.
    await goTo(ACCOUNT_ID);
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Continue checkout" }),
      );
    });
    await settle(60);
    expect(checkout.opened).toEqual([CHECKOUT_URL]);
  });

  test("drops a settled start error when payment access ends and keeps it away when access returns", async () => {
    const { api } = startableApi();
    api.userId = ADMIN;
    const member = api.accounts
      .get(ACCOUNT_ID)!
      .members.find((member) => member.userId === ADMIN)!;
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    const failure = deferNextCall(api, "StartSubscription");
    await startSubscription();
    await act(async () => {
      failure.fail(new ConnectError("down", Code.Unavailable));
    });
    await screen.findByText(/Delino Accounts is not available/);

    async function refreshRole(role: BillingAccountRole, label: string) {
      member.role = role;
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await screen.findByText(`Your role: ${label}`);
    }

    await refreshRole(BillingAccountRole.VIEWER, "Viewer");
    expect(screen.queryByText(/Delino Accounts is not available/)).toBeNull();
    await refreshRole(BillingAccountRole.ADMIN, "Admin");
    expect(screen.queryByText(/Delino Accounts is not available/)).toBeNull();

    // A new checkout can still show its own failure.
    const second = deferNextCall(api, "StartSubscription");
    await startSubscription();
    await act(async () => {
      second.fail(new ConnectError("down", Code.Unavailable));
    });
    await screen.findByText(/Delino Accounts is not available/);
    expect(checkout.opened).toEqual([]);
  });

  test("ignores a stale start error after a fresh checkout starts", async () => {
    const { api } = startableApi();
    api.userId = ADMIN;
    const member = api.accounts
      .get(ACCOUNT_ID)!
      .members.find((member) => member.userId === ADMIN)!;
    const first = deferNextCall(api, "StartSubscription");
    const second = deferNextCall(api, "StartSubscription");
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();

    async function refreshRole(role: BillingAccountRole, label: string) {
      member.role = role;
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await screen.findByText(`Your role: ${label}`);
    }

    await refreshRole(BillingAccountRole.VIEWER, "Viewer");
    await refreshRole(BillingAccountRole.ADMIN, "Admin");
    await startSubscription();
    await act(async () => {
      first.fail(new ConnectError("down", Code.Unavailable));
    });
    await settle();
    expect(screen.queryByText(/Delino Accounts is not available/)).toBeNull();
    expect(
      screen
        .getByRole("button", { name: "Start subscription" })
        .getAttribute("aria-disabled"),
    ).toBe("true");
    expect(checkout.opened).toEqual([]);
    await act(async () => second.release());
    await waitFor(() => expect(checkout.opened).toEqual([CHECKOUT_URL]));
  });
});
