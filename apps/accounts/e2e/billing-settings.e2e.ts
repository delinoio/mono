// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { formatCreditInputSyntax } from "../src/money.ts";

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
          "$10.00 per month. Each payment adds up to 10,000 credits, based on the amount paid after discounts and before tax. Services need an active subscription.",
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
    await screen.getByRole("link", "Settings").click();
    const capUsage = browser.locator('dt:text-is("Monthly cap usage") + dd');
    await expect(capUsage).toHaveText("25,000 credits");
    await expect(
      screen.getByText(/Automatic top-ups in progress count toward the cap\./),
    ).toBeVisible();
    await expect(screen.getByText("Charged this month")).toBeHidden();

    const amount = screen.getByRole("textbox", "Top-up amount (credits)");
    await amount.fill("75,000");
    await browser.evaluate(() =>
      window.dispatchEvent(new Event("billing-fixture:refresh-cap-usage")),
    );
    await expect(capUsage).toHaveText("30,000 credits");
    await expect(
      browser.locator('dt:text-is("Failed top-ups in a row") + dd'),
    ).toHaveText("1");
    await expect(amount).toHaveValue("75,000");
  });

  test("refreshes the cap usage at UTC rollover while Settings stays open", async ({
    app,
    browser,
    screen,
  }) => {
    // Control the wall clock while leaving the app's month timer in Chromium.
    await installCapUsageClock(browser, 1_000);
    await app.open("/billing-settings");
    await screen.getByRole("link", "Settings").click();
    const capUsage = browser.locator('dt:text-is("Monthly cap usage") + dd');
    const amount = screen.getByRole("textbox", "Top-up amount (credits)");
    await expect(capUsage).toHaveText("25,000 credits");
    await amount.fill("75,000");
    await app.screenshot("cap-usage-before-rollover");

    await browser.evaluate(() => {
      window.capUsageFixture.setUsage("0");
      window.dispatchEvent(
        new CustomEvent("billing-fixture:advance-clock", { detail: 1_000 }),
      );
      return null;
    });

    await expect(capUsage).toHaveText("0 credits");
    await expect(amount).toHaveValue("75,000");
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
        await screen.getByRole("link", "Settings").click();
        const capUsage = browser.locator(
          'dt:text-is("Monthly cap usage") + dd',
        );
        await expect(capUsage).toHaveText("25,000 credits");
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
        await screen.getByRole("link", "Settings").click();

        await expect(capUsage).toHaveText(
          crossesRollover ? "0 credits" : "25,000 credits",
        );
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
      await screen.getByRole("link", "Settings").click();
      const form = screen.getByRole("form", "Low-balance alert");
      const threshold = form.getByRole("textbox", "Alert threshold (credits)");
      const save = form.getByRole("button", "Save Low-balance alert");
      await expect(threshold).toHaveValue("10000");
      const readsBeforeSave = await browser.evaluate(() =>
        window.alertSettingsFixture.holdSaveAndRead(),
      );

      await threshold.fill("20,000");
      await save.click();
      await expect(save).toBeDisabled();
      await expect
        .poll(() =>
          browser.evaluate(() =>
            window.alertSettingsFixture.submittedThresholds(),
          ),
        )
        .toEqual(["20000000"]);
      await threshold.fill("25,000");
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
      await expect(threshold).toHaveValue("25,000");
      await threshold.fill("30,000");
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
      await expect(threshold).toHaveValue("30,000");

      await browser.evaluate(
        (fail) => window.alertSettingsFixture.finishRead(fail),
        failConfirmation,
      );
      if (failConfirmation) {
        const retry = screen.getByRole("button", {
          name: "Try again: low-balance alert settings",
        });
        await expect(retry).toBeVisible();
        await expect(threshold).toHaveValue("30,000");
        await app.screenshot("alert-confirmation-failed");
        await retry.click();
        await expect(retry).toBeHidden();
      }
      await expect(save).toBeEnabled();
      await expect(threshold).toHaveValue("30,000");
      await app.screenshot("alert-draft-preserved");

      await save.click();
      await expect(threshold).toHaveValue("30000");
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
    await screen.getByRole("link", "Settings").click();
    const form = screen.getByRole("form", "Low-balance alert");
    const threshold = form.getByRole("textbox", "Alert threshold (credits)");
    const save = form.getByRole("button", "Save Low-balance alert");
    await expect(threshold).toHaveValue("10000");
    const readsBeforeSave = await browser.evaluate(() =>
      window.alertSettingsFixture.holdSaveAndRead(),
    );

    await threshold.fill("20,000");
    await save.click();
    await browser.evaluate(() => window.alertSettingsFixture.releaseSave());
    await expect
      .poll(() =>
        browser.evaluate(() => window.alertSettingsFixture.readCount()),
      )
      .toBe(readsBeforeSave + 1);
    await expect(threshold).toHaveValue("20000");
    await app.screenshot("alert-threshold-pending-confirmation");

    await browser.evaluate(() =>
      window.alertSettingsFixture.finishRead(false, "10000000"),
    );
    await expect(save).toBeEnabled();
    await expect(threshold).toHaveValue("10000");
    await app.screenshot("alert-threshold-confirmed");
  });

  test("an idle pristine form follows a changed alert threshold", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings");
    await screen.getByRole("link", "Settings").click();
    const threshold = screen.getByRole("textbox", "Alert threshold (credits)");
    await expect(threshold).toHaveValue("10000");
    await browser.evaluate(() =>
      window.alertSettingsFixture.refreshThreshold("40000000"),
    );
    await expect(threshold).toHaveValue("40000");
  });

  for (const width of [320, 1200]) {
    for (const fail of [false, true]) {
      test(`keeps the focused alert draft visible on ${fail ? "a failed" : "a successful"} refresh at ${width} CSS px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 680 });
        await app.open("/billing-settings?owner");
        await browser.evaluate(() =>
          window.alertSettingsFixture.populateSettings(),
        );
        await screen.getByRole("link", "Settings").click();
        const form = screen.getByRole("form", "Low-balance alert");
        const threshold = form.getByRole("textbox", {
          name: "Alert threshold (credits)",
        });
        await expect(threshold).toHaveValue("20000");
        await browser.evaluate(() => {
          const label = [...document.querySelectorAll("label")].find(
            (candidate) =>
              candidate.textContent?.trim() === "Alert threshold (credits)",
          );
          const input = label?.control;
          if (!(input instanceof HTMLElement)) {
            throw new Error("Alert threshold field is missing.");
          }
          const rect = input.getBoundingClientRect();
          window.scrollBy(0, rect.bottom - (window.innerHeight - 8));
          return null;
        });
        await threshold.fill("25,000");
        const before = await alertThresholdLayout(browser);
        expect(before.focused).toBe(true);
        expect(before.value).toBe("25,000");
        expect(before.top).toBeGreaterThanOrEqual(0);
        expect(before.bottom).toBeLessThanOrEqual(before.viewportHeight);
        const readsBefore = await browser.evaluate(() => ({
          account: window.alertSettingsFixture.accountReadCount(),
          autoTopUp: window.capUsageFixture.readCount(),
          alert: window.alertSettingsFixture.readCount(),
        }));

        await browser.evaluate(async (shouldFail) => {
          if (shouldFail) window.alertSettingsFixture.failPageRefresh();
          const now = Date.now;
          // Make the cached account and both settings reads stale on focus.
          Date.now = () => now() + 11_000;
          try {
            window.dispatchEvent(new Event("visibilitychange"));
            await Promise.resolve();
          } finally {
            Date.now = now;
          }
          return null;
        }, fail);
        await expect
          .poll(() =>
            browser.evaluate(() => ({
              account: window.alertSettingsFixture.accountReadCount(),
              autoTopUp: window.capUsageFixture.readCount(),
              alert: window.alertSettingsFixture.readCount(),
            })),
          )
          .toEqual({
            account: readsBefore.account + 1,
            autoTopUp: readsBefore.autoTopUp + 1,
            alert: readsBefore.alert + 1,
          });

        if (fail) {
          await expect(
            screen
              .getByRole("main")
              .getByRole("alert")
              .filter({ hasText: "Something went wrong. Try again." }),
          ).toBeVisible();
          await expect(
            screen
              .getByRole("region", "Automatic top-up", { exact: true })
              .getByRole("alert"),
          ).toContainText(
            "Could not refresh automatic top-up settings. The settings shown may be out of date.",
          );
          await expect(
            screen
              .getByRole("region", "Low-balance alert", { exact: true })
              .getByRole("alert"),
          ).toContainText(
            "Could not refresh low-balance alert settings. The settings shown may be out of date.",
          );
        }

        await expect
          .poll(async () => {
            const layout = await alertThresholdLayout(browser);
            return (
              layout.focused &&
              layout.value === "25,000" &&
              layout.top >= -0.5 &&
              layout.bottom <= layout.viewportHeight + 0.5
            );
          })
          .toBe(true);
        await app.screenshot(
          `alert-draft-${fail ? "failed" : "successful"}-refresh-${width}`,
        );
      });
    }
  }
});

/** The focused low-balance draft field's viewport geometry. */
function alertThresholdLayout(browser: Browser) {
  return browser.evaluate(() => {
    const label = [...document.querySelectorAll("label")].find(
      (candidate) =>
        candidate.textContent?.trim() === "Alert threshold (credits)",
    );
    const input = label?.control;
    if (!(input instanceof HTMLInputElement)) {
      throw new Error("Alert threshold field is missing.");
    }
    const rect = input.getBoundingClientRect();
    return {
      focused: document.activeElement === input,
      value: input.value,
      top: rect.top,
      bottom: rect.bottom,
      viewportHeight: window.innerHeight,
    };
  });
}

// The inline error element inside the wrapper of the labelled field.
function inlineFieldError(browser: Browser, label: string) {
  return browser.locator(
    `.dui-text-field:has(label:text-is("${label}")) .dui-text-field-error`,
  );
}

// Reads the inline error elements that the labelled textbox references with its
// own aria-describedby, and whether each one is inside the textbox's own field
// wrapper. Referenced help text is ignored.
function describedErrors(browser: Browser, label: string) {
  return browser.evaluate((label) => {
    const control = [...document.querySelectorAll("label")].find(
      (candidate) => candidate.textContent?.trim() === label,
    )?.control;
    if (control === null || control === undefined) return null;
    const wrapper = control.closest(".dui-text-field");
    return {
      invalid: control.getAttribute("aria-invalid"),
      errors: (control.getAttribute("aria-describedby") ?? "")
        .split(/\s+/)
        .map((id) => document.getElementById(id))
        .filter((element) => element?.matches(".dui-text-field-error") ?? false)
        .map((element) => ({
          own: wrapper?.contains(element!) ?? false,
          text: element!.textContent,
        })),
    };
  }, label);
}

function swapDescriptions(browser: Browser, first: string, second: string) {
  return browser.evaluate(
    ([first, second]) => {
      const [a, b] = [first, second].map(
        (label) =>
          [...document.querySelectorAll("label")].find(
            (candidate) => candidate.textContent?.trim() === label,
          )!.control!,
      );
      const descriptions = a.getAttribute("aria-describedby")!;
      a.setAttribute("aria-describedby", b.getAttribute("aria-describedby")!);
      b.setAttribute("aria-describedby", descriptions);
      return null;
    },
    [first, second],
  );
}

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

describe("billing settings after the caller becomes a viewer", () => {
  test("show the saved values, not the unsaved drafts, and no Save action", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings");
    await screen.getByRole("link", "Settings").click();
    const name = screen.getByRole("textbox", "Billing account name");
    const alert = screen.getByRole("textbox", "Alert threshold (credits)");
    const threshold = screen.getByRole("textbox", "Threshold (credits)");
    await name.fill("Unsaved draft");
    await alert.fill("42,000");
    await threshold.fill("20,000");

    await browser.evaluate(() =>
      window.alertSettingsFixture.demoteCallerToViewer(),
    );

    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(name).toBeDisabled();
    await expect(name).toHaveValue("Acme Robotics");
    await expect(alert).toBeDisabled();
    await expect(alert).toHaveValue("10000");
    await expect(threshold).toBeDisabled();
    await expect(threshold).toHaveValue("");
    await expect(screen.getByRole("button", { name: /^Save / })).toBeHidden();
    await app.screenshot("viewer-sees-saved-settings");
  });
});

describe("settings refresh failure notices", () => {
  for (const width of [1280, 320]) {
    test(`names each stale section and holds only its read on retry at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 1000 });
      await app.open("/billing-settings?owner");
      await browser.evaluate(() =>
        window.alertSettingsFixture.populateSettings(),
      );
      await screen.getByRole("link", "Settings").click();
      const topUp = screen.getByRole("region", "Automatic top-up", {
        exact: true,
      });
      const alert = screen.getByRole("region", "Low-balance alert", {
        exact: true,
      });
      await expect(
        topUp.getByRole("textbox", "Top-up amount (credits)"),
      ).toHaveValue("50000");
      await expect(
        alert.getByRole("textbox", "Alert threshold (credits)"),
      ).toHaveValue("20000");

      await expect
        .poll(() => browser.evaluate(() => window.capUsageFixture.readCount()))
        .toBe(1);
      await expect
        .poll(() =>
          browser.evaluate(() => window.alertSettingsFixture.readCount()),
        )
        .toBe(1);

      await browser.evaluate(async () => {
        window.alertSettingsFixture.failSettingsReads();
        const now = Date.now;
        // Make the cached settings stale for the window-focus refetch.
        Date.now = () => now() + 11_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          await Promise.resolve();
        } finally {
          Date.now = now;
        }
        return null;
      });
      const topUpAlert = topUp.getByRole("alert");
      const alertAlert = alert.getByRole("alert");
      await expect(topUpAlert).toContainText(
        "Could not refresh automatic top-up settings. The settings shown may be out of date.",
      );
      await expect(alertAlert).toContainText(
        "Could not refresh low-balance alert settings. The settings shown may be out of date.",
      );
      const topUpRetry = topUpAlert.getByRole("button", {
        name: "Try again: automatic top-up settings",
      });
      const alertRetry = alertAlert.getByRole("button", {
        name: "Try again: low-balance alert settings",
      });
      await expect(topUpRetry).toBeVisible();
      await expect(alertRetry).toBeVisible();
      await expect
        .poll(() => browser.evaluate(() => window.capUsageFixture.readCount()))
        .toBe(2);
      await expect
        .poll(() =>
          browser.evaluate(() => window.alertSettingsFixture.readCount()),
        )
        .toBe(2);
      await app.screenshot(`settings-refresh-notices-${width}`);

      await browser.evaluate(() =>
        window.alertSettingsFixture.holdSettingsRead("autoTopUp"),
      );
      await topUpRetry.click();
      await expect
        .poll(() => browser.evaluate(() => window.capUsageFixture.readCount()))
        .toBe(3);
      expect(
        await browser.evaluate(() => window.alertSettingsFixture.readCount()),
      ).toBe(2);
      await expect(topUpRetry).toHaveAttribute("aria-busy", "true");
      await browser.evaluate(() =>
        window.alertSettingsFixture.releaseSettingsRead("autoTopUp"),
      );
      await expect(topUpAlert).toBeHidden();
      await expect(alertAlert).toBeVisible();
      await expect
        .poll(() => browser.evaluate(() => window.capUsageFixture.readCount()))
        .toBe(3);

      await browser.evaluate(() =>
        window.alertSettingsFixture.holdSettingsRead("alert"),
      );
      await alertRetry.click();
      await expect
        .poll(() =>
          browser.evaluate(() => window.alertSettingsFixture.readCount()),
        )
        .toBe(3);
      expect(
        await browser.evaluate(() => window.capUsageFixture.readCount()),
      ).toBe(3);
      await expect(alertRetry).toHaveAttribute("aria-busy", "true");
      await browser.evaluate(() =>
        window.alertSettingsFixture.releaseSettingsRead("alert"),
      );
      await expect(alertAlert).toBeHidden();
      await expect
        .poll(() =>
          browser.evaluate(() => window.alertSettingsFixture.readCount()),
        )
        .toBe(3);
    });
  }
});

