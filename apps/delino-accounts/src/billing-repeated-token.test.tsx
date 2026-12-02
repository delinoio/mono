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
import { addBillingAccounts, createFakeApi } from "./testing/fake-api.ts";
import { HEAVY_LIST_WAIT_MS, listRows } from "./testing/list-rows.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * A chain of `ListBillingAccounts` pages whose continuation token repeats
 * (`useAllPages`, shown by `MorePages`). The chain cannot finish, so the loaded
 * rows stay with the retryable continuation notice and the retry reads the
 * list again from the first page.
 */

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

function pageTokens(api: ReturnType<typeof createFakeApi>) {
  return api.calls
    .filter((c) => c.method === "ListBillingAccounts")
    .map((c) => c.request.pageToken);
}

const NOTICE = /Some items did not load/;

/** The tokens that the API returns for the requests "", p200, p400, ... */
async function renderChain(
  accounts: number,
  nextToken: (requestToken: string, token: string) => string,
) {
  const api = createFakeApi();
  addBillingAccounts(api, accounts - 1);
  api.billingAccountsNextToken = nextToken;
  renderApp("/billing", { api });
  return api;
}

describe("a repeated continuation token", () => {
  test("stops at a token that the last request used and keeps the rows", async () => {
    // The first page returns p200, and the page of p200 returns p200 again.
    const api = await renderChain(400, (requestToken) =>
      requestToken === "" ? "p200" : "p200",
    );
    const notice = (
      await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS })
    ).closest('[role="alert"]') as HTMLElement;
    expect(listRows("Billing accounts")).toHaveLength(400);
    expect(screen.queryByText("Loading more")).toBeNull();
    expect(
      within(notice).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    // The loop stops: no request follows the repeated token.
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 100));
    });
    expect(pageTokens(api)).toEqual(["", "p200"]);
  });

  test("stops at a token that closes a longer cycle", async () => {
    const cycle: Record<string, string> = {
      "": "p200",
      p200: "p400",
      p400: "p200",
    };
    const api = await renderChain(600, (requestToken) => cycle[requestToken]!);
    await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS });
    expect(pageTokens(api)).toEqual(["", "p200", "p400"]);
    expect(listRows("Billing accounts")).toHaveLength(600);
    expect(screen.queryByText("Loading more")).toBeNull();
  });

  test("the retry reads a valid chain again from the first page", async () => {
    const api = await renderChain(400, (requestToken) =>
      requestToken === "" ? "p200" : "p200",
    );
    const notice = (
      await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS })
    ).closest('[role="alert"]') as HTMLElement;
    const rowsBefore = listRows("Billing accounts").map((r) => r.textContent);
    api.billingAccountsNextToken = undefined;
    await click(within(notice).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByText(NOTICE)).toBeNull(), {
      timeout: HEAVY_LIST_WAIT_MS,
    });
    expect(listRows("Billing accounts").map((r) => r.textContent)).toEqual(
      rowsBefore,
    );
    expect(pageTokens(api)).toEqual(["", "p200", "", "p200"]);
  });

  test("unique tokens continue and an empty token ends the list", async () => {
    const api = await renderChain(401, (_request, token) => token);
    await waitFor(
      () => expect(listRows("Billing accounts")).toHaveLength(401),
      {
        timeout: HEAVY_LIST_WAIT_MS,
      },
    );
    expect(pageTokens(api)).toEqual(["", "p200", "p400"]);
    expect(screen.queryByText(NOTICE)).toBeNull();
    expect(screen.queryByText("Loading more")).toBeNull();
  });
});
