// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { LOCALIZED_READ_LABELS_FIXTURE } from "./localized-read-labels-fixture.ts";

declare global {
  interface Window {
    sandrunMissingTranslationCount: number;
  }
}

describe("Read label localization", () => {
  test("renders future, unspecified and known enum values in German", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(
      ({ origin, key }) => {
        if (location.origin !== origin) return;
        sessionStorage.setItem(key, "enabled");
        window.sandrunMissingTranslationCount = 0;
        const reportError = console.error.bind(console);
        console.error = (...args: unknown[]) => {
          if (args[0] === "i18n_missing_key") {
            window.sandrunMissingTranslationCount++;
          }
          reportError(...args);
        };
      },
      { origin: app.baseUrl, key: LOCALIZED_READ_LABELS_FIXTURE },
    );
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    await screen.getByRole("link", "Entwicklungssitzungen").tap();

    const sessions = screen.getByRole("table", "Dev-Sitzungen");
    const scenarios = [
      ["future-state", "Unbekannt"],
      ["unspecified-state", "Unbekannt"],
      ["running-state", "Läuft"],
    ] as const;
    for (const [name, state] of scenarios) {
      const row = sessions.getByRole("row").filter({ hasText: name });
      await expect(row.getByRole("cell", state, { exact: true })).toBeVisible();
      await expect(row.getByRole("button", "Löschen")).toBeVisible();
    }

    await screen.getByRole("checkbox", "Beendete Dev-Sitzungen anzeigen").tap();
    const ended = sessions.getByRole("row").filter({ hasText: "ended-state" });
    await expect(ended.getByRole("cell", "Beendet")).toBeVisible();
    await expect(ended.getByRole("cell", "Unbekannt")).toBeVisible();
    await expect(ended.getByRole("button", "Löschen")).toBeHidden();
    expect(
      await browser.evaluate(() => window.sandrunMissingTranslationCount),
    ).toBe(0);
    await app.screenshot("dev-session-enum-labels-de");

    await screen.getByRole("link", "Audit-Ereignisse").tap();
    const audit = screen.getByRole("table", "Audit-Ereignisse");
    await expect(
      audit
        .getByRole("row")
        .filter({ hasText: "future-action" })
        .getByRole("cell", "Unbekannt", { exact: true }),
    ).toBeVisible();
    await expect(
      audit
        .getByRole("row")
        .filter({ hasText: "known-action" })
        .getByRole("cell", "Organisation erstellt", { exact: true }),
    ).toBeVisible();
    expect(
      await browser.evaluate(() => window.sandrunMissingTranslationCount),
    ).toBe(0);
    await app.screenshot("audit-enum-labels-de");
  });

  test("formats profile resources when the language changes and keeps exact edit values", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, LOCALIZED_READ_LABELS_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    await screen.getByRole("link", "Runner profiles").tap();

    const profile = screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" });
    const legacy = screen
      .getByRole("listitem")
      .filter({ hasText: "legacy-precise-resources ·" });
    await expect(profile).toContainText(
      "1,024 vCPU · 16,777,216 MiB · 1,048,576 GiB · priority high · warm 10",
    );
    await expect(legacy).toContainText("9,007,199,254,740,993 GiB · Unknown");
    await app.screenshot("runner-profile-resources-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();
    await expect(profile).toContainText(
      "1.024 vCPU · 16.777.216 MiB · 1.048.576 GiB · Hohe Priorität · 10 vorgewärmt",
    );
    await expect(legacy).toContainText(
      "4.096 MiB · 9.007.199.254.740.993 GiB · Unbekannt",
    );
    await expect(browser).toHaveURL(`/orgs/${MOCK_IDS.acme}/profiles`);
    await app.screenshot("runner-profile-resources-de");

    await profile.getByRole("button", "Bearbeiten").tap();
    const dialog = screen.getByRole("dialog", "linux-build bearbeiten");
    await expect(dialog.getByLabel("vCPUs")).toHaveValue("1024");
    await expect(dialog.getByLabel("Arbeitsspeicher (MiB)")).toHaveValue(
      "16777216",
    );
    await expect(dialog.getByLabel("Festplattenspeicher (GiB)")).toHaveValue(
      "1048576",
    );
    await expect(
      dialog.getByLabel("Anzahl vorgehaltener Sandboxes"),
    ).toHaveValue("10");
    await app.screenshot("runner-profile-resource-edit-de");
  });
});
