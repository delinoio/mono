// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";

const SETTINGS = "/orgs/acme/ownsand/settings";

type SummaryCell = {
  term: string;
  value: string;
  termFits: boolean;
  valueFits: boolean;
};

type SummaryLayout = {
  found: boolean;
  documentFits: boolean;
  sideBySide: boolean;
  cells: SummaryCell[];
};

/**
 * Measures the billing summary strip. Text can extend past its cell even when
 * the grid clips it, so each text range checks against the cell box.
 */
function billingSummaryLayout(browser: Browser): Promise<SummaryLayout> {
  return browser.evaluate(() => {
    const strip = document.querySelector(".billing-summary-strip");
    if (!(strip instanceof HTMLElement)) {
      return {
        found: false,
        documentFits: false,
        sideBySide: false,
        cells: [],
      };
    }
    const doc = document.documentElement;
    const isInside = (inner: DOMRect, outer: DOMRect) =>
      inner.width > 0 &&
      inner.height > 0 &&
      inner.left >= outer.left - 0.5 &&
      inner.right <= outer.right + 0.5 &&
      inner.top >= outer.top - 0.5 &&
      inner.bottom <= outer.bottom + 0.5;
    const textRects = (element: Element): DOMRect[] => {
      const range = document.createRange();
      range.selectNodeContents(element);
      return Array.from(range.getClientRects()).filter(
        (rect) => rect.width > 0 && rect.height > 0,
      );
    };
    const cells = Array.from(strip.children).filter(
      (child): child is HTMLElement => child instanceof HTMLElement,
    );
    const boxes = cells.map((cell) => cell.getBoundingClientRect());
    return {
      found: true,
      documentFits: doc.scrollWidth <= doc.clientWidth,
      sideBySide:
        boxes.length === 3 &&
        boxes.every(
          (box, index) =>
            box.width > 0 &&
            (index === 0 || box.left >= boxes[index - 1]!.right - 0.5),
        ),
      cells: cells.map((cell, index) => {
        const term = cell.querySelector("dt");
        const value = cell.querySelector("dd");
        const box = boxes[index]!;
        const termRects = term ? textRects(term) : [];
        const valueRects = value ? textRects(value) : [];
        return {
          term: term?.textContent?.trim() ?? "",
          value: value?.textContent?.trim() ?? "",
          termFits:
            termRects.length > 0 &&
            termRects.every((rect) => isInside(rect, box)),
          valueFits:
            valueRects.length > 0 &&
            valueRects.every((rect) => isInside(rect, box)),
        };
      }),
    };
  });
}

describe("billing summary layout", () => {
  for (const width of [901, 920]) {
    test(`keeps enlarged German labels inside their cells at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open(SETTINGS);
      await screen.getByRole("radio", "Billing & Usage").tap();
      await screen.getByRole("combobox", "Language").tap();
      await screen.getByRole("option", "Deutsch").tap();
      await expect(
        screen.getByText("Abrechnungskonto", { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByText("Kontostand", { exact: true }),
      ).toBeVisible();

      for (const rootPx of [16, 28, 32]) {
        await browser.evaluate(async (size) => {
          document.documentElement.style.fontSize = `${size}px`;
          await new Promise(requestAnimationFrame);
          return null;
        }, rootPx);
        const layout = await billingSummaryLayout(browser);
        const context = `${width} px viewport with ${rootPx} px root font`;
        expect(layout.found, context).toBe(true);
        expect(layout.documentFits, context).toBe(true);
        expect(layout.sideBySide, context).toBe(true);
        expect(layout.cells.length, context).toBe(3);
        expect(layout.cells[0], context).toEqual({
          term: "Abrechnungskonto",
          value: "Acme Robotics billing",
          termFits: true,
          valueFits: true,
        });
        expect(layout.cells[1]?.term, context).toBe("Kontostand");
        expect(layout.cells[2]?.term.startsWith("Kosten für "), context).toBe(
          true,
        );
        for (const cell of layout.cells) {
          expect(cell.value.length, `${context}: ${cell.term}`).toBeGreaterThan(
            0,
          );
          expect(cell.termFits, `${context}: ${cell.term}`).toBe(true);
          expect(cell.valueFits, `${context}: ${cell.term}`).toBe(true);
        }
      }
    });
  }
});
