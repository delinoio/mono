// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { newUser, signIn } from "../../../../../scripts/dev/e2e-api/session.ts";

import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";

async function openMembership(browser: Browser) {
  const user = await newUser();
  if (!user.organizationId) throw new Error("Missing SandRun fixture");
  await signIn(browser, user);
  return user.organizationId;
}

describe("organization picker", () => {
  test("lists the signed-in user's Accounts grant", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await openMembership(browser);
    await app.open("/");
    await expect(screen.getByRole("link", /org Owner/)).toHaveAttribute(
      "href",
      new RegExp(organizationId),
    );
  });
  test("keeps the last-used organization after an unavailable bookmark", async ({
    app,
    browser,
    screen,
  }) => {
    const organizationId = await openMembership(browser);
    await app.open("/");
    await expect(screen.getByRole("link", /org Owner/)).toBeVisible();
    const unavailable = (await newUser()).organizationId;
    if (!unavailable) throw new Error("Missing other membership");
    await screen.getByRole("link", /org/).tap();
    await expect(browser).toHaveURL(
      new RegExp(`/orgs/${organizationId}/sessions$`),
    );
    await expect(
      screen.getByRole("heading", "Sessions", { level: 1 }),
    ).toBeVisible();

    await app.open(`/orgs/${unavailable}/sessions`);

    await expect(
      screen.getByText(
        "You no longer have access to that organization. Select another one.",
      ),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/");
    await expect(
      screen.getByRole("list", "Organizations").getByRole("link").first(),
    ).toContainText(/org.*Last used/);
  });

  test("clears the last-used organization when it is unavailable", async ({
    app,
    browser,
    screen,
  }) => {
    await openMembership(browser);
    await app.open("/");
    await expect(screen.getByRole("link", /org Owner/)).toBeVisible();
    const unavailable = (await newUser()).organizationId;
    if (!unavailable) throw new Error("Missing other membership");
    await browser.evaluate((organizationId) => {
      window.localStorage.setItem(
        "sandcrew.selected-organization",
        organizationId,
      );
      return null;
    }, unavailable);

    await app.open(`/orgs/${unavailable}/sessions`);

    await expect(
      screen.getByText(
        "You no longer have access to that organization. Select another one.",
      ),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/");
    await expect(
      await browser.evaluate(() =>
        window.localStorage.getItem("sandcrew.selected-organization"),
      ),
    ).toEqual(null);
  });
});

describe("localized account navigation", () => {
  for (const [lang, messages] of Object.entries({
    en,
    de,
    fr,
    es,
    "pt-BR": ptBR,
  })) {
    test(`keeps the ${lang} account controls reachable at 320 px`, async ({
      app,
      browser,
      screen,
    }) => {
      const organizationId = await openMembership(browser);
      await app.open("/");
      await expect(screen.getByRole("link", /org Owner/)).toBeVisible();
      await browser.evaluate((language) => {
        localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang: language, generation: 1 }),
        );
        return null;
      }, lang);
      await browser.setViewport({ width: 320, height: 720 });

      for (const [page, path] of [
        ["picker", "/"],
        ["organization", `/orgs/${organizationId}/sessions`],
      ]) {
        await app.open(path);

        const language = screen.getByRole(
          "combobox",
          messages["common.language"],
        );
        const settings = screen.getByRole(
          "link",
          messages["shell.accountSettings"],
        );
        const signOut = screen.getByRole("button", messages["shell.signOut"]);
        await expect(language).toBeVisible();
        await expect(settings).toHaveAttribute(
          "href",
          "https://accounts.delino.io",
        );
        await expect(signOut).toBeVisible();
        if (page === "organization") {
          await expect(
            screen.getByRole("combobox", messages["shell.organization"]),
          ).toBeVisible();
        }

        expect(
          await browser.evaluate(() => ({
            viewportWidth: window.innerWidth,
            pageOverflow:
              document.documentElement.scrollWidth -
              document.documentElement.clientWidth,
          })),
        ).toEqual({ viewportWidth: 320, pageOverflow: 0 });
        await app.screenshot(`account-controls-${lang}-${page}`);

        await browser.keyboard.press("Tab"); // App switcher
        await browser.keyboard.press("Tab"); // Brand link
        if (page === "organization") await browser.keyboard.press("Tab"); // Organization switcher
        await browser.keyboard.press("Tab");
        await expect(language).toBeFocused();
        await browser.keyboard.press("Enter");
        await expect(screen.getByRole("option", "English")).toBeVisible();
        await app.screenshot(`account-language-${lang}-${page}`);
        await browser.keyboard.press("Escape");
        await expect(language).toBeFocused();
        await browser.keyboard.press("Tab");
        await expect(settings).toBeFocused();
        await browser.keyboard.press("Tab");
        await expect(signOut).toBeFocused();
      }
    });
  }
});

