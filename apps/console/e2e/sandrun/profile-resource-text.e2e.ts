// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { PROFILE_SAVE_FIXTURE } from "../../products/sandrun/e2e/profile-integration-fixture.ts";

function profileUpdateAttempts(browser: Browser) {
  return browser.evaluate(() => {
    const fixture = window.sandrunProfileSaveFixture;
    if (!fixture) throw new Error("Expected the runner profile save recorder");
    return fixture.updates.length;
  });
}

const scenarios = [
  {
    lang: "de",
    vcpuLabel: "vCPUs",
    edit: "linux-build bearbeiten",
    title: "linux-build bearbeiten",
    save: "Änderungen speichern",
    error:
      /Geben Sie eine ganze Zahl von 1 bis 1\.024 für die Anzahl der vCPUs ein\./,
  },
  {
    lang: "fr",
    vcpuLabel: "vCPU",
    edit: "Modifier linux-build",
    title: "Modifier linux-build",
    save: "Enregistrer les modifications",
    error: /Saisissez un nombre entier de vCPU compris entre 1 et 1/,
  },
  {
    lang: "en",
    vcpuLabel: "vCPUs",
    edit: "Edit linux-build",
    title: "Edit linux-build",
    save: "Save changes",
    error: /Enter a whole number of vCPUs from 1 to 1,024\./,
  },
] as const;

describe("runner profile resource fields", () => {
  for (const scenario of scenarios) {
    test(`rejects a fractional vCPU draft in ${scenario.lang} without an update`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(
        ({ lang, fixtureKey }) => {
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang, generation: 1 }),
          );
          sessionStorage.setItem(fixtureKey, "fail-update");
          return null;
        },
        { lang: scenario.lang, fixtureKey: PROFILE_SAVE_FIXTURE },
      );
      await app.open("/orgs/acme/sandrun/profiles");

      const row = screen
        .getByRole("listitem")
        .filter({ hasText: "linux-build ·" });
      await row.getByRole("button", scenario.edit).tap();
      const dialog = screen.getByRole("dialog", scenario.title);
      const vcpus = dialog.getByLabel(scenario.vcpuLabel);
      await expect(vcpus).toHaveValue("4");
      const save = dialog.getByRole("button", scenario.save);

      for (const draft of ["1,5", "1.5"]) {
        await vcpus.tap();
        await browser.keyboard.press("ControlOrMeta+A");
        await browser.keyboard.type(draft);
        await expect(vcpus).toHaveValue(draft);
        await save.tap();
        await expect(vcpus).toHaveAttribute("aria-invalid", "true");
        await expect(dialog.getByText(scenario.error)).toBeVisible();
        await expect(dialog).toBeVisible();
        expect(await profileUpdateAttempts(browser)).toBe(0);
        await app.screenshot(
          `runner-profile-resource-${scenario.lang}-${draft === "1,5" ? "comma" : "period"}`,
        );
      }
    });
  }
});
