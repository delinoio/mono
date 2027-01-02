// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";

const SANDBOXES = "/orgs/acme/ownsand/sandboxes";

type LabelErrorLayout = {
  found: boolean;
  fieldFocused: boolean;
  documentFits: boolean;
  fieldFitsDialog: boolean;
  errorFitsDialog: boolean;
  fieldVisible: boolean;
  errorVisible: boolean;
  errorLines: number;
  errorText: string;
};

/**
 * Measures the invalid Labels field and its error against the dialog's inner
 * box and visible scroll area. An unbroken echo of the invalid line can widen
 * the field and the error past the dialog.
 */
function labelErrorLayout(browser: Browser): Promise<LabelErrorLayout> {
  return browser.evaluate(() => {
    const failed: LabelErrorLayout = {
      found: false,
      fieldFocused: false,
      documentFits: false,
      fieldFitsDialog: false,
      errorFitsDialog: false,
      fieldVisible: false,
      errorVisible: false,
      errorLines: 0,
      errorText: "",
    };
    const dialog = document.querySelector<HTMLElement>('[role="dialog"]');
    const field = dialog?.querySelector<HTMLElement>("textarea");
    const container = field?.closest<HTMLElement>(".dui-text-field");
    const error = container?.querySelector<HTMLElement>(
      ".dui-text-field-error",
    );
    if (!dialog || !field || !container || !error) return failed;
    const doc = document.documentElement;
    const dialogBox = dialog.getBoundingClientRect();
    const style = getComputedStyle(dialog);
    const contentLeft =
      dialogBox.left + dialog.clientLeft + Number.parseFloat(style.paddingLeft);
    const contentRight =
      dialogBox.left +
      dialog.clientLeft +
      dialog.clientWidth -
      Number.parseFloat(style.paddingRight);
    const visibleTop = dialogBox.top + dialog.clientTop;
    const visibleBottom = visibleTop + dialog.clientHeight;
    const fieldBox = field.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(error);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    const isVerticallyVisible = (rect: DOMRect) =>
      rect.top >= visibleTop - 0.5 && rect.bottom <= visibleBottom + 0.5;
    return {
      found: true,
      fieldFocused: document.activeElement === field,
      documentFits: doc.scrollWidth <= doc.clientWidth,
      fieldFitsDialog:
        fieldBox.left >= contentLeft - 0.5 &&
        fieldBox.right <= contentRight + 0.5 &&
        dialog.scrollWidth <= dialog.clientWidth + 0.5,
      errorFitsDialog:
        fragments.length > 0 &&
        fragments.every(
          (rect) =>
            rect.left >= contentLeft - 0.5 && rect.right <= contentRight + 0.5,
        ),
      fieldVisible: isVerticallyVisible(fieldBox),
      errorVisible:
        fragments.length > 0 && fragments.every(isVerticallyVisible),
      errorLines: new Set(fragments.map((rect) => Math.round(rect.top))).size,
      errorText: error.textContent?.trim() ?? "",
    };
  });
}

describe("sandbox create label error layout", () => {
  const longLine = "W".repeat(40);
  const shortLine = "invalid";

  for (const width of [320, 375, 1280]) {
    test(`keeps the invalid Labels field and error inside the dialog at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open("/");
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-create-response", "valid");
        return true;
      });
      await app.open(SANDBOXES);
      await screen.getByRole("button", "Create sandbox").tap();
      const dialog = screen.getByRole("dialog", "Create a sandbox");
      const labels = dialog.getByLabel("Labels");

      for (const line of [longLine, shortLine]) {
        await labels.fill(line);
        await dialog.getByRole("button", "Create").tap();
        const expected = `Write each label as key=value: "${line}"`;
        await expect(dialog.getByText(expected, { exact: true })).toBeVisible();
        await expect(labels).toHaveAttribute("aria-invalid", "true");
        await expect(labels).toHaveValue(line);
        expect(
          await browser.evaluate(() =>
            Number(
              sessionStorage.getItem("ownsand-e2e-create-attempts") ?? "0",
            ),
          ),
          `CreateSandbox attempts after "${line}"`,
        ).toBe(0);

        const layout = await labelErrorLayout(browser);
        const context = `${width} px dialog with "${line}"`;
        expect(layout.found, context).toBe(true);
        expect(layout.fieldFocused, context).toBe(true);
        expect(layout.documentFits, context).toBe(true);
        expect(layout.fieldFitsDialog, context).toBe(true);
        expect(layout.errorFitsDialog, context).toBe(true);
        expect(layout.fieldVisible, context).toBe(true);
        expect(layout.errorVisible, context).toBe(true);
        expect(layout.errorText, context).toBe(expected);
        if (line === longLine && width < 1280) {
          expect(layout.errorLines, `${context} error wraps`).toBeGreaterThan(
            1,
          );
        }
      }
    });
  }
});
