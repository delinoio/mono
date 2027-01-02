// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, rs, test } from "@rstest/core";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  LedgerEntryKind,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import { ACCOUNT_PATH, setupBillingTest } from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  createFakeApi,
  type FakeApi,
  OWNER,
} from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

/**
 * A visible grant refreshes the balance and grants at its expiry while the
 * Overview stays mounted. Every test runs on a fake clock, because a grant
 * expiry cannot be waited for in real time.
 */

const NOW = Date.parse("2026-12-15T00:00:00Z");
const EXPIRING_REMAINDER_MICROS = 7_500_000n;
const LATER_REMAINDER_MICROS = 25_000_000n;
const EXPIRING_AT_MS = NOW + 2_000;
const LATER_AT_MS = NOW + 8 * 24 * 60 * 60 * 1000;
const EXPIRING_GRANT_ID = "0193a1b2-0000-7000-8000-0000000000e1";
const LATER_GRANT_ID = "0193a1b2-0000-7000-8000-0000000000e2";
/** Enough fake time for the loading skeleton delay and the first reads. */
const SETTLE_MS = 100;

setupBillingTest();

function useCreditClock() {
  rs.useFakeTimers({
    now: NOW,
    toFake: [
      "setTimeout",
      "clearTimeout",
      "setInterval",
      "clearInterval",
      "Date",
    ],
  });
}

/** Runs the fake clock forward inside `act`, flushing pending requests. */
async function advance(ms: number) {
  await act(async () => {
    await rs.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) => rs.getRealTimers().setTimeout(resolve, 20));
  });
}

function creditApi() {
  const api = createFakeApi();
  api.userId = OWNER;
  const account = api.accounts.get(ACCOUNT_ID)!;
  const [, manual] = account.grants;
  account.subscription = {
    status: SubscriptionStatus.ACTIVE,
    cancelAtPeriodEnd: false,
    periodEnd: new Date(NOW + 30 * 24 * 60 * 60 * 1000),
  };
  account.balance = EXPIRING_REMAINDER_MICROS + LATER_REMAINDER_MICROS;
  account.grants = [
    {
      ...manual!,
      creditGrantId: EXPIRING_GRANT_ID,
      source: LedgerEntryKind.SUBSCRIPTION_CREDIT,
      originalUsdMicros: 10_000_000n,
      remainingUsdMicros: EXPIRING_REMAINDER_MICROS,
      paddleTransactionId: "txn_grant_expiring",
      createTime: timestampFromMs(NOW - 365 * 24 * 60 * 60 * 1000),
      expireTime: timestampFromMs(EXPIRING_AT_MS),
    },
    {
      ...manual!,
      creditGrantId: LATER_GRANT_ID,
      source: LedgerEntryKind.MANUAL_TOP_UP,
      originalUsdMicros: LATER_REMAINDER_MICROS,
      remainingUsdMicros: LATER_REMAINDER_MICROS,
      paddleTransactionId: "txn_grant_later",
      createTime: timestampFromMs(NOW),
      expireTime: timestampFromMs(LATER_AT_MS),
    },
  ];
  return api;
}

/** The server expires the first grant, so a later read returns the later one. */
function expireFirstGrant(api: FakeApi) {
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.balance = LATER_REMAINDER_MICROS;
  account.grants = account.grants.filter(
    (grant) => grant.creditGrantId !== EXPIRING_GRANT_ID,
  );
}

async function renderOverview(api: FakeApi) {
  renderApp(ACCOUNT_PATH, { api });
  await advance(SETTLE_MS);
  await advance(SETTLE_MS);
}

const balanceNow = () =>
  screen.getByRole("region", { name: "Balance" }).querySelector(".balance")
    ?.textContent;

const grantRows = () =>
  [...screen.getByRole("list", { name: "Credit grants" }).children].map(
    (item) => item.textContent ?? "",
  );

const balanceReads = (api: FakeApi) =>
  api.calls.filter((call) => call.method === "GetBalance").length;

