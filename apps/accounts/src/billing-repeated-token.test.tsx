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
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  addBillingAccounts,
  billingAccountsPageToken,
  createFakeApi,
} from "./testing/fake-api.ts";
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

/** The token of the page that starts after the first `count` accounts. */
type PageToken = (count: number) => string;

/**
 * `nextToken` returns the token that the API returns for the request token;
 * `token` is the valid continuation token of that request.
 */
async function renderChain(
  accounts: number,
  nextToken: (requestToken: string, token: string, at: PageToken) => string,
) {
  const api = createFakeApi();
  addBillingAccounts(api, accounts - 1);
  const at: PageToken = (count) => billingAccountsPageToken(api, count);
  api.billingAccountsNextToken = (requestToken, token) =>
    nextToken(requestToken, token, at);
  renderApp("/billing", { api });
  return { api, at };
}

describe("a repeated continuation token", () => {
  test("stops at a token that the last request used and keeps the rows", async () => {
    // The first page returns the token after 200 rows, and that page returns
    // the same token again.
    const { api, at } = await renderChain(400, (_request, _token, at) =>
      at(200),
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
    expect(pageTokens(api)).toEqual(["", at(200)]);
  });

  test("stops at a token that closes a longer cycle", async () => {
    // "" -> 200 -> 400 -> 200.
    const { api, at } = await renderChain(600, (requestToken, _token, at) =>
      requestToken === at(200) ? at(400) : at(200),
    );
    await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS });
    expect(pageTokens(api)).toEqual(["", at(200), at(400)]);
    expect(listRows("Billing accounts")).toHaveLength(600);
    expect(screen.queryByText("Loading more")).toBeNull();
  });

  test("the retry reads a valid chain again from the first page", async () => {
    const { api, at } = await renderChain(400, (_request, _token, at) =>
      at(200),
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
    expect(pageTokens(api)).toEqual(["", at(200), "", at(200)]);
  });
});

/**
 * The recovery of a repeated token reads the list again from the first page.
 * The rows of the failed chain stay until the whole replacement chain has
 * loaded, and then the replacement appears together.
 */
