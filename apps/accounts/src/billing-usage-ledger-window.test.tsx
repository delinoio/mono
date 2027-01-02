// SPDX-License-Identifier: Apache-2.0
// Late usage ledger entries keep their posting time and show the UTC start of
// the billed usage window, so entries from different months stay identifiable
// while the monthly summary changes.
import { expect, rs, test } from "@rstest/core";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import { LedgerEntryKind } from "@delino/accounts-protos/v1/credit_pb";
import { Meter, ServiceId } from "@delino/accounts-protos/v1/usage_pb";
import { formatTime } from "./format.ts";
import { click, setupBillingTest } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

setupBillingTest();

const POSTING_TIME = new Date("2026-12-02T12:00:00Z");
const NOVEMBER_WINDOW = new Date("2026-11-30T23:55:00Z");
const DECEMBER_WINDOW = new Date("2026-12-01T00:00:00Z");

function usageEntry(
  ledgerEntryId: string,
  windowStart: Date,
  balanceAfterUsdMicros: bigint,
) {
  return {
    ledgerEntryId,
    billingAccountId: ACCOUNT_ID,
    kind: LedgerEntryKind.USAGE,
    amountUsdMicros: -1n,
    balanceAfterUsdMicros,
    createTime: timestampFromDate(POSTING_TIME),
    paddleTransactionId: "",
    creditGrantId: "",
    service: "ownsand",
    organizationId: "org-1",
    meter: "ownsand.relay_egress",
    windowStart: timestampFromDate(windowStart),
    quantity: 20n,
  };
}

test("identifies the billed UTC usage window across month views", async () => {
  const previousZone = process.env.TZ;
  process.env.TZ = "America/Los_Angeles";
  // The fake API returns its seeded usage for the current UTC month, so move
  // its clock to each month the test checks.
  rs.useFakeTimers({
    now: new Date("2026-12-15T12:00:00Z"),
    toFake: ["Date"],
  });
  try {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID);
    if (account === undefined) throw new Error("seeded account missing");
    account.linked = [];
    account.usage = [
      {
        service: ServiceId.OWNSAND,
        organizationId: "org-1",
        meter: Meter.OWNSAND_RELAY_EGRESS,
        quantity: 20n,
        amountUsdMicros: 1n,
      },
    ];
    account.ledger = [
      usageEntry(
        "0193a1b2-0000-7000-8000-0000000000l2",
        DECEMBER_WINDOW,
        12_345_676n,
      ),
      usageEntry(
        "0193a1b2-0000-7000-8000-0000000000l1",
        NOVEMBER_WINDOW,
        12_345_677n,
      ),
    ];

    await renderAppWithI18n(`/billing/${ACCOUNT_ID}/usage`, { api });
    const ledger = await screen.findByRole("list", { name: "Ledger entries" });
    await settle(60);

    const expectSummary = async (month: string) => {
      await waitFor(() =>
        expect(document.querySelector(".month-label")?.textContent).toBe(month),
      );
      await waitFor(() => {
        const table = screen.getByRole("table");
        expect(table.textContent).toContain("20 bytes");
        expect(table.textContent).toContain("0.001 credits");
      });
    };
    const expectLedgerWindows = async () => {
      await waitFor(() =>
        expect(within(ledger).getAllByRole("listitem")).toHaveLength(2),
      );
      const rows = within(ledger)
        .getAllByRole("listitem")
        .map((row) => row.textContent ?? "");
      const postingTime = formatTime(timestampFromDate(POSTING_TIME), "en");
      for (const row of rows) {
        expect(row).toContain(postingTime);
      }
      expect(
        rows.some((row) =>
          row.includes("Usage window Nov 30, 2026, 11:55 PM UTC"),
        ),
      ).toBe(true);
      expect(
        rows.some((row) =>
          row.includes("Usage window Dec 1, 2026, 12:00 AM UTC"),
        ),
      ).toBe(true);
      expect(new Set(rows).size).toBe(2);
    };

    await expectSummary("December 2026 (UTC)");
    await expectLedgerWindows();

    rs.setSystemTime(new Date("2026-11-15T12:00:00Z"));
    await click(screen.getByRole("button", { name: "Previous month" }));
    await expectSummary("November 2026 (UTC)");
    await expectLedgerWindows();
  } finally {
    if (previousZone === undefined) delete process.env.TZ;
    else process.env.TZ = previousZone;
  }
});
