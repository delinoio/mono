// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  ACCOUNT_ID,
  addInvoices,
  addLedgerEntries,
  addUsageRows,
  createFakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { listRows } from "./testing/list-rows.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * A repeated continuation cursor in the invoices, the usage summary and the
 * ledger. These lists read on with a button. The button must never request a
 * cursor that the chain already used. The loaded rows stay with a notice whose
 * retry restarts from the first page.
 */

type FakeApi = ReturnType<typeof createFakeApi>;
type ListMethod = "ListInvoices" | "ListLedgerEntries" | "ListUsageSummary";

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const NOTICE = "Something went wrong. Try again.";
const USAGE_MONTH = { year: 2026, month: 12 };
const NOW = Date.parse("2026-12-15T00:00:00Z");

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.useFakeTimers({ now: NOW, toFake: ["Date"] });
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

function pageTokens(api: FakeApi, method: string) {
  return api.calls
    .filter((c) => c.method === method)
    .map((c) => c.request.pageToken);
}

function usageRows() {
  const body = document.querySelector(
    '[aria-labelledby="usage-table-caption"] > table > tbody',
  );
  if (body === null) throw new Error("no usage table body");
  return Array.from(body.querySelectorAll<HTMLTableRowElement>(":scope > tr"));
}

function moreButton(more: string) {
  return screen.queryByText(more, {
    selector: "button",
  }) as HTMLButtonElement | null;
}

/** The three lists. `seed` gives the account one row more than a page. */
const lists = [
  {
    name: "invoices",
    method: "ListInvoices" as ListMethod,
    tab: "Invoices",
    more: "Show older invoices",
    firstPage: 200,
    total: 201,
    rowCount: () => listRows("Invoices").length,
    seed(api: FakeApi) {
      const account = api.accounts.get(ACCOUNT_ID)!;
      addInvoices(account, 201 - account.invoices.length);
    },
  },
  {
    name: "ledger",
    method: "ListLedgerEntries" as ListMethod,
    tab: "Usage",
    more: "Show older entries",
    firstPage: 50,
    total: 61,
    rowCount: () => listRows("Ledger entries").length,
    seed(api: FakeApi) {
      const account = api.accounts.get(ACCOUNT_ID)!;
      addLedgerEntries(account, 61 - account.ledger.length);
    },
  },
  {
    name: "usage summary",
    method: "ListUsageSummary" as ListMethod,
    tab: "Usage",
    more: "Show more usage",
    firstPage: 200,
    total: 201,
    rowCount: () => usageRows().length,
    seed(api: FakeApi) {
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.usage.length = 0;
      addUsageRows(account, 201);
    },
  },
];

/** Opens the list with its first page loaded. */
async function openList(entry: (typeof lists)[number]) {
  const api = createFakeApi({ usageMonth: USAGE_MONTH });
  api.userId = OWNER;
  entry.seed(api);
  renderApp(ACCOUNT_PATH, { api });
  await click(await screen.findByRole("link", { name: entry.tab }));
  await screen.findByText(entry.more, { selector: "button" });
  await waitFor(() => expect(entry.rowCount()).toBe(entry.firstPage));
  return api;
}

/** Every continuation page returns the cursor that requested it. */
const repeatRequestToken = (requestToken: string, token: string) =>
  requestToken === "" ? token : requestToken;

for (const entry of lists) {
  describe(`${entry.name}: a repeated next cursor`, () => {
    test("never requests the used cursor again and keeps the rows with a notice", async () => {
      const api = await openList(entry);
      api.listNextToken.set(entry.method as "ListInvoices", repeatRequestToken);

      await click(moreButton(entry.more)!);
      await screen.findByText(NOTICE);
      const requests = pageTokens(api, entry.method);
      expect(requests).toEqual(["", expect.stringMatching(/./)]);
      // The loaded rows stay: both pages, with no duplicate of the repeat.
      expect(entry.rowCount()).toBe(entry.total);
      // The button is gone, so the used cursor cannot be requested again.
      expect(moreButton(entry.more)).toBeNull();
      // Nothing requests it by itself either.
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 100));
      });
      expect(pageTokens(api, entry.method)).toEqual(requests);
    });

    test("the recovery action restarts from the first page", async () => {
      const api = await openList(entry);
      api.listNextToken.set(entry.method as "ListInvoices", repeatRequestToken);
      await click(moreButton(entry.more)!);
      const notice = (await screen.findByText(NOTICE)).closest(
        '[role="alert"]',
      ) as HTMLElement;
      const requestsBeforeRetry = pageTokens(api, entry.method);

      api.listNextToken.delete(entry.method as "ListInvoices");
      await click(within(notice).getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(screen.queryByText(NOTICE)).toBeNull());
      // The chain reads again from the first page and ends normally.
      expect(pageTokens(api, entry.method)).toEqual([
        ...requestsBeforeRetry,
        "",
        requestsBeforeRetry[1],
      ]);
      expect(entry.rowCount()).toBe(entry.total);
      expect(moreButton(entry.more)).toBeNull();
    });

    test("a new valid cursor still loads a continuation", async () => {
      const api = await openList(entry);
      await click(moreButton(entry.more)!);
      await waitFor(() => expect(entry.rowCount()).toBe(entry.total));
      expect(pageTokens(api, entry.method)).toEqual([
        "",
        expect.stringMatching(/./),
      ]);
      expect(screen.queryByText(NOTICE)).toBeNull();
      expect(moreButton(entry.more)).toBeNull();
    });
  });
}
