// SPDX-License-Identifier: Apache-2.0
// The ledger shows the two instants of a repeated local time during a daylight
// saving change as distinct times in every language, in a zone west of UTC and
// in UTC. The usage summary month label names the UTC time zone it uses.
import { describe, expect, test } from "@rstest/core";
import { screen, waitFor, within } from "@testing-library/react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { LedgerEntryKind } from "@delino/accounts-protos/v1/credit_pb";
import { ACCOUNT_ID, createFakeApi } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";
import { setupBillingTest } from "./testing/billing-harness.ts";

setupBillingTest();

function usageEntry(ledgerEntryId: string, createTime: string) {
  return {
    ledgerEntryId,
    billingAccountId: ACCOUNT_ID,
    kind: LedgerEntryKind.USAGE,
    amountUsdMicros: -123n,
    balanceAfterUsdMicros: 12_345_678n,
    createTime: timestampFromDate(new Date(createTime)),
    paddleTransactionId: "",
    creditGrantId: "",
    service: "ownsand",
    organizationId: "org-1",
    meter: "ownsand.relay_egress",
    windowStart: timestampFromDate(new Date(createTime)),
    quantity: 1_048_576n,
  };
}

const CASES: [string, string, string, string, string][] = [
  [
    "en",
    "America/Los_Angeles",
    "Ledger entries",
    "Nov 1, 2026, 1:30 AM PDT",
    "Nov 1, 2026, 1:30 AM PST",
  ],
  [
    "ko",
    "America/Los_Angeles",
    "원장 내역",
    "2026. 11. 1. 오전 1:30 GMT-7",
    "2026. 11. 1. 오전 1:30 GMT-8",
  ],
  [
    "de",
    "America/Los_Angeles",
    "Buchungen",
    "01.11.2026, 01:30 GMT-7",
    "01.11.2026, 01:30 GMT-8",
  ],
  [
    "en",
    "UTC",
    "Ledger entries",
    "Nov 1, 2026, 8:30 AM UTC",
    "Nov 1, 2026, 9:30 AM UTC",
  ],
  [
    "ko",
    "UTC",
    "원장 내역",
    "2026. 11. 1. 오전 8:30 UTC",
    "2026. 11. 1. 오전 9:30 UTC",
  ],
  ["de", "UTC", "Buchungen", "01.11.2026, 08:30 UTC", "01.11.2026, 09:30 UTC"],
];

describe("ledger time zone", () => {
  test.each(CASES)(
    "%s in %s distinguishes repeated local times",
    async (lang, zone, ledgerList, earlier, later) => {
      const previousZone = process.env.TZ;
      try {
        process.env.TZ = zone;
        window.localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang, generation: 1 }),
        );
        const api = createFakeApi();
        api.accountPreferences.language = lang;
        const account = api.accounts.get(ACCOUNT_ID);
        if (account === undefined) throw new Error("seeded account missing");
        account.usage = [];
        account.ledger = [
          usageEntry(
            "0193a1b2-0000-7000-8000-0000000000l2",
            "2026-11-01T09:30:00Z",
          ),
          usageEntry(
            "0193a1b2-0000-7000-8000-0000000000l1",
            "2026-11-01T08:30:00Z",
          ),
        ];

        await renderAppWithI18n(`/billing/${ACCOUNT_ID}/usage`, { api });
        const ledger = await screen.findByRole("list", { name: ledgerList });
        await settle(60);

        expect(screen.queryByRole("table")).toBeNull();
        await waitFor(() =>
          expect(document.querySelector(".month-label")?.textContent).toMatch(
            /\(UTC\)$/,
          ),
        );
        const rows = within(ledger)
          .getAllByRole("listitem")
          .map((row) => row.textContent ?? "");
        expect(rows).toHaveLength(2);
        expect(rows.some((text) => text.includes(earlier))).toBe(true);
        expect(rows.some((text) => text.includes(later))).toBe(true);
        expect(rows[0]).not.toBe(rows[1]);
      } finally {
        if (previousZone === undefined) delete process.env.TZ;
        else process.env.TZ = previousZone;
      }
    },
  );
});
