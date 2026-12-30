// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import en from "../i18n/messages/en.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { Translator } from "delino-i18n";
import { formatCredits } from "../src/money.ts";
import type {} from "./billing-credit-grants.fixture.tsx";
import { GRANT_CREATE_TIME, GRANT_EXPIRE_TIME } from "./credit-grant-times.ts";

const catalogs = { en, fr, ja, ko, "zh-Hans": zhHans };

describe("credit grant amounts", () => {
  for (const [lang, width] of [
    ["en", 1280],
    ["en", 320],
    ["fr", 320],
    ["ja", 320],
    ["ko", 320],
    ["zh-Hans", 320],
  ] as const) {
    test(`keeps a 10,000,000 credit grant inside its row at ${width} px in ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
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
      await app.open("/billing-credit-grants");
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);
      const list = screen.getByRole("list", catalogs[lang]["credit.list"]);
      await expect(list.getByRole("listitem")).toBeVisible();
      const amount = formatCredits(
        10_000_000_000n,
        new Translator(lang, catalogs[lang], en),
      );
      await expect(list).toContainText(amount);
      // The first date is the date the credit was added, in every language.
      await expect(list).toContainText(
        catalogs[lang]["credit.dates"].split("{bought}")[0]!,
      );
      if (lang === "en") {
        // The app shows dates in the browser zone, so format them there.
        const [bought, expires] = await browser.evaluate(
          (times) =>
            times.map((time) =>
              new Date(time).toLocaleDateString("en", { dateStyle: "medium" }),
            ),
          [GRANT_CREATE_TIME, GRANT_EXPIRE_TIME],
        );
        await expect(list).toContainText(
          `Credit added ${bought} · Expires ${expires}`,
        );
      }

      // Every line box of the message and the page itself stay inside the
      // list, which clips its overflow. The formatted amount appears twice.
      const layout = () =>
        browser.evaluate((amount) => {
          const list = document.querySelector<HTMLElement>("ul.list")!;
          const bounds = list.getBoundingClientRect();
          const message = list.querySelector<HTMLElement>(".amount")!;
          const range = document.createRange();
          range.selectNodeContents(message);
          const lines = [...range.getClientRects()];
          const lineHeight = parseFloat(getComputedStyle(message).lineHeight);
          const probe = document.createElement("span");
          probe.className = "amount";
          document.body.append(probe);
          const probeWhiteSpace = getComputedStyle(probe).whiteSpace;
          probe.remove();
          return {
            inside: lines.every(
              (rect) =>
                rect.left >= bounds.left - 0.5 &&
                rect.right <= bounds.right + 0.5,
            ),
            listClipped: list.scrollWidth > list.clientWidth,
            pageScrolls:
              document.documentElement.scrollWidth >
              document.documentElement.clientWidth,
            amountCount: (message.textContent ?? "").split(amount).length - 1,
            wrapped: message.getBoundingClientRect().height > lineHeight * 1.5,
            probeWhiteSpace,
          };
        }, amount);

      const result = await layout();
      expect(result.inside).toBe(true);
      expect(result.listClipped).toBe(false);
      expect(result.pageScrolls).toBe(false);
      expect(result.amountCount).toBe(2);
      // The English desktop control stays on one line; a plain `.amount`
      // field keeps `white-space: nowrap`.
      if (width === 1280) expect(result.wrapped).toBe(false);
      expect(result.probeWhiteSpace).toBe("nowrap");
      await browser.evaluate(() => {
        document.querySelector("ul.list")!.scrollIntoView({ block: "center" });
        return null;
      });
      await app.screenshot(`credit-grant-${lang}-${width}px`);
    });
  }
});
