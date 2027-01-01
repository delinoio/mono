// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import { renderAccount, setupBillingTest } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";

setupBillingTest();

/** 10,000,000 credits in micro-USD; one credit is 1,000 micro-USD. */
const ORIGINAL_MICROS = 10_000_000_000n;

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
});
