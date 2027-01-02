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
import { Code, ConnectError } from "@connectrpc/connect";
import { onlineManager, type QueryClient } from "@tanstack/react-query";
import {
  ACCOUNT_ID,
  addInvoices,
  addLedgerEntries,
  addUsageRows,
  createFakeApi,
  numbered,
  OWNER,
} from "./testing/fake-api.ts";
import { listRows } from "./testing/list-rows.ts";
import { renderApp } from "./testing/render.tsx";
import { createQueryClient } from "./api.ts";

/**
 * A failed request for a later page of the invoices, the usage summary and
 * the ledger. These lists read on with a button, so the failure of that
 * request must keep the loaded rows and show a notice that retries the failed
 * page.
 */

type FakeApi = ReturnType<typeof createFakeApi>;

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const UNAVAILABLE =
  "Delino Accounts is not available right now. Try again in a moment.";
const SIGN_IN = "Sign in with Delino";
const TRY_AGAIN = "Try again";
const USAGE_MONTH = { year: 2026, month: 12 };
const UTC_ROLLOVER = Date.parse("2027-01-01T00:00:00Z");

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  onlineManager.setOnline(true);
  rs.useRealTimers();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
}

function accountOf(api: FakeApi) {
  return api.accounts.get(ACCOUNT_ID)!;
}

function pageTokens(api: FakeApi, method: string) {
  return api.calls
    .filter((c) => c.method === method)
    .map((c) => c.request.pageToken);
}

/**
 * The rendered rows of the list: list items, or usage table rows.
 *
 * The rows are counted from the DOM instead of with `getAllByRole`. A role
 * query computes the accessible role of every element of a list of 200 rows,
 * which costs tens of milliseconds, and `waitFor` and `findBy*` repeat it on
 * every DOM mutation while the lists render. On a loaded CI runner that made
 * the tests exceed the 5 s test timeout. See `testing/list-rows.ts`; the
 * usage table rows are scoped to the body of the usage table.
 */
function usageRows() {
  const body = document.querySelector(
    '[aria-labelledby="usage-table-caption"] > table > tbody',
  );
  if (body === null) throw new Error("no usage table body");
  return Array.from(body.querySelectorAll<HTMLTableRowElement>(":scope > tr"));
}

function rowCount(list: string | undefined) {
  return list === undefined ? usageRows().length : listRows(list).length;
}

/**
 * The "read on" button, found by its text. `findByRole` with a name would
 * compute the role of every element of the 200 rows on each DOM mutation.
 */
function moreButton(more: string) {
  return screen.queryByText(more, {
    selector: "button",
  }) as HTMLButtonElement | null;
}

/** Whether a pagination button is held back, natively or through ARIA. */
function readOnBlocked(button: HTMLButtonElement | null) {
  return (
    button !== null &&
    (button.disabled || button.getAttribute("aria-disabled") === "true")
  );
}

/**
 * The three lists that read on with a button. `seed` gives the account more
 * rows than one page, so that the button shows after the first page.
 */
const lists = [
  {
    name: "invoices",
    method: "ListInvoices",
    tab: "Invoices",
    list: "Invoices",
    more: "Show older invoices",
    firstPage: 200,
    readRowIdentities() {
      return listRows(this.list).map(
        (row) => row.querySelector("code")?.textContent,
      );
    },
    seed(account: ReturnType<typeof accountOf>) {
      addInvoices(account, 201 - account.invoices.length);
      return account.invoices.map((invoice) => invoice.paddleTransactionId);
    },
  },
  {
    name: "ledger",
    method: "ListLedgerEntries",
    tab: "Usage",
    list: "Ledger entries",
    more: "Show older entries",
    firstPage: 50,
    readRowIdentities() {
      return listRows(this.list).map((row) =>
        row
          .querySelector(".list-main .muted")
          ?.textContent?.split(" · ")
          .slice(1)
          .join(" · "),
      );
    },
    seed(account: ReturnType<typeof accountOf>) {
      const generatedCount = 61 - account.ledger.length;
      addLedgerEntries(account, generatedCount);
      // Newest first. The generated Nov 2 entries share a timestamp, so
      // their IDs put them in descending order between the two seeded entries.
      return [
        "OwnSand · org-1 · Relay egress · 1,048,576 bytes · Usage window Nov 3, 2026, 12:00 AM UTC",
        ...Array.from(
          { length: generatedCount },
          (_, i) =>
            `OwnSand · org-${numbered(generatedCount - i)} · Relay egress · 1 byte · Usage window Nov 2, 2026, 12:00 AM UTC`,
        ),
        "Paddle txn_sub1",
      ];
    },
  },
  {
    name: "usage summary",
    method: "ListUsageSummary",
    tab: "Usage",
    list: undefined,
    more: "Show more usage",
    firstPage: 200,
    readRowIdentities() {
      return usageRows().map((row) => [
        row.cells[1]?.textContent,
        row.cells[2]?.textContent,
      ]);
    },
    seed(account: ReturnType<typeof accountOf>) {
      account.usage.length = 0;
      addUsageRows(account, 201, 1_000_000n);
      return account.usage.map((row) => [row.organizationId, "Relay egress"]);
    },
  },
];

