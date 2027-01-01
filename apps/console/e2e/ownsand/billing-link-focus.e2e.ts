// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

import {
  mockBillingPath,
  mockOrgPath,
  useBillingDialogFixture,
} from "./billing-fixture.ts";
import { waitForDialogExit } from "../../products/ownsand/e2e/dialog-exit.ts";

async function refreshBillingList({
  key,
  value,
}: {
  key: string;
  value: string;
}) {
  sessionStorage.setItem(`ownsand-e2e-billing-list-${key}`, value);
  const now = Date.now;
  // React Query refetches stale queries when the tab becomes visible.
  Date.now = () => now() + 11_000;
  try {
    window.dispatchEvent(new Event("visibilitychange"));
    await Promise.resolve();
  } finally {
    Date.now = now;
  }
  return true;
}

/**
 * Whether the billing heading is visible between the sticky top bar and the
 * bottom of the viewport.
 */
function billingHeadingInView() {
  const heading = document.getElementById("billing-title");
  const topBar = document.querySelector(".dui-topbar");
  if (!heading || !topBar) return false;
  const { top, bottom } = heading.getBoundingClientRect();
  return (
    top >= topBar.getBoundingClientRect().bottom && bottom <= window.innerHeight
  );
}

describe("billing link focus", () => {
  useBillingDialogFixture();

  test("focuses the first option after loading and on cached reopen", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
      sessionStorage.setItem("ownsand-e2e-billing-list-initial", "hold");
      return true;
    });
    await app.open(mockBillingPath);
    const opener = screen.getByRole("button", "Link a billing account");
    await opener.tap();
    const dialog = screen.getByRole("dialog", "Link a billing account");
    const first = dialog.getByRole("radio", "Acme Robotics billing · Owner");
    await expect(first).toBeHidden();
    await expect(dialog.getByRole("button", "Link")).toHaveAttribute(
      "disabled",
      "",
    );
    await expect
      .poll(() =>
        browser.evaluate(() =>
          sessionStorage.getItem("ownsand-e2e-billing-list-initial"),
        ),
      )
      .toEqual("held");

    await browser.evaluate(() =>
      window.dispatchEvent(
        new Event("ownsand-e2e-billing-list-initial-release"),
      ),
    );
    await expect(first).toBeFocused();
    await app.screenshot("billing-link-focus-after-loading");
    await dialog.getByRole("radio", "Research lab credits · Admin").tap();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await opener.tap();
    await expect(first).toBeFocused();
    await expect(first).toHaveAttribute("aria-checked", "false");
    await app.screenshot("billing-link-focus-cached-reopen");
  });

  test("keeps focus on retained controls and moves focus when its option disappears", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
      return true;
    });
    await app.open(mockBillingPath);
    await screen.getByRole("button", "Link a billing account").tap();
    const dialog = screen.getByRole("dialog", "Link a billing account");
    const first = dialog.getByRole("radio", "Acme Robotics billing · Owner");
    const lab = dialog.getByRole("radio", "Research lab credits · Admin");
    const cancel = dialog.getByRole("button", "Cancel");
    const link = dialog.getByRole("button", "Link");
    await expect(first).toBeFocused();
    await browser.keyboard.press("Space");
    await expect(first).toHaveAttribute("aria-checked", "true");

    for (const [target, name, screenshot] of [
      [cancel, "Acme billing renamed", "cancel"],
      [link, "Acme billing updated", "link"],
    ] as const) {
      await browser.keyboard.press("Tab");
      await expect(target).toBeFocused();
      await browser.evaluate(refreshBillingList, {
        key: "rename-first",
        value: name,
      });
      await expect(
        dialog.getByRole("radio", `${name} · Owner`),
      ).toHaveAttribute("aria-checked", "true");
      await expect(target).toBeFocused();
      await app.screenshot(`billing-link-focus-${screenshot}`);
    }

    // Move focus independently of selection so a jump to the checked radio fails the test.
    await browser.evaluate(() => {
      document
        .querySelectorAll<HTMLElement>('[role="dialog"] [role="radio"]')[1]
        ?.focus();
      return true;
    });
    await expect(lab).toBeFocused();
    await browser.evaluate(refreshBillingList, {
      key: "rename-first",
      value: "Acme billing refreshed",
    });
    const renamed = dialog.getByRole("radio", "Acme billing refreshed · Owner");
    await expect(renamed).toHaveAttribute("aria-checked", "true");
    await expect(lab).toBeFocused();
    await app.screenshot("billing-link-focus-retained-option");

    await renamed.tap();
    await expect(renamed).toBeFocused();
    await browser.evaluate(refreshBillingList, {
      key: "remove-first",
      value: "true",
    });
    await expect(renamed).toBeHidden();
    await expect(lab).toHaveAttribute("aria-checked", "false");
    await expect(lab).toBeFocused();
    await app.screenshot("billing-link-focus-removed-option");
  });

  test("focuses the page heading when Back closes the link dialog", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
      return true;
    });
    await app.open(`${mockOrgPath}/settings`);
    await screen.getByRole("link", "Link a billing account").tap();
    await screen.getByRole("button", "Link a billing account").tap();
    const dialog = screen.getByRole("dialog", "Link a billing account");
    await expect(
      dialog.getByRole("radio", "Acme Robotics billing · Owner"),
    ).toBeFocused();

    await browser.evaluate(() => {
      history.back();
      return true;
    });
    await expect(dialog).toBeHidden();
    await expect(screen.getByRole("heading", "Settings")).toBeFocused();
    await app.screenshot("billing-link-focus-back-closes-dialog");
    await browser.keyboard.press("Tab");
    await expect(screen.getByRole("radio", "General & Policy")).toBeFocused();

    // Forward and Back again, now with the focus on the section control.
    await browser.evaluate(() => {
      history.forward();
      return true;
    });
    await expect(
      screen.getByRole("button", "Link a billing account"),
    ).toBeVisible();
    await expect(screen.getByRole("radio", "General & Policy")).toBeFocused();
    await expect(dialog).toBeHidden();
  });

  for (const [label, viewport] of [
    ["phone", { width: 320, height: 568 }],
    ["desktop", { width: 1280, height: 800 }],
  ] as const) {
    test(`keeps focus in the dialog when a refresh disables Link on a ${label} viewport`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport(viewport);
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
        return true;
      });
      await app.open(mockBillingPath);
      await screen.getByRole("button", "Link a billing account").tap();
      const dialog = screen.getByRole("dialog", "Link a billing account");
      const first = dialog.getByRole("radio", "Acme Robotics billing · Owner");
      const lab = dialog.getByRole("radio", "Research lab credits · Admin");
      const cancel = dialog.getByRole("button", "Cancel");
      const link = dialog.getByRole("button", "Link");
      await expect(first).toBeFocused();
      await expect(lab).toBeVisible();
      await browser.keyboard.press("Space");
      await expect(first).toHaveAttribute("aria-checked", "true");
      await browser.keyboard.press("Tab");
      await expect(cancel).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(link).toBeFocused();

      await browser.evaluate(refreshBillingList, {
        key: "remove-all",
        value: "true",
      });
      await expect(first).toBeHidden();
      await expect(lab).toBeHidden();
      await expect(link).toHaveAttribute("disabled", "");
      await expect(cancel).toBeFocused();

      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-billing-list-remove-first", "true");
        return true;
      });
      await browser.evaluate(refreshBillingList, {
        key: "remove-all",
        value: "false",
      });
      await expect(lab).toBeFocused();
      await expect(first).toBeHidden();
      await expect(lab).toHaveAttribute("aria-checked", "false");
      await browser.keyboard.press("Space");
      await expect(lab).toHaveAttribute("aria-checked", "true");
    });

    test(`brings the billing section into view on a ${label} viewport`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport(viewport);
      await browser.evaluate(() => {
        sessionStorage.setItem("ownsand-e2e-billing-status-seed", "blocked");
        return true;
      });
      const heading = screen.getByRole("heading", "Billing");
      const expectRevealed = async (screenshot: string) => {
        await expect(heading).toBeFocused();
        await expect
          .poll(() => browser.evaluate(billingHeadingInView))
          .toBe(true);
        await app.screenshot(`billing-link-${label}-${screenshot}`);
      };

      // The banner link from another page.
      await app.open(`${mockOrgPath}/sandboxes`);
      await screen.getByRole("link", "Link a billing account").tap();
      await expectRevealed("from-sandboxes");

      // The banner link while the billing section is already shown.
      await browser.evaluate(() => {
        window.scrollTo(0, 0);
        return true;
      });
      await screen.getByRole("link", "Link a billing account").tap();
      await expectRevealed("already-shown");

      // The banner link from another section of Settings.
      await app.open(`${mockOrgPath}/settings`);
      await screen.getByRole("link", "Link a billing account").tap();
      await expectRevealed("from-settings");

      // The billing link of the sandbox list.
      await app.open(`${mockOrgPath}/sandboxes`);
      await screen.getByRole("link", "View billing →").tap();
      await expectRevealed("view-billing");
    });
  }
});
