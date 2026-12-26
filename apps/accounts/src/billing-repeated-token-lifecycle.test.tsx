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
import {
  addBillingAccounts,
  billingAccountsPageToken,
  createFakeApi,
} from "./testing/fake-api.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * A chain of `ListBillingAccounts` pages that ended with a repeated token is a
 * successful query with a continuation notice. A stale lifecycle event (focus,
 * reconnect, remount) must not read the list again from the first page: that
 * would drop the loaded rows and the notice without the user's choice. Only
 * "Try again" reads the list again.
 */

const noticeText = /Some items did not load/;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

const lifecycleEvents = {
  focus: async () => {
    await act(async () => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
  },
  reconnect: async () => {
    await act(async () => {
      window.dispatchEvent(new Event("offline"));
      window.dispatchEvent(new Event("online"));
    });
  },
  remount: async () => {
    await act(async () => {
      window.history.pushState(null, "", "/unknown");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.queryByRole("list", { name: "Billing accounts" })).toBeNull();
    // Client-side navigation remounts the list with the same QueryClient.
    await act(async () => {
      window.history.pushState(null, "", "/billing");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
  },
};

const pageTokens = (api: ReturnType<typeof createFakeApi>) =>
  api.calls
    .filter((c) => c.method === "ListBillingAccounts")
    .map((c) => c.request.pageToken);

function continuationNotice() {
  const notice = screen
    .getByText(noticeText)
    .closest<HTMLElement>('[role="alert"]');
  if (!notice) throw new Error("Missing continuation alert");
  return within(notice);
}

for (const [event, trigger] of Object.entries(lifecycleEvents)) {
  describe(`repeated token lifecycle: ${event}`, () => {
    test("a stale repeated chain keeps its rows and notice until the retry", async () => {
      const api = createFakeApi();
      // The seeded account and 399 more; the second page repeats its token.
      addBillingAccounts(api, 399);
      const second = billingAccountsPageToken(api, 200);
      api.billingAccountsNextToken = () => second;
      // The test client's default stale time is zero and retries are disabled.
      renderApp("/billing", { api });
      await screen.findByText(noticeText, {}, { timeout: HEAVY_LIST_WAIT_MS });
      expect(listRows("Billing accounts")).toHaveLength(400);
      expect(pageTokens(api)).toEqual(["", second]);

      await trigger();
      await settle();
      expect(pageTokens(api)).toEqual(["", second]);
      expect(listRows("Billing accounts")).toHaveLength(400);
      expect(screen.getByText(noticeText)).toBeTruthy();

      // The explicit retry still reads the list again from the first page.
      api.billingAccountsNextToken = undefined;
      await click(
        continuationNotice().getByRole("button", { name: "Try again" }),
      );
      await waitFor(() => expect(screen.queryByText(noticeText)).toBeNull(), {
        timeout: HEAVY_LIST_WAIT_MS,
      });
      expect(pageTokens(api)).toEqual(["", second, "", second]);
      expect(listRows("Billing accounts")).toHaveLength(400);
    });

    test("a healthy stale chain still refreshes from the first page", async () => {
      const api = createFakeApi();
      addBillingAccounts(api, 399);
      renderApp("/billing", { api });
      await waitFor(
        () => expect(listRows("Billing accounts")).toHaveLength(400),
        { timeout: HEAVY_LIST_WAIT_MS },
      );
      const second = billingAccountsPageToken(api, 200);
      expect(pageTokens(api)).toEqual(["", second]);

      await trigger();
      await waitFor(() =>
        expect(pageTokens(api)).toEqual(["", second, "", second]),
      );
      expect(listRows("Billing accounts")).toHaveLength(400);
    });
  });
}
