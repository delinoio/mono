// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const sidebar = ".rp-doc-layout__sidebar";

describe("guide sections", () => {
  for (const { prefix, overview, prices } of [
    { prefix: "", overview: "Overview", prices: "Prices and usage" },
    { prefix: "/ko", overview: "개요", prices: "요금 및 사용량" },
  ]) {
    test(`shows only the pages of the open section on ${prefix || "/"}`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 1440, height: 900 });
      const link = (page: string) =>
        browser.locator(`${sidebar} a[href="${prefix}/guide/${page}"]`);

      await app.open(`${prefix}/guide/introduction`);
      await expect(link("accounts-billing")).toBeVisible();
      await expect(link("ownsand")).toBeVisible();
      await expect(link("accounts-billing/prices")).toHaveCount(0);

      await link("accounts-billing").click();
      await expect(browser).toHaveURL(`${prefix}/guide/accounts-billing`);
      await expect(link("accounts-billing")).toHaveText(overview);
      await expect(link("ownsand")).toBeVisible();

      await link("accounts-billing/prices").click();
      await expect(browser).toHaveURL(
        `${prefix}/guide/accounts-billing/prices`,
      );
      await expect(link("accounts-billing/prices")).toHaveText(prices);
      await expect(browser.locator(".rp-doc h1")).toContainText(prices);
    });
  }

  test("shows one home page card for each product section", async ({
    app,
    browser,
  }) => {
    await app.open("/");

    // Rspress keys the cards by title, so the titles must differ.
    await expect(browser.locator(".rp-home-feature__title")).toHaveCount(5);
    for (const [index, title] of [
      "Delino Gateway",
      "OwnSand",
      "SandRun",
      "BYOA",
      "Accounts and billing",
    ].entries()) {
      await expect(
        browser.locator(".rp-home-feature__title").nth(index),
      ).toHaveText(title);
    }
  });
});
