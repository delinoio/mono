// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { expect, test } from "@rstest/core";
import { defaultScheduler, notifyManager } from "@tanstack/react-query";
import { act, cleanup, screen, within } from "@testing-library/react";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * A refresh cancels the active continuation request and settles with a first
 * page that is identical to the cached one. Structural sharing keeps the data,
 * and React sees no other change, so the continuation must resume from the
 * token that the refresh returned.
 */
test("a refresh that replaces an active continuation resumes paging when the data is identical", async () => {
  const requests: string[] = [];
  let nextRequests = 0;
  // The first request of the second page never settles in the test: the
  // refresh cancels it, and the page cannot deliver its result afterwards.
  const heldPageTwo = new Promise<never>(() => {});
  const api = createFakeApi();
  api.transport = createRouterTransport(({ service }) => {
    service(BillingAccountService, {
      async listBillingAccounts({ pageToken }) {
        requests.push(pageToken);
        if (pageToken === "") {
          return {
            billingAccounts: [{ billingAccountId: "1", name: "Acme" }],
            nextPageToken: "next",
          };
        }
        nextRequests += 1;
        if (nextRequests === 1) await heldPageTwo;
        return {
          billingAccounts: [{ billingAccountId: "2", name: "Bravo" }],
          nextPageToken: "",
        };
      },
    });
  });

  // Hold every notification of React Query back, so that React does not
  // render the fetching state of the continuation or of the refresh. The
  // render after the refresh sees the same data and an idle query.
  const notifications: Array<() => void> = [];
  notifyManager.setScheduler((notify) => notifications.push(notify));
  const flush = () =>
    act(async () => {
      for (const notify of notifications.splice(0)) notify();
      await Promise.resolve();
    });
  try {
    let queryClient!: ReturnType<typeof renderApp>["queryClient"];
    await act(async () => {
      queryClient = renderApp("/billing", { api }).queryClient;
    });
    // Page one settles and React renders it with the continuation token.
    await flush();
    expect(requests).toEqual(["", "next"]);

    // The refresh cancels the held continuation and settles with page one,
    // while React still shows the state from before the refresh.
    await act(async () => {
      await queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: BillingAccountService.method.listBillingAccounts,
          cardinality: undefined,
        }),
      });
    });
    expect(requests).toEqual(["", "next", ""]);
    await flush();
    await flush();

    expect(requests).toEqual(["", "next", "", "next"]);
    const list = screen.getByRole("list", { name: "Billing accounts" });
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((item) => item.textContent),
    ).toEqual([
      expect.stringContaining("Acme"),
      expect.stringContaining("Bravo"),
    ]);
    // The completed list clears the loading indicator and shows no error.
    expect(screen.queryByText("Loading more")).toBeNull();
    expect(screen.queryByText(/Some items did not load/)).toBeNull();
  } finally {
    cleanup();
    notifyManager.setScheduler(defaultScheduler);
  }
});
