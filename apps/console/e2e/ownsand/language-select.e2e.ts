// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("ownsand");

const koreanCatalog = "**/*i18n_messages_ko_json.js";
const frenchCatalog = "**/*i18n_messages_fr_json.js";
const failedMessage = "The language could not be loaded. Try again.";
const acmeSandboxes = "/orgs/0193a000-0000-7000-8000-000000000001/sandboxes";

function storedLanguage(browser: Browser) {
  return browser.evaluate(
    () =>
      JSON.parse(localStorage.getItem("delino.language.selection") ?? "null")
        ?.lang ?? null,
  );
}

async function waitForKoreanCatalogToSettle(browser: Browser) {
  await expect(
    browser.locator('script[src$="i18n_messages_ko_json.js"]'),
  ).toHaveCount(0);
  await browser.evaluate(async () => {
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    return null;
  });
}

async function waitForFrenchFailure(browser: Browser) {
  // The chunk loader removes the script when it handles the failed request.
  await expect(
    browser.locator('script[src$="i18n_messages_fr_json.js"]'),
  ).toHaveCount(0);
  // Let the rejection handler render its toast, if any, before sampling.
  await browser.evaluate(async () => {
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    return null;
  });
}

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

    try {
      await menu.click();
      await screen.getByRole("option", "한국어").click();
      await expect.poll(() => requestedKorean).toBe(true);
      await expect(html).toHaveAttribute("lang", "en");

      await menu.click();
      await screen.getByRole("option", "English").click();
      await expect.poll(() => storedLanguage(browser)).toBe("en");

      const response = browser.waitForResponse(koreanCatalog);
      releaseKorean();
      await (await response).body();
      await waitForKoreanCatalogToSettle(browser);
      await expect(menu).toHaveText("English");
      await expect(
        screen.getByRole("button", "Sign in with Delino"),
      ).toBeVisible();
      await expect(html).toHaveAttribute("lang", "en");
      expect(await storedLanguage(browser)).toBe("en");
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
      'script[src$="i18n_messages_fr_json.js"]',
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
      await waitForFrenchFailure(browser);
      expect(await screen.getByRole("region", "알림").count()).toBe(0);
      await expect(screen.getByRole("combobox", "언어")).toHaveText("한국어");
      await expect(screen.getByRole("button", "Delino로 로그인")).toBeVisible();
      await expect(html).toHaveAttribute("lang", "ko");
      expect(await storedLanguage(browser)).toBe("ko");
      await app.screenshot("korean-after-failed-french-catalog");
    } finally {
      releaseFrench();
    }
  });

  test("keeps Korean without a toast when French fails after an organization switch", async ({
    app,
    browser,
    screen,
  }) => {
    let releaseFrench!: () => void;
    const frenchGate = new Promise<void>((resolve) => {
      releaseFrench = resolve;
    });
    await browser.route(frenchCatalog, async (route) => {
      await frenchGate;
      await route.abort();
    });

    await browser.addInitScript(() =>
      localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: "en", generation: 1 }),
      ),
    );
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(acmeSandboxes);
    const organization = screen.getByRole("combobox", "Organization");
    const menu = screen.getByRole("combobox", "Language");
    const html = browser.locator("html");
    const frenchScript = browser.locator(
      'script[src$="i18n_messages_fr_json.js"]',
    );

    try {
      await expect(organization).toHaveText("Acme Robotics");
      await menu.click();
      await screen.getByRole("option", "Français").click();
      await expect(frenchScript).toHaveCount(1);

      await organization.click();
      await screen.getByRole("option", "Northwind Labs").click();
      await expect(organization).toHaveText("Northwind Labs");
      // The original import is still pending in the same document.
      await expect(frenchScript).toHaveCount(1);
      await expect(html).toHaveAttribute("lang", "en");
      expect(await storedLanguage(browser)).toBe("en");
      await menu.click();
      await screen.getByRole("option", "한국어").click();
      await expect(html).toHaveAttribute("lang", "ko");

      releaseFrench();
      await waitForFrenchFailure(browser);
      expect(await screen.getByRole("region", "알림").count()).toBe(0);
      await expect(screen.getByRole("combobox", "언어")).toHaveText("한국어");
      await expect(
        screen.getByRole("heading", "샌드박스", { level: 1 }),
      ).toBeVisible();
      expect(await storedLanguage(browser)).toBe("ko");
      await app.screenshot(
        "korean-after-organization-switch-and-failed-french-catalog",
      );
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
      localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang: "en", generation: 1 }),
      ),
    );
    await browser.route(frenchCatalog, (route) => route.abort());
    await app.open("/");

    const menu = screen.getByRole("combobox", "Language");
    await menu.click();
    await screen.getByRole("option", "Français").click();

    const notifications = screen.getByRole("region", "Notifications");
    const retry = notifications.getByText(failedMessage, { exact: true });
    const announcement = browser.locator('[aria-live="assertive"]');
    // Count after the delayed live announcement has copied the message.
    await expect(announcement).toContainText(failedMessage);
    expect(await retry.count()).toBe(1);
    await expect(retry).toBeVisible();
    await expect(menu).toHaveText("English");
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(browser.locator("html")).toHaveAttribute("lang", "en");
    expect(await storedLanguage(browser)).toBe("en");
    await app.screenshot("retry-after-failed-current-catalog");

    // Observe each failure on its own. The first toast expires after 5 s, so a
    // count of both toasts would depend on how long the steps above take.
    await expect(retry).toHaveCount(0, { timeout: 15_000 });
    await menu.click();
    await screen.getByRole("option", "Français").click();
    await expect(retry).toHaveCount(1);
    // The new toast slides in from below the viewport. Wait until it is at
    // its place, so the screenshot shows it.
    await expect
      .poll(() =>
        browser.evaluate(() => {
          const toast = document.querySelector(".dui-toast");
          return (
            toast !== null &&
            getComputedStyle(toast).opacity === "1" &&
            toast.getBoundingClientRect().bottom <= innerHeight - 15
          );
        }),
      )
      .toBe(true);
    await app.screenshot("retry-after-second-failed-catalog");
  });
});
