// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { GetPreferencesResponseSchema } from "@delino/accounts-protos/v1/account_pb";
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
  ListLinkedOrganizationsResponseSchema,
  ListUsageSummaryResponseSchema,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const BASE_TIME = Date.UTC(2026, 11, 15, 12, 0, 0);
const FIRST_PAGE_ROWS = 25;
const RETRY_ROWS = 2;
const FAILURE_TEXT = "Something went wrong. Try again.";

const account = {
  billingAccountId: ACCOUNT_ID,
  name: "Acme Robotics",
  callerRole: BillingAccountRole.OWNER,
  createTime: timestampFromMs(BASE_TIME),
};

function invoiceRows(prefix: string, count: number) {
  return Array.from({ length: count }, (_, index) => ({
    paddleTransactionId: `${prefix}-${String(index + 1).padStart(2, "0")}`,
    amountUsdMicros: 25_000_000n,
    kind: LedgerEntryKind.MANUAL_TOP_UP,
    createTime: timestampFromMs(BASE_TIME - index * 60_000),
  }));
}

function ledgerRows(prefix: string, count: number) {
  return Array.from({ length: count }, (_, index) => {
    const createTime = timestampFromMs(BASE_TIME - index * 60_000);
    return {
      ledgerEntryId: `${prefix}-${String(index + 1).padStart(2, "0")}`,
      billingAccountId: ACCOUNT_ID,
      kind: LedgerEntryKind.USAGE,
      amountUsdMicros: -1_000n,
      balanceAfterUsdMicros: 10_000_000n - BigInt(index) * 1_000n,
      createTime,
      paddleTransactionId: "",
      creditGrantId: "",
      service: "ownsand",
      organizationId: `org-${prefix}-${String(index + 1).padStart(2, "0")}`,
      meter: "ownsand.relay_egress",
      windowStart: createTime,
      quantity: 1n,
    };
  });
}

const lists = [
  {
    name: "invoices",
    path: `${ACCOUNT_PATH}/invoices`,
    method: "ListInvoices",
    list: "Invoices",
    more: "Show older invoices",
  },
  {
    name: "ledger",
    path: `${ACCOUNT_PATH}/usage`,
    method: "ListLedgerEntries",
    list: "Ledger entries",
    more: "Show older entries",
  },
] as const;

type ListEntry = (typeof lists)[number];

async function installFixture(
  browser: Browser,
  appOrigin: string,
  entry: ListEntry,
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, [entry.method]);
  const requests: string[] = [];
  let failed = false;
  const firstPage =
    entry.name === "invoices"
      ? toBinary(
          ListInvoicesResponseSchema,
          create(ListInvoicesResponseSchema, {
            invoices: invoiceRows("txn_page1", FIRST_PAGE_ROWS),
            nextPageToken: "older",
          }),
        )
      : toBinary(
          ListLedgerEntriesResponseSchema,
          create(ListLedgerEntriesResponseSchema, {
            ledgerEntries: ledgerRows("ledger-page1", FIRST_PAGE_ROWS),
            nextPageToken: "older",
          }),
        );
  const retryPage =
    entry.name === "invoices"
      ? toBinary(
          ListInvoicesResponseSchema,
          create(ListInvoicesResponseSchema, {
            invoices: invoiceRows("txn_retry", RETRY_ROWS),
          }),
        )
      : toBinary(
          ListLedgerEntriesResponseSchema,
          create(ListLedgerEntriesResponseSchema, {
            ledgerEntries: ledgerRows("ledger-retry", RETRY_ROWS),
          }),
        );
  const responses: Record<string, Uint8Array> = {
    GetBillingAccount: toBinary(
      GetBillingAccountResponseSchema,
      create(GetBillingAccountResponseSchema, { billingAccount: account }),
    ),
    ListBillingAccounts: toBinary(
      ListBillingAccountsResponseSchema,
      create(ListBillingAccountsResponseSchema, {
        billingAccounts: [account],
      }),
    ),
    GetPreferences: toBinary(
      GetPreferencesResponseSchema,
      create(GetPreferencesResponseSchema, { preferences: {} }),
    ),
    ListLinkedOrganizations: toBinary(
      ListLinkedOrganizationsResponseSchema,
      create(ListLinkedOrganizationsResponseSchema, {
        linkedOrganizations: [],
      }),
    ),
    ListUsageSummary: toBinary(
      ListUsageSummaryResponseSchema,
      create(ListUsageSummaryResponseSchema, {}),
    ),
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
    const method = new URL(route.request.url).pathname.split("/").pop() ?? "";
    if (method === entry.method) {
      const bytes = fixtureRequestBytes(route.request);
      const pageToken =
        method === "ListInvoices"
          ? fromBinary(ListInvoicesRequestSchema, bytes).pageToken
          : fromBinary(ListLedgerEntriesRequestSchema, bytes).pageToken;
      requests.push(pageToken);
      if (pageToken === "") {
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body: firstPage,
        });
        return;
      }
      if (!failed) {
        failed = true;
        await route.fulfill({
          status: 500,
          contentType: "application/json",
          headers,
          body: JSON.stringify({
            code: "internal",
            message: "the page service failed",
          }),
        });
        return;
      }
      await route.fulfill({
        contentType: "application/proto",
        headers,
        body: retryPage,
      });
      return;
    }
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
  return {
    requests: () => [...requests],
  };
}

