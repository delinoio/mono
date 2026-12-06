// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  ListBillingAccountsRequestSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

/**
 * The billing accounts list reads every page. A server that returns a
 * continuation token that the chain already used stops the chain with a
 * retryable notice. The retry reads the list again from the first page: the
 * rows of the failed chain stay on screen until the whole replacement chain
 * has loaded, and then the replacement appears together.
 */

const NOTICE = "Some items did not load. Something went wrong. Try again.";
const ROWS = 'ul[aria-label="Billing accounts"] > li';

function account(n: number, name: string) {
  return {
    billingAccountId: `0193a1b2-0000-7000-8000-00000000000${n}`,
    name,
    callerRole: BillingAccountRole.OWNER,
  };
}

/** The pages of the failed chain: the page of `again` returns `again`. */
const FAILED_CHAIN: Record<string, { names: [number, string]; next: string }> =
  {
    "": { names: [1, "Old first"], next: "again" },
    again: { names: [2, "Old second"], next: "again" },
  };
/** The replacement chain: three pages, the third of which the test holds. */
const REPLACEMENT_CHAIN: Record<
  string,
  { names: [number, string]; next: string }
> = {
  "": { names: [3, "New first"], next: "second" },
  second: { names: [4, "New second"], next: "third" },
  third: { names: [5, "New third"], next: "" },
};

describe("the recovery of a repeated billing list token", () => {
  test("keeps the failed chain's rows until the replacement chain has loaded", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);
    await captureFixtureRequestBytes(browser, app.baseUrl, [
      "ListBillingAccounts",
    ]);
    const requestedTokens: string[] = [];
    let chain = FAILED_CHAIN;
    let holdThird: Promise<void> | undefined;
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
      let body: Uint8Array = new Uint8Array();
      if (name === "ListBillingAccounts") {
        const { pageToken } = fromBinary(
          ListBillingAccountsRequestSchema,
          fixtureRequestBytes(route.request),
        );
        requestedTokens.push(pageToken);
        if (pageToken === "third") await holdThird;
        const page = chain[pageToken]!;
        body = toBinary(
          ListBillingAccountsResponseSchema,
          create(ListBillingAccountsResponseSchema, {
            billingAccounts: [account(...page.names)],
            nextPageToken: page.next,
          }),
        );
      }
      await route.fulfill({ contentType: "application/proto", headers, body });
    });

    await app.open("/billing");
    await expect(screen.getByText(NOTICE)).toBeVisible();
    const rows = browser.locator(ROWS);
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toContainText("Old first");
    await expect(rows.nth(1)).toContainText("Old second");
    await app.screenshot("failed-chain-notice");
    expect(requestedTokens).toEqual(["", "again"]);

    // The retry reads the replacement chain; its third page is held.
    let release!: () => void;
    holdThird = new Promise<void>((resolve) => {
      release = resolve;
    });
    chain = REPLACEMENT_CHAIN;
    await screen.getByRole("button", "Try again").click();
    await expect
      .poll(() => requestedTokens)
      .toEqual(["", "again", "", "second", "third"]);
    // Two pages of the replacement have loaded, but the failed chain's rows
    // stay until the third page arrives.
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toContainText("Old first");
    await expect(rows.nth(1)).toContainText("Old second");
    await app.screenshot("replacement-held-old-rows-stay");

    release();
    await expect(rows).toHaveCount(3);
    await expect(rows.nth(0)).toContainText("New first");
    await expect(rows.nth(1)).toContainText("New second");
    await expect(rows.nth(2)).toContainText("New third");
    await expect(screen.getByText(NOTICE)).toBeHidden();
    await app.screenshot("replacement-chain-shown-together");
  });
});
