// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  GetInvoiceUrlRequestSchema,
  GetInvoiceUrlResponseSchema,
  LedgerEntryKind,
  ListInvoicesResponseSchema,
} from "@delino/accounts-protos/v1/credit_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect, type Screen } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const INVOICE_PATH = "/fixture-invoice.pdf";
const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ACCOUNT_NAME = "Example billing account";
const INVOICE_DATE = new Date("2026-11-01T12:00:00Z");

function invoiceButtonName(transactionId = "txn_fixture", date = INVOICE_DATE) {
  const shown = date.toLocaleDateString("en", { dateStyle: "medium" });
  return `Open invoice dated ${shown} for $25.00 (transaction ${transactionId})`;
}

async function installInvoiceFixture(
  browser: Browser,
  appOrigin: string,
  {
    invoiceFailure,
    popupBlocked = false,
    unauthenticatedFirst = false,
    transactionIds = ["txn_fixture"],
    createTime = timestampFromDate(INVOICE_DATE),
    holdEachInvoiceRequest = false,
    callerRole = BillingAccountRole.OWNER,
    holdAccountRead = false,
  }: {
    invoiceFailure?: {
      status: number;
      code: string;
      message?: string;
    };
    popupBlocked?: boolean;
    unauthenticatedFirst?: boolean;
    transactionIds?: string[];
    createTime?: ReturnType<typeof timestampFromDate>;
    /**
     * Holds every invoice request until `settleInvoice` answers its own
     * transaction, so that requests can settle in any order. Without it, one
     * shared gate answers all requests.
     */
    holdEachInvoiceRequest?: boolean;
    /** The caller's role in the initial GetBillingAccount reply. */
    callerRole?: BillingAccountRole;
    /** Holds the first GetBillingAccount reply until `releaseAccountRead`. */
    holdAccountRead?: boolean;
  } = {},
) {
  await seedFixtureSession(browser, appOrigin);
  if (popupBlocked) {
    await browser.addInitScript((origin) => {
      if (location.origin === origin) window.open = () => null;
    }, appOrigin);
  }

  let markStarted!: () => void;
  const started = new Promise<void>((resolve) => {
    markStarted = resolve;
  });
  let release!: () => void;
  const responseGate = new Promise<void>((resolve) => {
    release = resolve;
  });
  let releaseAccountRead!: () => void;
  const accountGate = new Promise<void>((resolve) => {
    releaseAccountRead = resolve;
  });
  let accountReadHeld = false;
  const account = {
    billingAccountId: ACCOUNT_ID,
    name: ACCOUNT_NAME,
    callerRole,
  };
  const responses = new Map([
    [
      "ListBillingAccounts",
      toBinary(
        ListBillingAccountsResponseSchema,
        create(ListBillingAccountsResponseSchema, {
          billingAccounts: [account],
        }),
      ),
    ],
    [
      "ListInvoices",
      toBinary(
        ListInvoicesResponseSchema,
        create(ListInvoicesResponseSchema, {
          invoices: transactionIds.map((paddleTransactionId) => ({
            paddleTransactionId,
            amountUsdMicros: 25_000_000n,
            kind: LedgerEntryKind.MANUAL_TOP_UP,
            createTime,
          })),
        }),
      ),
    ],
    [
      "GetInvoiceUrl",
      toBinary(
        GetInvoiceUrlResponseSchema,
        create(GetInvoiceUrlResponseSchema, {
          invoiceUrl: API_ORIGIN + INVOICE_PATH,
        }),
      ),
    ],
  ]);

  // The held requests of `holdEachInvoiceRequest`, by transaction.
  const heldInvoices = new Map<
    string,
    {
      requested: Promise<void>;
      markRequested(): void;
      settle(outcome: "success" | "unauthenticated"): void;
      outcome: Promise<"success" | "unauthenticated">;
    }
  >();
  const heldInvoice = (transactionId: string) => {
    let held = heldInvoices.get(transactionId);
    if (held === undefined) {
      let markRequested!: () => void;
      let settle!: (outcome: "success" | "unauthenticated") => void;
      held = {
        requested: new Promise<void>((resolve) => {
          markRequested = resolve;
        }),
        markRequested,
        outcome: new Promise((resolve) => {
          settle = resolve;
        }),
        settle,
      };
      heldInvoices.set(transactionId, held);
    }
    return held;
  };

  let failNextInvoiceRequest = unauthenticatedFirst;
  let invoiceRequests = 0;
  const requestedInvoices: {
    billingAccountId: string;
    paddleTransactionId: string;
  }[] = [];
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const path = new URL(route.request.url).pathname;
    if (path === INVOICE_PATH) {
      invoiceRequests++;
      await route.fulfill({
        contentType: "text/html",
        body: "<title>Fixture invoice</title><h1>Fixture invoice</h1>",
      });
      return;
    }
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const method = path.split("/").pop()!;
    if (method === "GetBillingAccount" && holdAccountRead && !accountReadHeld) {
      accountReadHeld = true;
      await accountGate;
    }
    if (method === "GetInvoiceUrl") {
      const { billingAccountId, paddleTransactionId } = fromBinary(
        GetInvoiceUrlRequestSchema,
        Buffer.from(route.request.postData ?? ""),
      );
      requestedInvoices.push({ billingAccountId, paddleTransactionId });
      if (failNextInvoiceRequest) {
        failNextInvoiceRequest = false;
        await route.fulfill({
          status: 401,
          contentType: "application/json",
          headers,
          body: JSON.stringify({ code: "unauthenticated" }),
        });
        return;
      }
      // Like the production lookup, reject a pair that the account does not
      // hold before it waits for delivery.
      if (
        billingAccountId !== ACCOUNT_ID ||
        !transactionIds.includes(paddleTransactionId)
      ) {
        await route.fulfill({
          status: 404,
          contentType: "application/json",
          headers,
          body: JSON.stringify({ code: "not_found" }),
        });
        return;
      }
      if (holdEachInvoiceRequest) {
        const held = heldInvoice(paddleTransactionId);
        held.markRequested();
        if ((await held.outcome) === "unauthenticated") {
          await route.fulfill({
            status: 401,
            contentType: "application/json",
            headers,
            body: JSON.stringify({ code: "unauthenticated" }),
          });
          return;
        }
      } else {
        markStarted();
        await responseGate;
      }
      if (invoiceFailure) {
        await route.fulfill({
          status: invoiceFailure.status,
          contentType: "application/json",
          headers,
          body: JSON.stringify({
            code: invoiceFailure.code,
            message: invoiceFailure.message,
          }),
        });
        return;
      }
    }
    const body =
      method === "GetBillingAccount"
        ? toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: account,
            }),
          )
        : responses.get(method);
    await route.fulfill({
      contentType: "application/proto",
      headers,
      // An empty protobuf response is enough for the Overview reads.
      body: body ?? new Uint8Array(),
    });
  });
  return {
    get invoiceRequests() {
      return invoiceRequests;
    },
    requestedInvoices,
    async refetchAs(role: BillingAccountRole) {
      account.callerRole = role;
      await browser.evaluate(async () => {
        const now = Date.now;
        // Make the cached account stale for the window focus refetch.
        Date.now = () => now() + 11_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          // React Query checks staleness after resuming paused mutations.
          await Promise.resolve();
        } finally {
          Date.now = now;
        }
        return null;
      });
    },
    started,
    /** Answers the held request of one transaction (see the option). */
    async settleInvoice(
      transactionId: string,
      outcome: "success" | "unauthenticated",
    ) {
      const held = heldInvoice(transactionId);
      await held.requested;
      const response = browser.waitForResponse(/\/GetInvoiceUrl$/);
      held.settle(outcome);
      return response;
    },
    async invoiceRequested(transactionId: string) {
      await heldInvoice(transactionId).requested;
    },
    async respond() {
      const response = browser.waitForResponse(/\/GetInvoiceUrl$/);
      release();
      return response;
    },
    release() {
      release();
      releaseAccountRead();
      // Answer the requests that a test left held, so that cleanup ends.
      for (const held of heldInvoices.values()) held.settle("success");
    },
    /** Answers the held first GetBillingAccount request. */
    releaseAccountRead() {
      releaseAccountRead();
    },
  };
}