describe("the recovery of a repeated continuation token", () => {
  test("Home and Billing keep the previous rows until the replacement chain completes", async () => {
    const api = createFakeApi();
    const page = (item: number, nextPageToken: string) => ({
      billingAccounts: [{ billingAccountId: `${item}`, name: `Item ${item}` }],
      nextPageToken,
    });
    let finalPageRequested = false;
    let releaseFinalPage!: () => void;
    const finalPage = new Promise<void>((resolve) => {
      releaseFinalPage = resolve;
    });
    let firstPages = 0;
    api.transport = createRouterTransport(({ service }) => {
      service(BillingAccountService, {
        async listBillingAccounts({ pageToken }) {
          switch (pageToken) {
            case "":
              firstPages += 1;
              return firstPages === 1 ? page(1, "cycle") : page(3, "next");
            case "cycle":
              return page(2, "cycle");
            case "next":
              return page(4, "final");
            case "final":
              finalPageRequested = true;
              await finalPage;
              return page(5, "");
            default:
              throw new Error(`Unexpected page token: ${pageToken}`);
          }
        },
      });
    });
    const names = (list: string) =>
      listRows(list).map(
        (row) => row.querySelector(".list-title")?.textContent,
      );

    renderApp("/billing", { api });
    await screen.findByText(NOTICE);
    const previousNames = ["Item 1", "Item 2"];
    expect(names("Billing accounts")).toEqual(previousNames);
    try {
      await click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(finalPageRequested).toBe(true));
      expect(screen.getByText("Loading more")).toBeTruthy();
      expect(names("Billing accounts")).toEqual(previousNames);

      await click(screen.getByRole("link", { name: "Home" }));
      expect(names("Your billing accounts")).toEqual(previousNames);
      await click(screen.getByRole("link", { name: "Billing accounts" }));
      expect(names("Billing accounts")).toEqual(previousNames);
    } finally {
      await act(async () => releaseFinalPage());
    }

    await waitFor(() =>
      expect(names("Billing accounts")).toEqual(["Item 3", "Item 4", "Item 5"]),
    );
    expect(screen.queryByText("Loading more")).toBeNull();
  });

  /** The failed chain of 400 rows: the page after 200 rows repeats its token. */
  async function renderRepeatedChain() {
    const { api, at } = await renderChain(500, (_request, _token, at) =>
      at(200),
    );
    const notice = (
      await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS })
    ).closest('[role="alert"]') as HTMLElement;
    expect(listRows("Billing accounts")).toHaveLength(400);
    return { api, notice, at };
  }

  /**
   * A gate that lets the first `open` requests pass after it is set and holds
   * every later request until `release`.
   */
  function holdAfter(open: number) {
    let seen = 0;
    const held: Array<() => void> = [];
    return {
      gate: {
        then(resolve: () => void) {
          seen += 1;
          if (seen <= open) resolve();
          else held.push(resolve);
        },
      } as unknown as Promise<unknown>,
      release() {
        for (const resolve of held.splice(0)) resolve();
      },
    };
  }

  /** The replacement chain: pages at offsets 0, 100 and 300, 500 rows in all. */
  const replacement = (requestToken: string, at: PageToken) => {
    if (requestToken === "") return at(100);
    return requestToken === at(100) ? at(300) : "";
  };

  test("keeps the failed chain's rows until the whole replacement chain loaded", async () => {
    const { api, notice, at } = await renderRepeatedChain();
    const before = listRows("Billing accounts").map((r) => r.textContent);
    api.billingAccountsNextToken = (requestToken) =>
      replacement(requestToken, at);
    const held = holdAfter(2);
    api.gates.set("ListBillingAccounts", held.gate);
    await click(within(notice).getByRole("button", { name: "Try again" }));
    // The first two pages of the replacement have loaded; the third is held.
    await waitFor(() =>
      expect(pageTokens(api)).toEqual(["", at(200), "", at(100), at(300)]),
    );
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 100));
    });
    // Two pages of the replacement hold only 300 rows, but they are not shown.
    expect(listRows("Billing accounts").map((r) => r.textContent)).toEqual(
      before,
    );
    api.gates.delete("ListBillingAccounts");
    await act(async () => {
      held.release();
    });
    await waitFor(
      () => expect(listRows("Billing accounts")).toHaveLength(500),
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    // The replacement keeps server order and drops the rows that the
    // overlapping pages delivered twice.
    const after = listRows("Billing accounts").map((r) => r.textContent);
    expect(new Set(after).size).toBe(500);
    expect(after.slice(0, 400)).toEqual(before);
    expect(screen.queryByText(NOTICE)).toBeNull();
    expect(screen.queryByText("Loading more")).toBeNull();
  });

  test("keeps the failed chain's rows when a page of the replacement fails and resumes at that page", async () => {
    const { api, notice, at } = await renderRepeatedChain();
    const before = listRows("Billing accounts").map((r) => r.textContent);
    api.billingAccountsNextToken = (requestToken) => {
      // Fail the third page of the replacement, which the second page names.
      if (requestToken === at(100)) {
        api.failContinuation.set(
          "ListBillingAccounts",
          new ConnectError("unavailable", Code.Unavailable),
        );
      }
      return replacement(requestToken, at);
    };
    await click(within(notice).getByRole("button", { name: "Try again" }));
    await waitFor(
      () =>
        expect(pageTokens(api)).toEqual(["", at(200), "", at(100), at(300)]),
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    const failed = (
      await screen.findByText(NOTICE, {}, { timeout: HEAVY_LIST_WAIT_MS })
    ).closest('[role="alert"]') as HTMLElement;
    // The failed recovery keeps the rows and offers the retry.
    expect(listRows("Billing accounts").map((r) => r.textContent)).toEqual(
      before,
    );
    expect(
      within(failed).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    // The retry resumes at the failed page and then the replacement appears.
    await click(within(failed).getByRole("button", { name: "Try again" }));
    await waitFor(
      () => expect(listRows("Billing accounts")).toHaveLength(500),
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    expect(pageTokens(api)).toEqual([
      "",
      at(200),
      "",
      at(100),
      at(300),
      at(300),
    ]);
    expect(screen.queryByText(NOTICE)).toBeNull();
  });

  test("a repeated token during the recovery stops the chain and keeps the rows", async () => {
    const { api, notice, at } = await renderRepeatedChain();
    const before = listRows("Billing accounts").map((r) => r.textContent);
    // The replacement chain repeats too: its second page returns its own token.
    api.billingAccountsNextToken = () => at(100);
    await click(within(notice).getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(pageTokens(api)).toEqual(["", at(200), "", at(100)]),
    );
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 100));
    });
    expect(pageTokens(api)).toEqual(["", at(200), "", at(100)]);
    const again = (await screen.findByText(NOTICE)).closest(
      '[role="alert"]',
    ) as HTMLElement;
    expect(
      within(again).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();
    expect(listRows("Billing accounts").map((r) => r.textContent)).toEqual(
      before,
    );
  });
});

describe("a list without a repeated token", () => {
  test("shows the rows of the first page while a later page loads", async () => {
    const api = createFakeApi();
    addBillingAccounts(api, 399);
    let seen = 0;
    const held: Array<() => void> = [];
    api.gates.set("ListBillingAccounts", {
      then(resolve: () => void) {
        seen += 1;
        if (seen === 1) resolve();
        else held.push(resolve);
      },
    } as unknown as Promise<unknown>);
    renderApp("/billing", { api });
    await waitFor(
      () => expect(listRows("Billing accounts")).toHaveLength(200),
      { timeout: HEAVY_LIST_WAIT_MS },
    );
    expect(screen.getByText("Loading more")).toBeTruthy();
    api.gates.delete("ListBillingAccounts");
    await act(async () => {
      for (const resolve of held.splice(0)) resolve();
    });
    await waitFor(
      () => expect(listRows("Billing accounts")).toHaveLength(400),
      { timeout: HEAVY_LIST_WAIT_MS },
    );
  });
});