/** Opens the list with its first page loaded and `failure` armed. */
async function openList(
  entry: (typeof lists)[number],
  failure: ConnectError | undefined,
  {
    rolloverUsageMonth = false,
    queryClient,
    arm,
  }: {
    rolloverUsageMonth?: boolean;
    queryClient?: QueryClient;
    /** Runs on the fake API before the page renders and reads the first page. */
    arm?: (api: FakeApi) => void;
  } = {},
) {
  const usageMonth =
    entry.method === "ListUsageSummary" ? USAGE_MONTH : undefined;
  if (usageMonth !== undefined) {
    rs.useFakeTimers({ now: UTC_ROLLOVER - 1_000, toFake: ["Date"] });
  }
  const api = createFakeApi({ usageMonth });
  api.userId = OWNER;
  arm?.(api);
  const expectedRows = entry.seed(accountOf(api));
  let releaseUsageResponse!: () => void;
  if (rolloverUsageMonth) {
    api.gates.set(
      entry.method,
      new Promise<void>((resolve) => {
        releaseUsageResponse = resolve;
      }),
    );
  }
  const { signIns } = renderApp(ACCOUNT_PATH, { api, queryClient });
  try {
    await click(await screen.findByRole("link", { name: entry.tab }));
    if (rolloverUsageMonth) {
      await waitFor(() => {
        const request = api.calls.find(
          ({ method }) => method === entry.method,
        )?.request;
        expect(request).toMatchObject({ ...USAGE_MONTH, pageToken: "" });
      });
      // Cross midnight after the page sends the request and before the fake serves it.
      rs.setSystemTime(UTC_ROLLOVER);
    }
  } finally {
    if (rolloverUsageMonth) {
      api.gates.delete(entry.method);
      releaseUsageResponse();
    }
  }
  await screen.findByText(entry.more, { selector: "button" });
  await waitFor(() => expect(rowCount(entry.list)).toBe(entry.firstPage));
  if (failure !== undefined) api.failContinuation.set(entry.method, failure);
  return { api, expectedRows, signIns };
}

for (const entry of lists) {
  describe(`${entry.name}: a failed next page`, () => {
    test("keeps the rows, shows the notice and retries the failed cursor once", async () => {
      const isUsageSummary = entry.method === "ListUsageSummary";
      const { api, expectedRows } = await openList(
        entry,
        new ConnectError("the page service is down", Code.Unavailable),
        { rolloverUsageMonth: isUsageSummary },
      );
      const firstPageRows = expectedRows.slice(0, entry.firstPage);
      expect(entry.readRowIdentities()).toEqual(firstPageRows);
      const usageTotal = () => screen.getByLabelText("Usage total").textContent;
      if (isUsageSummary) {
        expect(usageTotal()).toBe("201,000 credits");
        accountOf(api).usage.at(-1)!.amountUsdMicros = 3_000_000n;
      }

      await click(moreButton(entry.more)!);
      const notice = (await screen.findByText(UNAVAILABLE)).closest(
        '[role="alert"]',
      ) as HTMLElement;
      expect(entry.readRowIdentities()).toEqual(firstPageRows);
      if (isUsageSummary) expect(usageTotal()).toBe("201,000 credits");
      const requestsBeforeRetry = pageTokens(api, entry.method);
      expect(requestsBeforeRetry).toEqual(["", expect.stringMatching(/./)]);
      const failedToken = requestsBeforeRetry[1];
      // The button still reads on, and no request starts by itself.
      expect(readOnBlocked(moreButton(entry.more))).toBe(false);

      await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
      await waitFor(() =>
        expect(rowCount(entry.list)).toBe(expectedRows.length),
      );
      if (isUsageSummary) {
        expect(usageTotal()).toBe("203,000 credits");
        expect(usageRows().at(-1)?.cells[4]?.textContent).toBe("3,000 credits");
      }
      // The retry sent the failed cursor, not a refetch of the first page.
      expect(pageTokens(api, entry.method)).toEqual([
        ...requestsBeforeRetry,
        failedToken,
      ]);
      expect(screen.queryByText(UNAVAILABLE)).toBeNull();
      expect(moreButton(entry.more)).toBeNull();
      expect(entry.readRowIdentities()).toEqual(expectedRows);
    });

    test("an ended session keeps the rows and offers the sign-in action", async () => {
      const { api, signIns } = await openList(
        entry,
        new ConnectError("token expired", Code.Unauthenticated),
      );
      await click(moreButton(entry.more)!);
      const signIn = await screen.findByText(SIGN_IN, { selector: "button" });
      expect(rowCount(entry.list)).toBe(entry.firstPage);
      expect(screen.queryByText(TRY_AGAIN, { selector: "button" })).toBeNull();
      expect(pageTokens(api, entry.method)).toEqual([
        "",
        expect.stringMatching(/./),
      ]);
      await click(signIn);
      expect(signIns).toHaveLength(1);
      expect(rowCount(entry.list)).toBe(entry.firstPage);
    });

    test("a failed first request still replaces the section", async () => {
      const api = createFakeApi();
      api.userId = OWNER;
      entry.seed(accountOf(api));
      api.failNext.set(
        entry.method,
        new ConnectError("the page service is down", Code.Unavailable),
      );
      renderApp(ACCOUNT_PATH, { api });
      await click(await screen.findByRole("link", { name: entry.tab }));
      await screen.findByText(UNAVAILABLE);
      expect(moreButton(entry.more)).toBeNull();
      if (entry.list !== undefined) {
        expect(screen.queryByRole("list", { name: entry.list })).toBeNull();
      }
      if (entry.method === "ListUsageSummary") {
        expect(screen.queryByLabelText("Usage total")).toBeNull();
        expect(screen.queryByText("No usage in this month")).toBeNull();
      }
    });
  });
}

