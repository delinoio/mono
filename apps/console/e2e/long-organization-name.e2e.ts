// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

// An unbroken name of the longest length that the name field accepts.
const NAME = "Z".repeat(100);

// The pages that repeat the organization name, with one element of each that is
// on the page only after its content has loaded.
const PAGES = [
  { path: "/orgs/acme/", ready: ".console-product-card" },
  { path: "/orgs/acme/settings/members", ready: ".console-danger-row" },
  { path: "/orgs/acme/settings/billing", ready: ".console-billing-card" },
];

describe("Console long organization names", () => {
  test("stay inside a phone viewport", async ({ app, browser, screen }) => {
    await browser.setViewport({ width: 360, height: 800 });
    await app.open("/orgs/acme/");
    await browser.evaluate((name) => {
      sessionStorage.setItem("console.organizationName", name);
      return null;
    }, NAME);

    for (const { path, ready } of PAGES) {
      await app.open(path);
      await expect(browser.locator(ready).first()).toBeVisible();
      const widths = await browser.evaluate((wanted: string) => {
        return {
          named: document.querySelector("main")!.textContent!.includes(wanted),
          scrollWidth: document.documentElement.scrollWidth,
          clientWidth: document.documentElement.clientWidth,
        };
      }, NAME);
      expect(widths.named, `${path} shows the name`).toBe(true);
      expect(
        widths.scrollWidth,
        `${path} does not scroll sideways`,
      ).toBeLessThanOrEqual(widths.clientWidth);
    }

    // The dialog is outside the page, so its text does not widen the document.
    await app.open("/orgs/acme/settings/members");
    await screen
      .getByRole("button", "Remove mock-user-member", { exact: true })
      .tap();
    await expect(screen.getByRole("alertdialog")).toBeVisible();
    const dialog = await browser.evaluate((_: null) => {
      const text = document.querySelector(
        "[role=alertdialog] .dui-dialog-description",
      )!;
      return {
        scrollWidth: text.scrollWidth,
        clientWidth: text.clientWidth,
      };
    }, null);
    expect(
      dialog.scrollWidth,
      "the dialog text stays inside the dialog",
    ).toBeLessThanOrEqual(dialog.clientWidth);
  });
});