describe("invoice fallback focus", () => {
  for (const width of [320, 1280]) {
    test(`keeps the focus off the Overview heading when a viewer opens an Invoices deep link at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      const invoice = await installInvoiceFixture(browser, app.baseUrl, {
        callerRole: BillingAccountRole.VIEWER,
        holdAccountRead: true,
      });
      await browser.setViewport({ width, height: 844 });
      await app.open(`${ACCOUNT_PATH}/invoices`);
      await expect(
        screen.getByRole("heading", ACCOUNT_NAME, { level: 1 }),
      ).toHaveCount(0);
      await expect
        .poll(() =>
          browser.evaluate(() => document.activeElement === document.body),
        )
        .toBe(true);

      invoice.releaseAccountRead();
      const heading = screen.getByRole("heading", ACCOUNT_NAME, { level: 1 });
      await expect(heading).toBeVisible();
      await expect(browser).toHaveURL(`${app.baseUrl}${ACCOUNT_PATH}`);
      await expect(heading).not.toBeFocused();
      await expect
        .poll(() =>
          browser.evaluate(() => document.activeElement?.tagName ?? ""),
        )
        .toBe("BODY");
      await app.screenshot(`invoice-fallback-focus-${width}`);
    });

    test(`keeps focus on the language trigger during a viewer's Invoices fallback at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      const invoice = await installInvoiceFixture(browser, app.baseUrl, {
        callerRole: BillingAccountRole.VIEWER,
        holdAccountRead: true,
      });
      await browser.setViewport({ width, height: 844 });
      await app.open(`${ACCOUNT_PATH}/invoices`);
      const language = screen.getByRole("combobox", "Language");
      await language.focus();
      await expect(language).toBeFocused();

      invoice.releaseAccountRead();
      const heading = screen.getByRole("heading", ACCOUNT_NAME, { level: 1 });
      await expect(heading).toBeVisible();
      await expect(browser).toHaveURL(`${app.baseUrl}${ACCOUNT_PATH}`);
      await expect(heading).not.toBeFocused();
      await expect(language).toBeFocused();
    });
  }

  test("keeps an owner's empty Invoices deep link and its focus", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      transactionIds: [],
      holdAccountRead: true,
    });
    await browser.setViewport({ width: 1280, height: 844 });
    await app.open(`${ACCOUNT_PATH}/invoices`);
    invoice.releaseAccountRead();

    const heading = screen.getByRole("heading", "Invoices", { level: 1 });
    await expect(heading).toBeVisible();
    await expect(screen.getByText("No invoices yet")).toBeVisible();
    await expect(browser).toHaveURL(`${app.baseUrl}${ACCOUNT_PATH}/invoices`);
    await expect(heading).not.toBeFocused();
    await expect
      .poll(() => browser.evaluate(() => document.activeElement?.tagName ?? ""))
      .toBe("BODY");
  });
});

