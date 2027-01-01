// SPDX-License-Identifier: Apache-2.0
import { beforeEach, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { Translator } from "delino-i18n";
import en from "../i18n/messages/en.json";
import ja from "../i18n/messages/ja.json";
import { formatCredits } from "../src/money.ts";

declare global {
  interface Window {
    usageWallTime: number;
    usageDuplicateKeyWarnings: string[];
  }
}

describe("billing usage month picker", () => {
  test("keeps the selected month through a visible-tab clock correction", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-usage");
    const usage = screen.getByRole("link", "Usage");
    await expect(usage).toBeVisible();
    await browser.evaluate(() => {
      window.usageWallTime = Date.parse("2026-12-15T12:00:00Z");
      window.Date = new Proxy(Date, {
        construct(target, args) {
          return Reflect.construct(
            target,
            args.length ? args : [window.usageWallTime],
          );
        },
      });
      // Shorten the minute-long recheck for this browser test. The clock
      // correction itself does not advance or dispatch any timers.
      window.setTimeout = new Proxy(window.setTimeout, {
        apply(target, receiver, [handler, delay, ...args]) {
          return Reflect.apply(target, receiver, [
            handler,
            delay === 60_000 ? 1_000 : delay,
            ...args,
          ]);
        },
      });
      return null;
    });
    await usage.click();
    const next = screen.getByRole("button", "Next month");
    await expect(next).toBeDisabled();
    await expect(screen.getByText("December 2026 (UTC)")).toBeVisible();
    const summaryMonths = () =>
      browser.evaluate(() => window.billingUsageFixture.summaryMonths());
    await expect.poll(summaryMonths).toEqual([[2026, 12]]);

    expect(
      await browser.evaluate(() => {
        window.usageWallTime = Date.parse("2027-01-01T00:00:00Z");
        return document.visibilityState;
      }),
    ).toBe("visible");
    await expect(next).toBeEnabled();
    await expect(screen.getByText("December 2026 (UTC)")).toBeVisible();
    expect(await summaryMonths()).toEqual([[2026, 12]]);

    await next.click();
    await expect(screen.getByText("January 2027 (UTC)")).toBeVisible();
    await expect(next).toBeDisabled();
    await expect.poll(summaryMonths).toEqual([
      [2026, 12],
      [2027, 1],
    ]);
    await app.screenshot("billing-usage-january-utc");
  });
});

const catalogs = { en, ja };
const extremeMicros = -9_223_372_036_854_775_807n;

