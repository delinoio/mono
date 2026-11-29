// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import de from "../i18n/messages/de.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ptBR from "../i18n/messages/pt-BR.json";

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
            localStorage.setItem("delino.language", language);
          }
        },
        { origin: new URL(app.baseUrl).origin, language: lang },
      );
      await app.open("/billing-settings");
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);

      const example = "25.00";
      const invalid = "25,00";
      const message = messages["validation.amountInvalid"];
      expect(message).toContain(example);
      const error = screen.getByText(message, { exact: true });

      await screen.getByRole("button", messages["balance.topUp"]).click();
      const dialog = screen.getByRole("dialog", messages["topUp.title"]);
      const manualAmount = dialog.getByRole(
        "textbox",
        messages["topUp.amount"],
      );
      const topUp = dialog.getByRole("button", messages["topUp.submit"]);
      await manualAmount.fill(invalid);
      await topUp.click();
      await expect(error).toBeVisible();
      await app.screenshot("manual-top-up-invalid");
      await manualAmount.fill(example);
      await topUp.click();
      await expect(dialog).toBeHidden();
      await expect(error).toBeHidden();

      await screen
        .getByRole("tab", messages["billingAccount.tab.settings"])
        .click();
      const automatic = screen.getByRole("form", messages["autoTopUp.title"]);
      const automaticAmount = automatic.getByRole(
        "textbox",
        messages["autoTopUp.amount"],
      );
      const saveAutomatic = automatic.getByRole(
        "button",
        messages["common.save"],
      );
      await automatic.getByRole("switch", messages["autoTopUp.title"]).click();
      await automatic
        .getByRole("textbox", messages["autoTopUp.threshold"])
        .fill("10.00");
      await automatic
        .getByRole("textbox", messages["autoTopUp.monthlyCap"])
        .fill("100.00");
      await automaticAmount.fill(invalid);
      await saveAutomatic.click();
      await expect(error).toBeVisible();
      await app.screenshot("automatic-top-up-invalid");
      await automaticAmount.fill(example);
      await saveAutomatic.click();
      await expect(error).toBeHidden();
      await expect(
        screen.getByText(messages["autoTopUp.saved"], { exact: true }),
      ).toBeVisible();

      const alert = screen.getByRole("form", messages["alert.title"]);
      const alertAmount = alert.getByRole(
        "textbox",
        messages["alert.threshold"],
      );
      const saveAlert = alert.getByRole("button", messages["common.save"]);
      await alertAmount.fill(invalid);
      await saveAlert.click();
      await expect(error).toBeVisible();
      await app.screenshot("low-balance-alert-invalid");
      await alertAmount.fill(example);
      await saveAlert.click();
      await expect(error).toBeHidden();
      await expect(
        screen.getByText(messages["alert.saved"], { exact: true }),
      ).toBeVisible();
    });
  }
});
