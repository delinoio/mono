// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { formatUsdInputSyntax } from "../src/money.ts";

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
    await screen.getByRole("link", "Settings").click();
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
    await screen.getByRole("link", "Settings").click();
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
        await screen.getByRole("link", "Settings").click();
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
        await screen.getByRole("link", "Settings").click();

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
      await screen.getByRole("link", "Settings").click();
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
    await screen.getByRole("link", "Settings").click();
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
    await screen.getByRole("link", "Settings").click();
    const threshold = screen.getByRole("textbox", "Alert threshold (USD)");
    await expect(threshold).toHaveValue("10.00");
    await browser.evaluate(() =>
      window.alertSettingsFixture.refreshThreshold("40000000"),
    );
    await expect(threshold).toHaveValue("40.00");
  });
});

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
    const alert = screen.getByRole("textbox", "Alert threshold (USD)");
    const threshold = screen.getByRole("textbox", "Threshold (USD)");
    await name.fill("Unsaved draft");
    await alert.fill("42");
    await threshold.fill("20");

    await browser.evaluate(() =>
      window.alertSettingsFixture.demoteCallerToViewer(),
    );

    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(name).toBeDisabled();
    await expect(name).toHaveValue("Acme Robotics");
    await expect(alert).toBeDisabled();
    await expect(alert).toHaveValue("10.00");
    await expect(threshold).toBeDisabled();
    await expect(threshold).toHaveValue("");
    await expect(screen.getByRole("button", "Save")).toBeHidden();
    await app.screenshot("viewer-sees-saved-settings");
  });
});

describe("billing account deletion requirements", () => {
  test("lists all three conditions before the confirmation opens", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings?owner");
    await screen.getByRole("link", "Settings").click();
    const section = screen.getByRole("region", "Delete billing account");
    await expect(
      section.getByText(
        "You can delete the billing account only when its balance is $0.00 or more, no organization is linked, and no top-up payment is awaiting confirmation. Deletion cancels the subscription at once, and the remaining credit is not refunded.",
      ),
    ).toBeVisible();
    await expect(
      screen.getByRole("alertdialog", "Delete Acme Robotics?"),
    ).toBeHidden();
    await browser.evaluate(() => {
      document.querySelector(".danger-zone")!.scrollIntoView({ block: "end" });
      return null;
    });
    await app.screenshot("billing-deletion-requirements");
  });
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
    await name.getByRole("button", "Save").click();
    await topUp.getByRole("switch", "Automatic top-up").click();
    await topUp.getByRole("textbox", "Threshold (USD)").fill("");
    await topUp.getByRole("textbox", "Top-up amount (USD)").fill("1");
    await topUp.getByRole("textbox", "Monthly cap (USD)").fill("");
    await topUp.getByRole("button", "Save").click();
    await alert.getByRole("textbox", "Alert threshold (USD)").fill("-1");
    await alert.getByRole("button", "Save").click();
    await expect(name.getByText("Enter a name.")).toBeVisible();
    await expect(topUp.getByText("Enter at least $25.00.")).toBeVisible();
    // The threshold and the cap show the same message, so find each one by
    // the wrapper of its own field.
    for (const label of ["Threshold (USD)", "Monthly cap (USD)"]) {
      await expect(inlineFieldError(browser, label)).toHaveText(
        "Enter an amount.",
      );
    }
    await expect(
      alert.getByText("Enter an amount in USD, for example 25.00."),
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
        message: "Introduce un nombre.",
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Umbral (USD)",
        value: "",
        message: "Introduce un importe.",
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Importe de la recarga (USD)",
        value: "1",
        message: `Introduce un importe de al menos ${formatUsdInputSyntax(25_000_000n)}.`,
      },
      {
        form: screen.getByRole("form", "Recarga automática"),
        label: "Límite mensual (USD)",
        value: "",
        message: "Introduce un importe.",
      },
      {
        form: screen.getByRole("form", "Alerta de saldo bajo"),
        label: "Umbral de alerta (USD)",
        value: "-1",
        message: "Introduce un importe en USD, por ejemplo, 25.00.",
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

  test("waits for the first submission and saves a corrected threshold", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/billing-settings?owner");
    await screen.getByRole("link", "Settings").click();
    await screen.getByRole("textbox", "Alert threshold (USD)").fill("-1");
    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    const alert = screen.getByRole("form", "Alerta de saldo bajo");
    const threshold = alert.getByRole("textbox", "Umbral de alerta (USD)");
    const error = alert.getByText(
      "Introduce un importe en USD, por ejemplo, 25.00.",
    );
    await expect(threshold).toHaveValue("-1");
    await expect(error).toBeHidden();
    await alert.getByRole("button", "Guardar").click();
    await expect(error).toBeVisible();

    await threshold.fill("10.00");
    await alert.getByRole("button", "Guardar").click();
    await expect(error).toBeHidden();
    await expect(
      screen.getByRole("listitem", "Se ha guardado la alerta."),
    ).toBeVisible();
    expect(
      await browser.evaluate(() =>
        window.alertSettingsFixture.submittedThresholds(),
      ),
    ).toEqual(["10000000"]);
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
    await name.getByRole("button", "Save").click();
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
    await alert.getByRole("textbox", "Alert threshold (USD)").fill("20");
    const before = await browser.evaluate(() =>
      window.alertSettingsFixture.holdSaveAndRead(),
    );
    await alert.getByRole("button", "Save").click();
    await expect(alert.getByRole("button", "Save")).toBeDisabled();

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
    await expect(
      screen.getByRole("listitem", "The alert is saved."),
    ).toBeHidden();
    await app.screenshot("billing-settings-success-spanish");
  });
});