describe("billing usage ledger layout", () => {
  for (const { language, width, needsScroll } of [
    { language: "en", width: 320, needsScroll: true },
    { language: "ja", width: 320, needsScroll: true },
    { language: "ja", width: 360, needsScroll: true },
    { language: "ja", width: 414, needsScroll: false },
  ] as const) {
    test(`keeps an extreme ledger amount on one line at ${width} px in ${language}`, async ({
      app,
      browser,
      screen,
    }) => {
      const messages = catalogs[language];
      const amountText = formatCredits(
        extremeMicros,
        new Translator(language, messages, en),
      );
      const balanceText = messages["ledger.balance"].replace(
        "{amount}",
        amountText,
      );
      await browser.setViewport({ width, height: 900 });
      await browser.addInitScript(
        ({ origin, language }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang: language, generation: 1 }),
            );
          }
        },
        { origin: new URL(app.baseUrl).origin, language },
      );
      await app.open("/billing-usage");
      await expect(browser.locator("html")).toHaveAttribute("lang", language);
      await browser.evaluate(() => {
        window.billingUsageFixture.seedExtremeLedger();
        return null;
      });
      await screen
        .getByRole("link", messages["billingAccount.tab.usage"])
        .click();

      const ledger = screen.getByRole("list", messages["ledger.list"]);
      await expect(ledger.getByText(amountText, { exact: true })).toBeVisible();
      await expect(
        ledger.getByText(balanceText, { exact: true }),
      ).toBeVisible();

      const layout = await browser.evaluate((listName) => {
        const list = [
          ...document.querySelectorAll<HTMLElement>("ul.list"),
        ].find((element) => element.getAttribute("aria-label") === listName)!;
        const listBounds = list.getBoundingClientRect();
        const amount = list.querySelector<HTMLElement>(".ledger-row .amount")!;
        const balance = list.querySelector<HTMLElement>(
          ".ledger-row .list-amount .muted",
        )!;
        const contentRects = (element: HTMLElement) => {
          const range = document.createRange();
          range.selectNodeContents(element);
          return Array.from(range.getClientRects(), (bounds) => ({
            left: bounds.left,
            right: bounds.right,
          }));
        };
        const insideList = (rect: { left: number; right: number }) =>
          rect.left >= listBounds.left - 0.5 &&
          rect.right <= listBounds.right + 0.5;
        const amountBounds = amount.getBoundingClientRect();
        const amountRects = contentRects(amount);
        const balanceRects = contentRects(balance);
        const overflowX = getComputedStyle(amount).overflowX;
        amount.scrollLeft = amount.scrollWidth;
        const scrolledLeft = amount.scrollLeft;
        const scrolledRects = contentRects(amount);
        const lastRight = Math.max(...scrolledRects.map((rect) => rect.right));
        const endVisible =
          scrolledRects.length > 0 &&
          lastRight >= amountBounds.left - 0.5 &&
          lastRight <= amountBounds.right + 0.5;
        amount.scrollLeft = 0;
        return {
          amountText: amount.textContent,
          amountLineCount: amountRects.length,
          amountInsideList:
            amountBounds.left >= listBounds.left - 0.5 &&
            amountBounds.right <= listBounds.right + 0.5,
          amountContentInsideList: amountRects.every(insideList),
          amountClientWidth: amount.clientWidth,
          amountScrollWidth: amount.scrollWidth,
          overflowX,
          scrolledLeft,
          endVisible,
          balanceInsideList:
            balanceRects.length > 0 && balanceRects.every(insideList),
          listScrolls: list.scrollWidth > list.clientWidth,
          pageScrolls:
            document.documentElement.scrollWidth >
            document.documentElement.clientWidth,
        };
      }, messages["ledger.list"]);

      expect(layout.amountText).toBe(amountText);
      expect(layout.amountLineCount).toBe(1);
      expect(layout.amountInsideList).toBe(true);
      expect(layout.balanceInsideList).toBe(true);
      expect(layout.endVisible).toBe(true);
      expect(layout.listScrolls).toBe(false);
      expect(layout.pageScrolls).toBe(false);
      if (needsScroll) {
        expect(layout.amountScrollWidth).toBeGreaterThan(
          layout.amountClientWidth,
        );
        expect(["auto", "scroll"]).toContain(layout.overflowX);
        expect(layout.scrolledLeft).toBeGreaterThan(0);
      } else {
        expect(layout.amountScrollWidth).toBeLessThanOrEqual(
          layout.amountClientWidth,
        );
        expect(layout.amountContentInsideList).toBe(true);
        expect(layout.scrolledLeft).toBe(0);
      }
    });
  }
});

