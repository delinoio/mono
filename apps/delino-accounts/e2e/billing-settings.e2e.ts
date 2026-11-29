// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("subscription credit", () => {
  for (const [scenario, path] of [
    ["an active subscription", "/billing-settings"],
    ["no subscription", "/billing-settings?subscription=none"],
  ]) {
    test(`shows the monthly price and credit terms with ${scenario}`, async ({
      app,
      screen,
    }) => {
      await app.open(path);
      const card = screen.getByRole("region", "Subscription", { exact: true });
      await expect(
        card.getByText(
          "$10.00 per month. Each payment adds up to $10.00 in credit, based on the amount paid after discounts and before tax. Services need an active subscription.",
        ),
      ).toBeVisible();
    });
  }
});

describe("automatic top-up settings", () => {
  test("shows cap usage and refreshes it without discarding the amount draft", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings");
    await screen.getByRole("tab", "Settings").click();
    const capUsage = browser.locator('dt:text-is("Monthly cap usage") + dd');
    await expect(capUsage).toHaveText("$25.00");
    await expect(
      screen.getByText(/Automatic top-ups in progress count toward the cap\./),
    ).toBeVisible();
    await expect(screen.getByText("Charged this month")).toBeHidden();

    const amount = screen.getByRole("textbox", "Top-up amount (USD)");
    await amount.fill("75");
    await browser.evaluate(() =>
      window.dispatchEvent(new Event("billing-fixture:refresh-cap-usage")),
    );
    await expect(capUsage).toHaveText("$30.00");
    await expect(
      browser.locator('dt:text-is("Failed top-ups in a row") + dd'),
    ).toHaveText("1");
    await expect(amount).toHaveValue("75");
  });

  test("refreshes the cap usage at UTC rollover while Settings stays open", async ({
    app,
    browser,
    screen,
  }) => {
    // Control the wall clock while leaving the app's month timer in Chromium.
    await installCapUsageClock(browser, 1_000);
    await app.open("/billing-settings");
    await screen.getByRole("tab", "Settings").click();
    const capUsage = browser.locator('dt:text-is("Monthly cap usage") + dd');
    const amount = screen.getByRole("textbox", "Top-up amount (USD)");
    await expect(capUsage).toHaveText("$25.00");
    await amount.fill("75");
    await app.screenshot("cap-usage-before-rollover");

    await browser.evaluate(() => {
      window.capUsageFixture.setUsage("0");
      window.dispatchEvent(
        new CustomEvent("billing-fixture:advance-clock", { detail: 1_000 }),
      );
      return null;
    });

    await expect(capUsage).toHaveText("$0.00");
    await expect(amount).toHaveValue("75");
    expect(
      await browser.evaluate(() => window.capUsageFixture.readCount()),
    ).toBe(2);
    expect(
      await browser.evaluate(() => window.capUsageFixture.saveCount()),
    ).toBe(0);
    await app.screenshot("cap-usage-after-rollover");
  });

  for (const crossesRollover of [true, false]) {
    test(
      crossesRollover
        ? "reads current cap usage when Settings reopens after UTC rollover"
        : "reuses fresh cap usage when Settings reopens in the same UTC month",
      async ({ app, browser, screen }) => {
        await installCapUsageClock(browser, crossesRollover ? 5_000 : 15_000);
        await app.open("/billing-settings");
        await screen.getByRole("tab", "Settings").click();
        const capUsage = browser.locator(
          'dt:text-is("Monthly cap usage") + dd',
        );
        await expect(capUsage).toHaveText("$25.00");
        expect(
          await browser.evaluate(() => window.capUsageFixture.readCount()),
        ).toBe(1);

        await screen.getByRole("link", "Billing accounts").click();
        const account = screen.getByRole("link", /Acme Robotics/);
        await expect(account).toBeVisible();
        await browser.evaluate(() => {
          window.capUsageFixture.setUsage("0");
          window.dispatchEvent(
            new CustomEvent("billing-fixture:advance-clock", { detail: 6_000 }),
          );
          return null;
        });
        await account.click();
        await screen.getByRole("tab", "Settings").click();

        await expect(capUsage).toHaveText(crossesRollover ? "$0.00" : "$25.00");
        expect(
          await browser.evaluate(() => window.capUsageFixture.readCount()),
        ).toBe(crossesRollover ? 2 : 1);
        await app.screenshot(
          crossesRollover
            ? "cap-usage-reopened-after-rollover"
            : "cap-usage-reopened-same-month",
        );
      },
    );
  }
});

