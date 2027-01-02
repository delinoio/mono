// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";

const SNAPSHOTS = "/orgs/acme/ownsand/snapshots";
const SETTINGS = "/orgs/acme/ownsand/settings";

type DescriptionLayout = {
  found: boolean;
  documentFits: boolean;
  paragraphFits: boolean;
  textFits: boolean;
  lines: number;
  text: string;
  scrollWidth: number;
  clientWidth: number;
};

/**
 * Measures the page header description against the document viewport. An
 * unbroken word can extend past the paragraph and widen the document even when
 * the paragraph box itself stays inside the viewport.
 */
function descriptionLayout(browser: Browser): Promise<DescriptionLayout> {
  return browser.evaluate(() => {
    const failed: DescriptionLayout = {
      found: false,
      documentFits: false,
      paragraphFits: false,
      textFits: false,
      lines: 0,
      text: "",
      scrollWidth: 0,
      clientWidth: 0,
    };
    const paragraph = document.querySelector<HTMLElement>(".page-header p");
    if (!paragraph) return failed;
    const doc = document.documentElement;
    const box = paragraph.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(paragraph);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    return {
      found: true,
      documentFits: doc.scrollWidth <= doc.clientWidth,
      paragraphFits: box.left >= -0.5 && box.right <= doc.clientWidth + 0.5,
      textFits:
        fragments.length > 0 &&
        fragments.every(
          (rect) => rect.left >= -0.5 && rect.right <= doc.clientWidth + 0.5,
        ),
      lines: new Set(fragments.map((rect) => Math.round(rect.top))).size,
      text: paragraph.textContent?.trim() ?? "",
      scrollWidth: doc.scrollWidth,
      clientWidth: doc.clientWidth,
    };
  });
}

async function applyRootTextSize(browser: Browser): Promise<boolean> {
  return browser.evaluate(
    () =>
      new Promise<boolean>((resolve) => {
        document.documentElement.style.fontSize = "32px";
        requestAnimationFrame(() => resolve(true));
      }),
  );
}

async function applyTextSpacing(browser: Browser): Promise<boolean> {
  return browser.evaluate(
    () =>
      new Promise<boolean>((resolve) => {
        const paragraph = document.querySelector<HTMLElement>(".page-header p");
        if (!paragraph) {
          resolve(false);
          return;
        }
        paragraph.style.letterSpacing = "0.12em";
        paragraph.style.wordSpacing = "0.16em";
        paragraph.style.lineHeight = "1.5";
        paragraph.style.marginBottom = "2em";
        requestAnimationFrame(() => resolve(true));
      }),
  );
}

describe("page header description layout", () => {
  for (const width of [320, 360]) {
    test(`wraps enlarged German page descriptions at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await browser.addInitScript(() => {
        try {
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang: "de", generation: 1 }),
          );
        } catch {
          // The initial about:blank document has no storage.
        }
      });
      await app.open(SNAPSHOTS);

      for (const page of [
        {
          name: "Snapshots",
          path: SNAPSHOTS,
          word: "Arbeitsspeicherzustand",
          ready: async () => {
            await expect(
              screen.getByRole("heading", "Snapshots", { level: 1 }),
            ).toBeVisible();
            await expect(
              screen.getByRole(
                "button",
                "Exportieren: Snapshot 0193a000…00b1",
                {
                  exact: true,
                },
              ),
            ).toBeVisible();
          },
        },
        {
          name: "Settings",
          path: SETTINGS,
          word: "Organisationsdetails",
          ready: async () => {
            await expect(
              screen.getByRole("heading", "Einstellungen", { level: 1 }),
            ).toBeVisible();
            await expect(
              screen.getByRole("radiogroup", "Update-Modus"),
            ).toBeVisible();
          },
        },
      ]) {
        await app.open(page.path);
        await page.ready();
        await expect
          .poll(() =>
            browser.evaluate(
              () => document.querySelector(".page-header p")?.textContent ?? "",
            ),
          )
          .toContain(page.word);

        expect(
          await applyRootTextSize(browser),
          `${width} px ${page.name}: root text size applied`,
        ).toBe(true);
        const enlarged = await descriptionLayout(browser);
        const enlargedContext = `${width} px ${page.name} at 32 px root font`;
        expect(enlarged.found, enlargedContext).toBe(true);
        expect(enlarged.text, enlargedContext).toContain(page.word);
        expect(
          enlarged.documentFits,
          `${enlargedContext}: document scrolls sideways (${enlarged.scrollWidth} > ${enlarged.clientWidth})`,
        ).toBe(true);
        expect(enlarged.paragraphFits, enlargedContext).toBe(true);
        expect(enlarged.textFits, enlargedContext).toBe(true);
        expect(
          enlarged.lines,
          `${enlargedContext}: description wraps`,
        ).toBeGreaterThan(1);

        expect(
          await applyTextSpacing(browser),
          `${width} px ${page.name}: text spacing applied`,
        ).toBe(true);
        const adjusted = await descriptionLayout(browser);
        const adjustedContext = `${width} px ${page.name} with adjusted text spacing`;
        expect(adjusted.found, adjustedContext).toBe(true);
        expect(
          adjusted.documentFits,
          `${adjustedContext}: document scrolls sideways (${adjusted.scrollWidth} > ${adjusted.clientWidth})`,
        ).toBe(true);
        expect(adjusted.paragraphFits, adjustedContext).toBe(true);
        expect(adjusted.textFits, adjustedContext).toBe(true);
        expect(
          adjusted.lines,
          `${adjustedContext}: description wraps`,
        ).toBeGreaterThan(1);
      }
    });
  }
});