describe("billing usage pagination", () => {
  beforeEach(async ({ browser }) => {
    // Keep the seeded rows in December while Chromium runs the app timers.
    await browser.addInitScript(() => {
      const rollover = Date.parse("2027-01-01T00:00:00Z");
      let now = rollover - 1_000;
      window.billingUsageMonth = { year: 2026, month: 12 };
      window.Date = new Proxy(Date, {
        construct(target, args) {
          return Reflect.construct(target, args.length === 0 ? [now] : args);
        },
        get(target, property, receiver) {
          return property === "now"
            ? () => now
            : Reflect.get(target, property, receiver);
        },
      });
      window.addEventListener(
        "billing-usage-fixture:cross-utc-boundary",
        () => {
          now = rollover;
        },
      );
    });
  });

  test("keeps the total during a failure and updates it on retry", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-usage");
    await browser.evaluate(() => {
      window.billingUsageFixture.seedPagination();
      return null;
    });
    await screen.getByRole("link", "Usage").click();

    const total = screen.getByLabel("Usage total");
    const rows = browser.locator("table tbody tr");
    const more = screen.getByRole("button", "Show more usage");
    const retry = screen.getByRole("button", "Try again");
    await expect(total).toHaveText("201,000 credits");
    await expect(rows).toHaveCount(200);
    await browser.evaluate(() => {
      window.billingUsageFixture.raiseLastRowCost();
      window.billingUsageFixture.failNextContinuation();
      return null;
    });
    await more.click();

    await expect(retry).toBeVisible();
    await expect(total).toHaveText("201,000 credits");
    await expect(rows).toHaveCount(200);
    // The continuation token is opaque: it names the last returned row.
    const [firstToken, continuation] = await browser.evaluate(() =>
      window.billingUsageFixture.pageTokens(),
    );
    expect(firstToken).toBe("");
    expect(continuation).toMatch(/^[A-Za-z0-9_-]+$/);
    await browser.evaluate(() => {
      window.scrollTo(0, 0);
      return null;
    });
    await app.screenshot("usage-failed-continuation");

    expect(
      await browser.evaluate(() => {
        window.dispatchEvent(
          new Event("billing-usage-fixture:cross-utc-boundary"),
        );
        return new Date().toISOString();
      }),
    ).toBe("2027-01-01T00:00:00.000Z");
    await retry.click();

    await expect(total).toHaveText("203,000 credits");
    await expect(rows).toHaveCount(201);
    await expect(rows.last().getByText("3,000 credits")).toBeVisible();
    await expect(retry).toBeHidden();
    await expect(more).toBeHidden();
    expect(
      await browser.evaluate(() => window.billingUsageFixture.pageTokens()),
    ).toEqual(["", continuation, continuation]);
    expect(
      await browser.evaluate(() => window.billingUsageFixture.summaryMonths()),
    ).toEqual([
      [2026, 12],
      [2026, 12],
      [2026, 12],
    ]);
    await app.screenshot("usage-successful-retry");
  });

  test("keeps each meter of one organization separate across pages and refresh", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      window.usageDuplicateKeyWarnings = [];
      const error = console.error.bind(console);
      console.error = (...args: unknown[]) => {
        const message = String(args[0]);
        if (message.includes("Encountered two children with the same key")) {
          window.usageDuplicateKeyWarnings.push(message);
        }
        error(...args);
      };
    });
    await app.open("/billing-usage");
    await browser.evaluate(() => {
      window.billingUsageFixture.seedOrganizationMeters();
      return null;
    });
    await screen.getByRole("link", "Usage").click();

    const rows = browser.locator("table tbody tr");
    const shared = rows.filter({ hasText: "usage-org-shared" });
    const total = screen.getByLabel("Usage total");
    const verifyRow = async (
      position: number,
      meter: string,
      quantity: string,
      cost: string,
    ) => {
      const row = shared.nth(position);
      await expect(row.getByRole("cell", meter, { exact: true })).toBeVisible();
      await expect(
        row.getByRole("cell", quantity, { exact: true }),
      ).toBeVisible();
      await expect(row.getByRole("cell", cost, { exact: true })).toBeVisible();
    };

    await expect(rows).toHaveCount(200);
    await expect(shared).toHaveCount(1);
    await expect(total).toHaveText("2.599 credits");
    await verifyRow(0, "Class A API calls", "11 calls", "1.1 credits");
    await screen.getByRole("button", "Show more usage").click();
    await expect(rows).toHaveCount(201);
    await expect(shared).toHaveCount(2);
    await expect(total).toHaveText("2.599 credits");
    await verifyRow(0, "Class A API calls", "11 calls", "1.1 credits");
    await verifyRow(1, "Class B API calls", "13 calls", "1.3 credits");

    await browser.evaluate(async () => {
      await window.billingUsageFixture.refreshOrganizationMeters();
      return null;
    });
    await expect(rows).toHaveCount(3);
    await expect(rows.first().getByText("usage-org-first")).toBeVisible();
    await expect(shared).toHaveCount(2);
    await expect(total).toHaveText("7.4 credits");
    await verifyRow(0, "Class A API calls", "11 calls", "1.1 credits");
    await verifyRow(1, "Class B API calls", "13 calls", "1.3 credits");
    await expect(screen.getByRole("button", "Show more usage")).toBeHidden();
    expect(
      await browser.evaluate(() => window.usageDuplicateKeyWarnings),
    ).toEqual([]);
    await app.screenshot("usage-organization-meters-after-refresh");
  });
});