describe("low-balance alert settings", () => {
  for (const failConfirmation of [false, true]) {
    const scenario = failConfirmation
      ? "a failed confirming read and retry"
      : "a successful confirming read";
    test(`keeps newer alert edits through ${scenario}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 1280, height: 1000 });
      await app.open("/billing-settings");
      await screen.getByRole("tab", "Settings").click();
      const form = screen.getByRole("form", "Low-balance alert");
      const threshold = form.getByRole("textbox", "Alert threshold (USD)");
      const save = form.getByRole("button", "Save");
      await expect(threshold).toHaveValue("10.00");
      const readsBeforeSave = await browser.evaluate(() =>
        window.alertSettingsFixture.holdSaveAndRead(),
      );

      await threshold.fill("20");
      await save.click();
      await expect(save).toBeDisabled();
      await expect
        .poll(() =>
          browser.evaluate(() =>
            window.alertSettingsFixture.submittedThresholds(),
          ),
        )
        .toEqual(["20000000"]);
      await threshold.fill("25");
      await browser.evaluate(() => window.alertSettingsFixture.releaseSave());
      await expect
        .poll(() =>
          browser.evaluate(() => window.alertSettingsFixture.readCount()),
        )
        .toBe(readsBeforeSave + 1);
      expect(
        await browser.evaluate(() =>
          window.alertSettingsFixture.savedThreshold(),
        ),
      ).toBe("20000000");
      await expect(save).toBeDisabled();
      await expect(threshold).toHaveValue("25");
      await threshold.fill("30");
      const capReadsBeforeRefresh = await browser.evaluate(() =>
        window.capUsageFixture.readCount(),
      );
      await browser.evaluate(() =>
        window.alertSettingsFixture.refreshAutoTopUp(),
      );
      expect(
        await browser.evaluate(() => window.capUsageFixture.readCount()),
      ).toBe(capReadsBeforeRefresh + 1);
      expect(
        await browser.evaluate(() => window.alertSettingsFixture.readCount()),
      ).toBe(readsBeforeSave + 1);
      await expect(save).toBeDisabled();
      await expect(threshold).toHaveValue("30");

      await browser.evaluate(
        (fail) => window.alertSettingsFixture.finishRead(fail),
        failConfirmation,
      );
      if (failConfirmation) {
        const retry = screen.getByRole("button", "Try again");
        await expect(retry).toBeVisible();
        await expect(threshold).toHaveValue("30");
        await app.screenshot("alert-confirmation-failed");
        await retry.click();
        await expect(retry).toBeHidden();
      }
      await expect(save).toBeEnabled();
      await expect(threshold).toHaveValue("30");
      await app.screenshot("alert-draft-preserved");

      await save.click();
      await expect(threshold).toHaveValue("30.00");
      await expect(save).toBeEnabled();
      expect(
        await browser.evaluate(() =>
          window.alertSettingsFixture.submittedThresholds(),
        ),
      ).toEqual(["20000000", "30000000"]);
    });
  }

  test("a same-clock confirming read replaces the saved alert threshold", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 1000 });
    await browser.addInitScript(() => {
      const now = Date.now();
      Date.now = () => now;
    });
    await app.open("/billing-settings");
    await screen.getByRole("tab", "Settings").click();
    const form = screen.getByRole("form", "Low-balance alert");
    const threshold = form.getByRole("textbox", "Alert threshold (USD)");
    const save = form.getByRole("button", "Save");
    await expect(threshold).toHaveValue("10.00");
    const readsBeforeSave = await browser.evaluate(() =>
      window.alertSettingsFixture.holdSaveAndRead(),
    );

    await threshold.fill("20");
    await save.click();
    await browser.evaluate(() => window.alertSettingsFixture.releaseSave());
    await expect
      .poll(() =>
        browser.evaluate(() => window.alertSettingsFixture.readCount()),
      )
      .toBe(readsBeforeSave + 1);
    await expect(threshold).toHaveValue("20.00");
    await app.screenshot("alert-threshold-pending-confirmation");

    await browser.evaluate(() =>
      window.alertSettingsFixture.finishRead(false, "10000000"),
    );
    await expect(save).toBeEnabled();
    await expect(threshold).toHaveValue("10.00");
    await app.screenshot("alert-threshold-confirmed");
  });

  test("an idle pristine form follows a changed alert threshold", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings");
    await screen.getByRole("tab", "Settings").click();
    const threshold = screen.getByRole("textbox", "Alert threshold (USD)");
    await expect(threshold).toHaveValue("10.00");
    await browser.evaluate(() =>
      window.alertSettingsFixture.refreshThreshold("40000000"),
    );
    await expect(threshold).toHaveValue("40.00");
  });
});

async function installCapUsageClock(
  browser: Browser,
  msBeforeRollover: number,
) {
  await browser.addInitScript((msBeforeRollover) => {
    let now = Date.parse("2027-01-01T00:00:00Z") - msBeforeRollover;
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
    window.addEventListener("billing-fixture:advance-clock", (event) => {
      now += (event as CustomEvent<number>).detail;
    });
  }, msBeforeRollover);
}
