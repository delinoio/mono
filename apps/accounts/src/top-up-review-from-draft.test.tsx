// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

const UNRESOLVED =
  "The payment result is unknown. Retry this top-up to check its result.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle(60);
}

const dialog = () => screen.getByRole("dialog");

describe("reviewing an unresolved top-up from a new draft", () => {
  test("keeps the earlier attempt available while entering another amount and after reopening", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    renderApp(`/billing/${ACCOUNT_ID}`, { api });
    const open = await screen.findByRole("button", { name: "Top up" });
    await waitFor(() => expect(open.hasAttribute("disabled")).toBe(false));
    await click(open);
    const amount = within(dialog()).getByRole("textbox", {
      name: "Amount (credits)",
    });
    await act(async () => {
      fireEvent.change(amount, { target: { value: "30000" } });
    });
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("internal error", Code.Internal),
    );
    await click(within(dialog()).getByRole("button", { name: "Top up" }));
    expect(within(dialog()).getByRole("status").textContent).toBe(UNRESOLVED);
    const sent = api.calls.filter(({ method }) => method === "CreateTopUp");
    expect(sent).toHaveLength(1);
    const reference = String(sent[0]!.request.idempotencyKey)
      .slice(-8)
      .toUpperCase();
    const reviewName = /^Review 30,000 credits top-up from /;

    await click(
      within(dialog()).getByRole("button", { name: "Make another top-up" }),
    );
    const draft = within(dialog()).getByRole("textbox", {
      name: "Amount (credits)",
    }) as HTMLInputElement;
    expect(draft.value).toBe("25000");
    expect(
      within(dialog()).getByRole("button", { name: reviewName }).textContent,
    ).toContain(reference);

    await act(async () => {
      fireEvent.change(draft, { target: { value: "45000" } });
    });
    await settle(60);
    expect(draft.value).toBe("45000");
    expect(
      within(dialog()).getByRole("button", { name: reviewName }).textContent,
    ).toContain(reference);

    await act(async () => {
      fireEvent.keyDown(dialog(), { key: "Escape" });
    });
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();

    await click(open);
    expect(
      within(dialog()).getByText("Submitted top-up: 30,000 credits."),
    ).toBeTruthy();
    expect(within(dialog()).getByRole("status").textContent).toBe(UNRESOLVED);

    await click(
      within(dialog()).getByRole("button", { name: "Make another top-up" }),
    );
    expect(
      within(dialog()).getByRole("textbox", { name: "Amount (credits)" }),
    ).toBeTruthy();
    const review = within(dialog()).getByRole("button", { name: reviewName });
    expect(review.textContent).toContain(reference);
    await click(review);
    expect(
      within(dialog()).getByText("Submitted top-up: 30,000 credits."),
    ).toBeTruthy();
    expect(within(dialog()).getByRole("status").textContent).toBe(UNRESOLVED);
    expect(
      api.calls.filter(({ method }) => method === "CreateTopUp"),
    ).toHaveLength(1);
  });
});