describe("account navigation at intermediate widths", () => {
  // The widths start at the first one above the compact query and cover the
  // desktop range where the German labels are widest compared to the bar.
  const WIDTHS = [761, 800, 900, 1024, 1280];

  /** Measures the top bar controls against the viewport. */
  const measureTopbar = () => {
    const viewport = window.innerWidth;
    // Controls must stay inside the content viewport, which a classic
    // scrollbar makes narrower than `innerWidth`.
    const contentWidth = document.documentElement.clientWidth;
    const controls = Array.from(
      document.querySelectorAll<HTMLElement>(
        ".topbar .brand, .topbar .org-switcher, .topbar .language-select, .topbar-links a, .topbar-links button",
      ),
    );
    return {
      viewport,
      pageOverflow:
        document.documentElement.scrollWidth -
        document.documentElement.clientWidth,
      hasControls: controls.length >= 5,
      outside: controls
        .filter((control) => {
          const box = control.getBoundingClientRect();
          return box.left < 0 || box.right > contentWidth;
        })
        .map((control) => control.className || control.tagName),
    };
  };

  for (const [lang, messages] of Object.entries({ en, de })) {
    test(`keeps every ${lang} top bar control inside the viewport from 761 px`, async ({
      app,
      browser,
      screen,
    }) => {
      const organizationId = await openMembership(browser);
      await app.open("/");
      await expect(screen.getByRole("link", /org Owner/)).toBeVisible();
      await browser.evaluate((language) => {
        localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang: language, generation: 1 }),
        );
        return null;
      }, lang);
      await app.open(`/orgs/${organizationId}/sessions`);
      await expect(
        screen.getByRole("combobox", messages["shell.organization"]),
      ).toBeVisible();

      for (const width of WIDTHS) {
        await browser.setViewport({ width, height: 720 });
        if (width === 761) await app.screenshot(`topbar-${lang}-761`);
        const measured = await browser.evaluate(measureTopbar);
        expect(measured).toEqual({
          viewport: width,
          pageOverflow: 0,
          hasControls: true,
          outside: [],
        });
      }

      await browser.setViewport({ width: 761, height: 720 });
      const language = screen.getByRole(
        "combobox",
        messages["common.language"],
      );
      const settings = screen.getByRole(
        "link",
        messages["shell.accountSettings"],
      );
      const signOut = screen.getByRole("button", messages["shell.signOut"]);
      await browser.keyboard.press("Tab"); // App switcher
      await browser.keyboard.press("Tab"); // Brand link
      await browser.keyboard.press("Tab"); // Organization switcher
      await browser.keyboard.press("Tab");
      await expect(language).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(settings).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(signOut).toBeFocused();
    });
  }
});

describe("Web Push language", () => {
  test("stores the effective language for the worker when the console language changes", async ({
    app,
    browser,
    screen,
  }) => {
    await openMembership(browser);
    await app.open("/");
    await expect(screen.getByRole("link", /org Owner/)).toBeVisible();
    const readStoredLanguage = () =>
      browser.evaluate(
        () =>
          new Promise<string>((resolve, reject) => {
            const open = indexedDB.open("sandcrew-notifications");
            open.onerror = () => reject(open.error);
            open.onsuccess = () => {
              const db = open.result;
              const transaction = db.transaction("preferences");
              const request = transaction
                .objectStore("preferences")
                .get("language");
              transaction.oncomplete = () => {
                db.close();
                resolve(request.result);
              };
              transaction.onabort = () => {
                db.close();
                reject(transaction.error);
              };
            };
          }),
      );

    expect(await readStoredLanguage()).toBe("en");

    await screen.getByRole("combobox", en["common.language"]).tap();
    await screen.getByRole("option", "한국어").tap();
    await expect(
      screen.getByRole("combobox", ko["common.language"]),
    ).toBeEnabled();

    await expect(screen.getByRole("region", "알림")).toHaveCount(0);
    await expect(screen.getByRole("region", "Notifications")).toHaveCount(0);
    expect(await readStoredLanguage()).toBe("ko");
  });
});

describe("session list", () => {
  test("shows the empty state", async ({ app, browser, screen }) => {
    await app.open(`/orgs/${await openMembership(browser)}/sessions`);

    await expect(screen.getByText("You have no sessions yet")).toBeVisible();
  });
});

