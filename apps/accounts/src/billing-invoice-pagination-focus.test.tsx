// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import {
  ACCOUNT_ID,
  addInvoices,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import {
  calls,
  holdAcceptance,
  openTab,
  renderAccount,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { settle } from "./testing/render.tsx";

setupBillingTest();

const SHOW_OLDER = "Show older invoices";
const HEAVY_LIST_TEST_TIMEOUT_MS = 20_000;
const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

function moreButton() {
  return screen.queryByText(SHOW_OLDER, {
    selector: "button",
  }) as HTMLButtonElement | null;
}

function actionButton(row: HTMLElement) {
  const button = row.querySelector("button");
  if (button === null) throw new Error("invoice row has no action");
  return button;
}

function tabbableElements() {
  return Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
}

async function pressTab() {
  const elements = tabbableElements();
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

function pageTokens(api: FakeApi) {
  return calls(api, "ListInvoices").map((request) => request.pageToken);
}

for (const continues of [false, true]) {
  test(
    `keeps keyboard navigation on the new invoice actions after loading older invoices${
      continues ? " with another continuation token" : ""
    }`,
    async () => {
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      addInvoices(account, 210 - account.invoices.length);
      if (continues) {
        // The second page returns ten rows and another continuation token, so
        // the Show older invoices button stays after the continuation loads.
        api.listNextToken.set("ListInvoices", (requestToken, token) =>
          requestToken === "" ? token : "further-invoices",
        );
      }
      await renderAccount(OWNER, { api });
      await openTab("Invoices");
      await waitFor(() => expect(listRows("Invoices")).toHaveLength(200), {
        timeout: HEAVY_LIST_WAIT_MS,
      });
      expect(pageTokens(api)).toEqual([""]);

      const gate = holdAcceptance();
      api.gates.set("ListInvoices", gate.promise);
      try {
        const button = moreButton();
        expect(button).not.toBeNull();
        await act(async () => button!.focus());
        expect(document.activeElement).toBe(button);
        await act(async () => {
          fireEvent.keyDown(button!, { key: "Enter" });
          fireEvent.click(button!);
        });
        await waitFor(() => expect(pageTokens(api)).toHaveLength(2), {
          timeout: HEAVY_LIST_WAIT_MS,
        });
        await settle(30);

        const loading = moreButton()!;
        expect(loading).not.toBeNull();
        // A browser moves focus to the body when a button becomes natively
        // disabled.
        if (loading.disabled) document.body.focus();
        expect(loading.disabled).toBe(false);
        expect(loading.getAttribute("aria-disabled")).toBe("true");
        expect(document.activeElement).toBe(loading);
      } finally {
        api.gates.delete("ListInvoices");
        await act(async () => gate.resolve());
      }

      await waitFor(() => expect(listRows("Invoices")).toHaveLength(210), {
        timeout: HEAVY_LIST_WAIT_MS,
      });
      await settle(30);
      if (continues) {
        expect(moreButton()).not.toBeNull();
        expect(moreButton()!.getAttribute("aria-disabled")).not.toBe("true");
      } else {
        expect(moreButton()).toBeNull();
      }

      const rows = listRows("Invoices");
      // Focus stays on the last previously loaded action, so the next Tab
      // reaches the first newly loaded invoice action in order.
      expect(document.activeElement).toBe(actionButton(rows[199]!));
      await pressTab();
      expect(document.activeElement).toBe(actionButton(rows[200]!));
      await pressTab();
      expect(document.activeElement).toBe(actionButton(rows[201]!));
      expect(calls(api, "GetInvoiceUrl")).toHaveLength(0);
    },
    HEAVY_LIST_TEST_TIMEOUT_MS,
  );
}
