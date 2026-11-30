// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const koreanCatalog = "**/i18n_messages_ko_json.js";
const frenchCatalog = "**/i18n_messages_fr_json.js";
const failedMessage = "The language could not be loaded. Try again.";

describe("language selection", () => {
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

  test("keeps Korean without a toast when the earlier French load fails", async ({
    app,
    browser,
    screen,
  }) => {
    let releaseFrench!: () => void;
    const frenchGate = new Promise<void>((resolve) => {
      releaseFrench = resolve;
    });
    let requestedFrench = false;
    await browser.route(frenchCatalog, async (route) => {
      requestedFrench = true;
      await frenchGate;
      await route.abort();
    });

    await app.open("/");
    const menu = screen.getByRole("combobox", "Language");
    const html = browser.locator("html");
    const frenchScript = browser.locator(
      'script[src$="/i18n_messages_fr_json.js"]',
    );

    try {
      await menu.click();
      await screen.getByRole("option", "Français").click();
      await expect.poll(() => requestedFrench).toBe(true);
      await expect(html).toHaveAttribute("lang", "en");
      await expect(frenchScript).toHaveCount(1);

      await menu.click();
      await screen.getByRole("option", "한국어").click();
      await expect(html).toHaveAttribute("lang", "ko");

      releaseFrench();
      // The chunk loader removes the script when it handles the failed request.
      await expect(frenchScript).toHaveCount(0);
      await expect(screen.getByText(failedMessage)).toHaveCount(0);
      await expect(screen.getByRole("combobox", "언어")).toHaveText("한국어");
      await expect(screen.getByRole("button", "Delino로 로그인")).toBeVisible();
      await expect(html).toHaveAttribute("lang", "ko");
      expect(
        await browser.evaluate(() => localStorage.getItem("delino.language")),
      ).toBe("ko");
      await app.screenshot("korean-after-failed-french-catalog");
    } finally {
      releaseFrench();
    }
  });

  test("shows retry guidance once when the latest load fails", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() =>
      localStorage.setItem("delino.language", "en"),
    );
    await browser.route(frenchCatalog, (route) => route.abort());
    await app.open("/");

    const menu = screen.getByRole("combobox", "Language");
    await menu.click();
    await screen.getByRole("option", "Français").click();

    const retry = screen.getByText(failedMessage);
    await expect(retry).toBeVisible();
    await expect(retry).toHaveCount(1);
    await expect(menu).toHaveText("English");
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(browser.locator("html")).toHaveAttribute("lang", "en");
    expect(
      await browser.evaluate(() => localStorage.getItem("delino.language")),
    ).toBe("en");
    await app.screenshot("retry-after-failed-current-catalog");
  });
});
