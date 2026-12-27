// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { OVERVIEW_NUMBERS_FIXTURE } from "./overview-numbers-fixture.ts";

describe("Overview number formatting", () => {
  test("formats capacity and counts when the selected language changes", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${MOCK_IDS.acme}`;
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, OVERVIEW_NUMBERS_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();

    const englishTable = screen.getByRole("table", "Devices");
    await expect(englishTable).toContainText(
      "1,024 of 20,480 (2,048 × 1,000%)",
    );
    await expect(englishTable).toContainText("4,096 of 8,192 MiB");
    await expect(englishTable).toContainText(
      "1,234 of 9,007,199,254,740,993 GiB",
    );
    await expect(englishTable).toContainText("1,001 (Busy 1,000, Warm 1)");
    await expect(screen.getByRole("region", "Runners by state")).toContainText(
      "Busy 1,000",
    );
    await expect(
      screen
        .getByRole("table", "Waiting requests")
        .getByRole("cell", "1,000", { exact: true }),
    ).toBeVisible();
    const reads = await browser.evaluate(
      () => window.sandrunOverviewNumberReads ?? null,
    );
    expect(reads?.capacity).toBeGreaterThan(0);
    expect(reads?.queue).toBeGreaterThan(0);
    await browser.evaluate(() => {
      document.querySelector("#runners-title")?.scrollIntoView();
      return null;
    });
    await app.screenshot("overview-numbers-en");

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Deutsch").tap();

    const germanTable = screen.getByRole("table", "Geräte", { exact: true });
    await expect(germanTable).toContainText(
      "1.024 von 20.480 (2.048 × 1.000 %)",
    );
    await expect(germanTable).toContainText("4.096 von 8.192 MiB");
    await expect(germanTable).toContainText(
      "1.234 von 9.007.199.254.740.993 GiB",
    );
    await expect(germanTable).toContainText(
      "1.001 (Beschäftigt 1.000, Vorgewärmt 1)",
    );
    await expect(
      screen.getByRole("region", "Runner nach Status"),
    ).toContainText("Beschäftigt 1.000");
    await expect(
      screen
        .getByRole("table", "Wartende Anfragen")
        .getByRole("cell", "1.000", { exact: true }),
    ).toBeVisible();
    await expect(browser).toHaveURL(path);
    expect(
      await browser.evaluate(() => window.sandrunOverviewNumberReads ?? null),
    ).toEqual(reads);
    await browser.evaluate(() => {
      document.querySelector("#runners-title")?.scrollIntoView();
      return null;
    });
    await app.screenshot("overview-numbers-de");
  });
});
