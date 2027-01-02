// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { Translator } from "delino-i18n";
import { formatCredits } from "../src/money.ts";
import type {} from "./billing-credit-grants.fixture.tsx";
import { GRANT_CREATE_TIME, GRANT_EXPIRE_TIME } from "./credit-grant-times.ts";

const catalogs = {
  de,
  en,
  es,
  fr,
  ja,
  ko,
  "pt-BR": ptBR,
  "zh-Hans": zhHans,
};

/** 10,000,000 credits in micro-USD; one credit is 1,000 micro-USD. */
const ORIGINAL_MICROS = 10_000_000_000n;
/** The first grant keeps 0.99% of its credit. */
const SMALL_REMAINING_MICROS = 99_000_000n;
/** The second grant keeps 99.99999999% of its credit. */
const NEARLY_FULL_REMAINING_MICROS = 9_999_999_999n;
const TRACK_PX = 140;
const SMALL_SHARE = 0.0099;
const NEARLY_FULL_SHARE = 9_999_999_999 / 10_000_000_000;

describe("credit grant amounts and progress", () => {
  for (const lang of Object.keys(catalogs) as (keyof typeof catalogs)[]) {
    for (const width of [1280, 320] as const) {
      test(`keeps a 10,000,000 credit grant and its fractional share at ${width} px in ${lang}`, async ({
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
        const messages = catalogs[lang];
        const text = new Translator(lang, messages, en);
        const list = screen.getByRole("list", messages["credit.list"]);
        const rows = list.getByRole("listitem");
        await expect(rows).toHaveCount(2);
        const original = formatCredits(ORIGINAL_MICROS, text);
        const small = formatCredits(SMALL_REMAINING_MICROS, text);
        const nearlyFull = formatCredits(NEARLY_FULL_REMAINING_MICROS, text);
        await expect(rows.nth(0)).toContainText(small);
        await expect(rows.nth(0)).toContainText(original);
        await expect(rows.nth(1)).toContainText(nearlyFull);
        await expect(rows.nth(1)).toContainText(original);
        // The first date is the date the credit was added, in every language.
        await expect(list).toContainText(
          messages["credit.dates"].split("{bought}")[0]!,
        );
        await expect(rows.nth(0)).toContainText("txn_big_1");
        await expect(rows.nth(1)).toContainText("txn_big_2");
        if (lang === "en") {
          // The app shows times in the browser zone, so format them there.
          const [bought, expires] = await browser.evaluate(
            (times) =>
              times.map((time) => {
                const date = new Date(time);
                const text = date.toLocaleString("en", {
                  dateStyle: "medium",
                  timeStyle: "short",
                });
                const zone = new Intl.DateTimeFormat("en", {
                  timeZoneName: "short",
                })
                  .formatToParts(date)
                  .find((part) => part.type === "timeZoneName")?.value;
                return zone === undefined ? text : `${text} ${zone}`;
              }),
            [GRANT_CREATE_TIME, GRANT_EXPIRE_TIME],
          );
          await expect(list).toContainText(
            `Credit added ${bought} · Expires ${expires}`,
          );
        }

        // Every line box of each message and the page itself stay inside the
        // list, which clips its overflow.
        const layout = () =>
          browser.evaluate(() => {
            const list = document.querySelector<HTMLElement>("ul.list")!;
            const bounds = list.getBoundingClientRect();
            const range = document.createRange();
            const messages = [...list.querySelectorAll<HTMLElement>(".amount")];
            const lineHeight = parseFloat(
              getComputedStyle(messages[0]!).lineHeight,
            );
            const probe = document.createElement("span");
            probe.className = "amount";
            document.body.append(probe);
            const probeWhiteSpace = getComputedStyle(probe).whiteSpace;
            probe.remove();
            return {
              messages: messages.map((message) => {
                range.selectNodeContents(message);
                return {
                  inside: [...range.getClientRects()].every(
                    (rect) =>
                      rect.left >= bounds.left - 0.5 &&
                      rect.right <= bounds.right + 0.5,
                  ),
                  wrapped:
                    message.getBoundingClientRect().height > lineHeight * 1.5,
                };
              }),
              listClipped: list.scrollWidth > list.clientWidth,
              pageScrolls:
                document.documentElement.scrollWidth >
                document.documentElement.clientWidth,
              probeWhiteSpace,
            };
          });

        const result = await layout();
        expect(result.messages).toHaveLength(2);
        for (const message of result.messages) {
          expect(message.inside).toBe(true);
        }
        expect(result.listClipped).toBe(false);
        expect(result.pageScrolls).toBe(false);
        // The English desktop control stays on one line; a plain `.amount`
        // field keeps `white-space: nowrap`.
        if (width === 1280 && lang === "en") {
          expect(result.messages.map((message) => message.wrapped)).toEqual([
            false,
            false,
          ]);
        }
        expect(result.probeWhiteSpace).toBe("nowrap");

        // The 0.99% share draws about 1.39 pixels of the 140-pixel track, and
        // the 99.99999999% share fills the track without integer truncation.
        const bars = await browser.evaluate(() =>
          [
            ...document.querySelectorAll<HTMLElement>(
              "ul.list .grant-bar-track",
            ),
          ].map((track) => ({
            track: track.getBoundingClientRect().width,
            fill: track
              .querySelector<HTMLElement>(".grant-bar-fill")!
              .getBoundingClientRect().width,
          })),
        );
        expect(bars).toHaveLength(2);
        const [smallBar, nearlyFullBar] = bars;
        expect(smallBar!.track).toBeCloseTo(TRACK_PX, 0);
        expect(nearlyFullBar!.track).toBeCloseTo(TRACK_PX, 0);
        expect(smallBar!.fill).toBeCloseTo(smallBar!.track * SMALL_SHARE, 1);
        expect(smallBar!.fill).toBeGreaterThan(1);
        expect(nearlyFullBar!.fill).toBeCloseTo(
          nearlyFullBar!.track * NEARLY_FULL_SHARE,
          1,
        );

        await browser.evaluate(() => {
          document
            .querySelector("ul.list")!
            .scrollIntoView({ block: "center" });
          return null;
        });
        await app.screenshot(`credit-grant-${lang}-${width}px`);
      });
    }
  }
});
