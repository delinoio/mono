// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { deferNextCall } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const PAID = 10_000_000n;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * A fake API whose first GetBalance of `heldAccountId` computes its response
 * at once but delivers it only after `release()`, like a slow read that
 * started before a payment.
 */
function apiWithHeldFirstBalance(heldAccountId: string | undefined) {
  const api = createFakeApi();
  api.userId = OWNER;
  const unary = api.transport.unary.bind(api.transport);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  let held = false;
  api.transport.unary = async (method, ...args) => {
    const response = await unary(method, ...args);
    // unary(method, signal, timeout, header, message, contextValues)
    const request = args[3] as { billingAccountId?: string };
    if (
      method.name === "GetBalance" &&
      request.billingAccountId === heldAccountId &&
      !held
    ) {
      held = true;
      await gate;
    }
    return response;
  };
  return { api, release };
}

const balance = () =>
  screen.getByRole("region", { name: "Balance" }).querySelector(".balance")
    ?.textContent;

const balanceReads = (api: ReturnType<typeof createFakeApi>) =>
  api.calls.filter((call) => call.method === "GetBalance").length;

/** The webhook credits the payment on the server. */
function credit(api: ReturnType<typeof createFakeApi>) {
  api.accounts.get(ACCOUNT_ID)!.balance += PAID;
}

async function openTopUp() {
  await act(async () => {
    fireEvent.click(await screen.findByRole("button", { name: "Top up" }));
  });
  await settle(60);
  return screen.getByRole("dialog");
}

async function submit(dialog: HTMLElement, name = "Top up") {
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name }));
  });
}

describe("top-up and a pending first balance read", () => {
  test("a first balance read from before the top-up cannot satisfy the refresh", async () => {
    const { api, release } = apiWithHeldFirstBalance(ACCOUNT_ID);
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    await waitFor(() => expect(balanceReads(api)).toBe(1));
    expect(balance()).toBeUndefined();

    // The held response is already computed; the server credits the payment
    // while the top-up request is in flight.
    const dialog = await openTopUp();
    credit(api);
    await submit(dialog);
    // The accepted top-up starts a replacement read instead of reusing the held one.
    await waitFor(() => expect(balanceReads(api)).toBe(2));
    await waitFor(() => expect(balance()).toBe("22,345.678 credits"));

    // The old response arrives late and does not replace the fresh balance.
    release();
    await settle(60);
    expect(balance()).toBe("22,345.678 credits");
  });

  test("a top-up accepted after the dialog was dismissed still replaces the first read", async () => {
    const { api, release } = apiWithHeldFirstBalance(ACCOUNT_ID);
    const held = deferNextCall(api, "CreateTopUp");
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    await waitFor(() => expect(balanceReads(api)).toBe(1));

    const dialog = await openTopUp();
    await submit(dialog);
    await act(async () => {
      fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    credit(api);
    await act(async () => held.release());
    await waitFor(() => expect(balanceReads(api)).toBe(2));
    await waitFor(() => expect(balance()).toBe("22,345.678 credits"));
    release();
    await settle(60);
    expect(balance()).toBe("22,345.678 credits");
  });

  test("a successful replay replaces the first read", async () => {
    const { api, release } = apiWithHeldFirstBalance(ACCOUNT_ID);
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    await waitFor(() => expect(balanceReads(api)).toBe(1));
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );

    const dialog = await openTopUp();
    await submit(dialog);
    await within(dialog).findByRole("alert");
    expect(balanceReads(api)).toBe(1);
    credit(api);
    await submit(dialog, "Retry top-up");
    await waitFor(() => expect(balanceReads(api)).toBe(2));
    await waitFor(() => expect(balance()).toBe("22,345.678 credits"));
    release();
    await settle(60);
    expect(balance()).toBe("22,345.678 credits");
  });

  test("a rejected top-up leaves the pending first read in place", async () => {
    const { api, release } = apiWithHeldFirstBalance(ACCOUNT_ID);
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    await waitFor(() => expect(balanceReads(api)).toBe(1));
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("No payment method", Code.FailedPrecondition),
    );

    const dialog = await openTopUp();
    await submit(dialog);
    await within(dialog).findByRole("alert");
    await settle(60);
    expect(balanceReads(api)).toBe(1);
    release();
    await waitFor(() => expect(balance()).toBe("12,345.678 credits"));
    expect(balanceReads(api)).toBe(1);
  });

  test("a cached balance refreshes through one invalidation", async () => {
    const { api, release } = apiWithHeldFirstBalance(undefined);
    release();
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    await waitFor(() => expect(balance()).toBe("12,345.678 credits"));
    expect(balanceReads(api)).toBe(1);

    const dialog = await openTopUp();
    credit(api);
    await submit(dialog);
    await waitFor(() => expect(balance()).toBe("22,345.678 credits"));
    expect(balanceReads(api)).toBe(2);
  });
});
