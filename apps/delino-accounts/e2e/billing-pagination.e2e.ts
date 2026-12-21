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
  {
    failPage,
    firstPageSize = 1,
    retryResponses = [],
    nextTokens,
  }: {
    failPage?: number;
    firstPageSize?: number;
    retryResponses?: Promise<"fail" | "succeed">[];
    /**
     * Replaces the continuation token of a page, by page index, while the
     * object holds an entry for it. A test deletes the entries to serve a
     * valid chain.
     */
    nextTokens?: Record<number, string>;
  } = {},
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, ["ListBillingAccounts"]);
  const requestedTokens: string[] = [];
  // Every ListBillingAccounts POST that the fixture rejects with a 400, so a
  // test fails when the app sends an out-of-range token or a wrong page size.
  const rejectedRequests: string[] = [];
  const retryPage = failPage;
  let firstPageRequests = 0;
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
    if (page === 0) firstPageRequests += 1;
    const initialFailure = page === failPage;
    if (initialFailure) failPage = undefined;
    if (
      initialFailure ||
      (page === retryPage && (await retryResponses.shift()) === "fail")
    ) {
      await route.fulfill({
        status: 429,
        contentType: "application/json",
        headers,
        body: '{"code":"resource_exhausted"}',
      });
      return;
    }
    const response = create(ListBillingAccountsResponseSchema, {
      billingAccounts: Array.from(
        { length: page === 0 ? firstPageSize : 1 },
        (_, index) => {
          const id = String(page * 200 + index + 1).padStart(12, "0");
          const name = index === 0 ? names[page] : `Account ${index + 1}`;
          return {
            billingAccountId: `0193a1b2-0000-7000-8000-${id}`,
            name:
              firstPageRequests === 1
                ? name
                : `${name} refresh ${firstPageRequests - 1}`,
            callerRole: BillingAccountRole.OWNER,
          };
        },
      ),
      nextPageToken:
        nextTokens?.[page] ?? (page + 1 < pageCount ? tokens[page + 1] : ""),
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
  test("rejects invalid binary list requests without serving a page", async ({
    app,
    browser,
  }) => {
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      2,
    );
    await app.open("/not-found");

    const url = `${API_ORIGIN}/delino.accounts.v1.BillingAccountService/ListBillingAccounts`;
    const preflightStatus = await browser.evaluate(
      async (url) => (await fetch(url, { method: "OPTIONS" })).status,
      url,
    );
    expect(preflightStatus).toBe(204);

    const list = (bytes: number[] | null) =>
      browser.evaluate(
        async ({ url, bytes }) => {
          const response = await fetch(url, {
            method: "POST",
            headers: { "content-type": "application/proto" },
            body: bytes === null ? null : Uint8Array.from(bytes),
          });
          return response.status;
        },
        { url, bytes },
      );

    const continuation = [0x12, 0x02, 0x70, 0x31]; // p1
    expect(await list([0x08, 0x96, 0x01, ...continuation])).toBe(400); // Size 150
    expect(await list([0x08, 0xc8])).toBe(400); // Truncated page size
    expect(await list(null)).toBe(400);
    expect(await list([0x08, 0xc8, 0x01, 0x12, 0x01, 0x78])).toBe(400); // x
    expect(await list([0x08, 0xc8, 0x01, 0x12, 0x02, 0x70, 0x32])).toBe(400); // p2
    expect(requestedTokens).toEqual([]);
    expect(rejectedRequests).toHaveLength(5);

    expect(await list([0x08, 0xc8, 0x01, ...continuation])).toBe(200);
    expect(requestedTokens).toEqual(["p1"]);
    expect(rejectedRequests).toHaveLength(5);
  });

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

  test("stops when the first page has no continuation token", async ({
    app,
    browser,
    screen,
  }) => {
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      1,
    );
    await app.open("/billing");

    await expect(screen.getByRole("link", "Acme Owner")).toBeVisible();
    await expect(screen.getByText("Loading more")).toBeHidden();
    expect(requestedTokens).toEqual([""]);
    expect(rejectedRequests).toEqual([]);
    await app.screenshot("billing-first-page-terminal");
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

  test("keeps loaded rows and retries the failed token", async ({
    app,
    browser,
    screen,
  }) => {
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      4,
      {
        failPage: 2,
      },
    );
    await app.open("/billing");

    const rows = screen
      .getByRole("list", "Billing accounts")
      .getByRole("listitem");
    const errorMessage = screen.getByText(/Some items did not load/);
    const loading = screen.getByText("Loading more");
    await expect(errorMessage).toBeVisible();
    await expect(rows).toHaveCount(2);
    await expect(loading).toBeHidden();
    expect(requestedTokens).toEqual(["", "p1", "p2"]);
    await app.screenshot("billing-continuation-paused");

    await screen.getByRole("button", "Try again").click();
    await expect(rows).toHaveCount(4);
    await expect(errorMessage).toBeHidden();
    await expect(loading).toBeHidden();
    expect(requestedTokens).toEqual(["", "p1", "p2", "p2", "p3"]);
    expect(rejectedRequests).toEqual([]);
    await app.screenshot("billing-continuation-recovered");
  });

  const cycles: {
    name: string;
    next: Record<number, string>;
    pages: number;
  }[] = [
    { name: "the same token twice", next: { 0: "p1", 1: "p1" }, pages: 2 },
    {
      name: "a cycle of tokens",
      next: { 0: "p1", 1: "p2", 2: "p1" },
      pages: 3,
    },
  ];
  for (const cycle of cycles) {
    test(`stops at a repeated token (${cycle.name}) and retries from page one`, async ({
      app,
      browser,
      screen,
    }) => {
      const nextTokens: Record<number, string> = { ...cycle.next };
      const { requestedTokens, rejectedRequests } = await serveBillingPages(
        browser,
        app.baseUrl,
        cycle.pages,
        { nextTokens },
      );
      await app.open("/billing");

      const rows = screen
        .getByRole("list", "Billing accounts")
        .getByRole("listitem");
      const errorMessage = screen.getByText(/Some items did not load/);
      const loading = screen.getByText("Loading more");
      await expect(errorMessage).toBeVisible();
      await expect(rows).toHaveCount(cycle.pages);
      await expect(loading).toBeHidden();
      expect(requestedTokens).toEqual(tokens.slice(0, cycle.pages));
      await app.screenshot("billing-repeated-token-paused");

      // The API returns a valid chain from now on.
      for (const page of Object.keys(nextTokens)) delete nextTokens[+page];
      await screen.getByRole("button", "Try again").click();
      await expect(errorMessage).toBeHidden();
      await expect(rows).toHaveCount(cycle.pages);
      await expect(loading).toBeHidden();
      expect(requestedTokens).toEqual([
        ...tokens.slice(0, cycle.pages),
        ...tokens.slice(0, cycle.pages),
      ]);
      expect(rejectedRequests).toEqual([]);
      await app.screenshot("billing-repeated-token-recovered");
    });
  }

  test("keeps a continuation retry pending and recovers after it fails", async ({
    app,
    browser,
    screen,
  }) => {
    let failRetry!: () => void;
    let completeRetry!: () => void;
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      2,
      {
        failPage: 1,
        firstPageSize: 200,
        retryResponses: [
          new Promise((resolve) => {
            failRetry = () => resolve("fail");
          }),
          new Promise((resolve) => {
            completeRetry = () => resolve("succeed");
          }),
        ],
      },
    );
    await app.open("/billing");

    const rows = screen
      .getByRole("list", "Billing accounts")
      .getByRole("listitem");
    const notice = screen.getByText(/Some items did not load/);
    const retry = screen.getByRole("button", "Try again");
    const activateRetryAgain = async () => {
      const bounds = await retry.boundingBox();
      if (bounds === null) throw new Error("Retry button has no bounds");
      await screen.doubleTapAt({
        x: bounds.x + bounds.width / 2,
        y: bounds.y + bounds.height / 2,
      });
    };
    await expect(notice).toBeVisible();
    await expect(rows).toHaveCount(200);
    expect(requestedTokens).toEqual(["", "p1"]);

    await browser.evaluate(() => {
      document.querySelector('[role="alert"]')?.scrollIntoView();
      return null;
    });
    await app.screenshot("billing-before-continuation-retry");
    try {
      await retry.click();
      await expect(retry).toHaveAttribute("aria-busy", "true");
      await activateRetryAgain();
      await expect(rows).toHaveCount(200);
      await app.screenshot("billing-continuation-retry-pending");
      expect(requestedTokens).toEqual(["", "p1", "p1"]);

      failRetry();
      await expect(retry).toBeEnabled();
      await expect(rows).toHaveCount(200);
      await app.screenshot("billing-continuation-retry-failed");

      await retry.click();
      await expect(retry).toHaveAttribute("aria-busy", "true");
      await activateRetryAgain();
      await expect(rows).toHaveCount(200);
      completeRetry();
      await expect(rows).toHaveCount(201);
      await expect(
        rows.nth(200).getByRole("link", "Bravo Owner"),
      ).toBeVisible();
      await expect(notice).toBeHidden();
      expect(requestedTokens).toEqual(["", "p1", "p1", "p1"]);
      expect(rejectedRequests).toEqual([]);
      await app.screenshot("billing-after-continuation-retry");
    } finally {
      failRetry();
      completeRetry();
    }
  });
});

