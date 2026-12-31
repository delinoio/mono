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
import {
  ACCOUNT_ID,
  createFakeApi,
  OWNER,
  type FakeApi,
} from "./testing/fake-api.ts";
import { createDeferralRegistry } from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const UNAVAILABLE =
  "The payment result is unknown. Retry this top-up to check its result.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

const deferrals = createDeferralRegistry();

afterEach(() => {
  cleanup();
  deferrals.releaseAll();
});

/** Renders the active owner's overview and opens the top-up dialog. */
async function openTopUp() {
  const api = createFakeApi();
  api.userId = OWNER;
  renderApp(`/billing/${ACCOUNT_ID}`, { api });
  const open = await screen.findByRole("button", { name: "Top up" });
  await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
  await act(async () => {
    open.focus();
    fireEvent.click(open);
  });
  await settle(60);
  const amount = within(screen.getByRole("dialog")).getByRole("textbox", {
    name: "Amount (credits)",
  }) as HTMLInputElement;
  await waitFor(() => expect(document.activeElement).toBe(amount));
  return { api, open, amount };
}

/** Submits the dialog form with Enter and fails the request's outcome. */
async function submitFailedForm(api: FakeApi, form: HTMLFormElement) {
  deferrals
    .deferNextCall(api, "CreateTopUp")
    .fail(new ConnectError("down", Code.Unavailable));
  await act(async () => {
    form.requestSubmit();
  });
  await settle(60);
}

describe("top-up dialog focus", () => {
  test("keeps focus inside the dialog after submission and Review selection", async () => {
    const { api, open, amount } = await openTopUp();
    const dialog = () => screen.getByRole("dialog");

    await submitFailedForm(api, amount.form!);
    const firstStatus = within(dialog()).getByRole("status");
    expect(firstStatus.textContent).toBe(UNAVAILABLE);
    expect(document.activeElement).toBe(firstStatus);

    const additional = within(dialog()).getByRole("button", {
      name: "Make another top-up",
    });
    await act(async () => {
      fireEvent.click(additional);
    });
    await settle(60);
    const nextAmount = within(dialog()).getByRole("textbox", {
      name: "Amount (credits)",
    }) as HTMLInputElement;
    await waitFor(() => expect(document.activeElement).toBe(nextAmount));

    await submitFailedForm(api, nextAmount.form!);
    expect(within(dialog()).getByRole("status").textContent).toBe(UNAVAILABLE);

    const review = within(dialog()).getByRole("button", {
      name: /^Review .* top-up from /,
    });
    // Enter on a native button dispatches a click in the browser.
    await act(async () => {
      review.focus();
      fireEvent.click(review);
    });
    await settle(60);
    const reviewedStatus = within(dialog()).getByRole("status");
    expect(reviewedStatus.textContent).toBe(UNAVAILABLE);
    expect(document.activeElement).toBe(reviewedStatus);
    expect(
      within(dialog()).getByRole("button", {
        name: /^Review .* top-up from /,
      }),
    ).not.toBe(review);

    await act(async () => {
      fireEvent.keyDown(dialog(), { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(open));
  });

  test("keeps focus inside the dialog while a retry is pending", async () => {
    const { api, amount } = await openTopUp();
    const dialog = () => screen.getByRole("dialog");

    await submitFailedForm(api, amount.form!);
    const deferred = deferrals.deferNextCall(api, "CreateTopUp");
    const retry = within(dialog()).getByRole("button", {
      name: "Retry top-up",
    });
    await act(async () => {
      retry.focus();
      fireEvent.click(retry);
    });
    await settle(60);
    const pendingStatus = within(dialog()).getByRole("status");
    expect(pendingStatus.textContent).toBe("Waiting for the top-up response.");
    expect(document.activeElement).toBe(pendingStatus);

    deferred.fail(new ConnectError("down", Code.Unavailable));
    await settle(60);
    expect(within(dialog()).getByRole("status").textContent).toBe(UNAVAILABLE);
    expect(document.activeElement).toBe(within(dialog()).getByRole("status"));
  });
});
