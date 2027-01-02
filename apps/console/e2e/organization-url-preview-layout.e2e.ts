// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { organizationPath } from "../src/catalog.ts";

// The longest slug that the organization URL field accepts.
const LONG_SLUG = "a".repeat(63);

const CATALOGS = [
  { lang: "en", messages: en },
  { lang: "ko", messages: ko },
  { lang: "ja", messages: ja },
  { lang: "zh-Hans", messages: zhHans },
  { lang: "es", messages: es },
  { lang: "fr", messages: fr },
  { lang: "de", messages: de },
  { lang: "pt-BR", messages: ptBR },
] as const;

type PreviewLayout = {
  found: boolean;
  documentFits: boolean;
  dialogOverflow: number;
  fieldsFit: boolean;
  descriptionFits: boolean;
  descriptionLines: number;
  descriptionText: string;
};

async function waitForDialogTransition(browser: Browser) {
  await expect
    .poll(() =>
      browser.evaluate(() => {
        const dialog = document.querySelector<HTMLElement>('[role="dialog"]');
        return dialog !== null && dialog.getAnimations().length === 0;
      }),
    )
    .toBe(true);
}

/**
 * Measures the dialog and its organization URL field guidance against the
 * dialog's horizontal content box. The unbroken full URL can widen the form
 * past the dialog unless the description wraps.
 */
function previewLayout(
  browser: Browser,
  expectedText: string,
): Promise<PreviewLayout> {
  return browser.evaluate((expected: string): PreviewLayout => {
    const failed: PreviewLayout = {
      found: false,
      documentFits: false,
      dialogOverflow: 0,
      fieldsFit: false,
      descriptionFits: false,
      descriptionLines: 0,
      descriptionText: "",
    };
    const dialog = document.querySelector<HTMLElement>('[role="dialog"]');
    if (!dialog) return failed;
    const description = Array.from(
      dialog.querySelectorAll<HTMLElement>(".dui-text-field-description"),
    ).find((element) => element.textContent?.trim() === expected);
    const inputs = Array.from(
      dialog.querySelectorAll<HTMLInputElement>(
        'form.console-dialog-form input[name="name"], form.console-dialog-form input[name="slug"]',
      ),
    );
    if (!description || inputs.length !== 2) return failed;
    const box = dialog.getBoundingClientRect();
    const style = getComputedStyle(dialog);
    const contentLeft =
      box.left + dialog.clientLeft + Number.parseFloat(style.paddingLeft);
    const contentRight =
      box.left +
      dialog.clientLeft +
      dialog.clientWidth -
      Number.parseFloat(style.paddingRight);
    const range = document.createRange();
    range.selectNodeContents(description);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    const fieldsFit = inputs.every((input) => {
      const inputBox = input.getBoundingClientRect();
      return (
        inputBox.left >= contentLeft - 0.5 &&
        inputBox.right <= contentRight + 0.5
      );
    });
    return {
      found: true,
      documentFits:
        document.documentElement.scrollWidth <=
        document.documentElement.clientWidth,
      dialogOverflow: dialog.scrollWidth - dialog.clientWidth,
      fieldsFit,
      descriptionFits:
        fragments.length > 0 &&
        fragments.every(
          (rect) =>
            rect.left >= contentLeft - 0.5 && rect.right <= contentRight + 0.5,
        ),
      descriptionLines: new Set(fragments.map((rect) => Math.round(rect.top)))
        .size,
      descriptionText: description.textContent?.trim() ?? "",
    };
  }, expectedText);
}

describe("organization URL preview layout", () => {
  for (const width of [320, 390, 1280]) {
    for (const { lang, messages } of CATALOGS) {
      test(`keeps the ${lang} organization URL preview inside the dialog at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 844 });
        await app.open("/");
        await browser.evaluate(
          ({ lang }) => {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang, generation: Date.now() }),
            );
            return null;
          },
          { lang },
        );
        await app.open("/orgs/acme/");
        const switcher = screen.getByRole("button", {
          name: `${messages.organization}: Acme Robotics`,
        });
        await expect(switcher).toBeVisible();
        await switcher.tap();
        await screen.getByRole("menuitem", messages.create).tap();
        const dialog = screen.getByRole("dialog", messages.create);
        await dialog.getByLabel(messages.name).fill("Team");
        await dialog.getByLabel(messages.slug).fill(LONG_SLUG);

        const expected = messages.slugDescription.replace(
          "{path}",
          organizationPath(LONG_SLUG),
        );
        await expect(dialog.getByText(expected, { exact: true })).toBeVisible();
        await waitForDialogTransition(browser);
        const layout = await previewLayout(browser, expected);
        const context = `${lang} at ${width}px`;

        expect(layout.found, `${context}: dialog preview exists`).toBe(true);
        expect(
          layout.descriptionText,
          `${context}: preview shows the full URL`,
        ).toBe(expected);
        expect(layout.documentFits, `${context}: page fits viewport`).toBe(
          true,
        );
        expect(
          layout.dialogOverflow,
          `${context}: dialog does not scroll sideways`,
        ).toBeLessThanOrEqual(0.5);
        expect(layout.fieldsFit, `${context}: fields stay inside dialog`).toBe(
          true,
        );
        expect(
          layout.descriptionFits,
          `${context}: preview and guidance stay inside dialog`,
        ).toBe(true);
        expect(
          layout.descriptionLines,
          `${context}: preview and guidance wrap`,
        ).toBeGreaterThan(1);
      });
    }
  }
});