/**
 * A different opaque token for the same position. The fake reads the offset
 * token `p<offset>` as a number, so a leading zero changes the string and not
 * the offset. It decodes a tuple cursor (the ledger) as base64url JSON and
 * ignores keys that it does not know, so an extra key changes the string and
 * not the position. Both tokens stay valid for the fake.
 */
function alternateToken(token: string): string {
  if (/^p\d+$/.test(token)) return `p0${token.slice(1)}`;
  const decoded = JSON.parse(
    atob(token.replace(/-/g, "+").replace(/_/g, "/")),
  ) as Record<string, unknown>;
  return btoa(JSON.stringify({ ...decoded, refresh: 1 }))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

for (const entry of lists) {
  describe(`${entry.name}: a paused refresh`, () => {
    test("holds the button back until the refresh finishes, then reads on with the refreshed token", async () => {
      const queryClient = createQueryClient();
      // The first read of the first page returns the token unchanged. Every
      // later read of the first page returns another token for the same
      // position, so that the token of the next request shows which response
      // supplied it.
      let cachedToken: string | undefined;
      let refreshedToken: string | undefined;
      let firstPageReads = 0;
      const { api, expectedRows } = await openList(entry, undefined, {
        queryClient,
        arm(armed) {
          armed.listNextToken.set(
            entry.method as "ListInvoices",
            (requestToken, token) => {
              if (requestToken !== "" || token === "") return token;
              firstPageReads += 1;
              if (firstPageReads === 1) {
                cachedToken = token;
                return token;
              }
              refreshedToken = alternateToken(token);
              return refreshedToken;
            },
          );
        },
      });
      const firstPageRequests = pageTokens(api, entry.method);
      expect(firstPageRequests).toEqual([""]);
      expect(readOnBlocked(moreButton(entry.more))).toBe(false);

      // Offline, a refresh of the loaded pages pauses instead of fetching, so
      // `isFetching` stays false while the refresh still holds the first
      // page's token.
      onlineManager.setOnline(false);
      void queryClient.refetchQueries({ type: "active" });
      await waitFor(() =>
        expect(
          queryClient
            .getQueryCache()
            .getAll()
            .some((query) => query.state.fetchStatus === "paused"),
        ).toBe(true),
      );
      expect(readOnBlocked(moreButton(entry.more))).toBe(true);
      // The click of a disabled button reads nothing, and the paused refresh
      // sends no request.
      await click(moreButton(entry.more)!);
      expect(pageTokens(api, entry.method)).toEqual(firstPageRequests);

      await act(async () => {
        onlineManager.setOnline(true);
      });
      await waitFor(() =>
        expect(readOnBlocked(moreButton(entry.more))).toBe(false),
      );
      const afterRefresh = pageTokens(api, entry.method);
      // The resumed refresh read the first page again, then the button reads
      // on with the token that refresh returned.
      expect(afterRefresh[0]).toBe("");
      expect(afterRefresh.slice(0, 2)).toEqual(["", ""]);
      await click(moreButton(entry.more)!);
      await waitFor(() =>
        expect(rowCount(entry.list)).toBe(expectedRows.length),
      );
      const tokens = pageTokens(api, entry.method);
      // The first page was read twice: at the first render and by the resumed
      // refresh. The refresh returned another token for the same position.
      expect(firstPageReads).toBe(2);
      expect(cachedToken).toEqual(expect.any(String));
      expect(refreshedToken).toEqual(expect.any(String));
      expect(refreshedToken).not.toBe(cachedToken);
      // The next request sends exactly the refreshed token, not the cached
      // one. The rows below still match, so only the token tells them apart.
      expect(tokens).toEqual(["", "", refreshedToken]);
      expect(tokens.at(-1)).not.toBe(cachedToken);
      expect(entry.readRowIdentities()).toEqual(expectedRows);
    });
  });
}