// A type alias, not an interface, so the object is a JSON value that
// `browser.evaluate` can return.
type RevealedNotice = {
  focused: boolean;
  alertTop: number | null;
  alertBottom: number | null;
  retryTop: number | null;
  retryBottom: number | null;
  viewportHeight: number;
};

/** Reports whether the failure notice and its retry action sit in the viewport. */
function revealedNotice(): RevealedNotice {
  const alert = document.querySelector<HTMLElement>('main [role="alert"]');
  const retry = alert?.querySelector<HTMLButtonElement>("button") ?? null;
  const alertBox = alert?.getBoundingClientRect();
  const retryBox = retry?.getBoundingClientRect();
  return {
    focused: alert !== null && document.activeElement === alert,
    alertTop: alertBox?.top ?? null,
    alertBottom: alertBox?.bottom ?? null,
    retryTop: retryBox?.top ?? null,
    retryBottom: retryBox?.bottom ?? null,
    viewportHeight: window.innerHeight,
  };
}

describe("billing history continuation failure view", () => {
  for (const width of [320, 1120] as const) {
    for (const entry of lists) {
      test(`${entry.name}: brings a failed older-page notice into view and retries at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 680 });
        const fixture = await installFixture(browser, app.baseUrl, entry);
        await app.open(entry.path);
        const rows = screen.getByRole("list", entry.list).getByRole("listitem");
        await expect(rows).toHaveCount(FIRST_PAGE_ROWS);
        const more = screen.getByRole("button", entry.more);
        await expect(more).toBeVisible();
        await browser.evaluate((text) => {
          const button = Array.from(
            document.querySelectorAll<HTMLButtonElement>("button"),
          ).find((candidate) => candidate.textContent?.trim() === text);
          button?.scrollIntoView({ block: "end" });
          return null;
        }, entry.more);
        await expect(more).toBeVisible();

        await more.click();
        await expect.poll(fixture.requests).toEqual(["", "older"]);
        const notice = screen
          .getByRole("main")
          .getByRole("alert")
          .filter({ hasText: FAILURE_TEXT });
        await expect(notice).toBeVisible();
        await expect(notice.getByRole("button", "Try again")).toBeVisible();
        await expect(notice).toBeFocused();
        await expect
          .poll(async () => {
            const view = await browser.evaluate(revealedNotice);
            return (
              view.focused &&
              view.alertTop !== null &&
              view.alertBottom !== null &&
              view.retryTop !== null &&
              view.retryBottom !== null &&
              view.alertTop >= -0.5 &&
              view.retryBottom <= view.viewportHeight + 0.5
            );
          })
          .toBe(true);
        const layout = await browser.evaluate(revealedNotice);
        expect(layout.alertTop).toBeGreaterThanOrEqual(0);
        expect(layout.alertBottom).toBeLessThanOrEqual(layout.viewportHeight);
        expect(layout.retryTop).toBeGreaterThanOrEqual(0);
        expect(layout.retryBottom).toBeLessThanOrEqual(layout.viewportHeight);
        await expect(rows).toHaveCount(FIRST_PAGE_ROWS);
        await app.screenshot(`${entry.name}-failure-revealed-${width}px`);

        await notice.getByRole("button", "Try again").click();
        await expect(rows).toHaveCount(FIRST_PAGE_ROWS + RETRY_ROWS);
        await expect(notice).toHaveCount(0);
        await expect(screen.getByRole("button", entry.more)).toHaveCount(0);
        expect(fixture.requests()).toEqual(["", "older", "older"]);
      });
    }
  }
});
