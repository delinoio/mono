// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { describe, expect, test } from "@rstest/core";
import { screen, within } from "@testing-library/react";
import {
  LedgerEntryKind,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import { renderAccount, setupBillingTest } from "./testing/billing-harness.ts";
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
});