describe("credit grant expiry", () => {
  test("refreshes the balance and grants when a visible grant reaches its expiry", async () => {
    useCreditClock();
    const api = creditApi();
    await renderOverview(api);
    expect(balanceReads(api)).toBe(1);
    expect(balanceNow()).toBe("32,500 credits");
    expect(grantRows()).toHaveLength(2);
    expect(grantRows()[0]).toContain("7,500 credits of 10,000 credits");

    // The server expires the first grant when its deadline passes. The
    // visible page still holds the previous read until the deadline refresh.
    expireFirstGrant(api);
    const untilExpiry = EXPIRING_AT_MS - Date.now();
    expect(untilExpiry).toBeGreaterThan(0);
    await advance(untilExpiry - 1);
    expect(balanceReads(api)).toBe(1);
    expect(balanceNow()).toBe("32,500 credits");
    expect(grantRows()).toHaveLength(2);

    await advance(1);
    await advance(SETTLE_MS);
    expect(balanceReads(api)).toBe(2);
    expect(balanceNow()).toBe("25,000 credits");
    expect(grantRows()).toHaveLength(1);
    expect(grantRows()[0]).toContain("25,000 credits of 25,000 credits");

    // The expiry refresh is one-shot: the later grant stays until its own
    // deadline.
    await advance(60_000);
    expect(balanceReads(api)).toBe(2);
  });

  test("keeps a later grant expiry armed after overdue recovery ends", async () => {
    useCreditClock();
    const api = creditApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    const secondAtMs = NOW + 120_000;
    account.grants = [
      account.grants[0]!,
      {
        ...account.grants[1]!,
        expireTime: timestampFromMs(secondAtMs),
      },
    ];
    await renderOverview(api);
    expect(balanceReads(api)).toBe(1);

    // The first grant stays overdue through the expiry refresh and all five
    // recovery reads, so the bounded recovery budget is spent before the
    // second deadline.
    await advance(60_000);
    expect(balanceReads(api)).toBe(7);
    expect(balanceNow()).toBe("32,500 credits");
    expect(grantRows()).toHaveLength(2);

    // The later grant still reaches its own expiry and refreshes the page.
    account.balance = 0n;
    account.grants = [];
    const untilSecond = secondAtMs - Date.now();
    expect(untilSecond).toBeGreaterThan(0);
    await advance(untilSecond);
    await advance(SETTLE_MS);
    expect(balanceReads(api)).toBe(8);
    expect(balanceNow()).toBe("0 credits");
    expect(screen.queryByRole("list", { name: "Credit grants" })).toBeNull();
  });

  test.each(["document", "window"] as const)(
    "refreshes an expired balance after a skipped clock jump on the %s visibility event",
    async (target) => {
      useCreditClock();
      const api = creditApi();
      await renderOverview(api);
      expect(balanceReads(api)).toBe(1);
      expect(balanceNow()).toBe("32,500 credits");
      expect(grantRows()).toHaveLength(2);

      // The browser clock passes the deadline without the expiry timer
      // running, as after a wall-clock jump or a throttled background timer.
      rs.setSystemTime(NOW + 24 * 60 * 60 * 1000);
      expireFirstGrant(api);

      // The cached page is stale until something wakes the expiry check.
      expect(balanceReads(api)).toBe(1);
      expect(balanceNow()).toBe("32,500 credits");
      expect(grantRows()).toHaveLength(2);

      await act(async () => {
        (target === "document" ? document : window).dispatchEvent(
          new Event("visibilitychange"),
        );
      });
      await advance(SETTLE_MS);
      expect(balanceReads(api)).toBe(2);
      expect(balanceNow()).toBe("25,000 credits");
      expect(grantRows()).toHaveLength(1);
      expect(grantRows()[0]).toContain("25,000 credits of 25,000 credits");
    },
  );

  test("keeps the stale balance and grants with a retry until an updated read succeeds", async () => {
    useCreditClock();
    const api = creditApi();
    await renderOverview(api);
    expireFirstGrant(api);
    api.failNext.set(
      "GetBalance",
      new ConnectError("unavailable", Code.ResourceExhausted),
    );

    const untilExpiry = EXPIRING_AT_MS - Date.now();
    await advance(untilExpiry);
    await advance(SETTLE_MS);
    expect(balanceReads(api)).toBe(2);
    // Both sections mark the loaded data stale without dropping it.
    expect(
      screen.getAllByText("Too many requests. Wait a moment and try again."),
    ).toHaveLength(2);
    expect(balanceNow()).toBe("32,500 credits");
    expect(grantRows()).toHaveLength(2);
    const balanceSection = screen.getByRole("region", { name: "Balance" });
    expect(
      within(balanceSection).getByRole("button", { name: "Try again" }),
    ).toBeTruthy();

    await act(async () => {
      fireEvent.click(
        within(balanceSection).getByRole("button", { name: "Try again" }),
      );
    });
    await advance(SETTLE_MS);
    expect(balanceReads(api)).toBe(3);
    expect(
      screen.queryByText("Too many requests. Wait a moment and try again."),
    ).toBeNull();
    expect(balanceNow()).toBe("25,000 credits");
    expect(grantRows()).toHaveLength(1);
  });
});
