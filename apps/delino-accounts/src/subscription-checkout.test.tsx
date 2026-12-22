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
  createFakeApi,
  numbered,
} from "./testing/fake-api.ts";
import type { Checkout } from "./paddle.tsx";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import {
  fakeCheckout,
  renderApp,
  renderAppWithI18n,
  settle,
} from "./testing/render.tsx";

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
    test(`guards ${label} through the RPC and checkout initialization`, async () => {
      const { api } = startableApi();
      api.accounts.get(ACCOUNT_ID)!.subscription.status = status;
      const request = deferNextCall(api, "StartSubscription");
      const refreshing = hold();
      const refresh = hold();
      const opening = hold();
      const adapterReady = hold();
      const fake = fakeCheckout();
      const checkout: Checkout = {
        async open(...args) {
          adapterReady.resolve();
          await opening.promise;
          await fake.open(...args);
        },
      };
      const unary = api.transport.unary.bind(api.transport);
      let holdBalance = false;
      api.transport.unary = async (method, ...args) => {
        if (
          method.parent.typeName === CreditService.typeName &&
          method.name === CreditService.method.getBalance.name &&
          holdBalance
        ) {
          refreshing.resolve();
          await refresh.promise;
        }
        return unary(method, ...args);
      };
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

      holdBalance = true;
      await act(async () => {
        request.release();
        await refreshing.promise;
      });
      const continuation = await screen.findByRole("button", {
        name: "Continue checkout",
      });
      expect(continuation.getAttribute("aria-disabled")).toBe("true");
      fireEvent.click(continuation);
      expect(startCount()).toBe(1);

      await act(async () => {
        refresh.resolve();
        await adapterReady.promise;
      });
      expect(continuation.getAttribute("aria-disabled")).toBe("true");
      fireEvent.click(continuation);
      expect(startCount()).toBe(1);
      expect(fake.opened).toEqual([]);
      await act(async () => opening.resolve());
      await waitFor(() => expect(fake.opened).toEqual(["txn_checkout1"]));

      await act(async () => fake.close());
      await waitFor(() => {
        expect(continuation.getAttribute("aria-disabled")).not.toBe("true");
      });
      await act(async () => fireEvent.click(continuation));
      await waitFor(() => {
        expect(fake.opened).toEqual(["txn_checkout1", "txn_checkout1"]);
      });
      expect(startCount()).toBe(2);
    });
  }

  for (const stage of ["request", "checkout"] as const) {
    test(`allows a retry when the ${stage} fails`, async () => {
      const { api } = startableApi();
      const fake = fakeCheckout();
      const request = deferNextCall(api, "StartSubscription");
      const error = new ConnectError("down", Code.Unavailable);
      let failOpening = stage === "checkout";
      const checkout: Checkout = {
        async open(...args) {
          if (failOpening) {
            failOpening = false;
            throw error;
          }
          await fake.open(...args);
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
      await waitFor(() => expect(fake.opened).toEqual(["txn_checkout1"]));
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
      expect(checkout.opened).toEqual(["txn_checkout1"]);
      expect(checkout.signals).toHaveLength(1);
      expect(checkout.signals[0]?.aborted).toBe(false);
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
      // The post-start credit read began and is still held, yet the overlay
      // already opened for the returned transaction.
      await act(async () => readStarted.promise);
      await waitFor(() => expect(checkout.opened).toEqual(["txn_checkout1"]));
      expect(checkout.signals).toHaveLength(1);
      expect(checkout.signals[0]?.aborted).toBe(false);

      // Closing the checkout still reads the stored subscription again.
      const subscriptionReads = () =>
        api.calls.filter((call) => call.method === "GetSubscription").length;
      const readsBefore = subscriptionReads();
      await act(async () => {
        readRelease.resolve();
        checkout.close();
      });
      await waitFor(() =>
        expect(subscriptionReads()).toBeGreaterThan(readsBefore),
      );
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
    await waitFor(() => expect(checkout.opened).toEqual(["txn_checkout1"]));
    expect(checkout.locales).toEqual(["ko"]);
  });

  test("keeps the usual language when no language switch happens", async () => {
    const { api } = startableApi();
    const checkout = fakeCheckout();
    await renderAppWithI18n(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await waitFor(() => expect(checkout.opened).toEqual(["txn_checkout1"]));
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
    expect(checkout.signals).toEqual([]);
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
    expect(checkout.opened).toEqual(["txn_checkout1"]);
  });

  test("aborts the signal of an open checkout call when the user leaves the account", async () => {
    const { api, secondId } = startableApi();
    const checkout = fakeCheckout();
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    await settle(60);
    expect(checkout.signals).toHaveLength(1);
    expect(checkout.signals[0]?.aborted).toBe(false);
    await goTo(secondId);
    await settle(60);
    expect(checkout.signals[0]?.aborted).toBe(true);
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

  test("ignores a stale opening error after a fresh checkout starts", async () => {
    const { api } = startableApi();
    api.userId = ADMIN;
    const member = api.accounts
      .get(ACCOUNT_ID)!
      .members.find((member) => member.userId === ADMIN)!;
    let failOpening!: (error: ConnectError) => void;
    const firstOpening = new Promise<void>((_resolve, reject) => {
      failOpening = reject;
    });
    const secondOpening = hold();
    const signals: (AbortSignal | undefined)[] = [];
    const checkout: Checkout = {
      async open(_transaction, _onClosed, signal) {
        signals.push(signal);
        await (signals.length === 1 ? firstOpening : secondOpening.promise);
      },
    };
    renderApp(`/billing/${ACCOUNT_ID}`, { api, checkout });
    await startSubscription();
    expect(signals).toHaveLength(1);

    async function refreshRole(role: BillingAccountRole, label: string) {
      member.role = role;
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await screen.findByText(`Your role: ${label}`);
    }

    await refreshRole(BillingAccountRole.VIEWER, "Viewer");
    expect(signals[0]?.aborted).toBe(true);
    await refreshRole(BillingAccountRole.ADMIN, "Admin");
    expect(signals).toHaveLength(1);
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Continue checkout" }),
      );
    });
    await settle();
    expect(signals).toHaveLength(2);
    expect(signals[1]?.aborted).toBe(false);

    await act(async () => {
      failOpening(new ConnectError("down", Code.Unavailable));
    });
    expect(screen.queryByText(/Delino Accounts is not available/)).toBeNull();
    const continuation = screen.getByRole("button", {
      name: "Continue checkout",
    });
    expect(continuation.getAttribute("aria-disabled")).toBe("true");
    await act(async () => secondOpening.resolve());
    expect(continuation.getAttribute("aria-disabled")).not.toBe("true");
  });
});
