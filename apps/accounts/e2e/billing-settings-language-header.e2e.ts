// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const portugueseCatalog = "**/i18n_messages_pt-BR_json.js";

describe("billing settings language header", () => {
  for (const { lang, settings, language, nameLabel, failure } of [
    {
      lang: "de",
      settings: "Einstellungen",
      language: "Sprache",
      nameLabel: "Name des Abrechnungskontos",
      failure: "Português (Brasil) konnte nicht geladen werden.",
    },
    {
      lang: "fr",
      settings: "Paramètres",
      language: "Langue",
      nameLabel: "Nom du compte de facturation",
      failure: "Impossible de charger Português (Brasil).",
    },
  ]) {
    test(`scrolls away a top bar taller than the viewport at 320 by 180 CSS px in ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width: 320, height: 180 });
      await browser.addInitScript(
        ({ origin, language }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang: language, generation: 1 }),
            );
          }
        },
        { origin: new URL(app.baseUrl).origin, language: lang },
      );
      await app.open("/billing-settings?owner");
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);
      await screen.getByRole("link", settings).click();
      const nameField = screen.getByRole("textbox", { name: nameLabel });
      await expect(nameField).toHaveValue("Acme Robotics");

      let failed = 0;
      await browser.route(portugueseCatalog, async (route) => {
        if (++failed === 1) {
          await route.abort();
          return;
        }
        await route.continue();
      });
      await screen.getByRole("combobox", language).click();
      await screen.getByRole("option", "Português (Brasil)").click();
      const alert = browser.locator('[role="alert"].topbar-language-error');
      await expect(alert).toHaveText(failure);

      const header = await browser.evaluate(() => {
        const bar = document.querySelector(".dui-topbar")!;
        return {
          height: bar.getBoundingClientRect().height,
          viewportHeight: window.innerHeight,
        };
      });
      expect(header.height).toBeGreaterThan(header.viewportHeight);

      await nameField.focus();
      await browser.keyboard.press("Tab");
      const focused = await browser.evaluate(() => {
        const active = document.activeElement;
        if (!(active instanceof HTMLElement)) {
          throw new Error("No element has focus after Tab.");
        }
        const rect = active.getBoundingClientRect();
        return {
          id: active.id,
          top: rect.top,
          bottom: rect.bottom,
          viewportHeight: window.innerHeight,
        };
      });
      expect(focused.id).toBe("name-title-save");
      expect(focused.top).toBeGreaterThanOrEqual(0);
      expect(focused.bottom).toBeLessThanOrEqual(focused.viewportHeight + 0.5);

      const scrolled = await browser.evaluate(() => {
        window.scrollTo(0, document.documentElement.scrollHeight);
        const bar = document.querySelector(".dui-topbar")!;
        const hits = [0.25, 0.5, 0.75].map((fraction) => {
          const x = Math.floor(window.innerWidth * fraction);
          const element = document.elementFromPoint(x, window.innerHeight - 1);
          return {
            exists: element !== null,
            inTopBar: element?.closest(".dui-topbar") !== null,
          };
        });
        return {
          headerBottom: bar.getBoundingClientRect().bottom,
          scrollY: window.scrollY,
          maxScroll: document.documentElement.scrollHeight - window.innerHeight,
          hits,
        };
      });
      expect(scrolled.scrollY).toBeGreaterThan(0);
      expect(scrolled.scrollY).toBeCloseTo(scrolled.maxScroll, 0);
      expect(scrolled.headerBottom).toBeLessThanOrEqual(0.5);
      expect(scrolled.hits).toEqual([
        { exists: true, inTopBar: false },
        { exists: true, inTopBar: false },
        { exists: true, inTopBar: false },
      ]);
      await app.screenshot(`billing-settings-language-header-${lang}`);
    });
  }
});