describe("billing settings language changes", () => {
  test("translates the visible field errors and preserves the drafts", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings?owner");
    await screen.getByRole("link", "Settings").click();
    const name = screen.getByRole("form", "Name", { exact: true });
    const topUp = screen.getByRole("form", "Automatic top-up");
    const alert = screen.getByRole("form", "Low-balance alert");
    await name.getByRole("textbox", "Billing account name").fill("");
    await name.getByRole("button", "Save Name").click();
    await topUp.getByRole("switch", "Automatic top-up").click();
    await topUp.getByRole("textbox", "Threshold (credits)").fill("");
    await topUp.getByRole("textbox", "Top-up amount (credits)").fill("1000");
    await topUp.getByRole("textbox", "Monthly cap (credits)").fill("");
    await topUp.getByRole("button", "Save Automatic top-up").click();
    await alert.getByRole("textbox", "Alert threshold (credits)").fill("-1");
    await alert.getByRole("button", "Save Low-balance alert").click();
    await expect(name.getByText("Enter a name.")).toBeVisible();
    await expect(topUp.getByText("Enter at least 25,000.")).toBeVisible();
    // The threshold and the cap show the same message, so find each one by
    // the wrapper of its own field.
    for (const label of ["Threshold (credits)", "Monthly cap (credits)"]) {
      await expect(inlineFieldError(browser, label)).toHaveText(
        "Enter an amount.",
      );
    }
    await expect(
      alert.getByText("Enter a credit amount, for example 10,000,000."),
    ).toBeVisible();
    await app.screenshot("billing-validation-english");

    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "es");
    // The UI SDK copies each field error into a hidden live region
    // ([data-ui-sdk-announcer]) 100 ms after it shows the error, and the e2e
    // engine counts that copy as on screen. Query each message inside the form
    // that shows it, so the check does not also match the copy when it runs
    // later than 100 ms after the language change.
    const invalidFields = [
      {
        form: screen.getByRole("form", "Nombre", { exact: true }),
        label: "Nombre de la cuenta de facturación",
        value: "",
        message: "Introduzca un nombre.",
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Umbral (créditos)",
        value: "",
        message: "Introduzca un importe.",
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Importe de la recarga (créditos)",
        value: "1000",
        message: `Introduzca un importe de al menos ${formatCreditInputSyntax(25_000_000n)}.`,
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Límite mensual (créditos)",
        value: "",
        message: "Introduzca un importe.",
      },
      {
        form: screen.getByRole("form", "Alerta de saldo bajo"),
        label: "Umbral de alerta (créditos)",
        value: "-1",
        message: "Introduzca un importe en créditos, por ejemplo, 10,000,000.",
      },
    ];
    for (const { form, label, value, message } of invalidFields) {
      await expect(form.getByRole("textbox", label)).toHaveValue(value);
      const error = inlineFieldError(browser, label);
      await expect(error).toBeVisible();
      await expect(error).toHaveText(message);
    }
    for (const { label, message } of invalidFields) {
      expect(await describedErrors(browser, label), label).toEqual({
        invalid: "true",
        errors: [{ own: true, text: message }],
      });
    }
    // Negative controls: exchange the references of two fields and require the
    // same read to report another field's error. The threshold and the cap
    // have equal messages, so only the owning element can tell them apart.
    for (const [first, second] of [
      [invalidFields[2], invalidFields[4]],
      [invalidFields[1], invalidFields[3]],
    ]) {
      await swapDescriptions(browser, first.label, second.label);
      for (const [field, other] of [
        [first, second],
        [second, first],
      ]) {
        expect(
          await describedErrors(browser, field.label),
          `${field.label} with swapped references`,
        ).toEqual({
          invalid: "true",
          errors: [{ own: false, text: other.message }],
        });
      }
      await swapDescriptions(browser, first.label, second.label);
    }
    expect(
      await browser.evaluate(() => window.alertSettingsFixture.saveCalls()),
    ).toEqual([]);
    await app.screenshot("billing-validation-spanish");
  });

  test("keeps a raw API error across languages", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings?owner");
    await screen.getByRole("link", "Settings").click();
    const name = screen.getByRole("form", "Name", { exact: true });
    await name
      .getByRole("textbox", "Billing account name")
      .fill("Fixture Billing");
    await browser.evaluate(() =>
      window.alertSettingsFixture.rejectNextNameSave(),
    );
    await name.getByRole("button", "Save Name").click();
    const message = screen.getByText("Fixture API validation error.", {
      exact: true,
    });
    await expect(message).toBeVisible();
    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "es");
    await expect(message).toBeVisible();
    expect(
      await browser.evaluate(() => window.alertSettingsFixture.saveCalls()),
    ).toEqual(["UpdateBillingAccount"]);
  });

  test("shows a delayed settings success in the language selected during save", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings?owner");
    await screen.getByRole("link", "Settings").click();
    const alert = screen.getByRole("form", "Low-balance alert");
    await alert
      .getByRole("textbox", "Alert threshold (credits)")
      .fill("20,000");
    const before = await browser.evaluate(() =>
      window.alertSettingsFixture.holdSaveAndRead(),
    );
    await alert.getByRole("button", "Save Low-balance alert").click();
    await expect(
      alert.getByRole("button", "Save Low-balance alert"),
    ).toBeDisabled();

    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    await expect(browser.locator("html")).toHaveAttribute("lang", "es");
    await browser.evaluate(() => window.alertSettingsFixture.releaseSave());
    await expect
      .poll(() =>
        browser.evaluate(() => window.alertSettingsFixture.readCount()),
      )
      .toBe(before + 1);
    const notice = screen.getByRole("listitem", "Se ha guardado la alerta.");
    await expect(notice).toBeHidden();
    await browser.evaluate(() => window.alertSettingsFixture.finishRead(false));
    await expect(notice).toBeVisible();
    await expect(screen.getByRole("listitem", "Alert saved.")).toBeHidden();
    await app.screenshot("billing-settings-success-spanish");
  });
});
