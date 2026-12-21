// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { DescMessage } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  LedgerEntryKind,
  ListInvoicesRequestSchema,
  ListInvoicesResponseSchema,
  ListLedgerEntriesRequestSchema,
  ListLedgerEntriesResponseSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  ListUsageSummaryRequestSchema,
  ListUsageSummaryResponseSchema,
  Meter,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

/**
 * The usage summary, the ledger and the invoices read on with a button. A
 * server that returns a cursor that the list already used must not make the
 * button request it again: the rows stay, the notice offers a retry, and the
 * retry restarts from the first page.
 */

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const NOTICE = "Something went wrong. Try again.";
const CREATED = timestampFromDate(new Date("2026-11-01T12:00:00Z"));

type ListMethod = "ListInvoices" | "ListLedgerEntries" | "ListUsageSummary";

/** Decodes the page token and builds the response of one list. */
const lists: Record<
  ListMethod,
  {
    request: DescMessage;
    response: (page: number, nextPageToken: string) => Uint8Array;
  }
> = {
  ListInvoices: {
    request: ListInvoicesRequestSchema,
    response: (page, nextPageToken) =>
      toBinary(
        ListInvoicesResponseSchema,
        create(ListInvoicesResponseSchema, {
          invoices: [
            {
              paddleTransactionId: `txn_page${page}`,
              amountUsdMicros: 25_000_000n,
              kind: LedgerEntryKind.MANUAL_TOP_UP,
              createTime: CREATED,
            },
          ],
          nextPageToken,
        }),
      ),
  },
  ListLedgerEntries: {
    request: ListLedgerEntriesRequestSchema,
    response: (page, nextPageToken) =>
      toBinary(
        ListLedgerEntriesResponseSchema,
        create(ListLedgerEntriesResponseSchema, {
          ledgerEntries: [
            {
              ledgerEntryId: `0193a1b2-0003-7000-8000-00000000000${page}`,
              billingAccountId: ACCOUNT_ID,
              kind: LedgerEntryKind.MANUAL_TOP_UP,
              amountUsdMicros: 1_000_000n,
              balanceAfterUsdMicros: 1_000_000n,
              createTime: CREATED,
              paddleTransactionId: `txn_ledger${page}`,
            },
          ],
          nextPageToken,
        }),
      ),
  },
  ListUsageSummary: {
    request: ListUsageSummaryRequestSchema,
    response: (page, nextPageToken) =>
      toBinary(
        ListUsageSummaryResponseSchema,
        create(ListUsageSummaryResponseSchema, {
          rows: [
            {
              service: ServiceId.OWNSAND,
              organizationId: `usage-org-page${page}`,
              meter: Meter.OWNSAND_RELAY_EGRESS,
              quantity: 1n,
              amountUsdMicros: 1n,
            },
          ],
          totalAmountUsdMicros: 2n,
          nextPageToken,
        }),
      ),
  },
};

/**
 * Serves one repeating list: the first page returns `repeat`, and the page of
 * `repeat` returns `repeat` again. `serveValidChain` makes the first page the
 * last one. Every requested page token is recorded.
 */
async function serveRepeatingList(
  browser: Browser,
  appOrigin: string,
  method: ListMethod,
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, [method]);
  const requestedTokens: string[] = [];
  let valid = false;
  const account = {
    billingAccountId: ACCOUNT_ID,
    name: "Example billing account",
    callerRole: BillingAccountRole.OWNER,
  };
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const name = new URL(route.request.url).pathname.split("/").pop()!;
    let body: Uint8Array;
    if (name === method) {
      const { pageToken } = fromBinary(
        lists[method].request,
        fixtureRequestBytes(route.request),
      ) as unknown as { pageToken: string };
      requestedTokens.push(pageToken);
      const page = pageToken === "" ? 1 : 2;
      body = lists[method].response(
        page,
        valid ? "" : pageToken === "" ? "repeat" : pageToken,
      );
    } else if (name === "GetBillingAccount") {
      body = toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, { billingAccount: account }),
      );
    } else if (name === "ListBillingAccounts") {
      body = toBinary(
        ListBillingAccountsResponseSchema,
        create(ListBillingAccountsResponseSchema, {
          billingAccounts: [account],
        }),
      );
    } else {
      // An empty protobuf response is enough for the other reads.
      body = new Uint8Array();
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
  return {
    requestedTokens,
    serveValidChain() {
      valid = true;
    },
  };
}

const cases = [
  {
    method: "ListInvoices" as const,
    tab: "Invoices",
    more: "Show older invoices",
    rows: 'ul[aria-label="Invoices"] > li',
  },
  {
    method: "ListLedgerEntries" as const,
    tab: "Usage",
    more: "Show older entries",
    rows: 'ul[aria-label="Ledger entries"] > li',
  },
  {
    method: "ListUsageSummary" as const,
    tab: "Usage",
    more: "Show more usage",
    rows: "table.table tbody > tr",
  },
];

describe("a repeated show-more cursor", () => {
  for (const entry of cases) {
    test(`${entry.method} keeps the rows and restarts from the first page`, async ({
      app,
      browser,
      screen,
    }) => {
      const server = await serveRepeatingList(
        browser,
        app.baseUrl,
        entry.method,
      );
      await app.open(ACCOUNT_PATH);
      await screen.getByRole("link", entry.tab).click();
      const more = screen.getByRole("button", entry.more);
      await expect(more).toBeVisible();
      const rows = browser.locator(entry.rows);
      await expect(rows).toHaveCount(1);

      await more.click();
      await expect(screen.getByText(NOTICE)).toBeVisible();
      // The second page loaded, the used cursor is not requested again and
      // the show-more button is gone.
      await expect(rows).toHaveCount(2);
      await expect(more).toBeHidden();
      await app.screenshot(`${entry.method}-repeated-cursor-notice`);
      expect(server.requestedTokens).toEqual(["", "repeat"]);

      server.serveValidChain();
      await screen.getByRole("button", "Try again").click();
      await expect(screen.getByText(NOTICE)).toBeHidden();
      await expect(rows).toHaveCount(1);
      await expect(more).toBeHidden();
      await app.screenshot(`${entry.method}-restarted-from-first-page`);
      expect(server.requestedTokens).toEqual(["", "repeat", ""]);
    });
  }
});
