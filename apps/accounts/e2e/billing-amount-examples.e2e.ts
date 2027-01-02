// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import de from "../i18n/messages/de.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ptBR from "../i18n/messages/pt-BR.json";
import { waitForDialogExit } from "./dialog-exit.ts";

const catalogs = { de, es, fr, "pt-BR": ptBR };

describe("localized billing amount examples", () => {
  for (const [lang, messages] of Object.entries(catalogs)) {
    test(`shows an accepted amount in all three billing forms in ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(
        ({ origin, language }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang: language, generation: 1 }),
            );
          }
        },
        { origin: new URL(app.baseUrl).origin, language: lang },
      );
      await app.open("/billing-settings");
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);

      const example = "25,000";
      const invalid = "25,00";
      const message = messages["validation.amountInvalid"];
      // Every amount field also shows the accepted input syntax with an
      // example that its validator accepts, next to limits that stay in the
      // language's own display format.
      const topUpExample = example;
      const capExample = "10,000,000";
      expect(message).toContain(capExample);
      const syntax = (typed: string) =>
        messages["amount.inputSyntax"].replace("{example}", typed);
      // The UI SDK copies each field error and toast into a hidden live region
      // ([data-ui-sdk-announcer]) 100 ms after it shows them, and the e2e
      // engine counts that copy as on screen. Query each message inside the
      // dialog, form or notification region that shows it, so the check does
      // not also match the copy when it runs later than 100 ms.
      const notifications = screen.getByRole(
        "region",
        messages["common.notifications"],
      );

      await screen.getByRole("button", messages["balance.topUp"]).click();
      const dialog = screen.getByRole("dialog", messages["topUp.title"]);
      const manualError = dialog.getByText(message, { exact: true });
      const manualAmount = dialog.getByRole(
        "textbox",
        messages["topUp.amount"],
      );
      const topUp = dialog.getByRole("button", messages["topUp.submit"]);
      await expect(
        dialog.getByText(syntax(topUpExample), { exact: false }),
      ).toBeVisible();
      await app.screenshot("manual-top-up-hint");
      await manualAmount.fill(invalid);
      await topUp.click();
      await expect(manualError).toBeVisible();
      await app.screenshot("manual-top-up-invalid");
      await manualAmount.fill(topUpExample);
      await topUp.click();
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(manualError).toBeHidden();

      await screen
        .getByRole("link", messages["billingAccount.tab.settings"])
        .click();
      const automatic = screen.getByRole("form", messages["autoTopUp.title"]);
      const automaticAmount = automatic.getByRole(
        "textbox",
        messages["autoTopUp.amount"],
      );
      const saveAutomatic = automatic.getByRole(
        "button",
        `${messages["common.save"]} ${messages["autoTopUp.title"]}`,
      );
      const automaticError = automatic.getByText(message, { exact: true });
      await expect(
        automatic.getByText(syntax(capExample), { exact: false }),
      ).toBeVisible();
      await automatic.getByRole("switch", messages["autoTopUp.title"]).click();
      await expect(
        automatic.getByText(syntax(topUpExample), { exact: false }).first(),
      ).toBeVisible();
      await app.screenshot("automatic-top-up-hints");
      await automatic
        .getByRole("textbox", messages["autoTopUp.threshold"])
        .fill(topUpExample);
      await automatic
        .getByRole("textbox", messages["autoTopUp.monthlyCap"])
        .fill(capExample);
      await automaticAmount.fill(invalid);
      await saveAutomatic.click();
      await expect(automaticError).toBeVisible();
      await app.screenshot("automatic-top-up-invalid");
      await automaticAmount.fill(topUpExample);
      await saveAutomatic.click();
      await expect(automaticError).toBeHidden();
      await expect(
        notifications.getByText(messages["autoTopUp.saved"], { exact: true }),
      ).toBeVisible();

      const alert = screen.getByRole("form", messages["alert.title"]);
      const alertAmount = alert.getByRole(
        "textbox",
        messages["alert.threshold"],
      );
      const saveAlert = alert.getByRole(
        "button",
        `${messages["common.save"]} ${messages["alert.title"]}`,
      );
      const alertError = alert.getByText(message, { exact: true });
      await expect(
        alert.getByText(syntax(topUpExample), { exact: false }),
      ).toBeVisible();
      await alertAmount.fill(invalid);
      await saveAlert.click();
      await expect(alertError).toBeVisible();
      await app.screenshot("low-balance-alert-invalid");
      await alertAmount.fill(topUpExample);
      await saveAlert.click();
      await expect(alertError).toBeHidden();
      await expect(
        notifications.getByText(messages["alert.saved"], { exact: true }),
      ).toBeVisible();
    });
  }
});