// Age the cache past the app's 10-second stale time without waiting 10 seconds.
async function ageCache(browser: Browser) {
  await browser.evaluate(() => {
    const now = Date.now;
    Date.now = () => now() + 11_000;
    return null;
  });
}

async function reconnect(browser: Browser) {
  await browser.evaluate(() => {
    window.dispatchEvent(new Event("offline"));
    window.dispatchEvent(new Event("online"));
    return null;
  });
}

for (const event of ["reconnect", "remount"] as const) {
  test(`a failed continuation waits for retry after ${event}`, async ({
    app,
    browser,
    screen,
  }) => {
    const { requestedTokens, rejectedRequests } = await serveBillingPages(
      browser,
      app.baseUrl,
      2,
      {
        failPage: 1,
        firstPageSize: 200,
      },
    );
    await app.open("/billing");

    const rows = screen
      .getByRole("list", "Billing accounts")
      .getByRole("listitem");
    const notice = screen.getByText(/Some items did not load/);
    await expect(notice).toBeVisible();
    await expect(rows).toHaveCount(200);
    expect(requestedTokens).toEqual(["", "p1"]);

    await ageCache(browser);
    if (event === "reconnect") {
      await reconnect(browser);
    } else {
      await screen.getByRole("link", "Delino Accounts").click();
      await expect(rows).toHaveCount(0);
      await screen.getByRole("link", "Manage billing").click();
    }

    await expect(notice).toBeVisible();
    await expect(rows).toHaveCount(200);
    await app.screenshot(`billing-continuation-after-${event}`);
    expect(requestedTokens).toEqual(["", "p1"]);
    await screen.getByRole("button", "Try again").click();
    await expect(rows).toHaveCount(201);
    await expect(notice).toBeHidden();
    expect(requestedTokens).toEqual(["", "p1", "p1"]);
    expect(rejectedRequests).toEqual([]);
    await app.screenshot(`billing-continuation-recovered-after-${event}`);
  });
}

test("healthy stale lists refresh after reconnect and remount", async ({
  app,
  browser,
  screen,
}) => {
  const { requestedTokens, rejectedRequests } = await serveBillingPages(
    browser,
    app.baseUrl,
    2,
    {
      firstPageSize: 200,
    },
  );
  await app.open("/billing");

  const rows = screen
    .getByRole("list", "Billing accounts")
    .getByRole("listitem");
  await expect(rows).toHaveCount(201);
  expect(requestedTokens).toEqual(["", "p1"]);

  await ageCache(browser);
  await reconnect(browser);
  await expect(screen.getByRole("link", "Bravo refresh 1 Owner")).toBeVisible();
  expect(requestedTokens).toEqual(["", "p1", "", "p1"]);

  await ageCache(browser);
  await screen.getByRole("link", "Delino Accounts").click();
  await expect(rows).toHaveCount(0);
  await screen.getByRole("link", "Manage billing").click();
  await expect(screen.getByRole("link", "Bravo refresh 2 Owner")).toBeVisible();
  await expect(rows).toHaveCount(201);
  expect(requestedTokens).toEqual(["", "p1", "", "p1", "", "p1"]);
  expect(rejectedRequests).toEqual([]);
});
