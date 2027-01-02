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
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  ACCOUNT_ID,
  addInvoices,
  addLedgerEntries,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { listRows } from "./testing/list-rows.ts";
import { renderApp, settle } from "./testing/render.tsx";

/**
 * A failed request for a later page of the billing history lists. The list
 * reads on with a button at its bottom, so the notice above the rows must be
 * focused and brought into view when that request fails.
 */

const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const GENERIC = "Something went wrong. Try again.";
const TRY_AGAIN = "Try again";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

async function click(element: Element) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

/** The fake decodes tuple cursor tokens as base64url JSON. */
function pageToken(method: string, seconds: bigint, id: string) {
  const cursor = JSON.stringify({
    method,
    scope: ACCOUNT_ID,
    seconds: String(seconds),
    nanos: 0,
    id,
  });
  return btoa(cursor)
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

/** Records the elements that `scrollIntoView` is called on. */
function trackScroll() {
  const descriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "scrollIntoView",
  );
  const scrolled: {
    target: HTMLElement;
    options?: ScrollIntoViewOptions;
  }[] = [];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: function (this: HTMLElement, options?: ScrollIntoViewOptions) {
      scrolled.push({ target: this, options });
    },
  });
  return {
    scrolled,
    restore() {
      if (descriptor) {
        Object.defineProperty(
          HTMLElement.prototype,
          "scrollIntoView",
          descriptor,
        );
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
      }
    },
  };
}

function moreButton(more: string) {
  return screen.queryByText(more, {
    selector: "button",
  }) as HTMLButtonElement | null;
}

/** Asserts that `notice` precedes the first row and stays above it in DOM order. */
function expectAboveList(notice: HTMLElement, list: string) {
  const firstRow = listRows(list)[0]!;
  expect(
    notice.compareDocumentPosition(firstRow) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
}

describe("billing history continuation failure view", () => {
  const lists = [
    {
      name: "invoices",
      method: "ListInvoices",
      tab: "Invoices",
      list: "Invoices",
      more: "Show older invoices",
      seed(api: FakeApi) {
        const account = api.accounts.get(ACCOUNT_ID)!;
        account.usage = [];
        account.invoices = [];
        addInvoices(account, 25);
        const anchor = account.invoices[24]!;
        api.listNextToken.set("ListInvoices", (requestToken, token) =>
          requestToken === ""
            ? pageToken(
                "ListInvoices",
                anchor.createTime!.seconds,
                anchor.paddleTransactionId,
              )
            : token,
        );
      },
      addRetriedRows(api: FakeApi) {
        const account = api.accounts.get(ACCOUNT_ID)!;
        const template = account.invoices[0]!;
        account.invoices.push(
          { ...template, paddleTransactionId: "txn_inv0026" },
          { ...template, paddleTransactionId: "txn_inv0027" },
        );
      },
      expectRetriedRows() {
        const rows = listRows("Invoices");
        expect(rows).toHaveLength(27);
        expect(rows[24]!.querySelector("code")?.textContent).toBe(
          "txn_inv0025",
        );
        expect(rows[26]!.querySelector("code")?.textContent).toBe(
          "txn_inv0027",
        );
      },
    },
    {
      name: "ledger",
      method: "ListLedgerEntries",
      tab: "Usage",
      list: "Ledger entries",
      more: "Show older entries",
      seed(api: FakeApi) {
        const account = api.accounts.get(ACCOUNT_ID)!;
        account.usage = [];
        account.ledger = [];
        addLedgerEntries(account, 25);
        const anchor = account.ledger.find((entry) =>
          entry.ledgerEntryId!.endsWith("0001"),
        )!;
        api.listNextToken.set("ListLedgerEntries", (requestToken, token) =>
          requestToken === ""
            ? pageToken(
                "ListLedgerEntries",
                anchor.createTime!.seconds,
                anchor.ledgerEntryId,
              )
            : token,
        );
      },
      addRetriedRows(api: FakeApi) {
        const account = api.accounts.get(ACCOUNT_ID)!;
        const older = timestampFromDate(new Date("2026-10-01T00:00:00Z"));
        const template = account.ledger[0]!;
        account.ledger.push(
          {
            ...template,
            ledgerEntryId: "0193a1b2-0003-7000-8000-00000000009a",
            organizationId: "org-old-1",
            createTime: older,
            windowStart: older,
          },
          {
            ...template,
            ledgerEntryId: "0193a1b2-0003-7000-8000-00000000009b",
            organizationId: "org-old-2",
            createTime: older,
            windowStart: older,
          },
        );
      },
      expectRetriedRows() {
        const rows = listRows("Ledger entries");
        expect(rows).toHaveLength(27);
        expect(rows[24]!.textContent).toContain("org-0001");
        expect(rows[25]!.textContent).toContain("org-old-2");
        expect(rows[26]!.textContent).toContain("org-old-1");
      },
    },
  ];

  for (const entry of lists) {
    test(`${entry.name}: focuses and reveals the failed page notice, then retries with two more records`, async () => {
      const api = createFakeApi();
      api.userId = OWNER;
      entry.seed(api);
      api.failContinuation.set(
        entry.method,
        new ConnectError("internal error", Code.Internal),
      );
      renderApp(ACCOUNT_PATH, { api });
      await click(await screen.findByRole("link", { name: entry.tab }));
      await screen.findByText(entry.more, { selector: "button" });
      await waitFor(() => expect(listRows(entry.list)).toHaveLength(25));

      const tracking = trackScroll();
      try {
        await click(moreButton(entry.more)!);
        const notice = (await screen.findByText(GENERIC)).closest(
          '[role="alert"]',
        ) as HTMLElement;
        expect(notice.textContent).toContain(GENERIC);
        expect(
          within(notice).getByRole("button", { name: TRY_AGAIN }),
        ).toBeTruthy();
        expect(listRows(entry.list)).toHaveLength(25);
        expectAboveList(notice, entry.list);
        expect(document.activeElement).toBe(notice);
        expect(tracking.scrolled).toContainEqual({
          target: notice,
          options: { block: "nearest" },
        });

        entry.addRetriedRows(api);
        await click(within(notice).getByRole("button", { name: TRY_AGAIN }));
        await waitFor(() => expect(listRows(entry.list)).toHaveLength(27));
        expect(screen.queryByText(GENERIC)).toBeNull();
        expect(moreButton(entry.more)).toBeNull();
        entry.expectRetriedRows();
      } finally {
        tracking.restore();
      }
    });
  }
});
