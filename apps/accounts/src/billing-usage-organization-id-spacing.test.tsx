// SPDX-License-Identifier: Apache-2.0
// Usage summary rows and ledger entries show organization IDs with their exact
// spaces, so IDs that differ only by repeated spaces remain distinguishable.
import { readFileSync } from "node:fs";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import { LedgerEntryKind } from "@delino/accounts-protos/v1/credit_pb";
import {
  Meter,
  ServiceId,
  type UsageSummaryRow,
} from "@delino/accounts-protos/v1/usage_pb";
import { openTab, renderAccount } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

/** One space, two spaces and a hyphenated control without repeated spaces. */
const IDS = ["team west", "team  west", "team-west"] as const;

function declarations(selector: string) {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  return css.slice(start, css.indexOf("}", start));
}

function spacingApi() {
  const api = createFakeApi({ usageMonth: { year: 2026, month: 12 } });
  const account = api.accounts.get(ACCOUNT_ID)!;
  // No linked organization resolves a name, so the table shows raw IDs.
  account.linked = [];
  account.usage = IDS.map((organizationId): UsageSummaryRow => ({
    $typeName: "delino.accounts.v1.UsageSummaryRow",
    service: ServiceId.SANDRUN,
    organizationId,
    meter: Meter.SANDRUN_CI_JOB,
    quantity: 1n,
    amountUsdMicros: 1_000_000n,
  }));
  account.ledger = IDS.map((organizationId, index) => ({
    ledgerEntryId: `0193a1b2-0000-7000-8000-00000000010${index}`,
    billingAccountId: ACCOUNT_ID,
    kind: LedgerEntryKind.USAGE,
    amountUsdMicros: -1_000_000n,
    balanceAfterUsdMicros: 12_345_678n,
    createTime: timestampFromMs(Date.UTC(2026, 11, 3, 0, 0, index)),
    paddleTransactionId: "",
    creditGrantId: "",
    service: "sandrun",
    organizationId,
    meter: "sandrun.ci_job",
    windowStart: timestampFromMs(Date.UTC(2026, 11, 3, 0, 0, index)),
    quantity: 1n,
  }));
  return api;
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.useFakeTimers({
    now: new Date("2026-12-15T12:00:00Z"),
    toFake: ["Date"],
  });
});

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

describe("usage organization ID spacing", () => {
  test("keeps the exact spaces of organization IDs in the usage table and ledger", async () => {
    const api = spacingApi();
    await renderAccount(OWNER, { api });
    await openTab("Usage");

    const table = await screen.findByRole("table");
    const tableIds = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => {
        const id = row.querySelector<HTMLElement>("code.org-id");
        expect(id).not.toBeNull();
        return id!.textContent;
      });
    expect(tableIds).toHaveLength(IDS.length);
    expect(new Set(tableIds)).toEqual(new Set(IDS));
    expect(declarations(".org-id")).toContain("white-space: pre-wrap;");
    expect(declarations(".org-id")).toContain("overflow-wrap: anywhere;");

    const ledger = screen.getByRole("list", { name: "Ledger entries" });
    const ledgerIds = within(ledger)
      .getAllByRole("listitem")
      .map((row) => {
        const details = row.querySelector<HTMLElement>(".ledger-details");
        expect(details).not.toBeNull();
        return details!.textContent!.split(" · ")[2];
      });
    expect(ledgerIds).toHaveLength(IDS.length);
    expect(new Set(ledgerIds)).toEqual(new Set(IDS));
    expect(declarations(".ledger-details")).toContain("white-space: pre-wrap;");
    expect(declarations(".ledger-details")).toContain(
      "overflow-wrap: anywhere;",
    );
  });
});
