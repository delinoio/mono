// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("SandRun organization settings", () => {
  test("uses the selected language to display and validate the limit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    // The mock records settings requests so the test can check the serialized limit.
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun-e2e-settings-limit", "5");
      return null;
    });
    const path = "/orgs/globex/sandrun/settings";
    await app.open(path);

    const englishInput = screen.getByLabel("Limit per user");
    const englishSave = screen.getByRole("button", "Save limit");
    const englishError = screen
      .getByRole("region", "Dev sessions per user")
      .getByText(
        "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.",
      );
    const updates = () =>
      browser.evaluate(() => window.sandrunSettingsUpdates ?? null);

    await expect(englishInput).toHaveValue("5");
    for (const invalid of ["1,1", "1,11,2"]) {
      await englishInput.fill(invalid);
      await expect(englishError).toBeHidden();
      await browser.keyboard.press("Tab");
      await expect(englishInput).toHaveValue(invalid);
      await englishSave.tap();
      await expect(englishError).toBeVisible();
      expect(await updates()).toEqual([]);
      await app.screenshot(`settings-invalid-english-grouping-${invalid}`);
    }

    await englishInput.fill("1234");
    await browser.keyboard.press("Tab");
    await expect(englishInput).toHaveValue("1,234");
    await app.screenshot("settings-limit-english");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    const germanInput = screen.getByLabel("Limit pro Nutzer");
    const germanSave = screen.getByRole("button", "Limit speichern");
    await expect(germanInput).toHaveValue("1.234");
    await expect(browser).toHaveURL(path);
    await app.screenshot("settings-limit-german");

    await germanSave.tap();
    await expect(germanSave).toBeDisabled();
    const groupedUpdate = {
      settings: { maxDevSessionsPerUser: 1234 },
      paths: ["max_dev_sessions_per_user"],
    };
    expect(await updates()).toEqual([groupedUpdate]);

    await germanInput.fill("1,25");
    await browser.keyboard.press("Tab");
    await expect(germanInput).toHaveValue("1,25");
    await germanSave.tap();
    await expect(
      screen.getByText(
        "Geben Sie eine ganze Zahl von 1 bis 2.147.483.647 ein oder lassen Sie das Feld leer, wenn kein Limit gelten soll.",
      ),
    ).toBeVisible();
    expect(await updates()).toEqual([groupedUpdate]);
    await app.screenshot("settings-invalid-german-fraction");

    await germanInput.fill("1.112");
    await germanSave.tap();
    await expect(germanSave).toBeDisabled();
    await expect(germanInput).toHaveValue("1.112");
    expect(await updates()).toEqual([
      groupedUpdate,
      {
        settings: { maxDevSessionsPerUser: 1112 },
        paths: ["max_dev_sessions_per_user"],
      },
    ]);
  });
});
