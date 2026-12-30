// SPDX-License-Identifier: Apache-2.0
import { type Browser, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { seedFixtureSession } from "./fixture-session.ts";

// Rsbuild serves target catalogs as separate async chunks in development.
const koreanCatalog = "**/i18n_messages_ko_json.js";
const japaneseCatalog = "**/i18n_messages_ja_json.js";

// The app has no observable settle signal for a superseded load. Wait until
// the chunk loader removes the Korean script, then flush two frames so the
// load continuation (and any state it would wrongly apply) has run.
async function waitForKoreanCatalogToSettle(browser: Browser) {
  await expect(
    browser.locator('script[src$="/i18n_messages_ko_json.js"]'),
  ).toHaveCount(0);
  await browser.evaluate(async () => {
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    return null;
  });
}

test("keeps the latest language choice during a catalog load", async ({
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
  await seedFixtureSession(browser, app.baseUrl);
  await app.open("/");
  const menu = screen.getByRole("combobox", "Language");
  const html = browser.locator("html");
  const storedLanguage = () =>
    browser.evaluate(
      () =>
        JSON.parse(localStorage.getItem("delino.language.selection") ?? "null")
          ?.lang ?? null,
    );

  try {
    await menu.click();
    await screen.getByRole("option", "한국어").click();
    await expect.poll(() => requestedKorean).toBe(true);
    await expect(html).toHaveAttribute("lang", "en");
    expect(await storedLanguage()).toBe(null);

    await menu.click();
    await screen.getByRole("option", "English").click();
    await expect.poll(storedLanguage).toBe("en");

    const response = browser.waitForResponse(koreanCatalog);
    releaseKorean();
    await (await response).body();
    await waitForKoreanCatalogToSettle(browser);
    await expect(menu).toHaveText("English");
    await expect(html).toHaveAttribute("lang", "en");
    expect(await storedLanguage()).toBe("en");
  } finally {
    releaseKorean();
  }

  await browser.reload();
  await expect(html).toHaveAttribute("lang", "en");
  await expect(
    screen.getByRole("link", "Billing accounts", { exact: true }),
  ).toBeVisible();
  expect(await storedLanguage()).toBe("en");
  await app.screenshot("english-after-reload");
  await menu.click();
  await expect(screen.getByRole("option", "English")).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await app.screenshot("english-language-menu");
  await screen.getByRole("option", "한국어").click();

  const koreanMenu = screen.getByRole("combobox", "언어");
  await expect(koreanMenu).toHaveText("한국어");
  await expect(html).toHaveAttribute("lang", "ko");
  expect(await storedLanguage()).toBe("ko");

  let rejectedJapanese = false;
  await browser.route(japaneseCatalog, async (route) => {
    await route.abort();
    rejectedJapanese = true;
  });
  await koreanMenu.click();
  await screen.getByRole("option", "日本語").click();
  await expect.poll(() => rejectedJapanese).toBe(true);
  await expect(koreanMenu).toHaveText("한국어");
  await expect(html).toHaveAttribute("lang", "ko");
  expect(await storedLanguage()).toBe("ko");
  // The failure is announced in the working language (Korean).
  const failure = browser.locator('[role="alert"].topbar-language-error');
  await expect(failure).toHaveText("日本語을(를) 불러오지 못했습니다.");
  await app.screenshot("japanese-catalog-failed");

  // On a narrow viewport the notice stays inside the window.
  await browser.setViewport({ width: 320, height: 700 });
  const bounds = await browser.evaluate(() => {
    const rect = document
      .querySelector(".topbar-language-error")
      ?.getBoundingClientRect();
    return rect
      ? { left: rect.left, right: rect.right, width: window.innerWidth }
      : null;
  });
  expect(bounds).not.toBeNull();
  expect(bounds!.left).toBeGreaterThanOrEqual(0);
  expect(bounds!.right).toBeLessThanOrEqual(bounds!.width);
  await app.screenshot("japanese-catalog-failed-narrow");
  await browser.setViewport({ width: 1280, height: 720 });

  // A later successful selection clears the notice.
  await koreanMenu.click();
  await screen.getByRole("option", "English").click();
  await expect(screen.getByRole("combobox", "Language")).toHaveText("English");
  await expect(html).toHaveAttribute("lang", "en");
  await expect(failure).toHaveCount(0);
  expect(await storedLanguage()).toBe("en");
});
