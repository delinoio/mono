// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import {
  ENROLLMENT_DEVICE_COLLISION_FIXTURE,
  FIRST_COLLIDING_DEVICE_ID,
  FIRST_PENDING_TOKEN_ID,
  SECOND_COLLIDING_DEVICE_ID,
  SECOND_PENDING_TOKEN_ID,
} from "../../products/ownsand/e2e/enrollment-device-collision-fixture.ts";

type IdentifierRowGeometry = {
  found: boolean;
  documentFits: boolean;
  codeFitsRow: boolean;
  textFitsMain: boolean;
  textFitsRow: boolean;
};

function measureIdentifierRow(
  browser: Browser,
  id: string,
): Promise<IdentifierRowGeometry> {
  return browser.evaluate((value): IdentifierRowGeometry => {
    const code = Array.from(document.querySelectorAll("code")).find(
      (candidate) => candidate.textContent === value,
    );
    const row = code?.closest("li");
    const main = row?.querySelector<HTMLElement>(".list-main");
    if (!code || !row || !main) {
      return {
        found: false,
        documentFits: false,
        codeFitsRow: false,
        textFitsMain: false,
        textFitsRow: false,
      };
    }
    const fits = (inner: DOMRect, outer: DOMRect) =>
      inner.width > 0 &&
      inner.height > 0 &&
      inner.left >= outer.left - 0.5 &&
      inner.right <= outer.right + 0.5 &&
      inner.top >= outer.top - 0.5 &&
      inner.bottom <= outer.bottom + 0.5;
    const rowBox = row.getBoundingClientRect();
    const mainBox = main.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(main);
    const textBoxes = Array.from(range.getClientRects()).filter(
      (box) => box.width > 0 && box.height > 0,
    );
    const documentElement = document.documentElement;
    return {
      found: true,
      documentFits: documentElement.scrollWidth <= documentElement.clientWidth,
      codeFitsRow: fits(code.getBoundingClientRect(), rowBox),
      textFitsMain: textBoxes.every((box) => fits(box, mainBox)),
      textFitsRow: textBoxes.every((box) => fits(box, rowBox)),
    };
  }, id);
}

const collisionPage = test.extend<{
  openTokens(language: string): Promise<void>;
}>({
  openTokens: async ({ app, browser }, use) => {
    await use(async (language) => {
      await browser.setViewport({ width: 390, height: 844 });
      await app.open("/");
      await browser.evaluate(
        ({ fixture, lang }) => {
          sessionStorage.setItem(fixture, "true");
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang, generation: 1 }),
          );
          return true;
        },
        { fixture: ENROLLMENT_DEVICE_COLLISION_FIXTURE, lang: language },
      );
      await app.open("/orgs/acme/ownsand/enrollment-tokens");
      await expect(browser.locator("html")).toHaveAttribute("lang", language);
    });
  },
});

describe("used enrollment device IDs with the same abbreviation", () => {
  for (const { language, listName } of [
    { language: "en", listName: "Enrollment tokens" },
    { language: "de", listName: "Registrierungstoken" },
  ] as const) {
    collisionPage(
      `keeps full device IDs inside their rows at compact widths in ${language}`,
      async ({ browser, openTokens, screen }) => {
        await openTokens(language);
        const list = screen.getByRole("list", listName);
        for (const id of [
          FIRST_COLLIDING_DEVICE_ID,
          SECOND_COLLIDING_DEVICE_ID,
          FIRST_PENDING_TOKEN_ID,
          SECOND_PENDING_TOKEN_ID,
        ]) {
          await expect(list.getByText(id, { exact: true })).toBeVisible();
        }
        await expect(list.getByText("0194026a…9999")).toHaveCount(0);

        for (const width of [320, 390]) {
          await browser.setViewport({ width, height: 844 });
          await waitForCompactTopBar(browser);
          for (const id of [
            FIRST_COLLIDING_DEVICE_ID,
            SECOND_COLLIDING_DEVICE_ID,
            FIRST_PENDING_TOKEN_ID,
            SECOND_PENDING_TOKEN_ID,
          ]) {
            const metrics = await measureIdentifierRow(browser, id);
            expect(metrics, `${id} at ${width} px in ${language}`).toEqual({
              found: true,
              documentFits: true,
              codeFitsRow: true,
              textFitsMain: true,
              textFitsRow: true,
            });
          }
        }
      },
    );
  }
});
