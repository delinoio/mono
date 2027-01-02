// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  LedgerEntryKind,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  openTab,
  renderAccount,
  setupBillingTest,
} from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";

setupBillingTest();

/** 10,000,000 credits in micro-USD; one credit is 1,000 micro-USD. */
const ORIGINAL_MICROS = 10_000_000_000n;

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

function forcedColorsDeclarations(selector: string): string {
  const marker = "@media (forced-colors: active)";
  expect(css).toContain(marker);
  let declarations = "";
  for (
    let start = css.indexOf(marker);
    start !== -1;
    start = css.indexOf(marker, start + marker.length)
  ) {
    const open = css.indexOf("{", start);
    if (open === -1) break;
    let depth = 0;
    let end = css.length;
    for (let index = open; index < css.length; index += 1) {
      if (css[index] === "{") depth += 1;
      else if (css[index] === "}") {
        depth -= 1;
        if (depth === 0) {
          end = index;
          break;
        }
      }
    }
    const block = css.slice(open + 1, end);
    for (const match of block.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const selectors = match[1]!.split(",").map((value) => value.trim());
      if (selectors.includes(selector)) declarations += match[2]!;
    }
  }
  return declarations;
}

describe("credit grant progress", () => {
  test("draws a fractional remaining share and keeps the amounts exact", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const [, manual] = account.grants;
    account.balance = 99_000_000n + 9_999_999_999n;
    account.grants = [
      {
        ...manual!,
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g9",
        originalUsdMicros: ORIGINAL_MICROS,
        remainingUsdMicros: 99_000_000n,
      },
      {
        ...manual!,
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000ga",
        originalUsdMicros: ORIGINAL_MICROS,
        remainingUsdMicros: 9_999_999_999n,
      },
    ];

    await renderAccount(OWNER, { api });
    const list = screen.getByRole("list", { name: "Credit grants" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]!.textContent).toContain(
      "99,000 credits of 10,000,000 credits",
    );
    expect(rows[1]!.textContent).toContain(
      "9,999,999.999 credits of 10,000,000 credits",
    );

    // The first grant keeps 0.99% of its credit and the second 99.99999999%.
    // A whole percent would draw the first bar with no width and truncate the
    // second to 99%.
    const small = Number.parseFloat(
      rows[0]!.querySelector<HTMLElement>(".grant-bar-fill")!.style.width,
    );
    const nearlyFull = Number.parseFloat(
      rows[1]!.querySelector<HTMLElement>(".grant-bar-fill")!.style.width,
    );
    expect(small).toBeCloseTo(0.99, 3);
    expect(nearlyFull).toBeCloseTo(99.99999999, 3);
  });

  test("draws the remaining half of a 50,000 credit grant in the Overview", async () => {
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const [, manual] = account.grants;
    account.subscription.status = SubscriptionStatus.ACTIVE;
    account.linked = [];
    account.balance = 25_000_000n;
    account.grants = [
      {
        ...manual!,
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000gc",
        source: LedgerEntryKind.SUBSCRIPTION_CREDIT,
        originalUsdMicros: 50_000_000n,
        remainingUsdMicros: 25_000_000n,
      },
    ];

    await renderAccount(OWNER, { api });
    const list = screen.getByRole("list", { name: "Credit grants" });
    const row = within(list).getByRole("listitem");
    expect(row.textContent).toContain("25,000 credits of 50,000 credits");
    expect(row.querySelector(".grant-bar-track")).not.toBeNull();
    const fill = row.querySelector<HTMLElement>(".grant-bar-fill");
    expect(fill).not.toBeNull();
    expect(fill!.style.width).toBe("50%");
  });

  test("keeps the grant bar track and remaining fill distinguishable in forced colors", () => {
    const track = forcedColorsDeclarations(".grant-bar-track");
    expect(track).toContain("box-sizing: border-box;");
    expect(track).toContain("border: 1px solid CanvasText;");

    const fill = forcedColorsDeclarations(".grant-bar-fill");
    expect(fill).toContain("background: Highlight;");
  });

  test("distinguishes same-day manual grants by their times and transaction references", async () => {
    const previousZone = process.env.TZ;
    try {
      process.env.TZ = "UTC";
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      const [, manual] = account.grants;
      const firstCreate = new Date("2026-11-01T12:00:00Z");
      const secondCreate = new Date(firstCreate.getTime() + 60_000);
      const firstExpire = new Date("2027-11-01T12:00:00Z");
      const secondExpire = new Date(firstExpire.getTime() + 60_000);
      account.grants = [
        {
          ...manual!,
          creditGrantId: "0193a1b2-0000-7000-8000-0000000000gd",
          source: LedgerEntryKind.MANUAL_TOP_UP,
          originalUsdMicros: 25_000_000n,
          remainingUsdMicros: 25_000_000n,
          paddleTransactionId: "txn_same_day_1",
          createTime: timestampFromDate(firstCreate),
          expireTime: timestampFromDate(firstExpire),
        },
        {
          ...manual!,
          creditGrantId: "0193a1b2-0000-7000-8000-0000000000ge",
          source: LedgerEntryKind.MANUAL_TOP_UP,
          originalUsdMicros: 25_000_000n,
          remainingUsdMicros: 25_000_000n,
          paddleTransactionId: "txn_same_day_2",
          createTime: timestampFromDate(secondCreate),
          expireTime: timestampFromDate(secondExpire),
        },
      ];
      account.invoices = [
        {
          paddleTransactionId: "txn_same_day_1",
          kind: LedgerEntryKind.MANUAL_TOP_UP,
          amountUsdMicros: 25_000_000n,
          createTime: timestampFromDate(firstCreate),
        },
        {
          paddleTransactionId: "txn_same_day_2",
          kind: LedgerEntryKind.MANUAL_TOP_UP,
          amountUsdMicros: 25_000_000n,
          createTime: timestampFromDate(secondCreate),
        },
      ];

      await renderAccount(OWNER, { api });
      const grantList = screen.getByRole("list", { name: "Credit grants" });
      const grantRows = within(grantList).getAllByRole("listitem");
      expect(grantRows).toHaveLength(2);
      expect(grantRows[0]!.textContent).toContain(
        "Credit added Nov 1, 2026, 12:00 PM UTC · Expires Nov 1, 2027, 12:00 PM UTC · txn_same_day_1",
      );
      expect(grantRows[1]!.textContent).toContain(
        "Credit added Nov 1, 2026, 12:01 PM UTC · Expires Nov 1, 2027, 12:01 PM UTC · txn_same_day_2",
      );
      expect(grantRows[0]!.textContent).not.toBe(grantRows[1]!.textContent);

      await openTab("Invoices");
      const invoiceList = await screen.findByRole("list", {
        name: "Invoices",
      });
      const invoiceRows = within(invoiceList).getAllByRole("listitem");
      expect(invoiceRows).toHaveLength(2);
      expect(new Set(invoiceRows.map((row) => row.textContent)).size).toBe(2);
      for (const transactionId of ["txn_same_day_1", "txn_same_day_2"]) {
        expect(
          grantRows.filter((row) => row.textContent?.includes(transactionId)),
        ).toHaveLength(1);
        expect(
          invoiceRows.filter((row) => row.textContent?.includes(transactionId)),
        ).toHaveLength(1);
      }
      expect(
        api.calls.filter((call) => call.method === "GetInvoiceUrl"),
      ).toHaveLength(0);
    } finally {
      if (previousZone === undefined) delete process.env.TZ;
      else process.env.TZ = previousZone;
    }
  });
});
