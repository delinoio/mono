// SPDX-License-Identifier: Apache-2.0
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import en from "../../products/sandflow/i18n/messages/en.json";

const NESTED_EVENT_FIXTURE_KEY = "sandflow.e2e-nested-event-run";

async function measureEventField(
  browser: WebFixtures["browser"],
  stepName: string,
) {
  return browser.evaluate((name) => {
    const article = Array.from(
      document.querySelectorAll<HTMLElement>(".sandflow-root article.step"),
    ).find(
      (item) =>
        item.querySelector(":scope > details > summary strong")?.textContent ===
        name,
    );
    const input = article?.querySelector<HTMLInputElement>("input.code");
    const send = article?.querySelector<HTMLButtonElement>("button");
    if (!article || !input || !send) {
      throw new Error("Event field is not rendered");
    }
    const style = getComputedStyle(input);
    const rect = input.getBoundingClientRect();
    const contentWidth =
      rect.width -
      parseFloat(style.paddingLeft) -
      parseFloat(style.paddingRight) -
      parseFloat(style.borderLeftWidth) -
      parseFloat(style.borderRightWidth);
    const canvas = document.createElement("canvas");
    const context = canvas.getContext("2d");
    if (!context) throw new Error("Canvas is unavailable");
    context.font = style.font;
    return {
      contentWidth,
      textWidth: context.measureText(input.value).width,
      buttonHeight: send.getBoundingClientRect().height,
      value: input.value,
    };
  }, stepName);
}

describe("sandflow run timeline", () => {
  test("keeps a deeply nested event field readable at desktop widths", async ({
    app,
    browser,
    screen,
  }) => {
    const payload = '{"event":"ship"}';
    await browser.setViewport({ width: 1024, height: 680 });
    await app.open("/");
    await browser.evaluate((key) => {
      window.sessionStorage.setItem(key, "true");
      return null;
    }, NESTED_EVENT_FIXTURE_KEY);
    await app.open("/orgs/acme/sandflow");

    const step = screen.getByRole("article", {
      name: /20 Wait for event Event Waiting$/,
    });
    await expect(step).toBeVisible();
    await step.scrollIntoView();
    const input = step.getByLabel(en.input);
    await input.fill(payload);
    await expect(input).toHaveValue(payload);

    const desktop = await measureEventField(browser, "Wait for event");
    expect(desktop.value).toBe(payload);
    expect(desktop.contentWidth).toBeGreaterThan(0);
    expect(desktop.contentWidth).toBeGreaterThanOrEqual(desktop.textWidth);
    expect(desktop.buttonHeight).toBeLessThanOrEqual(60);
    await app.screenshot("sandflow-nested-event-1024px");

    await browser.setViewport({ width: 901, height: 680 });
    await expect(input).toHaveValue(payload);
    const minimumDesktop = await measureEventField(browser, "Wait for event");
    expect(minimumDesktop.value).toBe(payload);
    expect(minimumDesktop.contentWidth).toBeGreaterThanOrEqual(
      minimumDesktop.textWidth,
    );
    expect(minimumDesktop.buttonHeight).toBeLessThanOrEqual(60);

    await browser.setViewport({ width: 760, height: 680 });
    await waitForCompactTopBar(browser);
    await step.scrollIntoView();
    await expect(input).toHaveValue(payload);
    const compact = await measureEventField(browser, "Wait for event");
    expect(compact.value).toBe(payload);
    expect(compact.contentWidth).toBeGreaterThan(0);
    expect(compact.contentWidth).toBeGreaterThanOrEqual(compact.textWidth);
    await app.screenshot("sandflow-nested-event-760px");
  });
});