describe("invoice access", () => {
  test("keeps Overview selected when access returns on the open account", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl);
    await app.open(ACCOUNT_PATH);
    const nav = screen.getByRole("navigation", "Billing account sections");
    const invoices = nav.getByRole("link", "Invoices");
    const invoicePanel = screen.getByRole("region", "Invoices");
    const overviewPanel = screen.getByRole("region", "Balance");
    const selectedNav = browser.locator('nav a[aria-current="page"]');
    await invoices.click();

    await invoice.refetchAs(BillingAccountRole.ADMIN);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(selectedNav).toHaveText("Invoices");
    await expect(invoicePanel).toBeVisible();
    await app.screenshot("invoice-access-retained");

    await invoice.refetchAs(BillingAccountRole.VIEWER);
    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(invoices).toBeHidden();
    await expect(invoicePanel).toBeHidden();
    await expect(selectedNav).toHaveText("Overview");
    await expect(overviewPanel).toBeVisible();
    await app.screenshot("invoice-access-removed");

    await invoice.refetchAs(BillingAccountRole.ADMIN);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(invoices).toBeVisible();
    await expect(invoices).not.toHaveAttribute("aria-current", "page");
    await expect(selectedNav).toHaveText("Overview");
    await expect(overviewPanel).toBeVisible();
    await expect(browser).toHaveURL(app.baseUrl + ACCOUNT_PATH);
    await app.screenshot("invoice-access-restored");

    await invoices.click();
    await expect(selectedNav).toHaveText("Invoices");
    await expect(invoicePanel).toBeVisible();
    await app.screenshot("invoices-reselected");
  });
});

