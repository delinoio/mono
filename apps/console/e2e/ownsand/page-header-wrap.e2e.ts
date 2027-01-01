// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const ACME = "0193a000-0000-7000-8000-000000000001";
const TEXT_STYLE_ID = "ownsand-e2e-text-size";
const SNAPSHOTS_DESCRIPTION =
  "Snapshots bleiben auf dem Gerät, auf dem sie erstellt wurden. Exportieren Sie einen Snapshot, um ihn auf anderen Geräten mit demselben Betriebssystem und derselben Architektur zu verwenden. Ein macOS-Snapshot benötigt ein Gerät, das sein Hardwaremodell unterstützt. Der gespeicherte Arbeitsspeicherzustand wird nur auf dem ursprünglichen Gerät wiederhergestellt, sofern die Voraussetzungen erfüllt sind.";
const SETTINGS_DESCRIPTION =
  "Verwalten Sie Organisationsdetails, die Richtlinie für die Agent-Version und die Abrechnung.";

type HeaderDescriptionLayout = {
  found: boolean;
  scrollWidth: number;
  clientWidth: number;
  lines: number;
  textFitsParagraph: boolean;
};

async function setTextSize(browser: Browser, spaced: boolean) {
  await browser.evaluate(
    (arg: { styleId: string; spaced: boolean }) => {
      document.getElementById(arg.styleId)?.remove();
      const style = document.createElement("style");
      style.id = arg.styleId;
      const spacing = arg.spaced
        ? `letter-spacing: 0.12em !important;
           word-spacing: 0.16em !important;
           line-height: 1.5 !important;
           margin-block-end: 2em !important;`
        : "";
      style.textContent = `
        html { font-size: 32px !important; }
        .page-header p { ${spacing} }
      `;
      document.head.append(style);
      return true;
    },
    { styleId: TEXT_STYLE_ID, spaced },
  );
}

function measureHeaderDescription(
  browser: Browser,
  description: string,
): Promise<HeaderDescriptionLayout> {
  return browser.evaluate(async (expected: string) => {
    await document.fonts.ready;
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    const doc = document.documentElement;
    const paragraph = Array.from(
      document.querySelectorAll<HTMLElement>(".page-header p"),
    ).find((element) => element.textContent === expected);
    if (!paragraph) {
      return {
        found: false,
        scrollWidth: doc.scrollWidth,
        clientWidth: doc.clientWidth,
        lines: 0,
        textFitsParagraph: false,
      };
    }
    const paragraphRect = paragraph.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(paragraph);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0,
    );
    return {
      found: true,
      scrollWidth: doc.scrollWidth,
      clientWidth: doc.clientWidth,
      lines: new Set(fragments.map((rect) => Math.round(rect.top))).size,
      textFitsParagraph: fragments.every(
        (rect) =>
          rect.left >= paragraphRect.left - 0.5 &&
          rect.right <= paragraphRect.right + 0.5,
      ),
    };
  }, description);
}

function expectDescriptionWraps(
  layout: HeaderDescriptionLayout,
  message: string,
) {
  expect(layout.found, `${message}: description exists`).toBe(true);
  expect(layout.lines, `${message}: description wraps`).toBeGreaterThan(1);
  expect(layout.textFitsParagraph, `${message}: text fits paragraph`).toBe(
    true,
  );
  expect(
    layout.scrollWidth,
    `${message}: document fits viewport`,
  ).toBeLessThanOrEqual(layout.clientWidth);
}

describe("page header description wrapping", () => {
  for (const { name, path, heading, description } of [
    {
      name: "Snapshots",
      path: "snapshots",
      heading: "Snapshots",
      description: SNAPSHOTS_DESCRIPTION,
    },
    {
      name: "Settings",
      path: "settings",
      heading: "Einstellungen",
      description: SETTINGS_DESCRIPTION,
    },
  ]) {
    test(`wraps the German ${name} description at compact widths and 200% text size`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await browser.evaluate(() => {
        localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang: "de", generation: 1 }),
        );
        return true;
      });
      await app.open(`/orgs/${ACME}/ownsand/${path}`);
      await expect(
        screen.getByRole("heading", { name: heading, level: 1 }),
      ).toBeVisible();
      await expect(
        screen.getByText(description, { exact: true }),
      ).toBeVisible();

      for (const width of [320, 360]) {
        await browser.setViewport({ width, height: 800 });
        await setTextSize(browser, false);
        expectDescriptionWraps(
          await measureHeaderDescription(browser, description),
          `${name} at ${width} px with default spacing`,
        );
        await setTextSize(browser, true);
        expectDescriptionWraps(
          await measureHeaderDescription(browser, description),
          `${name} at ${width} px with text spacing`,
        );
      }
    });
  }
});
