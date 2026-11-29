// SPDX-License-Identifier: Apache-2.0
import { test } from "@e2e-dev/web";
import { expect } from "e2e";

const koreanCatalog = "**/i18n_messages_ko_json.js";

test("keeps English when a superseded Korean catalog arrives", async ({
  app,
  browser,
  screen,
}) => {
  let releaseKorean!: () => void;
  const koreanGate = new Promise<void>((resolve) => {
    releaseKorean = resolve;
  });
  let requestedKorean = false;
  await browser.route(koreanCatalog, async (route) => {
    requestedKorean = true;
    await koreanGate;
    await route.continue();
  });

  await app.open("/");
  const menu = screen.getByRole("combobox", "Language");
  const html = browser.locator("html");
  const storedLanguage = () =>
    browser.evaluate(() => localStorage.getItem("delino.language"));

  try {
    await menu.click();
    await screen.getByRole("option", "한국어").click();
    await expect.poll(() => requestedKorean).toBe(true);
    await expect(html).toHaveAttribute("lang", "en");

    await menu.click();
    await screen.getByRole("option", "English").click();
    await expect.poll(storedLanguage).toBe("en");

    const response = browser.waitForResponse(koreanCatalog);
    releaseKorean();
    await (await response).body();
    await expect(menu).toHaveText("English");
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(html).toHaveAttribute("lang", "en");
    expect(await storedLanguage()).toBe("en");
    await app.screenshot("english-after-korean-catalog");
  } finally {
    releaseKorean();
  }
});