describe("invoice navigation", () => {
  test("opens the selected invoice when dates and amounts match", async ({
    app,
    browser,
    screen,
  }) => {
    const transactionIds = ["txn_fixture_a", "txn_fixture_b"];
    const midnight = new Date(INVOICE_DATE);
    midnight.setHours(0, 0, 0, 0);
    const beforeMidnight = timestampFromDate(
      new Date(midnight.getTime() - 1000),
    );
    // The timestamp is 0.4 ms before local midnight, so its date is the
    // previous local day. Both rows share that date and amount.
    const shownDate = new Date(midnight.getTime() - 1);
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      transactionIds,
      createTime: { ...beforeMidnight, nanos: 999_600_000 },
    });
    invoice.release();
    await app.open(ACCOUNT_PATH);
    await screen.getByRole("link", "Invoices").click();
    const [billingTab] = browser.tabs();
    const buttons = transactionIds.map((id) =>
      screen.getByRole("button", invoiceButtonName(id, shownDate), {
        exact: true,
      }),
    );
    for (const button of buttons) {
      await expect(button).toHaveCount(1);
      await expect(button).toHaveText("Open invoice");
    }
    await app.screenshot("invoice-buttons-with-matching-date-and-amount");

    for (const button of buttons) {
      const popup = await browser.waitForPopup(() => button.click());
      await popup.activate();
      await expect(
        screen.getByRole("heading", "Fixture invoice"),
      ).toBeVisible();
      await expect(browser).toHaveURL(API_ORIGIN + INVOICE_PATH);
      await popup.close();
      await billingTab!.activate();
    }
    // Each click sends the open account and its own transaction, in order.
    expect(invoice.requestedInvoices).toEqual(
      transactionIds.map((paddleTransactionId) => ({
        billingAccountId: ACCOUNT_ID,
        paddleTransactionId,
      })),
    );
  });

  for (const reopen of [false, true]) {
    test(
      reopen
        ? "keeps the reopened Invoices panel after a blocked pop-up"
        : "keeps the billing list after a blocked pop-up",
      async ({ app, browser, screen }) => {
        const invoice = await installInvoiceFixture(browser, app.baseUrl, {
          popupBlocked: true,
        });
        try {
          await app.open(ACCOUNT_PATH);
          await screen.getByRole("link", "Invoices").click();
          await screen
            .getByRole("button", invoiceButtonName(), { exact: true })
            .click();
          await invoice.started;
          await screen.getByRole("link", "Billing accounts").click();
          await expect(
            screen.getByRole("heading", "Billing accounts", { level: 1 }),
          ).toBeVisible();
          if (reopen) {
            await screen.getByRole("link", new RegExp(ACCOUNT_NAME)).click();
            await screen.getByRole("link", "Invoices").click();
          }

          await (await invoice.respond()).body();
          // Let the page act on the completed response before checking the URL.
          await browser.evaluate(
            () =>
              new Promise<number>((resolve) => {
                requestAnimationFrame(() => requestAnimationFrame(resolve));
              }),
          );
          await expect(browser).toHaveURL(
            app.baseUrl + (reopen ? `${ACCOUNT_PATH}/invoices` : "/billing"),
          );
          await expect(
            screen.getByRole(
              "heading",
              reopen ? "Invoices" : "Billing accounts",
            ),
          ).toBeVisible();
          await app.screenshot(reopen ? "reopened-invoices" : "billing-list");
        } finally {
          invoice.release();
        }
      },
    );
  }

  test("uses the current tab when a pop-up is blocked and Invoices stays open", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      popupBlocked: true,
    });
    try {
      await app.open(ACCOUNT_PATH);
      await screen.getByRole("link", "Invoices").click();
      await screen
        .getByRole("button", invoiceButtonName(), { exact: true })
        .click();
      await invoice.started;

      await invoice.respond();

      await expect(
        screen.getByRole("heading", "Fixture invoice"),
      ).toBeVisible();
      await expect(browser).toHaveURL(API_ORIGIN + INVOICE_PATH);
    } finally {
      invoice.release();
    }
  });

  test("loads the link in an open pop-up after leaving Invoices", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl);
    try {
      await app.open(ACCOUNT_PATH);
      await screen.getByRole("link", "Invoices").click();
      const [billingTab] = browser.tabs();
      const popup = await browser.waitForPopup(() =>
        screen
          .getByRole("button", invoiceButtonName(), { exact: true })
          .click(),
      );
      await invoice.started;
      await billingTab!.activate();
      await screen.getByRole("link", "Billing accounts").click();

      await invoice.respond();

      await expect(
        screen.getByRole("heading", "Billing accounts", { level: 1 }),
      ).toBeVisible();
      await popup.activate();
      await expect(
        screen.getByRole("heading", "Fixture invoice"),
      ).toBeVisible();
    } finally {
      invoice.release();
    }
  });

  test("shows a delayed invoice failure in the selected language", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      invoiceFailure: { status: 503, code: "unavailable" },
    });
    try {
      await app.open(ACCOUNT_PATH);
      await screen.getByRole("link", "Invoices").click();
      const [billingTab] = browser.tabs();
      await browser.waitForPopup(() =>
        screen
          .getByRole("button", invoiceButtonName(), { exact: true })
          .click(),
      );
      await invoice.started;
      await billingTab!.activate();

      await screen.getByRole("combobox", "Language").click();
      await screen.getByRole("option", "한국어").click();
      await expect(screen.getByRole("link", "청구서")).toHaveAttribute(
        "aria-current",
        "page",
      );

      await invoice.respond();

      await expect(browser.locator('[data-slot="toast-title"]')).toHaveText(
        "지금은 Delino Accounts를 이용할 수 없습니다. 잠시 후 다시 시도하세요.",
      );
      await expect.poll(() => browser.tabs().length).toBe(1);
      await expect
        .poll(() =>
          browser.evaluate(() => {
            const title = document.querySelector('[data-slot="toast-title"]');
            return (
              (title?.getBoundingClientRect().bottom ?? Infinity) <= innerHeight
            );
          }),
        )
        .toBe(true);
      await app.screenshot("invoice-failure-in-korean");
    } finally {
      invoice.release();
    }
  });

  test("shows the API detail for an immediate invoice failure", async ({
    app,
    browser,
    screen,
  }) => {
    const message = "Not allowed to open the invoice.";
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      invoiceFailure: { status: 403, code: "permission_denied", message },
    });
    invoice.release();
    await app.open(ACCOUNT_PATH);
    await screen.getByRole("link", "Invoices").click();
    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "한국어").click();
    await screen.getByRole("button", /^청구서 열기:/).click();

    await expect(browser.locator('[data-slot="toast-title"]')).toHaveText(
      message,
    );
    await expect.poll(() => browser.tabs().length).toBe(1);
  });

  describe("overlapping opens", () => {
    const [txnA, txnB] = ["txn_fixture_a", "txn_fixture_b"] as const;

    async function openBoth(
      browser: Browser,
      billingTab: { activate(): Promise<void> },
      screen: Screen,
      invoice: Awaited<ReturnType<typeof installInvoiceFixture>>,
    ) {
      const popupA = await browser.waitForPopup(() =>
        screen
          .getByRole("button", invoiceButtonName(txnA), { exact: true })
          .click(),
      );
      await invoice.invoiceRequested(txnA);
      // The new tab took focus; click the next button from the billing tab.
      await billingTab.activate();
      const popupB = await browser.waitForPopup(() =>
        screen
          .getByRole("button", invoiceButtonName(txnB), { exact: true })
          .click(),
      );
      await invoice.invoiceRequested(txnB);
      return { popupA, popupB };
    }

    test("keeps an older failure from replacing the state of a newer success", async ({
      app,
      browser,
      screen,
    }) => {
      const invoice = await installInvoiceFixture(browser, app.baseUrl, {
        transactionIds: [txnA, txnB],
        holdEachInvoiceRequest: true,
      });
      try {
        await app.open(ACCOUNT_PATH);
        await screen.getByRole("link", "Invoices").click();
        const [billingTab] = browser.tabs();
        const { popupB } = await openBoth(
          browser,
          billingTab!,
          screen,
          invoice,
        );
        expect(browser.tabs()).toHaveLength(3);
        await billingTab!.activate();

        await (await invoice.settleInvoice(txnB, "success")).body();
        await popupB.activate();
        await expect(
          screen.getByRole("heading", "Fixture invoice"),
        ).toBeVisible();
        await billingTab!.activate();

        await (await invoice.settleInvoice(txnA, "unauthenticated")).body();

        // The reserved tab of the older click closes and the newer invoice
        // stays open.
        await expect.poll(() => browser.tabs().length).toBe(2);
        await popupB.activate();
        await expect(
          screen.getByRole("heading", "Fixture invoice"),
        ).toBeVisible();
        await expect(browser).toHaveURL(API_ORIGIN + INVOICE_PATH);
        await billingTab!.activate();
        // Let the page act on the failure before checking for the notice.
        await browser.evaluate(
          () =>
            new Promise<number>((resolve) => {
              requestAnimationFrame(() => requestAnimationFrame(resolve));
            }),
        );
        await expect(
          screen.getByText("Your session ended. Sign in again."),
        ).toBeHidden();
        await expect(browser).toHaveURL(
          app.baseUrl + `${ACCOUNT_PATH}/invoices`,
        );
        await app.screenshot("older-invoice-failure-after-newer-success");
      } finally {
        invoice.release();
      }
    });

    test("reports the failure of the latest click while an older one is open", async ({
      app,
      browser,
      screen,
    }) => {
      const invoice = await installInvoiceFixture(browser, app.baseUrl, {
        transactionIds: [txnA, txnB],
        holdEachInvoiceRequest: true,
      });
      try {
        await app.open(ACCOUNT_PATH);
        await screen.getByRole("link", "Invoices").click();
        const [billingTab] = browser.tabs();
        await openBoth(browser, billingTab!, screen, invoice);
        await billingTab!.activate();

        await (await invoice.settleInvoice(txnB, "unauthenticated")).body();

        await expect(
          screen.getByText("Your session ended. Sign in again."),
        ).toBeVisible();
        await expect.poll(() => browser.tabs().length).toBe(2);
        await app.screenshot("latest-invoice-failure");
      } finally {
        invoice.release();
      }
    });

    test("keeps the notice of a newer failure after an older success", async ({
      app,
      browser,
      screen,
    }) => {
      const invoice = await installInvoiceFixture(browser, app.baseUrl, {
        transactionIds: [txnA, txnB],
        holdEachInvoiceRequest: true,
      });
      try {
        await app.open(ACCOUNT_PATH);
        await screen.getByRole("link", "Invoices").click();
        const [billingTab] = browser.tabs();
        const { popupA } = await openBoth(
          browser,
          billingTab!,
          screen,
          invoice,
        );
        const sessionEnded = screen.getByText(
          "Your session ended. Sign in again.",
        );
        await billingTab!.activate();

        await (await invoice.settleInvoice(txnB, "unauthenticated")).body();
        await expect(sessionEnded).toBeVisible();

        await (await invoice.settleInvoice(txnA, "success")).body();
        await popupA.activate();
        await expect(
          screen.getByRole("heading", "Fixture invoice"),
        ).toBeVisible();
        await billingTab!.activate();
        await expect(sessionEnded).toBeVisible();
        await app.screenshot("older-invoice-success-after-newer-failure");
      } finally {
        invoice.release();
      }
    });
  });

  test("discards the link when the user closes the invoice pop-up with Invoices open", async ({
    app,
    browser,
    screen,
  }) => {
    const invoice = await installInvoiceFixture(browser, app.baseUrl, {
      unauthenticatedFirst: true,
    });
    try {
      await app.open(ACCOUNT_PATH);
      const invoices = screen.getByRole("link", "Invoices");
      const invoicePanel = screen.getByRole("region", "Invoices");
      const openInvoice = screen.getByRole("button", invoiceButtonName(), {
        exact: true,
      });
      const sessionEnded = screen.getByText(
        "Your session ended. Sign in again.",
      );
      await invoices.click();
      const [billingTab] = browser.tabs();

      await openInvoice.click();
      await expect(sessionEnded).toBeVisible();
      await app.screenshot("invoice-session-ended");

      const popup = await browser.waitForPopup(() => openInvoice.click());
      await invoice.started;
      await popup.close();
      await billingTab!.activate();
      await expect(sessionEnded).toBeVisible();

      await invoice.respond();

      // The success handler clears the notice after handling navigation.
      await expect(sessionEnded).toBeHidden();
      await expect(invoicePanel).toBeVisible();
      await expect(invoices).toHaveAttribute("aria-current", "page");
      await expect(browser).toHaveURL(app.baseUrl + `${ACCOUNT_PATH}/invoices`);
      expect(browser.tabs()).toHaveLength(1);
      expect(invoice.invoiceRequests).toBe(0);
      await app.screenshot("invoice-popup-closed");
    } finally {
      invoice.release();
    }
  });
});
