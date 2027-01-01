// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { RUN_PICKER_IDS, RUN_PICKER_KEY } from "./run-fixture.ts";

const cases = [
  { lang: "ko", width: 320 },
  { lang: "ko", width: 520 },
  { lang: "fr", width: 320 },
  { lang: "fr", width: 520 },
  { lang: "en", width: 320 },
  { lang: "en", width: 520 },
] as const;

describe("SandFlow compact run picker", () => {
  for (const { lang, width } of cases) {
    test(`keeps the selected run suffix visible in ${lang} at ${width}px`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 800 });
      await app.open("/");
      await browser.evaluate(
        ({ key, lang }) => {
          sessionStorage.setItem(key, "true");
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang, generation: Date.now() }),
          );
          return null;
        },
        { key: RUN_PICKER_KEY, lang },
      );
      await app.open("/orgs/acme/sandflow");
      const picker = browser.locator(".sandflow-root .run-picker select");
      await expect(picker).toBeAttached();
      const shown: string[] = [];
      for (const runId of [
        RUN_PICKER_IDS[0],
        RUN_PICKER_IDS[1],
        RUN_PICKER_IDS[0],
      ]) {
        await picker.selectOption({ value: runId });
        await expect(picker).toHaveValue(runId);
        await expect(
          browser.locator(".sandflow-root .timeline > small code"),
        ).toHaveText(runId);
        const metrics = await browser.evaluate((runId) => {
          const select = document.querySelector<HTMLSelectElement>(
            ".sandflow-root .run-picker select",
          );
          if (!select) throw new Error("Missing compact run picker");
          const option = Array.from(select.options).find(
            (candidate) => candidate.value === runId,
          );
          if (!option) throw new Error("Missing run option for " + runId);
          const text = option.textContent ?? "";
          const style = getComputedStyle(select);
          const padding =
            parseFloat(style.paddingLeft) + parseFloat(style.paddingRight);
          // A native select draws its dropdown arrow inside the content box.
          const available = select.clientWidth - padding - 24;
          const context = document.createElement("canvas").getContext("2d");
          if (!context) throw new Error("Missing 2D canvas context");
          context.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
          let visible = "";
          for (const char of text) {
            if (context.measureText(visible + char).width > available) break;
            visible += char;
          }
          return { text, visible, available };
        }, runId);
        expect(
          metrics.available,
          `${lang} at ${width}px leaves room in the picker`,
        ).toBeGreaterThan(0);
        expect(
          metrics.visible.includes(runId.slice(-8)),
          `${lang} at ${width}px shows the run suffix in "${metrics.visible}"`,
        ).toBe(true);
        shown.push(metrics.visible);
      }
      expect(
        shown[0],
        `${lang} at ${width}px distinguishes the two runs`,
      ).not.toBe(shown[1]);
      expect(shown[2], `${lang} at ${width}px restores the first run`).toBe(
        shown[0],
      );
    });
  }
});
