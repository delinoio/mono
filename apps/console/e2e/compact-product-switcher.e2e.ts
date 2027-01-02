// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { SETUP_GUIDANCE_FIXTURE } from "../products/sandrun/e2e/setup-guidance-fixture.ts";

// A name at the maximum length that the organization name field accepts.
const LONG_NAME = "W".repeat(100);
const SHORT_NAME = "W".repeat(8);

type SwitcherLayout = {
  triggerLeft: number;
  triggerRight: number;
  centerX: number;
  centerY: number;
  markLeft: number;
  markRight: number;
  chevronLeft: number;
  chevronRight: number;
  slashRight: number;
  accountLeft: number;
  centerHit: boolean;
  rightEdgeHit: boolean;
  documentFits: boolean;
};

function measureProductSwitcher(): SwitcherLayout {
  const trigger = document.querySelector<HTMLElement>(
    ".console-product-trigger",
  );
  if (!trigger) throw new Error("Missing product switcher trigger");
  const mark = trigger.querySelector("svg:not(.console-chevron)");
  const chevron = trigger.querySelector(".console-chevron");
  const slash = trigger.previousElementSibling;
  const account = document.querySelector<HTMLElement>(
    ".console-mobile-account-trigger",
  );
  if (!mark || !chevron || !slash || !account) {
    throw new Error("Missing compact breadcrumb elements");
  }
  const triggerBox = trigger.getBoundingClientRect();
  const markBox = mark.getBoundingClientRect();
  const chevronBox = chevron.getBoundingClientRect();
  const slashBox = slash.getBoundingClientRect();
  const accountBox = account.getBoundingClientRect();
  const centerX = triggerBox.left + triggerBox.width / 2;
  const centerY = triggerBox.top + triggerBox.height / 2;
  const centerHit = document.elementFromPoint(centerX, centerY);
  const rightEdgeHit = document.elementFromPoint(triggerBox.right - 1, centerY);
  const root = document.documentElement;
  return {
    triggerLeft: triggerBox.left,
    triggerRight: triggerBox.right,
    centerX,
    centerY,
    markLeft: markBox.left,
    markRight: markBox.right,
    chevronLeft: chevronBox.left,
    chevronRight: chevronBox.right,
    slashRight: slashBox.right,
    accountLeft: accountBox.left,
    centerHit: centerHit !== null && trigger.contains(centerHit),
    rightEdgeHit: rightEdgeHit !== null && trigger.contains(rightEdgeHit),
    documentFits: root.scrollWidth === root.clientWidth,
  };
}

describe("Compact Console product switcher", () => {
  for (const width of [320, 390]) {
    test(`keeps the product mark and chevron inside the trigger at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 800 });
      for (const name of [LONG_NAME, SHORT_NAME]) {
        await app.open("/");
        await browser.evaluate(
          ({ name, fixtureKey }) => {
            sessionStorage.setItem("console.organizationName", name);
            sessionStorage.setItem(fixtureKey, "without-work-sources");
            return null;
          },
          { name, fixtureKey: SETUP_GUIDANCE_FIXTURE },
        );
        await app.open("/orgs/acme/sandrun/profiles");
        await expect(screen.getByText("No runner profiles")).toBeVisible();

        const layout = await browser.evaluate(measureProductSwitcher);
        const context = `${width}px with ${name.length} W characters`;
        expect(
          layout.markLeft,
          `${context}: mark stays inside the trigger's left edge`,
        ).toBeGreaterThanOrEqual(layout.triggerLeft - 0.5);
        expect(
          layout.markRight,
          `${context}: mark stays inside the trigger's right edge`,
        ).toBeLessThanOrEqual(layout.triggerRight + 0.5);
        expect(
          layout.chevronLeft,
          `${context}: chevron stays inside the trigger's left edge`,
        ).toBeGreaterThanOrEqual(layout.triggerLeft - 0.5);
        expect(
          layout.chevronRight,
          `${context}: chevron stays inside the trigger's right edge`,
        ).toBeLessThanOrEqual(layout.triggerRight + 0.5);
        expect(
          layout.triggerLeft,
          `${context}: trigger clears the breadcrumb slash`,
        ).toBeGreaterThanOrEqual(layout.slashRight);
        expect(
          layout.triggerRight,
          `${context}: trigger clears the account control`,
        ).toBeLessThanOrEqual(layout.accountLeft);
        expect(
          layout.centerHit,
          `${context}: hit test at the center reaches the trigger`,
        ).toBe(true);
        expect(
          layout.rightEdgeHit,
          `${context}: hit test at the right edge reaches the trigger`,
        ).toBe(true);
        expect(
          layout.documentFits,
          `${context}: the top bar does not widen the document`,
        ).toBe(true);

        await browser.mouse.move(layout.centerX, layout.centerY);
        await browser.mouse.down();
        await browser.mouse.up();
        await expect(
          screen.getByRole("menuitem", "Overview", { exact: true }),
        ).toBeVisible();
        expect(
          await browser.evaluate(
            () => document.querySelectorAll("[role=menuitem]").length,
          ),
          `${context}: the product menu opens every choice`,
        ).toBe(7);
        await browser.keyboard.press("Escape");
        await expect(
          screen.getByRole("menuitem", "Overview", { exact: true }),
        ).toBeHidden();
      }
    });
  }
});
