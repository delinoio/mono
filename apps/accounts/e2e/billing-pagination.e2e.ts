// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  ListBillingAccountsRequestSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";

const tokens = ["", "p1", "p2", "p3"];
const names = ["Acme", "Bravo", "Cedar", "Delta"];

async function serveBillingPages(
  browser: Browser,
  appOrigin: string,
  pageCount: number,
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, ["ListBillingAccounts"]);
  const requestedTokens: string[] = [];
  // Every ListBillingAccounts POST that the fixture rejects with a 400, so a
  // test fails when the app sends an out-of-range token or a wrong page size.
  const rejectedRequests: string[] = [];
  await browser.route(`${API_ORIGIN}/**/ListBillingAccounts`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }

    let page: number;
    let pageToken: string;
    try {
      const request = fromBinary(
        ListBillingAccountsRequestSchema,
        fixtureRequestBytes(route.request),
      );
      if (request.pageSize !== 200) {
        throw new Error(`Expected page size 200, received ${request.pageSize}`);
      }
      pageToken = request.pageToken;
      page = tokens.indexOf(pageToken);
      if (page < 0 || page >= pageCount) {
        throw new Error(`Unexpected page token ${JSON.stringify(pageToken)}`);
      }
    } catch (error) {
      rejectedRequests.push(String(error));
      await route.fulfill({
        status: 400,
        contentType: "application/json",
        headers,
        body: JSON.stringify({
          code: "invalid_argument",
          message: `Invalid ListBillingAccounts request: ${error}`,
        }),
      });
      return;
    }

    requestedTokens.push(pageToken);
    const response = create(ListBillingAccountsResponseSchema, {
      billingAccounts: [
        {
          billingAccountId: `0193a1b2-0000-7000-8000-${String(page * 200 + 1).padStart(12, "0")}`,
          name: names[page],
          callerRole: BillingAccountRole.OWNER,
        },
      ],
      nextPageToken: page + 1 < pageCount ? tokens[page + 1] : "",
    });
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: toBinary(ListBillingAccountsResponseSchema, response),
    });
  });
  return { requestedTokens, rejectedRequests };
}

describe("billing account pagination", () => {
  test("reads four immediate pages in order", async ({
    app,
    browser,
    screen,
  }) => {
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      4,
    );
    await app.open("/billing");

    const rows = screen
      .getByRole("list", "Billing accounts")
      .getByRole("listitem");
    await expect(rows).toHaveCount(4);
    for (const [index, name] of names.entries()) {
      await expect(
        rows.nth(index).getByRole("link", `${name} Owner`),
      ).toBeVisible();
    }
    await expect(screen.getByText("Loading more")).toBeHidden();
    expect(requestedTokens).toEqual(tokens);
    expect(rejectedRequests).toEqual([]);
    await app.screenshot("billing-all-pages");
  });

  for (const offline of [false, true]) {
    const state = offline ? "paused" : "active";
    test(`waits for the ${state} refresh before continuing`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`/billing-pagination.html${offline ? "?offline" : ""}`);
      await expect(screen.getByRole("link", "Acme Owner")).toBeVisible();

      const requests = () =>
        browser.evaluate(() => window.billingPaginationFixture.requests());
      const fetchStatus = () =>
        browser.evaluate(() => window.billingPaginationFixture.fetchStatus());
      if (offline) {
        await expect.poll(fetchStatus).toBe("paused");
        expect(await requests()).toEqual([]);
        await browser.evaluate(() => {
          window.dispatchEvent(new Event("online"));
          return null;
        });
      }

      try {
        await expect.poll(requests).toEqual([""]);
        await expect.poll(fetchStatus).toBe("fetching");
        await app.screenshot(`billing-${state}-refresh-held`);
      } finally {
        await browser.evaluate(() =>
          window.billingPaginationFixture.releaseRefresh(),
        );
      }
      await expect(screen.getByRole("link", "Bravo Owner")).toBeVisible();
      await expect(screen.getByText("Loading more")).toBeHidden();
      expect(await requests()).toEqual(["", offline ? "cached" : "refreshed"]);
      expect(
        await browser.evaluate(() =>
          window.billingPaginationFixture.reusedCachedData(),
        ),
      ).toBe(offline);
      await app.screenshot(`billing-${state}-refresh-complete`);
    });
  }

  test("keeps one refresh retry active until it settles", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-pagination.html?failed-refresh");

    const cachedRow = screen.getByRole("link", "Acme Owner");
    const notice = screen.getByText(
      "Too many requests. Wait a moment and try again.",
    );
    const retry = screen.getByRole("button", "Try again");
    const requests = () =>
      browser.evaluate(() => window.billingPaginationFixture.requests());
    const retryAborts = () =>
      browser.evaluate(() => window.billingPaginationFixture.retryAborts());
    const settle = (succeed: boolean) =>
      browser.evaluate(
        (ok) => window.billingPaginationFixture.settleRetry(ok),
        succeed,
      );

    await expect(retry).toBeEnabled();
    await expect(cachedRow).toBeVisible();
    expect(await requests()).toEqual([""]);

    for (const succeed of [false, true]) {
      const expectedRequests = succeed ? ["", "", ""] : ["", ""];
      await retry.click();
      await expect.poll(requests).toEqual(expectedRequests);
      const bounds = await retry.boundingBox();
      if (bounds === null) throw new Error("Retry button has no bounds");
      await screen.doubleTapAt({
        x: bounds.x + bounds.width / 2,
        y: bounds.y + bounds.height / 2,
      });

      await expect(cachedRow).toBeVisible();
      expect((await retryAborts())[expectedRequests.length - 2]).toBe(false);
      expect(await requests()).toEqual(expectedRequests);
      await expect(retry).toHaveAttribute("aria-busy", "true");
      if (!succeed) await app.screenshot("billing-refresh-retry-pending");
      await settle(succeed);

      if (!succeed) {
        await expect(retry).toBeEnabled();
        await expect(cachedRow).toBeVisible();
      }
    }

    await expect(notice).toBeHidden();
    await expect(screen.getByRole("link", "Refreshed Owner")).toBeVisible();
    expect(await requests()).toEqual(["", "", ""]);
  });
});
