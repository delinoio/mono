// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { EVENT_SPACING_KEY, EVENT_SPACING_WORKFLOWS } from "./run-fixture.ts";

const cases = [
  { lang: "ko", template: "이벤트: {name}" },
  { lang: "fr", template: "Événement : {name}" },
] as const;

describe("SandFlow event trigger selector", () => {
  for (const { lang, template } of cases) {
    test(`keeps internal spaces in the displayed event identifier in ${lang}`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width: 1280, height: 900 });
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
        { key: EVENT_SPACING_KEY, lang },
      );
      await app.open("/orgs/acme/sandflow");
      const select = browser.locator(".sandflow-root .start-form select");
      const measured: {
        line: string;
        label: string;
        width: number;
        spaceWidth: number;
      }[] = [];
      for (const workflow of EVENT_SPACING_WORKFLOWS) {
        await browser
          .locator(
            `.sandflow-root .sandflow-workflow-btn[title="${workflow.workflowId}"]`,
          )
          .tap();
        await expect(browser.locator(".sandflow-root h1")).toHaveText(
          workflow.name,
        );
        await expect(select).toBeAttached();
        await select.selectOption({ value: "event" });
        await expect(select).toHaveValue("event");
        const metrics = await browser.evaluate(() => {
          const trigger = document.querySelector<HTMLSelectElement>(
            ".sandflow-root .start-form select",
          );
          if (!trigger) throw new Error("Missing SandFlow trigger selector");
          const line =
            trigger.innerText.split("\n")[trigger.selectedIndex] ?? "";
          const style = getComputedStyle(trigger);
          const context = document.createElement("canvas").getContext("2d");
          if (!context) throw new Error("Missing 2D canvas context");
          context.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
          return {
            line,
            label: line.replaceAll("\u00a0", " "),
            width: trigger.getBoundingClientRect().width,
            spaceWidth: context.measureText(" ").width,
          };
        });
        expect(metrics.label).toBe(
          template.replace("{name}", workflow.eventName),
        );
        measured.push(metrics);
      }
      const single = measured[0]!;
      const double = measured[1]!;
      const west = measured[2]!;
      expect(double.line).not.toBe(single.line);
      expect(double.width - single.width).toBeGreaterThan(
        single.spaceWidth / 2,
      );
      expect(west.line).not.toBe(single.line);
      expect(west.line).not.toBe(double.line);
    });
  }
});
