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
import { onlineManager } from "@tanstack/react-query";
import { openTab } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  OWNER,
  type FakeApi,
} from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const QUEUED =
  "You are offline. This top-up request has not been sent yet. It will be sent when the connection returns. Closing this dialog leaves it queued.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  onlineManager.setOnline(true);
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

async function setOnline(online: boolean) {
  await act(async () => {
    window.dispatchEvent(new Event(online ? "online" : "offline"));
  });
  await settle(60);
}

function topUpCalls(api: FakeApi) {
  return api.calls.filter((call) => call.method === "CreateTopUp");
}

describe("top-up submitted while offline", () => {
  test("shows the queued top-up as unsent and keeps it queued when the dialog closes", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    api.failNext.set(
      "CreateTopUp",
      new ConnectError(
        "the subscription is not active",
        Code.FailedPrecondition,
      ),
    );
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const open = await screen.findByRole("button", { name: "Top up" });
    // The button stays disabled until the subscription is loaded.
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await click(open);
    const dialog = screen.getByRole("dialog");
    const amount = within(dialog).getByRole("textbox", {
      name: "Amount (credits)",
    });
    await act(async () => {
      fireEvent.change(amount, { target: { value: "30000" } });
    });
    await settle(60);

    await setOnline(false);
    await click(within(dialog).getByRole("button", { name: "Top up" }));

    expect(topUpCalls(api)).toHaveLength(0);
    expect(
      within(dialog).getByText("Submitted top-up: 30,000 credits."),
    ).toBeTruthy();
    expect(within(dialog).getByRole("status").textContent).toBe(QUEUED);
    expect(
      within(dialog).queryByText("Waiting for the top-up response."),
    ).toBeNull();
    expect(within(dialog).queryByRole("button", { name: "Cancel" })).toBeNull();
    await click(within(dialog).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(topUpCalls(api)).toHaveLength(0);

    // Opening the dialog again shows the queued attempt without sending it.
    await click(open);
    const reopened = screen.getByRole("dialog");
    expect(
      within(reopened).getByText("Submitted top-up: 30,000 credits."),
    ).toBeTruthy();
    expect(within(reopened).getByRole("status").textContent).toBe(QUEUED);
    await click(within(reopened).getByRole("button", { name: "Close" }));
    expect(topUpCalls(api)).toHaveLength(0);

    await setOnline(true);
    await waitFor(() => expect(topUpCalls(api)).toHaveLength(1));
    const request = topUpCalls(api)[0]!.request;
    expect(request.billingAccountId).toBe(ACCOUNT_ID);
    expect(request.amountUsdMicros).toBe(30_000_000n);
    expect(request.replayOnly).toBe(false);
  });

  test("queues an offline retry and replays the same key when the connection returns", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const open = await screen.findByRole("button", { name: "Top up" });
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await click(open);
    const dialog = screen.getByRole("dialog");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    expect(topUpCalls(api)).toHaveLength(1);
    expect(within(dialog).getByRole("status").textContent).toBe(
      "The payment result is unknown. Retry this top-up to check its result.",
    );

    await setOnline(false);
    const retryButton = within(dialog).getByRole("button", {
      name: "Retry top-up",
    });
    await act(async () => {
      retryButton.focus();
    });
    expect(document.activeElement).toBe(retryButton);
    await click(retryButton);
    expect(topUpCalls(api)).toHaveLength(1);
    const status = within(dialog).getByRole("status");
    expect(status.textContent).toBe(QUEUED);
    expect(document.activeElement).toBe(status);
    expect(
      within(dialog).queryByRole("button", { name: "Retry top-up" }),
    ).toBeNull();
    await click(within(dialog).getByRole("button", { name: "Close" }));

    await setOnline(true);
    await waitFor(() => expect(topUpCalls(api)).toHaveLength(2));
    const [first, retry] = topUpCalls(api).map((call) => call.request);
    expect(retry!.replayOnly).toBe(true);
    expect(retry!.idempotencyKey).toBe(first!.idempotencyKey);
    expect(retry!.amountUsdMicros).toBe(first!.amountUsdMicros);
  });

  test("keeps a queued top-up and sends it after switching billing sections", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const open = await screen.findByRole("button", { name: "Top up" });
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await click(open);
    const dialog = screen.getByRole("dialog");
    const amount = within(dialog).getByRole("textbox", {
      name: "Amount (credits)",
    });
    await act(async () => {
      fireEvent.change(amount, { target: { value: "30000" } });
    });
    await settle(60);
    await setOnline(false);
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await click(within(dialog).getByRole("button", { name: "Close" }));
    expect(topUpCalls(api)).toHaveLength(0);

    await openTab("Settings");
    expect(screen.queryByRole("button", { name: "Top up" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Settings" })).toBeTruthy();

    await setOnline(true);
    await waitFor(() => expect(topUpCalls(api)).toHaveLength(1));
    const request = topUpCalls(api)[0]!.request;
    expect(request.amountUsdMicros).toBe(30_000_000n);
    expect(request.replayOnly).toBe(false);
  });

  test("shows the sign-in notice when a queued top-up fails with Unauthenticated", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const { signIns } = renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const open = await screen.findByRole("button", { name: "Top up" });
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await click(open);
    const dialog = screen.getByRole("dialog");
    const amount = within(dialog).getByRole("textbox", {
      name: "Amount (credits)",
    });
    await act(async () => {
      fireEvent.change(amount, { target: { value: "30000" } });
    });
    await settle(60);
    await setOnline(false);
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    expect(within(dialog).getByRole("status").textContent).toBe(QUEUED);

    api.failNext.set(
      "CreateTopUp",
      new ConnectError("token expired", Code.Unauthenticated),
    );
    await setOnline(true);
    await waitFor(() => expect(topUpCalls(api)).toHaveLength(1));
    await waitFor(() =>
      expect(within(dialog).getByRole("alert").textContent).toContain(
        "Your session ended. Sign in again.",
      ),
    );
    expect(within(dialog).getByRole("status").textContent).toBe(
      "The top-up was rejected.",
    );
    await click(
      within(dialog).getByRole("button", { name: "Sign in with Delino" }),
    );
    expect(signIns).toHaveLength(1);
  });
});