describe("organization settings", () => {
  test("translates both organization settings steppers and retains edits", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${await openMembership(browser)}/settings/organization`;
    await app.open(path);

    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").tap();

    const decreasePause = screen.getByRole(
      "button",
      "Diminuer le délai de mise en pause",
    );
    const increasePause = screen.getByRole(
      "button",
      "Augmenter le délai de mise en pause",
    );
    const decreaseRetention = screen.getByRole(
      "button",
      "Diminuer la durée de conservation",
    );
    const increaseRetention = screen.getByRole(
      "button",
      "Augmenter la durée de conservation",
    );
    await expect(decreasePause).toHaveCount(1);
    await expect(increasePause).toHaveCount(1);
    await expect(decreaseRetention).toHaveCount(1);
    await expect(increaseRetention).toHaveCount(1);
    await increasePause.tap();
    await decreaseRetention.tap();
    await expect(
      screen.getByLabel("Délai de mise en pause en minutes"),
    ).toHaveValue("11");
    await expect(
      screen.getByLabel("Durée de conservation en jours"),
    ).toHaveValue("29");
    await app.screenshot("organization-settings-french-steppers");

    await screen.getByRole("combobox", "Langue").tap();
    await screen.getByRole("option", "English").tap();

    const pauseDelay = screen.getByLabel("Pause delay in minutes");
    const retention = screen.getByLabel("Retention in days");
    await expect(pauseDelay).toHaveValue("11");
    await expect(retention).toHaveValue("29");
    const englishDecreasePause = screen.getByRole(
      "button",
      "Decrease pause delay",
    );
    const englishIncreasePause = screen.getByRole(
      "button",
      "Increase pause delay",
    );
    const englishDecreaseRetention = screen.getByRole(
      "button",
      "Decrease retention days",
    );
    const englishIncreaseRetention = screen.getByRole(
      "button",
      "Increase retention days",
    );
    await expect(englishDecreasePause).toHaveCount(1);
    await expect(englishIncreasePause).toHaveCount(1);
    await expect(englishDecreaseRetention).toHaveCount(1);
    await expect(englishIncreaseRetention).toHaveCount(1);
    await englishDecreasePause.tap();
    await englishIncreaseRetention.tap();
    await expect(pauseDelay).toHaveValue("10");
    await expect(retention).toHaveValue("30");
  });

  test("saves one day of paused-session retention", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${await openMembership(browser)}/settings/organization`;
    await app.open(path);

    await screen.getByLabel("Retention in days").fill("1");
    await screen.getByRole("button", "Save settings").tap();

    await expect(
      screen.getByRole("region", "Notifications").getByText("Settings saved"),
    ).toBeVisible();
    await app.open(path);
    await expect(screen.getByLabel("Retention in days")).toHaveValue("1");
  });

  test("keeps invalid organization durations visible until corrected", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${await openMembership(browser)}/settings/organization`;
    await app.open(path);
    const delay = screen.getByLabel("Pause delay in minutes");
    const days = screen.getByLabel("Retention in days");
    const save = screen.getByRole("button", "Save settings");
    const durations = screen.getByRole("region", "Pause and retention");
    const pauseError = durations.getByText(
      "Enter a whole number of minutes from 1 to 1,440.",
    );
    const retentionError = durations.getByText(
      "Enter a whole number of days from 1 to 365.",
    );

    await delay.fill("1.5");
    await browser.keyboard.press("Tab");
    await expect(delay).toHaveValue("1.5");
    await expect(pauseError).toBeVisible();
    await days.fill("366");
    await browser.keyboard.press("Enter");
    await expect(days).toHaveValue("366");
    await expect(retentionError).toBeVisible();
    await expect(
      screen.getByRole("region", "Notifications").getByText("Settings saved"),
    ).toHaveCount(0);

    await delay.fill("7");
    await days.fill("17");
    await save.tap();
    await expect(
      screen.getByRole("region", "Notifications").getByText("Settings saved"),
    ).toBeVisible();
    await app.open(path);
    await expect(delay).toHaveValue("7");
    await expect(days).toHaveValue("17");
    await expect(save).toBeDisabled();
  });

  test("formats pause delay validation bounds in the selected language", async ({
    app,
    browser,
    screen,
  }) => {
    const path = `/orgs/${await openMembership(browser)}/settings/organization`;
    await app.open(path);
    await screen.getByRole("combobox", "Language").tap();
    await screen.getByRole("option", "Français").tap();
    await screen.getByLabel("Délai de mise en pause en minutes").fill("");
    await screen.getByRole("button", "Enregistrer les paramètres").tap();

    await expect(
      screen
        .getByRole("region", "Mise en pause et conservation")
        .getByText(
          /^Saisissez un nombre entier de minutes compris entre 1 et 1\u202f440\.$/,
        ),
    ).toBeVisible();
    await app.screenshot("pause-delay-validation-fr");

    await screen.getByRole("combobox", "Langue").tap();
    await screen.getByRole("option", "English").tap();
    const englishError = screen
      .getByRole("region", "Pause and retention")
      .getByText("Enter a whole number of minutes from 1 to 1,440.");
    await expect(englishError).toBeVisible();
    await screen.getByRole("button", "Save settings").tap();
    await expect(englishError).toBeVisible();
  });
});
